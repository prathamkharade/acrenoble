// Package insights is M8 (DATA_MODEL.md §Insights, RULES.md §5–§6, §13): metrics with missing-data reasons
// (batch, field, plant), year-on-year compare, metric_facts (nightly + on-demand recompute), anomaly/alert
// rules with an alerts inbox, one global search and CSV export. Formulas live in formulas.go (pure).
package insights

import (
	"context"
	"encoding/json"
	"errors"
	"strconv"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"app/internal/platform/db"
	"app/internal/platform/history"
	"app/internal/platform/httpx"
	"app/internal/platform/kit"
	"app/internal/platform/perm"
)

type Module struct{ d *kit.Deps }

// Register mounts /insights, /alerts, /search and /export. group(prefix) must return a router that already runs
// Auth + perm.Load + Idempotency.
func Register(group func(prefix string) fiber.Router, d *kit.Deps) {
	m := &Module{d}
	r := group("/insights")
	r.Get("/summary", perm.Require("reports.view"), m.summary)
	r.Get("/batches/:id", perm.Require("reports.view"), perm.Require("crops.view"), m.batch)
	r.Get("/batches/:id/weeks", perm.Require("reports.view"), perm.Require("crops.view"), m.batchWeeks)
	r.Get("/fields/:id", perm.Require("reports.view"), perm.Require("structure.view"), m.field)
	r.Get("/yoy", perm.Require("reports.view"), m.yoy)
	r.Post("/recompute", perm.Require("reports.view"), m.recompute)
	r.Get("/months", perm.Require("reports.view"), m.months)
	r.Get("/plants/:id", perm.Require("plants.view"), m.plantPage)
	r.Get("/solar/:id", perm.Require("energy.view"), perm.Require("assets.view"), m.solar) // M13-B6
	r.Get("/animal-groups/:id", perm.Require("livestock.view"), m.groupFeed)
	r.Get("/animals/:id", perm.Require("livestock.view"), m.animalMetrics)
	r.Get("/settings", perm.Require("alerts.view"), m.getSettings)
	r.Put("/settings", perm.Require("settings.edit"), m.putSettings)

	r = group("/alerts")
	r.Get("/", perm.Require("alerts.view"), m.listAlerts)
	r.Patch("/:id", perm.Require("alerts.edit"), m.updateAlert)

	group("/search").Get("/", m.search)
	group("/export").Get("/:entity", m.export)
}

func notFound() error { return httpx.Err(404, "not_found", "Not found") }

func idParam(c fiber.Ctx) (uuid.UUID, error) {
	id, err := uuid.Parse(c.Params("id"))
	if err != nil {
		return uuid.Nil, notFound()
	}
	return id, nil
}

func yearParam(c fiber.Ctx) (int, error) {
	s := c.Query("year")
	if s == "" {
		return time.Now().Year(), nil
	}
	y, err := strconv.Atoi(s)
	if err != nil || y < 1950 || y > 2200 {
		return 0, httpx.Err(422, "validation_failed", "Invalid year")
	}
	return y, nil
}

// visible drops money metrics for roles without see_money.
func visible(c fiber.Ctx, ms []Metric) []Metric {
	if perm.FromCtx(c).SeeMoney {
		return ms
	}
	out := ms[:0:0]
	for _, m := range ms {
		if !m.Money {
			out = append(out, m)
		}
	}
	return out
}

// ---------------------------------------------------------------- metrics

func (m *Module) batch(c fiber.Ctx) error {
	id, err := idParam(c)
	if err != nil {
		return err
	}
	org := httpx.OrgID(c)
	var year int
	cond, args := perm.ScopeSQL(perm.FromCtx(c), perm.ScopeCols{Farm: "farm_id"}, 3)
	sql := `SELECT year FROM crop_batches WHERE id=$1 AND org_id=$2 AND deleted_at IS NULL`
	if cond != "" {
		sql += " AND " + cond
	}
	if err := m.d.DB.QueryRow(c, sql, append([]any{id, org}, args...)...).Scan(&year); errors.Is(err, pgx.ErrNoRows) {
		return notFound()
	} else if err != nil {
		return err
	}
	ms, err := BatchMetrics(c, m.d.DB, org, id)
	if err != nil {
		return err
	}
	if err := storeBatch(c, m.d.DB, org, id, year, ms); err != nil {
		return err
	}
	return c.JSON(fiber.Map{"level": "batch", "id": id, "year": year, "metrics": visible(c, ms)})
}

func (m *Module) fieldOK(c fiber.Ctx, id uuid.UUID) error {
	cond, args := perm.ScopeSQL(perm.FromCtx(c), perm.ScopeCols{Farm: "farm_id", Block: "block_id", Field: "id"}, 3)
	sql := `SELECT EXISTS(SELECT 1 FROM fields WHERE id=$1 AND org_id=$2 AND deleted_at IS NULL`
	if cond != "" {
		sql += " AND " + cond
	}
	var ok bool
	if err := m.d.DB.QueryRow(c, sql+")", append([]any{id, httpx.OrgID(c)}, args...)...).Scan(&ok); err != nil {
		return err
	}
	if !ok {
		return notFound()
	}
	return nil
}

func (m *Module) field(c fiber.Ctx) error {
	id, err := idParam(c)
	if err != nil {
		return err
	}
	year, err := yearParam(c)
	if err != nil {
		return err
	}
	if err := m.fieldOK(c, id); err != nil {
		return err
	}
	org := httpx.OrgID(c)
	ms, err := FieldMetrics(c, m.d.DB, org, id, year)
	if err != nil {
		return err
	}
	if err := store(c, m.d.DB, org, "field", id, "year", strconv.Itoa(year), ms); err != nil {
		return err
	}
	return c.JSON(fiber.Map{"level": "field", "id": id, "year": year, "metrics": ms})
}

// yoy: the same entity, years N-4…N side by side (RULES §5). level field (structure.view) or plant (plants.view).
func (m *Module) yoy(c fiber.Ctx) error {
	id, err := uuid.Parse(c.Query("id"))
	if err != nil {
		return httpx.Err(422, "validation_failed", "id is required")
	}
	year, err := yearParam(c)
	if err != nil {
		return err
	}
	org := httpx.OrgID(c)
	a := perm.FromCtx(c)
	var calc func(int) ([]Metric, error)
	level := c.Query("level")
	switch level {
	case "field":
		if !a.Can("structure.view") {
			return notFound()
		}
		if err := m.fieldOK(c, id); err != nil {
			return err
		}
		calc = func(y int) ([]Metric, error) { return FieldMetrics(c, m.d.DB, org, id, y) }
	case "plant":
		if !a.Can("plants.view") {
			return notFound()
		}
		cond, args := perm.ScopeSQL(a, perm.ScopeCols{Farm: "p.farm_id", Block: "p.block_id", Field: "p.field_id"}, 3)
		sql := `SELECT EXISTS(SELECT 1 FROM plants pl JOIN plots p ON p.id=pl.plot_id WHERE pl.id=$1 AND pl.org_id=$2`
		if cond != "" {
			sql += " AND " + cond
		}
		var ok bool
		if err := m.d.DB.QueryRow(c, sql+")", append([]any{id, org}, args...)...).Scan(&ok); err != nil {
			return err
		}
		if !ok {
			return notFound()
		}
		calc = func(y int) ([]Metric, error) { return PlantMetrics(c, m.d.DB, org, id, y) }
	case "batch":
		return m.batchYoY(c, id)
	default:
		return httpx.Err(422, "validation_failed", "level must be field, plant or batch")
	}
	years := make([]fiber.Map, 0, 5)
	for y := year - 4; y <= year; y++ {
		ms, err := calc(y)
		if err != nil {
			return err
		}
		if err := store(c, m.d.DB, org, level, id, "year", strconv.Itoa(y), ms); err != nil {
			return err
		}
		years = append(years, fiber.Map{"year": y, "metrics": ms})
	}
	return c.JSON(fiber.Map{"level": level, "id": id, "years": years})
}

// summary reads only metric_facts (RULES §13): one row per batch of the year with its metrics.
func (m *Module) summary(c fiber.Ctx) error {
	year, err := yearParam(c)
	if err != nil {
		return err
	}
	a := perm.FromCtx(c)
	cond, args := perm.ScopeSQL(a, perm.ScopeCols{Farm: "b.farm_id"}, 3)
	sql := `SELECT b.id, coalesce(nullif(b.name,''), ci.name), ci.name, b.status,
			coalesce(jsonb_object_agg(f.key, jsonb_build_object('value', f.value, 'unit', f.unit, 'completeness', f.completeness, 'missing', f.missing))
				FILTER (WHERE f.key IS NOT NULL), '{}'), max(f.computed_at)
		FROM crop_batches b JOIN catalog_items ci ON ci.id=b.crop_id
		LEFT JOIN metric_facts f ON f.org_id=b.org_id AND f.level='batch' AND f.entity_id=b.id AND f.period='year' AND f.period_key=b.year::text
		WHERE b.org_id=$1 AND b.year=$2 AND b.deleted_at IS NULL`
	if cond != "" {
		sql += " AND " + cond
	}
	rows, err := m.d.DB.Query(c, sql+` GROUP BY b.id, ci.name ORDER BY b.start_date DESC, b.id`, append([]any{httpx.OrgID(c), year}, args...)...)
	if err != nil {
		return err
	}
	defer rows.Close()
	items := []fiber.Map{}
	for rows.Next() {
		var id uuid.UUID
		var name, crop, status string
		var metrics map[string]map[string]any
		var at *time.Time
		if err := rows.Scan(&id, &name, &crop, &status, &metrics, &at); err != nil {
			return err
		}
		if !a.SeeMoney {
			for _, k := range moneyKeys {
				delete(metrics, k)
			}
		}
		items = append(items, fiber.Map{"id": id, "name": name, "crop": crop, "status": status, "metrics": metrics, "computed_at": at})
	}
	if err := rows.Err(); err != nil {
		return err
	}
	return c.JSON(fiber.Map{"year": year, "items": items})
}

var moneyKeys = []string{"cost", "revenue", "profit", "cost_per_kg", "revenue_per_kg", "labour_cost", "machine_cost", "resource_cost", "overheads", "planting_cost", "weather_loss"}

// recompute refreshes the org's facts and alerts now (the nightly job does the same).
func (m *Module) recompute(c fiber.Ctx) error {
	if err := RunOrg(c, m.d.DB, httpx.OrgID(c)); err != nil {
		return err
	}
	return m.summary(c)
}

// ---------------------------------------------------------------- job

// RunOrg recomputes batch facts (batches of this and last year, and every unclosed one), field facts for this year,
// then the alert rules.
func RunOrg(ctx context.Context, q db.Querier, org uuid.UUID) error {
	// M13: post the straight-line depreciation of every completed month before the alert rules look at the ledger
	if _, err := q.Exec(ctx, `SELECT ledger_depreciate($1, org_today($1))`, org); err != nil {
		return err
	}
	year := time.Now().Year()
	type ent struct {
		id   uuid.UUID
		year int
	}
	read := func(sql string) ([]ent, error) {
		rows, err := q.Query(ctx, sql, org, year)
		if err != nil {
			return nil, err
		}
		defer rows.Close()
		var out []ent
		for rows.Next() {
			var e ent
			if err := rows.Scan(&e.id, &e.year); err != nil {
				return nil, err
			}
			out = append(out, e)
		}
		return out, rows.Err()
	}
	batches, err := read(`SELECT id, year FROM crop_batches WHERE org_id=$1 AND deleted_at IS NULL AND (year >= $2-1 OR status <> 'closed')`)
	if err != nil {
		return err
	}
	for _, b := range batches {
		ms, err := BatchMetrics(ctx, q, org, b.id)
		if err != nil {
			return err
		}
		if err := storeBatch(ctx, q, org, b.id, b.year, ms); err != nil {
			return err
		}
	}
	fields, err := read(`SELECT id, $2::int FROM fields WHERE org_id=$1 AND deleted_at IS NULL`)
	if err != nil {
		return err
	}
	for _, f := range fields {
		ms, err := FieldMetrics(ctx, q, org, f.id, f.year)
		if err != nil {
			return err
		}
		if err := store(ctx, q, org, "field", f.id, "year", strconv.Itoa(f.year), ms); err != nil {
			return err
		}
	}
	if err := storeMonths(ctx, q, org); err != nil {
		return err
	}
	return RunAlerts(ctx, q, org)
}

// Job (hourly): every active org once per local day, after 01:00 org time.
func Job(pool db.Querier) func(context.Context) error {
	return func(ctx context.Context) error {
		rows, err := pool.Query(ctx, `SELECT o.id FROM orgs o JOIN countries co ON co.code=o.country_code
			WHERE o.status='active' AND extract(hour FROM now() AT TIME ZONE co.timezone) >= 1
			  AND (o.insights_run_on IS NULL OR o.insights_run_on < (now() AT TIME ZONE co.timezone)::date)`)
		if err != nil {
			return err
		}
		ids, err := pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
		if err != nil {
			return err
		}
		for _, id := range ids {
			if err := RunOrg(ctx, pool, id); err != nil {
				return err
			}
			if _, err := pool.Exec(ctx, `UPDATE orgs o SET insights_run_on=(now() AT TIME ZONE co.timezone)::date
				FROM countries co WHERE co.code=o.country_code AND o.id=$1`, id); err != nil {
				return err
			}
		}
		// Evening pass (once a day from the attendance hour, default 18:00): alert rules only, so "no attendance by
		// 6 pm" and same-day issues show the same evening.
		rows, err = pool.Query(ctx, `SELECT o.id FROM orgs o JOIN countries co ON co.code=o.country_code
			WHERE o.status='active'
			  AND extract(hour FROM now() AT TIME ZONE co.timezone) >= coalesce((o.alert_thresholds->>'attendance_hour')::int, 18)
			  AND (o.alerts_evening_on IS NULL OR o.alerts_evening_on < (now() AT TIME ZONE co.timezone)::date)`)
		if err != nil {
			return err
		}
		ids, err = pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
		if err != nil {
			return err
		}
		for _, id := range ids {
			if err := RunAlerts(ctx, pool, id); err != nil {
				return err
			}
			if _, err := pool.Exec(ctx, `UPDATE orgs o SET alerts_evening_on=(now() AT TIME ZONE co.timezone)::date
				FROM countries co WHERE co.code=o.country_code AND o.id=$1`, id); err != nil {
				return err
			}
		}
		// Hourly: visitor overstay (opens soon after closing time, resolves once they are checked out).
		rows, err = pool.Query(ctx, `SELECT DISTINCT org_id FROM visits WHERE out_at IS NULL AND deleted_at IS NULL
			UNION SELECT org_id FROM alerts WHERE rule='visitor_overstay' AND status <> 'resolved'`)
		if err != nil {
			return err
		}
		ids, err = pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
		if err != nil {
			return err
		}
		for _, id := range ids {
			if err := RunVisitorAlerts(ctx, pool, id); err != nil {
				return err
			}
		}
		return nil
	}
}

// RunVisitorAlerts evaluates only the visitor overstay rule for one org.
func RunVisitorAlerts(ctx context.Context, q db.Querier, org uuid.UUID) error {
	return run(ctx, q, org, []rule{visitorRule}, []string{"visitor_overstay"})
}

// ---------------------------------------------------------------- alerts inbox

func (m *Module) listAlerts(c fiber.Ctx) error {
	a := perm.FromCtx(c)
	var mods []string
	for _, mod := range perm.Registry {
		if a.Can(mod.Key + ".view") {
			mods = append(mods, mod.Key)
		}
	}
	status := c.Query("status", "live")
	sql := `SELECT to_jsonb(t) - 'org_id' - 'dedupe_key' FROM alerts t WHERE t.org_id=$1 AND t.module = ANY($2)`
	args := []any{httpx.OrgID(c), mods}
	switch status {
	case "live":
		sql += ` AND t.status IN ('open','ack')`
	case "open", "ack", "resolved", "muted":
		sql += ` AND t.status=$3`
		args = append(args, status)
	case "all":
	default:
		return httpx.Err(422, "validation_failed", "Invalid status")
	}
	for _, k := range []string{"rule", "severity"} { // optional exact filters
		if v := c.Query(k); v != "" {
			args = append(args, v)
			sql += ` AND t.` + k + `=$` + strconv.Itoa(len(args))
		}
	}
	if a.Visibility == "assigned" && !a.IsOwner {
		sql += ` AND (t.assignee_id IS NULL OR t.assignee_id=$` + strconv.Itoa(len(args)+1) + `)`
		args = append(args, a.UserID)
	}
	rows, err := m.d.DB.Query(c, sql+` ORDER BY CASE t.severity WHEN 'high' THEN 0 WHEN 'medium' THEN 1 ELSE 2 END, t.opened_at DESC, t.id DESC LIMIT 200`, args...)
	if err != nil {
		return err
	}
	items, err := pgx.CollectRows(rows, pgx.RowTo[map[string]any])
	if err != nil {
		return err
	}
	moneyMod := map[string]bool{}
	for _, mod := range perm.Registry {
		moneyMod[mod.Key] = mod.Money
	}
	if !a.SeeMoney {
		for _, it := range items {
			if mod, _ := it["module"].(string); moneyMod[mod] {
				it["params"] = map[string]any{}
			}
		}
	}
	return c.JSON(fiber.Map{"items": items})
}

type alertIn struct {
	Status     string     `json:"status"`
	AssigneeID *uuid.UUID `json:"assignee_id"`
	Version    int        `json:"version"`
}

// updateAlert: ack / mute / resolve / reopen and assign. A resolved alert reopens on the next run if its condition holds.
func (m *Module) updateAlert(c fiber.Ctx) error {
	id, err := idParam(c)
	if err != nil {
		return err
	}
	var in alertIn
	if err := c.Bind().Body(&in); err != nil {
		return httpx.Err(400, "bad_request", "Malformed request body")
	}
	if in.Version == 0 {
		return httpx.Err(422, "validation_failed", "version is required")
	}
	switch in.Status {
	case "open", "ack", "muted", "resolved":
	default:
		return httpx.Err(422, "validation_failed", "Invalid status")
	}
	org, by := httpx.OrgID(c), httpx.UserID(c)
	a := perm.FromCtx(c)
	tx, err := m.d.DB.Begin(c)
	if err != nil {
		return err
	}
	defer tx.Rollback(c) //nolint:errcheck
	var mod, cur string
	var ver int
	if err := tx.QueryRow(c, `SELECT module, status, version FROM alerts WHERE id=$1 AND org_id=$2 FOR UPDATE`, id, org).Scan(&mod, &cur, &ver); errors.Is(err, pgx.ErrNoRows) {
		return notFound()
	} else if err != nil {
		return err
	}
	if !a.Can(mod + ".view") {
		return notFound()
	}
	if ver != in.Version {
		return httpx.Err(409, "version_conflict", "Someone else changed this alert. Reload and try again.")
	}
	if in.AssigneeID != nil {
		var ok bool
		if err := tx.QueryRow(c, `SELECT EXISTS(SELECT 1 FROM memberships WHERE org_id=$1 AND user_id=$2)`, org, *in.AssigneeID).Scan(&ok); err != nil {
			return err
		}
		if !ok {
			return httpx.Err(422, "validation_failed", "Unknown assignee")
		}
	}
	if cur == "resolved" && in.Status != "resolved" {
		// a resolved alert is history; a new live one may exist already
		return httpx.Err(422, "alert_resolved", "This alert is resolved; it opens again by itself if the problem returns.")
	}
	if _, err := tx.Exec(c, `UPDATE alerts SET status=$3, assignee_id=coalesce($4, assignee_id), updated_by=$5, version=version+1,
		resolved_at=CASE WHEN $3='resolved' THEN now() ELSE NULL END WHERE id=$1 AND org_id=$2`, id, org, in.Status, in.AssigneeID, by); err != nil {
		return err
	}
	if err := history.Record(c, tx, history.Entry{OrgID: org, Entity: "alerts", EntityID: id, Op: "update", By: by,
		Diff: map[string]any{"status": []string{cur, in.Status}}}); err != nil {
		return err
	}
	var out json.RawMessage
	if err := tx.QueryRow(c, `SELECT to_jsonb(t) - 'org_id' - 'dedupe_key' FROM alerts t WHERE id=$1`, id).Scan(&out); err != nil {
		return err
	}
	if err := tx.Commit(c); err != nil {
		return err
	}
	c.Set("Content-Type", "application/json")
	return c.Send(out)
}
