package insights

import (
	"context"
	"encoding/json"
	"fmt"
	"math"

	"github.com/google/uuid"

	"app/internal/platform/costs"
	"app/internal/platform/db"
)

// Metric computation from the two spines (RULES §5). Every function returns Metrics with missing-data
// reasons; nothing here writes. store() upserts them into metric_facts.

// BatchMetrics: harvest kg, area, cost (issued inputs at FIFO + expenses on the batch), revenue (sale lines of
// its lots), water, and the ratios cost/kg, yield/acre, revenue/kg, water/kg, profit.
func BatchMetrics(ctx context.Context, q db.Querier, org, batch uuid.UUID) ([]Metric, error) {
	// ---- area: batch_areas, falling back to the plot's or field's area
	rows, err := q.Query(ctx, `SELECT ba.id::text, coalesce(ba.area_m2, p.area_m2, CASE WHEN ba.plot_id IS NULL THEN f.area_m2 END),
			ba.plot_id IS NOT NULL, coalesce(ba.plot_id, ba.field_id)::text, coalesce(p.name, f.name)
		FROM batch_areas ba JOIN fields f ON f.id=ba.field_id LEFT JOIN plots p ON p.id=ba.plot_id
		WHERE ba.batch_id=$1 AND ba.org_id=$2 AND ba.deleted_at IS NULL ORDER BY ba.created_at`, batch, org)
	if err != nil {
		return nil, err
	}
	area := Metric{Key: "area_acres", Unit: "acre", Missing: []Missing{}}
	var total, withArea int
	var m2 float64
	for rows.Next() {
		var id, place, name string
		var a *float64
		var isPlot bool
		if err := rows.Scan(&id, &a, &isPlot, &place, &name); err != nil {
			rows.Close()
			return nil, err
		}
		total++
		if a != nil {
			withArea++
			m2 += *a
		} else {
			area.Missing = append(area.Missing, areaMissing(isPlot, place, name))
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if total == 0 {
		area.Missing = append(area.Missing, Missing{Code: "no_area", Entity: "crop_batch", ID: batch.String(),
			Label: "No fields or plots linked to this batch", FixPath: "/work/batch/" + batch.String()})
	} else {
		area.Completeness = float64(withArea) / float64(total)
		if withArea > 0 {
			area.Value = val(round(Acres(m2)))
		}
	}

	// ---- harvest kg (root lots only: split children would count twice)
	kg, err := harvestKg(ctx, q, `l.crop_batch_id=$1 AND l.org_id=$2`, "l.qty", batch, org)
	if err != nil {
		return nil, err
	}

	// ---- cost of production (RULES §5): inputs at FIFO + labour + machine + energy/fuel/water + expenses on the
	// batch (+ a share of the farm's unallocated expenses by area when cost_settings.overheads_share is on).
	set, err := costs.Load(ctx, q, org)
	if err != nil {
		return nil, err
	}
	var inputCost, expenseCost float64
	var inputs, unissued int
	if err := q.QueryRow(ctx, `SELECT coalesce(sum(ai.cost),0), count(*), count(*) FILTER (WHERE ai.cost IS NULL)
		FROM activity_inputs ai JOIN activities a ON a.id=ai.activity_id
		WHERE a.crop_batch_id=$1 AND a.org_id=$2 AND a.deleted_at IS NULL AND ai.deleted_at IS NULL AND a.status='done'`,
		batch, org).Scan(&inputCost, &inputs, &unissued); err != nil {
		return nil, err
	}
	if err := q.QueryRow(ctx, `SELECT coalesce(sum(amount),0) FROM expenses
		WHERE target_type='crop_batch' AND target_id=$1 AND org_id=$2 AND status='posted' AND deleted_at IS NULL`,
		batch, org).Scan(&expenseCost); err != nil {
		return nil, err
	}
	var labourCost, labourHours, machineCost, fuelL float64
	var labourN, labourUnpriced, machineN, machineUnpriced int
	if err := q.QueryRow(ctx, `SELECT coalesce(sum(l.cost),0), coalesce(sum(l.hours),0), count(*), count(*) FILTER (WHERE l.cost IS NULL)
		FROM activity_labour l JOIN activities a ON a.id=l.activity_id
		WHERE a.crop_batch_id=$1 AND a.org_id=$2 AND a.deleted_at IS NULL AND l.deleted_at IS NULL AND a.status='done'`,
		batch, org).Scan(&labourCost, &labourHours, &labourN, &labourUnpriced); err != nil {
		return nil, err
	}
	if err := q.QueryRow(ctx, `SELECT coalesce(sum(x.cost),0), coalesce(sum(x.fuel_l),0), count(*), count(*) FILTER (WHERE x.cost IS NULL)
		FROM activity_machine x JOIN activities a ON a.id=x.activity_id
		WHERE a.crop_batch_id=$1 AND a.org_id=$2 AND a.deleted_at IS NULL AND x.deleted_at IS NULL AND a.status='done'`,
		batch, org).Scan(&machineCost, &fuelL, &machineN, &machineUnpriced); err != nil {
		return nil, err
	}
	var resCost, kwh float64
	var resN, resUnpriced int
	rrows, err := q.Query(ctx, `SELECT ar.kind, ar.qty*u.to_base, ar.cost FROM activity_resources ar
		JOIN activities a ON a.id=ar.activity_id JOIN units u ON u.code=ar.unit
		WHERE a.crop_batch_id=$1 AND a.org_id=$2 AND ar.deleted_at IS NULL AND a.deleted_at IS NULL`, batch, org)
	if err != nil {
		return nil, err
	}
	for rrows.Next() {
		var kind string
		var qty float64
		var c *float64
		if err := rrows.Scan(&kind, &qty, &c); err != nil {
			rrows.Close()
			return nil, err
		}
		switch kind {
		case "energy":
			kwh += qty
		case "fuel":
			fuelL += qty
		}
		if p := costs.Resource(set, kind, qty, c); p != nil {
			resCost += *p
		}
		if kind != "water" { // own water is often free: unpriced water is not a gap
			resN++
			if costs.Resource(set, kind, qty, c) == nil {
				resUnpriced++
			}
		}
	}
	rrows.Close()
	if err := rrows.Err(); err != nil {
		return nil, err
	}
	overhead := Metric{Key: "overheads", Unit: "money", Money: true, Completeness: 1, Missing: []Missing{}}
	if set.OverheadsShare {
		var farmExp float64
		var farmM2 *float64
		if err := q.QueryRow(ctx, `SELECT coalesce((SELECT sum(e.amount) FROM expenses e WHERE e.org_id=b.org_id AND e.farm_id=b.farm_id
				AND e.status='posted' AND e.deleted_at IS NULL AND (e.target_type IS NULL OR e.target_type='farm')
				AND e.date BETWEEN b.start_date AND coalesce(b.end_date, (now() AT TIME ZONE co.timezone)::date)), 0),
			(SELECT sum(f.area_m2) FROM fields f WHERE f.farm_id=b.farm_id AND f.deleted_at IS NULL)
			FROM crop_batches b JOIN orgs o ON o.id=b.org_id JOIN countries co ON co.code=o.country_code WHERE b.id=$1 AND b.org_id=$2`,
			batch, org).Scan(&farmExp, &farmM2); err != nil {
			return nil, err
		}
		share, ok := OverheadShare(farmExp, m2, farmM2)
		if ok {
			overhead.Value = val(round(share))
		} else if farmExp > 0 {
			overhead.Completeness = 0
			overhead.Missing = append(overhead.Missing, Missing{Code: "overhead_area_missing", Entity: "crop_batch", ID: batch.String(),
				Label: "Farm or batch area not entered: overheads cannot be shared"})
		} else {
			overhead.Value = val(0)
		}
	}
	var ovh float64
	if overhead.Value != nil {
		ovh = *overhead.Value
	}
	// ---- planting material raised in the nursery (M13-B5): plants moved in × their cost per plant
	var plantingCost float64
	if err := q.QueryRow(ctx, `SELECT coalesce(sum(qty * unit_cost), 0)::float8 FROM nursery_logs
		WHERE crop_batch_id=$1 AND org_id=$2 AND kind='transplanted' AND deleted_at IS NULL`, batch, org).Scan(&plantingCost); err != nil {
		return nil, err
	}
	costTotal := inputCost + expenseCost + labourCost + machineCost + resCost + ovh + plantingCost
	cost := Metric{Key: "cost", Unit: "money", Money: true, Value: val(round(costTotal)), Completeness: 1, Missing: []Missing{}}
	lines, priced := inputs+labourN+machineN+resN, inputs-unissued+labourN-labourUnpriced+machineN-machineUnpriced+resN-resUnpriced
	if lines > 0 && priced < lines {
		cost.Completeness = float64(priced) / float64(lines)
	}
	if unissued > 0 {
		cost.Missing = append(cost.Missing, Missing{Code: "input_cost_missing", Entity: "crop_batch", ID: batch.String(),
			Label: fmt.Sprintf("%d of %d inputs not issued from stock (no cost)", unissued, inputs)})
	}
	if labourUnpriced > 0 {
		cost.Missing = append(cost.Missing, Missing{Code: "labour_cost_missing", Entity: "crop_batch", ID: batch.String(),
			Label: fmt.Sprintf("%d of %d labour lines have no wage rate or agreed pay", labourUnpriced, labourN), FixPath: "/settings/people"})
	}
	if machineUnpriced > 0 {
		cost.Missing = append(cost.Missing, Missing{Code: "machine_rate_missing", Entity: "crop_batch", ID: batch.String(),
			Label: fmt.Sprintf("%d of %d machine lines have no hourly rate or purchase cost and life", machineUnpriced, machineN)})
	}
	if resUnpriced > 0 {
		cost.Missing = append(cost.Missing, Missing{Code: "energy_rate_missing", Entity: "crop_batch", ID: batch.String(),
			Label: fmt.Sprintf("%d energy/fuel lines without a cost; set the rates in Alerts & costs", resUnpriced), FixPath: "/settings/alerts"})
	}
	if overhead.Completeness < 1 {
		cost.Completeness = math.Min(cost.Completeness, 0.99)
		cost.Missing = append(cost.Missing, overhead.Missing...)
	}
	part := func(key string, v float64) Metric {
		return Metric{Key: key, Unit: "money", Money: true, Value: val(round(v)), Completeness: 1, Missing: []Missing{}}
	}
	labourM, machineM, resM := part("labour_cost", labourCost), part("machine_cost", machineCost), part("resource_cost", resCost)
	plantingM := part("planting_cost", plantingCost)
	lossM, lossKgM, err := weatherLoss(ctx, q, org, batch)
	if err != nil {
		return nil, err
	}
	hoursM := Metric{Key: "labour_hours", Unit: "h", Missing: []Missing{}}
	if labourN > 0 {
		hoursM.Value, hoursM.Completeness = val(round(labourHours)), 1
	}
	kwhM := Metric{Key: "energy_kwh", Unit: "kWh", Missing: []Missing{}}
	if kwh > 0 {
		kwhM.Value, kwhM.Completeness = val(round(kwh)), 1
	}
	fuelM := Metric{Key: "fuel_l", Unit: "l", Missing: []Missing{}}
	if fuelL > 0 {
		fuelM.Value, fuelM.Completeness = val(round(fuelL)), 1
	}

	// ---- revenue: sale lines of the batch's lots (children of splits included: they carry the batch)
	var revenue float64
	if err := q.QueryRow(ctx, `SELECT coalesce(sum(sl.amount),0) FROM sale_lines sl JOIN sales s ON s.id=sl.sale_id JOIN lots l ON l.id=sl.lot_id
		WHERE l.crop_batch_id=$1 AND l.org_id=$2 AND s.status IN ('confirmed','paid') AND s.deleted_at IS NULL`, batch, org).Scan(&revenue); err != nil {
		return nil, err
	}
	rev := Metric{Key: "revenue", Unit: "money", Money: true, Value: val(round(revenue)), Completeness: 1, Missing: []Missing{}}

	// ---- water (irrigation lines) in litres
	water := Metric{Key: "water_l", Unit: "l", Missing: []Missing{}}
	var wl float64
	var wn int
	if err := q.QueryRow(ctx, `SELECT coalesce(sum(ar.qty*u.to_base),0), count(*) FROM activity_resources ar
		JOIN activities a ON a.id=ar.activity_id JOIN units u ON u.code=ar.unit
		WHERE a.crop_batch_id=$1 AND a.org_id=$2 AND ar.kind='water' AND ar.deleted_at IS NULL AND a.deleted_at IS NULL`, batch, org).Scan(&wl, &wn); err != nil {
		return nil, err
	}
	if wn == 0 {
		water.Missing = append(water.Missing, Missing{Code: "no_water_records", Entity: "crop_batch", ID: batch.String(),
			Label: "No irrigation recorded for this batch"})
	} else {
		water.Value, water.Completeness = val(round(wl)), 1
	}

	noHarvest := Missing{Code: "no_harvest", Entity: "crop_batch", ID: batch.String(), Label: "No harvest recorded yet"}
	noArea := Missing{Code: "area_missing", Entity: "crop_batch", ID: batch.String(), Label: "Area not entered"}
	profit := Metric{Key: "profit", Unit: "money", Money: true, Value: val(round(revenue - costTotal)),
		Completeness: cost.Completeness, Missing: cost.Missing}
	out := []Metric{kg, area, cost, rev, profit, water, labourM, machineM, resM, hoursM, kwhM, fuelM, plantingM, lossM, lossKgM,
		Ratio("cost_per_kg", "money/kg", cost, kg, 1, noHarvest),
		Ratio("revenue_per_kg", "money/kg", rev, kg, 1, noHarvest),
		Ratio("yield_per_acre", "kg/acre", kg, area, 1, noArea),
		Ratio("water_per_kg", "l/kg", water, kg, 1, noHarvest),
		Ratio("labour_hours_per_t", "h/t", hoursM, kg, 1000, noHarvest),
		Ratio("kwh_per_kg", "kWh/kg", kwhM, kg, 1, noHarvest),
		Ratio("fuel_per_acre", "l/acre", fuelM, area, 1, noArea),
	}
	if set.OverheadsShare {
		out = append(out, overhead)
	}
	return out, nil
}

// FieldMetrics for one calendar year: harvest kg from lot sources in the field (lot date in the year), area
// (the field's, else the sum of its plots, partial when some plots lack it) and yield per acre.
func FieldMetrics(ctx context.Context, q db.Querier, org, field uuid.UUID, year int) ([]Metric, error) {
	// this field's share of each root lot: the source row's qty, else the lot split evenly over its sources
	kg, err := harvestKg(ctx, q, `l.org_id=$2 AND extract(year FROM l.date)=$3`, `(SELECT sum(coalesce(s.qty, l.qty / (SELECT count(*) FROM lot_sources x WHERE x.lot_id=l.id)))
		FROM lot_sources s WHERE s.lot_id=l.id AND s.field_id=$1)`, field, org, year)
	if err != nil {
		return nil, err
	}
	area, err := fieldArea(ctx, q, org, field)
	if err != nil {
		return nil, err
	}
	noArea := Missing{Code: "area_missing", Entity: "field", ID: field.String(), Label: "Area not entered"}
	return []Metric{kg, area, Ratio("yield_per_acre", "kg/acre", kg, area, 1, noArea)}, nil
}

func fieldArea(ctx context.Context, q db.Querier, org, field uuid.UUID) (Metric, error) {
	area := Metric{Key: "area_acres", Unit: "acre", Missing: []Missing{}}
	var name string
	var fa *float64
	if err := q.QueryRow(ctx, `SELECT name, area_m2 FROM fields WHERE id=$1 AND org_id=$2`, field, org).Scan(&name, &fa); err != nil {
		return area, err
	}
	if fa != nil {
		area.Value, area.Completeness = val(round(Acres(*fa))), 1
		return area, nil
	}
	rows, err := q.Query(ctx, `SELECT id::text, name, area_m2 FROM plots WHERE field_id=$1 AND org_id=$2 AND deleted_at IS NULL ORDER BY sort, name`, field, org)
	if err != nil {
		return area, err
	}
	defer rows.Close()
	var total, with int
	var m2 float64
	for rows.Next() {
		var id, pn string
		var a *float64
		if err := rows.Scan(&id, &pn, &a); err != nil {
			return area, err
		}
		total++
		if a != nil {
			with++
			m2 += *a
		} else {
			area.Missing = append(area.Missing, areaMissing(true, id, pn))
		}
	}
	if err := rows.Err(); err != nil {
		return area, err
	}
	if total == 0 {
		area.Missing = append(area.Missing, areaMissing(false, field.String(), name))
		return area, nil
	}
	area.Completeness = float64(with) / float64(total)
	if with > 0 {
		area.Value = val(round(Acres(m2)))
	}
	return area, nil
}

// PlantMetrics: plant yield = Σ lot_sources at plant level in the year (RULES §5).
func PlantMetrics(ctx context.Context, q db.Querier, org, plant uuid.UUID, year int) ([]Metric, error) {
	var kg float64
	var n int
	if err := q.QueryRow(ctx, `SELECT coalesce(sum(coalesce(s.qty, l.qty)*u.to_base),0), count(*) FROM lot_sources s
		JOIN lots l ON l.id=s.lot_id JOIN units u ON u.code=l.unit
		WHERE s.plant_id=$1 AND s.org_id=$2 AND l.deleted_at IS NULL AND cardinality(l.parent_ids)=0 AND u.kind='weight'
		AND extract(year FROM l.date)=$3`, plant, org, year).Scan(&kg, &n); err != nil {
		return nil, err
	}
	m := Metric{Key: "yield_kg", Unit: "kg", Missing: []Missing{}}
	if n == 0 {
		m.Missing = append(m.Missing, Missing{Code: "no_harvest", Entity: "plant", ID: plant.String(), Label: "No harvest recorded for this plant"})
	} else {
		m.Value, m.Completeness = val(round(kg)), 1
	}
	return []Metric{m}, nil
}

// harvestKg sums qtyExpr over root lots matching cond ($1 entity, $2 org, more args after); split children are
// left out (they would count twice). Lots whose qtyExpr is null (no source in the place) are skipped.
func harvestKg(ctx context.Context, q db.Querier, cond, qtyExpr string, args ...any) (Metric, error) {
	m := Metric{Key: "yield_kg", Unit: "kg", Missing: []Missing{}}
	rows, err := q.Query(ctx, `SELECT * FROM (SELECT l.id::text, l.code, `+qtyExpr+` AS q, u.kind, u.to_base FROM lots l JOIN units u ON u.code=l.unit
		WHERE `+cond+` AND l.deleted_at IS NULL AND cardinality(l.parent_ids)=0 ORDER BY l.date) t WHERE q IS NOT NULL`, args...)
	if err != nil {
		return m, err
	}
	defer rows.Close()
	var kg float64
	var total, ok int
	for rows.Next() {
		var id, code, kind string
		var qty, base float64
		if err := rows.Scan(&id, &code, &qty, &kind, &base); err != nil {
			return m, err
		}
		total++
		if kind == "weight" {
			ok++
			kg += qty * base
		} else {
			m.Missing = append(m.Missing, Missing{Code: "unit_not_weight", Entity: "lot", ID: id,
				Label: "Lot " + code + " is not in a weight unit", FixPath: "/settings/harvest/lot/" + id})
		}
	}
	if err := rows.Err(); err != nil {
		return m, err
	}
	if total == 0 {
		m.Missing = append(m.Missing, Missing{Code: "no_harvest", Entity: "lot", Label: "No harvest recorded"})
		return m, nil
	}
	m.Completeness = float64(ok) / float64(total)
	if ok > 0 {
		m.Value = val(round(kg))
	}
	return m, nil
}

func areaMissing(isPlot bool, id, name string) Missing {
	if isPlot {
		return Missing{Code: "area_missing", Entity: "plot", ID: id, Label: "Area of Plot " + name + " not entered", FixPath: "/farm/plot/" + id + "/edit"}
	}
	return Missing{Code: "area_missing", Entity: "field", ID: id, Label: "Area of Field " + name + " not entered", FixPath: "/farm/field/" + id + "/edit"}
}

// store upserts metrics as facts for one period (year '2026', season '2026-kharif', month '2026-03').
func store(ctx context.Context, q db.Querier, org uuid.UUID, level string, id uuid.UUID, period, key string, ms []Metric) error {
	for _, m := range ms {
		miss, err := json.Marshal(m.Missing)
		if err != nil {
			return err
		}
		if _, err := q.Exec(ctx, `INSERT INTO metric_facts(org_id, period, period_key, level, entity_id, key, value, unit, completeness, missing)
			VALUES ($1,$10,$2,$3,$4,$5,$6,$7,$8,$9)
			ON CONFLICT (org_id, period, period_key, level, entity_id, key) DO UPDATE
			SET value=EXCLUDED.value, unit=EXCLUDED.unit, completeness=EXCLUDED.completeness, missing=EXCLUDED.missing, computed_at=now()`,
			org, key, level, id, m.Key, m.Value, m.Unit, m.Completeness, miss, period); err != nil {
			return err
		}
	}
	return nil
}

// weatherLoss: the estimated loss (money) and weight lost (kg) from incident impacts on the batch, or on its fields
// and plots while it grew there (M13-B5). An impact without an estimate is a missing-data reason, not zero.
func weatherLoss(ctx context.Context, q db.Querier, org, batch uuid.UUID) (Metric, Metric, error) {
	loss := Metric{Key: "weather_loss", Unit: "money", Money: true, Missing: []Missing{}}
	kg := Metric{Key: "weather_loss_kg", Unit: "kg", Missing: []Missing{}}
	rows, err := q.Query(ctx, `SELECT t.id::text, i.id::text, i.date::text, coalesce(i.event, i.kind), t.est_loss::float8,
			CASE WHEN u.kind='weight' THEN (t.qty_lost * u.to_base)::float8 END
		FROM incident_impacts t JOIN incidents i ON i.id=t.incident_id LEFT JOIN units u ON u.code=t.unit
		WHERE t.org_id=$1 AND t.deleted_at IS NULL AND i.deleted_at IS NULL AND `+costs.BatchImpactCond+`
		ORDER BY i.date`, org, batch)
	if err != nil {
		return loss, kg, err
	}
	defer rows.Close()
	var n, priced int
	var sum, kgSum float64
	var anyKg bool
	for rows.Next() {
		var id, inc, date, event string
		var est, w *float64
		if err := rows.Scan(&id, &inc, &date, &event, &est, &w); err != nil {
			return loss, kg, err
		}
		n++
		if est != nil {
			priced++
			sum += *est
		} else {
			loss.Missing = append(loss.Missing, Missing{Code: "weather_loss_unpriced", Entity: "incident", ID: inc,
				Label: fmt.Sprintf("%s on %s: loss not estimated", event, date), FixPath: "/settings/records/incident/" + inc})
		}
		if w != nil {
			anyKg = true
			kgSum += *w
		}
	}
	if err := rows.Err(); err != nil {
		return loss, kg, err
	}
	if n == 0 {
		return loss, kg, nil
	}
	loss.Value, loss.Completeness = val(round(sum)), float64(priced)/float64(n)
	if anyKg {
		kg.Value, kg.Completeness = val(round(kgSum)), 1
	}
	return loss, kg, nil
}
