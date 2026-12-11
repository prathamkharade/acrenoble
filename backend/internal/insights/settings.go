package insights

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"app/internal/platform/costs"
	"app/internal/platform/db"
	"app/internal/platform/history"
	"app/internal/platform/httpx"
	"app/internal/platform/perm"
)

// ---------------------------------------------------------------- alert & cost settings (threshold editor)

// getSettings: the org's alert thresholds and cost rates (defaults merged), plus the defaults for "reset".
func (m *Module) getSettings(c fiber.Ctx) error {
	org := httpx.OrgID(c)
	th, err := thresholds(c, m.d.DB, org)
	if err != nil {
		return err
	}
	cs, err := costs.Load(c, m.d.DB, org)
	if err != nil {
		return err
	}
	out := fiber.Map{"thresholds": th, "defaults": fiber.Map{"thresholds": DefaultThresholds(), "costs": costs.Default()}}
	if perm.FromCtx(c).SeeMoney {
		out["costs"] = cs
	}
	return c.JSON(out)
}

// putSettings (settings.edit) replaces thresholds and/or cost rates; absent keys keep their stored value.
func (m *Module) putSettings(c fiber.Ctx) error {
	var in struct {
		Thresholds *Thresholds     `json:"thresholds"`
		Costs      *costs.Settings `json:"costs"`
	}
	if err := c.Bind().Body(&in); err != nil {
		return httpx.Err(400, "bad_request", "Malformed request body")
	}
	if in.Thresholds != nil { // threshold keys left out keep the stored (or default) value, so older apps keep working
		cur, err := thresholds(c, m.d.DB, httpx.OrgID(c))
		if err != nil {
			return err
		}
		var raw struct {
			Thresholds json.RawMessage `json:"thresholds"`
		}
		if json.Unmarshal(c.Body(), &raw) != nil || json.Unmarshal(raw.Thresholds, &cur) != nil {
			return httpx.Err(400, "bad_request", "Malformed request body")
		}
		in.Thresholds = &cur
	}
	f := map[string]string{}
	if in.Thresholds != nil {
		for k, v := range in.Thresholds.Valid() {
			f["thresholds."+k] = v
		}
	}
	if in.Costs != nil {
		if !perm.FromCtx(c).SeeMoney {
			return httpx.Err(403, "forbidden", "You cannot change cost rates")
		}
		for k, v := range in.Costs.Valid() {
			f["costs."+k] = v
		}
	}
	if len(f) > 0 {
		return &httpx.APIError{Status: 422, Code: "validation_failed", Message: "Check the highlighted fields", Fields: f}
	}
	org, by := httpx.OrgID(c), httpx.UserID(c)
	var th, cs []byte
	if in.Thresholds != nil {
		th, _ = json.Marshal(in.Thresholds)
	}
	if in.Costs != nil {
		cs, _ = json.Marshal(in.Costs)
	}
	if _, err := m.d.DB.Exec(c, `UPDATE orgs SET alert_thresholds=coalesce($2::jsonb, alert_thresholds),
		cost_settings=coalesce($3::jsonb, cost_settings), version=version+1, updated_by=$4 WHERE id=$1`, org, th, cs, by); err != nil {
		return err
	}
	if err := history.Record(c, m.d.DB, history.Entry{OrgID: org, Entity: "orgs", EntityID: org, Op: "update", By: by,
		Diff: map[string]any{"alert_thresholds": in.Thresholds, "cost_settings": in.Costs}}); err != nil {
		return err
	}
	return m.getSettings(c)
}

// Valid checks each threshold's range (keys as in JSON).
func (t Thresholds) Valid() map[string]string {
	f := map[string]string{}
	pct := map[string]float64{"plant_drop_pct": t.PlantDropPct, "yield_drop_pct": t.YieldDropPct, "budget_warn_pct": t.BudgetWarnPct,
		"battery_low_pct": t.BatteryLowPct, "solar_low_pct": t.SolarLowPct, "milk_drop_pct": t.MilkDropPct,
		"flock_mortality_pct": t.FlockMortalityPct, "activity_drop_pct": t.ActivityDropPct}
	for k, v := range pct {
		if v <= 0 || v > 100 || math.IsNaN(v) {
			f[k] = "invalid"
		}
	}
	if t.InputOverPct <= 100 || t.InputOverPct > 1000 || math.IsNaN(t.InputOverPct) {
		f["input_over_pct"] = "invalid"
	}
	if t.ActivitySpikePct < 10 || t.ActivitySpikePct > 1000 || math.IsNaN(t.ActivitySpikePct) {
		f["activity_spike_pct"] = "invalid"
	}
	if t.THIMax < 60 || t.THIMax > 95 || math.IsNaN(t.THIMax) {
		f["thi_max"] = "invalid"
	}
	ints := map[string][3]int{"no_heat_days": {t.NoHeatDays, 20, 365}, "birth_due_days": {t.BirthDueDays, 1, 60},
		"dose_due_days": {t.DoseDueDays, 0, 60}, "expiry_days": {t.ExpiryDays, 1, 365}, "overdue_task_days": {t.OverdueTaskDay, 0, 60},
		"sensor_silent_hours": {t.SilentHours, 1, 168}, "worker_owed_days": {t.WorkerOwedDays, 1, 90}, "attendance_hour": {t.AttendanceHour, 10, 23},
		"cold_excursion_minutes": {t.ColdExcursionMinutes, 5, 720}, "visitor_close_hour": {t.VisitorCloseHour, 10, 23}}
	for k, v := range ints {
		if v[0] < v[1] || v[0] > v[2] {
			f[k] = "invalid"
		}
	}
	return f
}

// ---------------------------------------------------------------- season and month facts

// seasonKey is a batch's season period key ('2026-kharif'), "" without a season.
func seasonKey(ctx context.Context, q db.Querier, batch uuid.UUID) (string, error) {
	var k *string
	err := q.QueryRow(ctx, `SELECT b.year::text || '-' || lv.code FROM crop_batches b JOIN lookup_values lv ON lv.id=b.season WHERE b.id=$1`, batch).Scan(&k)
	if err == pgx.ErrNoRows || k == nil {
		return "", nil
	}
	if len(*k) > 20 {
		*k = (*k)[:20]
	}
	return *k, err
}

// storeBatch stores a batch's metrics for its year and, when it has a season, for that season.
func storeBatch(ctx context.Context, q db.Querier, org, id uuid.UUID, year int, ms []Metric) error {
	if err := store(ctx, q, org, "batch", id, "year", fmt.Sprint(year), ms); err != nil {
		return err
	}
	k, err := seasonKey(ctx, q, id)
	if err != nil || k == "" {
		return err
	}
	return store(ctx, q, org, "batch", id, "season", k, ms)
}

// MonthMetrics: the org's money and harvest in one calendar month (org days): cost (posted expenses + inputs,
// labour and machine of activities done that month), revenue (confirmed/paid sales), harvest kg (root lots).
func MonthMetrics(ctx context.Context, q db.Querier, org uuid.UUID, month time.Time) ([]Metric, error) {
	from := month.Format("2006-01-02")
	to := month.AddDate(0, 1, -1).Format("2006-01-02")
	var exp, act, rev float64
	err := q.QueryRow(ctx, `WITH z AS (SELECT co.timezone tz FROM orgs o JOIN countries co ON co.code=o.country_code WHERE o.id=$1),
		done AS (SELECT a.id FROM activities a, z WHERE a.org_id=$1 AND a.deleted_at IS NULL AND a.status='done'
			AND (a.done_at AT TIME ZONE z.tz)::date BETWEEN $2::date AND $3::date)
		SELECT (SELECT coalesce(sum(amount),0) FROM expenses WHERE org_id=$1 AND status='posted' AND deleted_at IS NULL AND date BETWEEN $2::date AND $3::date),
		  (SELECT coalesce(sum(cost),0) FROM activity_inputs WHERE activity_id IN (SELECT id FROM done) AND deleted_at IS NULL)
		  + (SELECT coalesce(sum(cost),0) FROM activity_labour WHERE activity_id IN (SELECT id FROM done) AND deleted_at IS NULL)
		  + (SELECT coalesce(sum(cost),0) FROM activity_machine WHERE activity_id IN (SELECT id FROM done) AND deleted_at IS NULL),
		  (SELECT coalesce(sum(total),0) FROM sales WHERE org_id=$1 AND deleted_at IS NULL AND status IN ('confirmed','paid') AND date BETWEEN $2::date AND $3::date)`,
		org, from, to).Scan(&exp, &act, &rev)
	if err != nil {
		return nil, err
	}
	kg, err := harvestKg(ctx, q, `l.org_id=$1 AND l.date BETWEEN $2::date AND $3::date`, "l.qty", org, from, to)
	if err != nil {
		return nil, err
	}
	return []Metric{kg,
		{Key: "cost", Unit: "money", Money: true, Value: val(round(exp + act)), Completeness: 1, Missing: []Missing{}},
		{Key: "revenue", Unit: "money", Money: true, Value: val(round(rev)), Completeness: 1, Missing: []Missing{}},
	}, nil
}

// storeMonths recomputes this month and the previous one (late entries land there too).
func storeMonths(ctx context.Context, q db.Querier, org uuid.UUID) error {
	var today time.Time
	if err := q.QueryRow(ctx, `SELECT (now() AT TIME ZONE co.timezone)::date FROM orgs o JOIN countries co ON co.code=o.country_code WHERE o.id=$1`,
		org).Scan(&today); err != nil {
		return err
	}
	cur := time.Date(today.Year(), today.Month(), 1, 0, 0, 0, 0, time.UTC)
	for _, mo := range []time.Time{cur.AddDate(0, -1, 0), cur} {
		ms, err := MonthMetrics(ctx, q, org, mo)
		if err != nil {
			return err
		}
		if err := store(ctx, q, org, "org", org, "month", mo.Format("2006-01"), ms); err != nil {
			return err
		}
	}
	return nil
}

// months reads the org's monthly facts of a year (RULES §13: dashboards read only metric_facts).
func (m *Module) months(c fiber.Ctx) error {
	year, err := yearParam(c)
	if err != nil {
		return err
	}
	org := httpx.OrgID(c)
	rows, err := m.d.DB.Query(c, `SELECT period_key, jsonb_object_agg(key, jsonb_build_object('value', value, 'unit', unit,
			'completeness', completeness, 'missing', missing))
		FROM metric_facts WHERE org_id=$1 AND period='month' AND level='org' AND entity_id=$1 AND period_key LIKE $2
		GROUP BY period_key ORDER BY period_key`, org, fmt.Sprint(year)+"-%")
	if err != nil {
		return err
	}
	defer rows.Close()
	items := []fiber.Map{}
	for rows.Next() {
		var k string
		var ms map[string]map[string]any
		if err := rows.Scan(&k, &ms); err != nil {
			return err
		}
		if !perm.FromCtx(c).SeeMoney {
			for _, mk := range moneyKeys {
				delete(ms, mk)
			}
		}
		items = append(items, fiber.Map{"month": k, "metrics": ms})
	}
	if err := rows.Err(); err != nil {
		return err
	}
	return c.JSON(fiber.Map{"year": year, "items": items})
}

// batchYoY: the batches of the same farm, crop and season over five years (same entity, same season, RULES §5).
func (m *Module) batchYoY(c fiber.Ctx, id uuid.UUID) error {
	org := httpx.OrgID(c)
	a := perm.FromCtx(c)
	if !a.Can("crops.view") {
		return notFound()
	}
	cond, args := perm.ScopeSQL(a, perm.ScopeCols{Farm: "b.farm_id"}, 3)
	sql := `SELECT b.farm_id, b.crop_id, b.season, b.year FROM crop_batches b WHERE b.id=$1 AND b.org_id=$2 AND b.deleted_at IS NULL`
	if cond != "" {
		sql += " AND " + cond
	}
	var farm, crop uuid.UUID
	var season *uuid.UUID
	var year int
	if err := m.d.DB.QueryRow(c, sql, append([]any{id, org}, args...)...).Scan(&farm, &crop, &season, &year); err == pgx.ErrNoRows {
		return notFound()
	} else if err != nil {
		return err
	}
	rows, err := m.d.DB.Query(c, `SELECT DISTINCT ON (year) id, year, coalesce(nullif(name,''), '') FROM crop_batches
		WHERE org_id=$1 AND farm_id=$2 AND crop_id=$3 AND season IS NOT DISTINCT FROM $4 AND deleted_at IS NULL AND year BETWEEN $5-4 AND $5
		ORDER BY year, (id=$6) DESC, start_date DESC`, org, farm, crop, season, year, id)
	if err != nil {
		return err
	}
	type b struct {
		id   uuid.UUID
		year int
		name string
	}
	bs, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (b, error) {
		var x b
		return x, r.Scan(&x.id, &x.year, &x.name)
	})
	if err != nil {
		return err
	}
	years := make([]fiber.Map, 0, len(bs))
	for _, x := range bs {
		ms, err := BatchMetrics(c, m.d.DB, org, x.id)
		if err != nil {
			return err
		}
		if err := storeBatch(c, m.d.DB, org, x.id, x.year, ms); err != nil {
			return err
		}
		years = append(years, fiber.Map{"year": x.year, "batch_id": x.id, "name": x.name, "metrics": visible(c, ms)})
	}
	return c.JSON(fiber.Map{"level": "batch", "id": id, "years": years})
}
