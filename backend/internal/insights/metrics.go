package insights

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/google/uuid"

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

	// ---- cost: inputs on done activities of the batch (FIFO cost once issued) + expenses on the batch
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
	cost := Metric{Key: "cost", Unit: "money", Money: true, Value: val(round(inputCost + expenseCost)), Completeness: 1, Missing: []Missing{}}
	if inputs > 0 && unissued > 0 {
		cost.Completeness = float64(inputs-unissued) / float64(inputs)
		cost.Missing = append(cost.Missing, Missing{Code: "input_cost_missing", Entity: "crop_batch", ID: batch.String(),
			Label: fmt.Sprintf("%d of %d inputs not issued from stock (no cost)", unissued, inputs)})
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
	profit := Metric{Key: "profit", Unit: "money", Money: true, Value: val(round(revenue - inputCost - expenseCost)),
		Completeness: cost.Completeness, Missing: cost.Missing}
	return []Metric{kg, area, cost, rev, profit, water,
		Ratio("cost_per_kg", "money/kg", cost, kg, 1, noHarvest),
		Ratio("revenue_per_kg", "money/kg", rev, kg, 1, noHarvest),
		Ratio("yield_per_acre", "kg/acre", kg, area, 1, noArea),
		Ratio("water_per_kg", "l/kg", water, kg, 1, noHarvest),
	}, nil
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

// store upserts metrics as facts (period year).
func store(ctx context.Context, q db.Querier, org uuid.UUID, level string, id uuid.UUID, year int, ms []Metric) error {
	for _, m := range ms {
		miss, err := json.Marshal(m.Missing)
		if err != nil {
			return err
		}
		if _, err := q.Exec(ctx, `INSERT INTO metric_facts(org_id, period, period_key, level, entity_id, key, value, unit, completeness, missing)
			VALUES ($1,'year',$2,$3,$4,$5,$6,$7,$8,$9)
			ON CONFLICT (org_id, period, period_key, level, entity_id, key) DO UPDATE
			SET value=EXCLUDED.value, unit=EXCLUDED.unit, completeness=EXCLUDED.completeness, missing=EXCLUDED.missing, computed_at=now()`,
			org, fmt.Sprint(year), level, id, m.Key, m.Value, m.Unit, m.Completeness, miss); err != nil {
			return err
		}
	}
	return nil
}
