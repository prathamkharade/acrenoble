package insights

import (
	"context"
	"fmt"
	"math"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"app/internal/platform/db"
)

// Alert rules added in M10c-B4 (RULES §6): plant yield anomaly, input overuse per acre, harvest inside the PHI and
// active re-entry intervals, no attendance by the evening hour, worker owed more than N days' wage, asset warranty/
// insurance and soil/water test expiry (in expiryRule), solar generation below the 7-day median.

// sprayOverlap: spray s and task h share a place (activity_places: own row + extra targets).
const sprayOverlap = `EXISTS (SELECT 1 FROM activity_places sp, activity_places hp WHERE sp.activity_id = s.id AND hp.activity_id = h.id
	AND sp.farm_id = hp.farm_id AND (sp.block_id IS NULL OR hp.block_id IS NULL OR sp.block_id = hp.block_id)
	AND (sp.field_id IS NULL OR hp.field_id IS NULL OR sp.field_id = hp.field_id)
	AND (sp.plot_id IS NULL OR hp.plot_id IS NULL OR sp.plot_id = hp.plot_id)
	AND (sp.plant_id IS NULL OR hp.plant_id IS NULL OR sp.plant_id = hp.plant_id))`

// plantYieldRule: this year's plant yield ≥ PlantDropPct below its own average of up to 3 earlier years (≥ 2), or
// below the plot's 10th percentile this year (≥ 10 plants with yield).
func plantYieldRule(ctx context.Context, q db.Querier, org uuid.UUID, th Thresholds) ([]found, error) {
	year := time.Now().Year()
	rows, err := q.Query(ctx, `SELECT s.plant_id, pl.plot_id, pl.code, extract(year FROM l.date)::int, sum(coalesce(s.qty, l.qty)*u.to_base)
		FROM lot_sources s JOIN lots l ON l.id=s.lot_id JOIN units u ON u.code=l.unit JOIN plants pl ON pl.id=s.plant_id
		WHERE s.org_id=$1 AND s.plant_id IS NOT NULL AND l.deleted_at IS NULL AND cardinality(l.parent_ids)=0 AND u.kind='weight'
		  AND pl.deleted_at IS NULL AND extract(year FROM l.date) BETWEEN $2-3 AND $2
		GROUP BY 1,2,3,4`, org, year)
	if err != nil {
		return nil, err
	}
	type py struct {
		plot uuid.UUID
		code string
		cur  *float64
		prev []float64
	}
	plants := map[uuid.UUID]*py{}
	plotCur := map[uuid.UUID][]float64{}
	for rows.Next() {
		var id, plot uuid.UUID
		var code string
		var y int
		var kg float64
		if err := rows.Scan(&id, &plot, &code, &y, &kg); err != nil {
			rows.Close()
			return nil, err
		}
		p := plants[id]
		if p == nil {
			p = &py{plot: plot, code: code}
			plants[id] = p
		}
		if y == year {
			p.cur = &kg
			plotCur[plot] = append(plotCur[plot], kg)
		} else {
			p.prev = append(p.prev, kg)
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	var out []found
	for id, p := range plants {
		if p.cur == nil || !PlantYieldLow(*p.cur, p.prev, plotCur[p.plot], th.PlantDropPct) {
			continue
		}
		id := id
		out = append(out, found{Rule: "plant_yield_low", Key: id.String(), Severity: "low", Entity: "plants", EntityID: &id, Module: "plants",
			Title:  "Plant " + p.code + ": yield low this year",
			Params: map[string]any{"yield_kg": *p.cur, "earlier": p.prev, "year": year}})
	}
	return out, nil
}

// inputOveruseRule: an input used per acre above InputOverPct of the median use of the same item on the same crop
// (done activities, last two years; needs ≥ 3 other uses), or above its catalogue label's maximum dose when the
// label gives it per area (dose_unit "kg/acre", "ml/ha"…; M10c-B11), for activities done in the last 60 days.
func inputOveruseRule(ctx context.Context, q db.Querier, org uuid.UUID, th Thresholds) ([]found, error) {
	rows, err := q.Query(ctx, `WITH use AS (
			SELECT a.id AS activity_id, ai.item_id, i.name, i.unit, b.crop_id,
				(SELECT CASE WHEN jsonb_typeof(ci.attrs->'dose_max')='number' THEN (ci.attrs->>'dose_max')::float8 END FROM catalog_items ci WHERE ci.id=i.catalog_id) AS dose_max,
				(SELECT coalesce(ci.attrs->>'dose_unit', '') FROM catalog_items ci WHERE ci.id=i.catalog_id) AS dose_unit, a.done_at > now() - interval '60 days' AS recent, sum(ai.qty) AS qty,
				(SELECT sum(coalesce(p.area_m2, CASE WHEN ap.plot_id IS NULL THEN f.area_m2 END)) FROM activity_places ap
					LEFT JOIN plots p ON p.id=ap.plot_id LEFT JOIN fields f ON f.id=ap.field_id
					WHERE ap.activity_id=a.id AND ap.field_id IS NOT NULL AND ap.plant_id IS NULL) AS m2
			FROM activity_inputs ai JOIN activities a ON a.id=ai.activity_id JOIN crop_batches b ON b.id=a.crop_batch_id JOIN items i ON i.id=ai.item_id
			WHERE ai.org_id=$1 AND ai.deleted_at IS NULL AND a.deleted_at IS NULL AND a.status='done' AND a.done_at > now() - interval '2 years'
			GROUP BY a.id, ai.item_id, i.name, i.unit, i.catalog_id, b.crop_id)
		SELECT activity_id, item_id, name, unit, crop_id, recent, qty / (m2 / 4046.8564224), coalesce(dose_max, 0), coalesce(dose_unit, '')
		FROM use WHERE m2 > 0`, org)
	if err != nil {
		return nil, err
	}
	type u struct {
		act, item, crop uuid.UUID
		name, unit      string
		recent          bool
		perAcre         float64
		doseMax         float64
		doseUnit        string
	}
	list, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (u, error) {
		var x u
		return x, r.Scan(&x.act, &x.item, &x.name, &x.unit, &x.crop, &x.recent, &x.perAcre, &x.doseMax, &x.doseUnit)
	})
	if err != nil {
		return nil, err
	}
	units, err := loadUnits(ctx, q)
	if err != nil {
		return nil, err
	}
	peers := map[[2]uuid.UUID][]u{}
	for _, x := range list {
		k := [2]uuid.UUID{x.item, x.crop}
		peers[k] = append(peers[k], x)
	}
	var out []found
	for _, x := range list {
		if !x.recent {
			continue
		}
		var others []float64
		for _, p := range peers[[2]uuid.UUID{x.item, x.crop}] {
			if p.act != x.act {
				others = append(others, p.perAcre)
			}
		}
		label := LabelMaxPerAcre(x.doseMax, x.doseUnit, x.unit, units)
		if !InputOveruse(x.perAcre, others, label, th.InputOverPct) {
			continue
		}
		act := x.act
		params := map[string]any{"per_acre": round(x.perAcre), "median": round(Median(others)), "unit": x.unit, "item_id": x.item}
		title := fmt.Sprintf("%s: %s %s per acre, above usual", x.name, num(round(x.perAcre)), x.unit)
		if label > 0 && x.perAcre > label {
			params["label_max_per_acre"] = round(label)
			title = fmt.Sprintf("%s: %s %s per acre, above the label's %s", x.name, num(round(x.perAcre)), x.unit, num(round(label)))
		}
		out = append(out, found{Rule: "input_overuse", Key: x.act.String() + ":" + x.item.String(), Severity: "medium", Entity: "activities",
			EntityID: &act, Module: "activities", Title: title, Params: params})
	}
	return out, nil
}

// chemRules: an open harvest task due inside a done spray's PHI on a shared place; a re-entry interval running now.
func chemRules(ctx context.Context, q db.Querier, org uuid.UUID, _ Thresholds) ([]found, error) {
	out, err := collect(ctx, q, `SELECT DISTINCT ON (h.id) h.id, coalesce(nullif(h.title,''), 'Harvest'), coalesce(ci.name, 'a chemical'),
			((s.done_at AT TIME ZONE co.timezone)::date + (s.chem->>'phi_days')::numeric::int)
		FROM activities h JOIN lookup_values lv ON lv.id=h.type JOIN orgs o ON o.id=h.org_id JOIN countries co ON co.code=o.country_code
		JOIN activities s ON s.org_id=h.org_id AND s.id<>h.id
		LEFT JOIN catalog_items ci ON ci.id = (s.chem->>'product_id')::uuid
		WHERE h.org_id=$1 AND h.deleted_at IS NULL AND lv.code='harvest' AND h.status IN ('todo','in_progress','blocked') AND h.due_at IS NOT NULL
		  AND s.deleted_at IS NULL AND s.status='done' AND s.done_at IS NOT NULL AND s.chem ? 'product_id' AND jsonb_typeof(s.chem->'phi_days')='number'
		  AND (s.done_at AT TIME ZONE co.timezone)::date <= (h.due_at AT TIME ZONE co.timezone)::date
		  AND (h.due_at AT TIME ZONE co.timezone)::date < (s.done_at AT TIME ZONE co.timezone)::date + (s.chem->>'phi_days')::numeric::int
		  AND `+sprayOverlap+`
		ORDER BY h.id, 4 DESC LIMIT 500`, []any{org}, func(r pgx.Rows) (found, error) {
		var id uuid.UUID
		var title, product string
		var safe time.Time
		if err := r.Scan(&id, &title, &product, &safe); err != nil {
			return found{}, err
		}
		return found{Rule: "phi_window", Key: id.String(), Severity: "high", Entity: "activities", EntityID: &id, Module: "activities",
			Title:  title + ": planned inside the waiting period of " + product,
			Params: map[string]any{"product": product, "safe_from": safe.Format("2006-01-02")}}, nil
	})
	if err != nil {
		return nil, err
	}
	rei, err := collect(ctx, q, `SELECT s.id, coalesce(ci.name, 'a chemical'), s.done_at + make_interval(hours => (s.chem->>'rei_hours')::numeric::int)
		FROM activities s LEFT JOIN catalog_items ci ON ci.id = (s.chem->>'product_id')::uuid
		WHERE s.org_id=$1 AND s.deleted_at IS NULL AND s.status='done' AND s.done_at IS NOT NULL AND s.chem ? 'product_id'
		  AND jsonb_typeof(s.chem->'rei_hours')='number' AND (s.chem->>'rei_hours')::numeric > 0
		  AND now() < s.done_at + make_interval(hours => (s.chem->>'rei_hours')::numeric::int) LIMIT 500`, []any{org}, func(r pgx.Rows) (found, error) {
		var id uuid.UUID
		var product string
		var until time.Time
		if err := r.Scan(&id, &product, &until); err != nil {
			return found{}, err
		}
		return found{Rule: "rei_active", Key: id.String(), Severity: "medium", Entity: "activities", EntityID: &id, Module: "activities",
			Title:  product + " sprayed: keep out until " + until.Format("2006-01-02 15:04") + " UTC",
			Params: map[string]any{"product": product, "until": until}}, nil
	})
	return append(out, rei...), err
}

// attendanceRule: no attendance recorded for the org's day (today once AttendanceHour has passed, else yesterday)
// while active workers exist.
func attendanceRule(ctx context.Context, q db.Querier, org uuid.UUID, th Thresholds) ([]found, error) {
	return collect(ctx, q, `WITH d AS (SELECT CASE WHEN extract(hour FROM now() AT TIME ZONE co.timezone) >= $2
			THEN (now() AT TIME ZONE co.timezone)::date ELSE (now() AT TIME ZONE co.timezone)::date - 1 END AS day
			FROM orgs o JOIN countries co ON co.code=o.country_code WHERE o.id=$1)
		SELECT d.day, (SELECT count(*) FROM people p WHERE p.org_id=$1 AND p.deleted_at IS NULL AND p.active
			AND (p.joined_on IS NULL OR p.joined_on <= d.day) AND (p.left_on IS NULL OR p.left_on >= d.day))
		FROM d WHERE NOT EXISTS (SELECT 1 FROM attendance a WHERE a.org_id=$1 AND a.date=d.day AND a.deleted_at IS NULL)`,
		[]any{org, th.AttendanceHour}, func(r pgx.Rows) (found, error) {
			var day time.Time
			var n int
			if err := r.Scan(&day, &n); err != nil {
				return found{}, err
			}
			if n == 0 {
				return found{}, nil
			}
			d := day.Format("2006-01-02")
			return found{Rule: "attendance_missing", Key: d, Severity: "low", Entity: "attendance", Module: "attendance",
				Title: "No attendance recorded for " + d, Params: map[string]any{"date": d, "workers": n}}, nil
		})
}

// ledgerRule (RULES §17): the books must reconcile with the records they are posted from. ledger_drift counts
// source events whose live journal entry differs from what the record says (posting nothing); the trial
// balance must be zero. Either opens ledger_mismatch; "Backfill" in Accounts repairs drift.
func ledgerRule(ctx context.Context, q db.Querier, org uuid.UUID, _ Thresholds) ([]found, error) {
	var drift int
	var diff float64
	if err := q.QueryRow(ctx, `SELECT ledger_drift($1), (SELECT coalesce(sum(l.debit - l.credit), 0)::float8 FROM journal_lines l
		JOIN journal_entries e ON e.id = l.entry_id WHERE l.org_id = $1 AND e.status = 'posted')`, org).Scan(&drift, &diff); err != nil {
		return nil, err
	}
	if drift == 0 && math.Abs(diff) < 0.005 {
		return nil, nil
	}
	return []found{{Rule: "ledger_mismatch", Key: "books", Severity: "high", Module: "ledger",
		Title:  fmt.Sprintf("Books out of step with records (%d records, difference %s)", drift, num(round(diff))),
		Params: map[string]any{"records": drift, "difference": round(diff)}}}, nil
}

// workerBalanceRule: the farm owes an active worker more than WorkerOwedDays days' wage.
func workerBalanceRule(ctx context.Context, q db.Querier, org uuid.UUID, th Thresholds) ([]found, error) {
	return collect(ctx, q, `SELECT p.id, p.name, coalesce(p.wage_type,''), p.wage_rate, b.bal FROM people p
		JOIN LATERAL (SELECT coalesce(sum(effect),0) AS bal FROM worker_ledger w WHERE w.person_id=p.id AND w.status='posted') b ON true
		WHERE p.org_id=$1 AND p.deleted_at IS NULL AND p.active AND b.bal < 0 LIMIT 1000`, []any{org}, func(r pgx.Rows) (found, error) {
		var id uuid.UUID
		var name, wt string
		var rate *float64
		var bal float64
		if err := r.Scan(&id, &name, &wt, &rate, &bal); err != nil {
			return found{}, err
		}
		dw := DayWage(wt, rate)
		if !WorkerOwed(bal, dw, th.WorkerOwedDays) {
			return found{}, nil
		}
		return found{Rule: "worker_owed", Key: id.String(), Severity: "medium", Entity: "people", EntityID: &id, Module: "worker_money",
			Title:  fmt.Sprintf("%s: owed %s days' wage", name, num(round(-bal/dw))),
			Params: map[string]any{"owed": -bal, "day_wage": dw, "days": round(-bal / dw)}}, nil
	})
}

// solarRule: a solar meter's generation yesterday below SolarLowPct of the median of the 7 days before, on a
// clear day (farm weather clouds ≤ 50 %, or no weather recorded).
func solarRule(ctx context.Context, q db.Querier, org uuid.UUID, th Thresholds) ([]found, error) {
	rows, err := q.Query(ctx, `WITH z AS (SELECT (now() AT TIME ZONE co.timezone)::date - 1 AS y FROM orgs o JOIN countries co ON co.code=o.country_code WHERE o.id=$1)
		SELECT mt.id, mt.name, mt.unit, d.day = z.y, d.max - d.min,
			(SELECT coalesce(w.clouds, wa.clouds) FROM farms f
				LEFT JOIN weather_daily w ON w.org_id=mt.org_id AND w.farm_id=f.id AND w.date=z.y AND w.deleted_at IS NULL
				LEFT JOIN weather_daily wa ON wa.weather_point_id=f.weather_point_id AND wa.date=z.y AND wa.deleted_at IS NULL
				WHERE f.id=mt.farm_id LIMIT 1)
		FROM meters mt CROSS JOIN z JOIN reading_daily d ON d.meter_id=mt.id AND d.day BETWEEN z.y - 7 AND z.y
		WHERE mt.org_id=$1 AND mt.kind='solar' AND mt.deleted_at IS NULL
		  AND (mt.device_id IS NULL OR EXISTS (SELECT 1 FROM devices dv WHERE dv.id=mt.device_id AND dv.deleted_at IS NULL AND dv.status='active'))
		ORDER BY mt.id, d.day`, org)
	if err != nil {
		return nil, err
	}
	type sm struct {
		name, unit string
		day        *float64
		earlier    []float64
		clouds     *float64
	}
	ms := map[uuid.UUID]*sm{}
	for rows.Next() {
		var id uuid.UUID
		var name, unit string
		var isY bool
		var gen float64
		var clouds *float64
		if err := rows.Scan(&id, &name, &unit, &isY, &gen, &clouds); err != nil {
			rows.Close()
			return nil, err
		}
		m := ms[id]
		if m == nil {
			m = &sm{name: name, unit: unit, clouds: clouds}
			ms[id] = m
		}
		if isY {
			m.day = &gen
		} else {
			m.earlier = append(m.earlier, gen)
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	var out []found
	for id, m := range ms {
		if m.day == nil || (m.clouds != nil && *m.clouds > 50) {
			continue
		}
		pct, low := SolarLow(*m.day, m.earlier, th.SolarLowPct)
		if !low {
			continue
		}
		id := id
		out = append(out, found{Rule: "solar_low", Key: id.String(), Severity: "medium", Entity: "meters", EntityID: &id, Module: "energy",
			Title:  fmt.Sprintf("%s: %s%% of usual generation yesterday", m.name, num(pct)),
			Params: map[string]any{"generated": *m.day, "median": Median(m.earlier), "unit": m.unit, "pct": pct}})
	}
	return out, nil
}

// expiryTitle trims a subject name for "<name>: <what> <date>".
func expiryTitle(name, what string, on time.Time) string {
	return strings.TrimSpace(trim(name, 140) + ": " + what + " " + on.Format("2006-01-02"))
}

// loadUnits reads every unit's kind and factor (LabelMaxPerAcre).
func loadUnits(ctx context.Context, q db.Querier) (map[string]Unit, error) {
	rows, err := q.Query(ctx, `SELECT code, kind, to_base::float8 FROM units`)
	if err != nil {
		return nil, err
	}
	out := map[string]Unit{}
	for rows.Next() {
		var code string
		var u Unit
		if err := rows.Scan(&code, &u.Kind, &u.ToBase); err != nil {
			rows.Close()
			return nil, err
		}
		out[code] = u
	}
	rows.Close()
	return out, rows.Err()
}

// repeatDiseaseRule (M10c-B11): disease observed on the same plant in ≥ 3 different years of the last five, the
// latest this year or last year (a plant that keeps getting sick: treat the root cause or replace it).
func repeatDiseaseRule(ctx context.Context, q db.Querier, org uuid.UUID, _ Thresholds) ([]found, error) {
	return collect(ctx, q, `SELECT o.plant_id, pl.code, count(DISTINCT extract(year FROM o.date))::int, max(extract(year FROM o.date))::int
		FROM observations o JOIN plants pl ON pl.id=o.plant_id
		WHERE o.org_id=$1 AND o.kind='disease' AND o.plant_id IS NOT NULL AND o.deleted_at IS NULL AND pl.deleted_at IS NULL
		  AND extract(year FROM o.date) >= extract(year FROM now()) - 4
		GROUP BY o.plant_id, pl.code
		HAVING count(DISTINCT extract(year FROM o.date)) >= 3 AND max(extract(year FROM o.date)) >= extract(year FROM now()) - 1
		LIMIT 500`, []any{org}, func(r pgx.Rows) (found, error) {
		var id uuid.UUID
		var code string
		var seasons, last int
		if err := r.Scan(&id, &code, &seasons, &last); err != nil {
			return found{}, err
		}
		return found{Rule: "repeat_disease", Key: id.String(), Severity: "medium", Entity: "plants", EntityID: &id, Module: "plants",
			Title:  fmt.Sprintf("Plant %s: disease in %d seasons", code, seasons),
			Params: map[string]any{"seasons": seasons, "last_year": last}}, nil
	})
}

// peerYieldRule (M10c-B11): a closed batch of this year or last whose yield per acre is YieldDropPct or more below
// the median of the same year's other batches of the same crop and variety (≥ 3 of them, any farm of the org).
func peerYieldRule(ctx context.Context, q db.Querier, org uuid.UUID, th Thresholds) ([]found, error) {
	rows, err := q.Query(ctx, `SELECT b.id, b.name, b.crop_id, b.variety_id, b.year, f.value::float8 FROM crop_batches b
		JOIN metric_facts f ON f.org_id=b.org_id AND f.level='batch' AND f.entity_id=b.id AND f.key='yield_per_acre' AND f.period_key=b.year::text
		WHERE b.org_id=$1 AND b.status='closed' AND b.deleted_at IS NULL AND b.variety_id IS NOT NULL AND f.value IS NOT NULL
		  AND b.year >= extract(year FROM now())::int - 1`, org)
	if err != nil {
		return nil, err
	}
	type bt struct {
		id         uuid.UUID
		name       string
		crop, var_ uuid.UUID
		year       int
		v          float64
	}
	list, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (bt, error) {
		var x bt
		return x, r.Scan(&x.id, &x.name, &x.crop, &x.var_, &x.year, &x.v)
	})
	if err != nil {
		return nil, err
	}
	var out []found
	for _, x := range list {
		var peers []float64
		for _, p := range list {
			if p.id != x.id && p.crop == x.crop && p.var_ == x.var_ && p.year == x.year {
				peers = append(peers, p.v)
			}
		}
		if !PeerYieldLow(x.v, peers, th.YieldDropPct) {
			continue
		}
		id := x.id
		m := Median(peers)
		out = append(out, found{Rule: "yield_below_peers", Key: id.String(), Severity: "low", Entity: "crop_batches", EntityID: &id, Module: "crops",
			Title:  strings.TrimSpace(fmt.Sprintf("%s: yield per acre %.0f%% below others of the same variety", x.name, (1-x.v/m)*100)),
			Params: map[string]any{"yield_per_acre": round(x.v), "peer_median": round(m), "peers": len(peers), "year": x.year}})
	}
	return out, nil
}

// loanFinanceRule (RULES §17 Loans): a loan installment unpaid a day after its due date → loan_overdue (high);
// one due within 7 days → loan_due (low). A finance record (insurance, subsidy, scheme, tax) still applied /
// active / claimed whose due date or end date is within 7 days → finance_due, once passed → finance_overdue.
func loanFinanceRule(ctx context.Context, q db.Querier, org uuid.UUID, _ Thresholds) ([]found, error) {
	out, err := collect(ctx, q, `SELECT l.id, pa.name, min(i.due_on), sum(i.principal+i.interest-i.paid_principal-i.paid_interest)::float8,
			min(i.due_on) < org_today($1)
		FROM loans l JOIN parties pa ON pa.id=l.lender_id JOIN loan_installments i ON i.loan_id=l.id
		WHERE l.org_id=$1 AND l.deleted_at IS NULL AND l.status='active' AND i.status<>'paid'
		  AND i.due_on <= org_today($1) + 7
		GROUP BY l.id, pa.name LIMIT 500`, []any{org}, func(r pgx.Rows) (found, error) {
		var id uuid.UUID
		var lender string
		var due time.Time
		var amount float64
		var overdue bool
		if err := r.Scan(&id, &lender, &due, &amount, &overdue); err != nil {
			return found{}, err
		}
		d := due.Format("2006-01-02")
		f := found{Rule: "loan_due", Key: id.String(), Severity: "low", Entity: "loans", EntityID: &id, Module: "loans",
			Title:  fmt.Sprintf("Loan from %s: %s due on %s", lender, num(round(amount)), d),
			Params: map[string]any{"lender": lender, "due_on": d, "amount": round(amount)}}
		if overdue {
			f.Rule, f.Severity = "loan_overdue", "high"
			f.Title = fmt.Sprintf("Loan from %s: %s overdue since %s", lender, num(round(amount)), d)
		}
		return f, nil
	})
	if err != nil {
		return nil, err
	}
	fin, err := collect(ctx, q, `SELECT f.id, f.title, f.kind, d.what, d.dt, d.dt < org_today($1)
		FROM finance_records f, LATERAL (VALUES ('due', f.due_on), ('ends', f.end_on)) d(what, dt)
		WHERE f.org_id=$1 AND f.deleted_at IS NULL AND f.status IN ('applied','active','claimed')
		  AND d.dt IS NOT NULL AND d.dt <= org_today($1) + 7 AND (d.what = 'due' OR d.dt >= org_today($1) - 30)
		LIMIT 500`, []any{org}, func(r pgx.Rows) (found, error) {
		var id uuid.UUID
		var title, kind, what string
		var on time.Time
		var passed bool
		if err := r.Scan(&id, &title, &kind, &what, &on, &passed); err != nil {
			return found{}, err
		}
		d := on.Format("2006-01-02")
		f := found{Rule: "finance_due", Key: id.String() + ":" + what, Severity: "medium", Entity: "finance_records", EntityID: &id,
			Module: "finance_records", Title: fmt.Sprintf("%s: %s %s", title, map[string]string{"due": "due on", "ends": "ends on"}[what], d),
			Params: map[string]any{"title": title, "kind": kind, "what": what, "on": d}}
		if passed {
			f.Rule, f.Severity = "finance_overdue", "high"
			f.Title = fmt.Sprintf("%s: %s %s", title, map[string]string{"due": "was due on", "ends": "ended on"}[what], d)
		}
		return f, nil
	})
	return append(out, fin...), err
}

// visitorRule (RULES §17 Visitors): a visitor still checked in after the farm's closing time (visitor_close_hour,
// visit_overstay()) — one alert per visit, resolved by checking them out. Runs hourly too (Job), not only nightly.
func visitorRule(ctx context.Context, q db.Querier, org uuid.UUID, _ Thresholds) ([]found, error) {
	return collect(ctx, q, `SELECT v.id, v.name, f.name, v.in_at FROM visits v JOIN farms f ON f.id=v.farm_id
		WHERE v.org_id=$1 AND v.deleted_at IS NULL AND v.out_at IS NULL AND visit_overstay(v.org_id, v.in_at, v.out_at)`,
		[]any{org}, func(r pgx.Rows) (found, error) {
			var id uuid.UUID
			var name, farm string
			var in time.Time
			if err := r.Scan(&id, &name, &farm, &in); err != nil {
				return found{}, err
			}
			return found{Rule: "visitor_overstay", Key: id.String(), Severity: "medium", Entity: "visits", EntityID: &id,
				Module: "visitors", Title: name + " is still on " + farm + " after closing time",
				Params: map[string]any{"name": name, "farm": farm, "in_at": in}}, nil
		})
}
