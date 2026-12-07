// Package assets is assets, resources and environment (DATA_MODEL.md §Assets, resources,
// environment): machines/pumps/tools with maintenance plans that generate service tasks when due by
// hours or days, breakdowns, meters + readings (manual now; sensors write the same tables in M10)
// with rollups, irrigation water per activity, water sources (features) and soil/water lab tests.
// Weather lives in internal/weather.
package assets

import (
	"context"
	"encoding/json"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"app/internal/platform/db"
	"app/internal/platform/httpx"
	"app/internal/platform/kit"
	"app/internal/platform/listquery"
	"app/internal/platform/perm"
	"app/internal/platform/refs"
)

type Module struct{ d *kit.Deps }

func init() {
	refs.Declare(refs.Lookup, refs.Column{Table: "assets", Column: "type"})
	refs.Declare(refs.Catalog, refs.Column{Table: "assets", Column: "model_id"})
}

// Register mounts assets, maintenance, breakdowns, meters, readings, irrigation, water sources
// and lab tests. group(prefix) must return a router that already runs Auth + perm.Load + Idempotency.
func Register(group func(prefix string) fiber.Router, d *kit.Deps) {
	m := &Module{d}
	r := group("/assets")
	r.Get("/", perm.Require("assets.view"), m.listAssets)
	r.Post("/", perm.Require("assets.create"), m.createAsset)
	r.Get("/:id", perm.Require("assets.view"), m.getAsset)
	r.Patch("/:id", perm.Require("assets.edit"), m.updateAsset)
	r.Delete("/:id", perm.Require("assets.delete"), m.deleteAsset)

	r = group("/maintenance-plans")
	r.Get("/", perm.Require("assets.view"), m.listPlans)
	r.Post("/", perm.Require("assets.create"), m.createPlan)
	r.Get("/:id", perm.Require("assets.view"), m.getPlan)
	r.Patch("/:id", perm.Require("assets.edit"), m.updatePlan)
	r.Delete("/:id", perm.Require("assets.delete"), m.deletePlan)
	r.Post("/:id/done", perm.Require("assets.edit"), m.planDone)

	r = group("/breakdowns")
	r.Get("/", perm.Require("assets.view"), m.listBreakdowns)
	r.Post("/", perm.Require("assets.create"), m.createBreakdown)
	r.Get("/:id", perm.Require("assets.view"), m.getBreakdown)
	r.Patch("/:id", perm.Require("assets.edit"), m.updateBreakdown)
	r.Delete("/:id", perm.Require("assets.delete"), m.deleteBreakdown)

	// Meters: the module behind a meter's kind (water/energy/weather/assets) gates it, see meterModule.
	r = group("/meters")
	r.Get("/", m.listMeters)
	r.Post("/", m.createMeter)
	r.Get("/:id", m.getMeter)
	r.Patch("/:id", m.updateMeter)
	r.Delete("/:id", m.deleteMeter)
	r.Get("/:id/readings", m.listReadings)
	r.Get("/:id/rollup", m.rollup)

	r = group("/readings")
	r.Post("/", m.createReading)
	r.Delete("/:id", m.deleteReading)

	r = group("/irrigation")
	r.Get("/", perm.Require("water.view"), m.listIrrigation)
	r.Post("/", perm.Require("water.create"), perm.Require("activities.create"), m.createIrrigation)

	r = group("/water-sources")
	r.Get("/", perm.Require("water.view"), m.waterSources)

	r = group("/lab-tests")
	r.Get("/", perm.Require("tests.view"), m.listTests)
	r.Post("/", perm.Require("tests.create"), m.createTest)
	r.Get("/:id", perm.Require("tests.view"), m.getTest)
	r.Patch("/:id", perm.Require("tests.edit"), m.updateTest)
	r.Delete("/:id", perm.Require("tests.delete"), m.deleteTest)
}

// ---------------------------------------------------------------- assets

type assetIn struct {
	ID             opt[uuid.UUID] `json:"id"`
	FarmID         opt[uuid.UUID] `json:"farm_id"`
	Type           opt[uuid.UUID] `json:"type"`
	Name           opt[string]    `json:"name"`
	ModelID        opt[uuid.UUID] `json:"model_id"`
	Code           opt[string]    `json:"code"`
	Serial         opt[string]    `json:"serial"`
	RegistrationNo opt[string]    `json:"registration_no"`
	PurchaseOn     opt[string]    `json:"purchase_on"`
	PurchaseID     opt[uuid.UUID] `json:"purchase_id"`
	Cost           opt[float64]   `json:"cost"`
	HourlyRate     opt[float64]   `json:"hourly_rate"` // machine cost per hour (hire rate or own estimate)
	WarrantyUntil  opt[string]    `json:"warranty_until"`
	InsuranceUntil opt[string]    `json:"insurance_until"`
	UsefulLifeY    opt[float64]   `json:"useful_life_y"`
	Status         opt[string]    `json:"status"`
	FeatureID      opt[uuid.UUID] `json:"feature_id"`
	HourMeter      opt[float64]   `json:"hour_meter"`
	OperatorID     opt[uuid.UUID] `json:"operator_id"`
	PooledQty      opt[int]       `json:"pooled_qty"`
	Notes          opt[string]    `json:"notes"`
	Version        int            `json:"version"`
}

var assetStatuses = map[string]bool{"active": true, "in_repair": true, "idle": true, "sold": true, "scrapped": true}

func (m *Module) checkAsset(c fiber.Ctx, in *assetIn, creating bool) (map[string]any, error) {
	f, v := map[string]string{}, map[string]any{}
	q := m.d.DB
	if creating && !in.FarmID.Set {
		// default: the org's only farm
		var farm uuid.UUID
		if err := q.QueryRow(c, `SELECT id FROM farms WHERE org_id=$1 AND deleted_at IS NULL`, httpx.OrgID(c)).Scan(&farm); err == nil {
			in.FarmID = opt[uuid.UUID]{Set: true, V: farm}
		}
	}
	if err := ref(c, q, "farms", in.FarmID, creating, "farm_id", f, v); err != nil {
		return nil, err
	}
	if in.Type.Set || creating {
		if err := lookupField(c, q, "asset_type", in.Type, true, "type", f, v); err != nil {
			return nil, err
		}
	}
	if in.Name.Set || creating {
		text(in.Name, "name", 120, f, v)
		if v["name"] == "" || v["name"] == nil {
			f["name"] = "required"
		}
	}
	text(in.Code, "code", 40, f, v)
	text(in.Serial, "serial", 80, f, v)
	text(in.RegistrationNo, "registration_no", 40, f, v)
	text(in.Notes, "notes", 4000, f, v)
	optDate(in.PurchaseOn, "purchase_on", f, v)
	optDate(in.WarrantyUntil, "warranty_until", f, v)
	optDate(in.InsuranceUntil, "insurance_until", f, v)
	nonNeg(in.Cost, "cost", 1e12, f, v)
	nonNeg(in.HourlyRate, "hourly_rate", 1e7, f, v)
	if in.UsefulLifeY.Set {
		if !in.UsefulLifeY.Null && (in.UsefulLifeY.V <= 0 || in.UsefulLifeY.V > 200) {
			f["useful_life_y"] = "invalid"
		}
		v["useful_life_y"] = in.UsefulLifeY.val()
	}
	if in.HourMeter.Set {
		if in.HourMeter.Null || in.HourMeter.V < 0 || in.HourMeter.V > 1e7 {
			f["hour_meter"] = "invalid"
		} else {
			v["hour_meter"] = in.HourMeter.V
		}
	}
	if in.PooledQty.Set {
		if !in.PooledQty.Null && in.PooledQty.V <= 0 {
			f["pooled_qty"] = "invalid"
		}
		v["pooled_qty"] = in.PooledQty.val()
	}
	if in.Status.Set {
		if !assetStatuses[in.Status.V] {
			f["status"] = "invalid"
		} else {
			v["status"] = in.Status.V
		}
	}
	if err := ref(c, q, "features", in.FeatureID, false, "feature_id", f, v); err != nil {
		return nil, err
	}
	if err := ref(c, q, "purchases", in.PurchaseID, false, "purchase_id", f, v); err != nil {
		return nil, err
	}
	if in.ModelID.Set {
		if !in.ModelID.Null {
			ok, err := exists(c, q, `SELECT 1 FROM catalog_items WHERE id=$1 AND (org_id IS NULL OR org_id=$2) AND status<>'rejected'`, in.ModelID.V, httpx.OrgID(c))
			if err != nil {
				return nil, err
			}
			if !ok {
				f["model_id"] = "invalid"
			}
		}
		v["model_id"] = in.ModelID.val()
	}
	if in.OperatorID.Set {
		if !in.OperatorID.Null {
			ok, err := isMember(c, q, in.OperatorID.V)
			if err != nil {
				return nil, err
			}
			if !ok {
				f["operator_id"] = "invalid"
			}
		}
		v["operator_id"] = in.OperatorID.val()
	}
	if len(f) > 0 {
		return nil, validation(f)
	}
	return v, nil
}

// assetSel adds the plans' due state: service_due, next_service {plan, hours_left, due_on}, and the
// straight-line valuation (no salvage value): depreciation_per_year = cost / useful_life_y, book_value = cost less
// the years since purchase_on × that (never below 0); null without cost, life or purchase date. Money: hidden
// without see_money like cost.
const assetSel = `to_jsonb(t) - 'org_id' - 'search' || jsonb_build_object(
	'depreciation_per_year', CASE WHEN t.cost IS NOT NULL AND t.useful_life_y IS NOT NULL THEN round(t.cost / t.useful_life_y, 2) END,
	'book_value', CASE WHEN t.cost IS NOT NULL AND t.useful_life_y IS NOT NULL AND t.purchase_on IS NOT NULL THEN
		round(greatest(0, t.cost - t.cost / t.useful_life_y * greatest(0, org_today(t.org_id) - t.purchase_on) / 365.25), 2) END,
	'service_due', EXISTS(SELECT 1 FROM maintenance_plans p WHERE p.asset_id=t.id AND ` + dueCond + `),
	'plans', coalesce((SELECT jsonb_agg(jsonb_build_object('id', p.id, 'name', p.name, 'due', ` + dueCond + `,
		'hours_left', CASE WHEN p.every_hours IS NOT NULL THEN p.every_hours - (t.hour_meter - coalesce(p.last_done_hours, 0)) END,
		'due_on', CASE WHEN p.every_days IS NOT NULL THEN coalesce(p.last_done_on, t.purchase_on, p.created_at::date) + p.every_days END,
		'open_activity_id', p.open_activity_id) ORDER BY p.name)
		FROM maintenance_plans p WHERE p.asset_id=t.id AND p.deleted_at IS NULL AND p.active), '[]'::jsonb))`

// dueCond: plan p of asset t is due (inside its lead window) — t must be the plan's asset.
const dueCond = `(p.active AND p.deleted_at IS NULL AND (
	(p.every_hours IS NOT NULL AND t.hour_meter - coalesce(p.last_done_hours, 0) >= p.every_hours - p.lead_hours)
	OR (p.every_days IS NOT NULL AND org_today(p.org_id) >= coalesce(p.last_done_on, t.purchase_on, p.created_at::date) + p.every_days - p.lead_days)))`

const assetFrom = ` FROM assets t`

func (m *Module) fetchAsset(c fiber.Ctx, q db.Querier, id uuid.UUID) (json.RawMessage, error) {
	return fetch(c, q, assetSel, assetFrom, "t.deleted_at IS NULL", id, moneyPost(c, "cost", "hourly_rate", "depreciation_per_year", "book_value"))
}

var assetSpec = listquery.Spec{
	Filters: map[string]listquery.Field{"type": {Column: "t.type", Type: listquery.UUID}, "status": {Column: "t.status", Type: listquery.Text},
		"farm_id": {Column: "t.farm_id", Type: listquery.UUID}, "updated_at": {Column: "t.updated_at", Type: listquery.Time}},
	Sorts:       map[string]listquery.Field{"name": {Column: "t.name", Type: listquery.Text}, "updated_at": {Column: "t.updated_at", Type: listquery.Time}},
	DefaultSort: "name", IDColumn: "t.id", SearchColumn: "t.search", FuzzyColumn: "t.name",
}

func (m *Module) listAssets(c fiber.Ctx) error {
	cond := "t.org_id = $1 AND t.deleted_at IS NULL"
	if c.Query("service_due") == "true" {
		cond += " AND EXISTS(SELECT 1 FROM maintenance_plans p WHERE p.asset_id=t.id AND " + dueCond + ")"
	}
	return m.page(c, assetSpec, assetSel, assetFrom, cond, moneyPost(c, "cost", "hourly_rate", "depreciation_per_year", "book_value"))
}

func (m *Module) getAsset(c fiber.Ctx) error {
	id, err := idParam(c, "id")
	if err != nil {
		return err
	}
	if err := Generate(c, m.d.DB, httpx.OrgID(c), &id); err != nil {
		return err
	}
	j, err := m.fetchAsset(c, m.d.DB, id)
	if err != nil {
		return err
	}
	return sendJSON(c, 200, j)
}

func (m *Module) createAsset(c fiber.Ctx) error {
	var in assetIn
	if err := c.Bind().Body(&in); err != nil {
		return bad()
	}
	v, err := m.checkAsset(c, &in, true)
	if err != nil {
		return err
	}
	if _, ok := v["cost"]; ok && !perm.FromCtx(c).SeeMoney {
		return perm.ErrDenied
	}
	if _, ok := v["hourly_rate"]; ok && !perm.FromCtx(c).SeeMoney {
		return perm.ErrDenied
	}
	return m.tx(c, 201, func(tx pgx.Tx) (json.RawMessage, error) {
		id, err := insertRow(c, tx, "assets", in.ID, v)
		if err != nil {
			return nil, err
		}
		return m.fetchAsset(c, tx, id)
	})
}

func (m *Module) updateAsset(c fiber.Ctx) error {
	id, err := idParam(c, "id")
	if err != nil {
		return err
	}
	var in assetIn
	if err := c.Bind().Body(&in); err != nil {
		return bad()
	}
	if in.Version == 0 {
		return validation(map[string]string{"version": "required"})
	}
	v, err := m.checkAsset(c, &in, false)
	if err != nil {
		return err
	}
	if _, ok := v["cost"]; ok && !perm.FromCtx(c).SeeMoney {
		return perm.ErrDenied
	}
	if _, ok := v["hourly_rate"]; ok && !perm.FromCtx(c).SeeMoney {
		return perm.ErrDenied
	}
	return send409(c, m.tx(c, 200, func(tx pgx.Tx) (json.RawMessage, error) {
		cur, err := lock(c, tx, "assets", id)
		if err != nil {
			return nil, err
		}
		if err := updateRow(c, tx, "assets", id, in.Version, cur, v, func(q db.Querier, id uuid.UUID) (json.RawMessage, error) { return m.fetchAsset(c, q, id) }); err != nil {
			return nil, err
		}
		if err := Generate(c, tx, httpx.OrgID(c), &id); err != nil {
			return nil, err
		}
		return m.fetchAsset(c, tx, id)
	}))
}

func (m *Module) deleteAsset(c fiber.Ctx) error {
	return m.softDelete(c, "assets", func(tx pgx.Tx, id uuid.UUID) error {
		_, err := tx.Exec(c, `UPDATE maintenance_plans SET active=false WHERE asset_id=$1 AND org_id=$2`, id, httpx.OrgID(c))
		return err
	})
}

// ---------------------------------------------------------------- maintenance generator

// Generate closes plans whose service task was done/cancelled/deleted (the interval restarts from
// that day and the asset's current hours), then opens one maintenance task per due plan without
// one. Scoped to one org (and asset when given); the periodic job passes uuid.Nil for all orgs.
func Generate(ctx context.Context, q db.Querier, org uuid.UUID, asset *uuid.UUID) error {
	scope, args := "($1 = '00000000-0000-0000-0000-000000000000'::uuid OR p.org_id = $1) AND ($2::uuid IS NULL OR p.asset_id = $2)", []any{org, asset}
	if _, err := q.Exec(ctx, `UPDATE maintenance_plans p SET open_activity_id = NULL,
			last_done_on = coalesce((a.done_at AT TIME ZONE org_tz(p.org_id))::date, org_today(p.org_id)), last_done_hours = t.hour_meter, version = p.version + 1
		FROM activities a, assets t
		WHERE a.id = p.open_activity_id AND t.id = p.asset_id AND (a.status IN ('done','cancelled') OR a.deleted_at IS NOT NULL) AND `+scope, args...); err != nil {
		return err
	}
	_, err := q.Exec(ctx, `WITH due AS (
			SELECT p.id AS plan_id, p.org_id, t.id AS asset_id, t.farm_id, coalesce(p.assignee_id, t.operator_id) AS assignee,
				'Service: ' || p.name || ' — ' || t.name AS title, array_to_string(p.checklist, E'\n') AS notes,
				CASE WHEN p.every_hours IS NOT NULL AND t.hour_meter - coalesce(p.last_done_hours, 0) >= p.every_hours THEN 'high' ELSE 'normal' END AS priority,
				CASE WHEN p.every_hours IS NOT NULL AND t.hour_meter - coalesce(p.last_done_hours, 0) >= p.every_hours - p.lead_hours THEN now()
				     ELSE (coalesce(p.last_done_on, t.purchase_on, p.created_at::date) + p.every_days)::timestamptz + interval '12 hours' END AS due_at
			FROM maintenance_plans p JOIN assets t ON t.id = p.asset_id AND t.deleted_at IS NULL AND t.status NOT IN ('sold','scrapped')
			WHERE p.open_activity_id IS NULL AND `+dueCond+` AND `+scope+`
			FOR UPDATE OF p SKIP LOCKED),
		ins AS (
			INSERT INTO activities(org_id, farm_id, type, title, assignee_id, priority, due_at, status, notes, asset_id, maintenance_plan_id, source)
			SELECT org_id, farm_id, (SELECT id FROM lookup_values WHERE list_key='activity_type' AND code='maintenance'),
				left(title, 200), assignee, priority, due_at, 'todo', notes, asset_id, plan_id, 'calculated' FROM due
			RETURNING id, maintenance_plan_id)
		UPDATE maintenance_plans p SET open_activity_id = ins.id, version = p.version + 1 FROM ins WHERE p.id = ins.maintenance_plan_id`, args...)
	return err
}

// GenerateAll is the periodic job (every 15 min, all orgs).
func GenerateAll(pool db.Querier) func(context.Context) error {
	return func(ctx context.Context) error { return Generate(ctx, pool, uuid.Nil, nil) }
}

// ---------------------------------------------------------------- maintenance plans

type planIn struct {
	ID         opt[uuid.UUID] `json:"id"`
	AssetID    opt[uuid.UUID] `json:"asset_id"`
	Name       opt[string]    `json:"name"`
	EveryHours opt[float64]   `json:"every_hours"`
	EveryDays  opt[int]       `json:"every_days"`
	LeadHours  opt[float64]   `json:"lead_hours"`
	LeadDays   opt[int]       `json:"lead_days"`
	Checklist  opt[[]string]  `json:"checklist"`
	AssigneeID opt[uuid.UUID] `json:"assignee_id"`
	LastDoneOn opt[string]    `json:"last_done_on"`
	LastHours  opt[float64]   `json:"last_done_hours"`
	Active     opt[bool]      `json:"active"`
	Notes      opt[string]    `json:"notes"`
	Version    int            `json:"version"`
}

func (m *Module) checkPlan(c fiber.Ctx, in *planIn, creating bool) (map[string]any, error) {
	f, v := map[string]string{}, map[string]any{}
	q := m.d.DB
	if creating {
		if err := ref(c, q, "assets", in.AssetID, true, "asset_id", f, v); err != nil {
			return nil, err
		}
	}
	if in.Name.Set || creating {
		text(in.Name, "name", 120, f, v)
		if v["name"] == "" || v["name"] == nil {
			f["name"] = "required"
		}
	}
	if in.EveryHours.Set {
		if !in.EveryHours.Null && (in.EveryHours.V <= 0 || in.EveryHours.V > 1e6) {
			f["every_hours"] = "invalid"
		}
		v["every_hours"] = in.EveryHours.val()
	}
	if in.EveryDays.Set {
		if !in.EveryDays.Null && (in.EveryDays.V <= 0 || in.EveryDays.V > 3660) {
			f["every_days"] = "invalid"
		}
		v["every_days"] = in.EveryDays.val()
	}
	if creating && (!in.EveryHours.Set || in.EveryHours.Null) && (!in.EveryDays.Set || in.EveryDays.Null) {
		f["every_hours"] = "required"
	}
	nonNeg(in.LeadHours, "lead_hours", 1e6, f, v)
	if in.LeadDays.Set {
		if in.LeadDays.Null || in.LeadDays.V < 0 || in.LeadDays.V > 365 {
			f["lead_days"] = "invalid"
		} else {
			v["lead_days"] = in.LeadDays.V
		}
	}
	if in.Checklist.Set {
		list := []string{}
		for _, s := range in.Checklist.V {
			if len([]rune(s)) > 200 || len(list) >= 50 {
				f["checklist"] = "too_long"
				break
			}
			if s != "" {
				list = append(list, s)
			}
		}
		v["checklist"] = list
	}
	if in.AssigneeID.Set {
		if !in.AssigneeID.Null {
			ok, err := isMember(c, q, in.AssigneeID.V)
			if err != nil {
				return nil, err
			}
			if !ok {
				f["assignee_id"] = "invalid"
			}
		}
		v["assignee_id"] = in.AssigneeID.val()
	}
	optDate(in.LastDoneOn, "last_done_on", f, v)
	nonNeg(in.LastHours, "last_done_hours", 1e7, f, v)
	if in.Active.Set && !in.Active.Null {
		v["active"] = in.Active.V
	}
	text(in.Notes, "notes", 2000, f, v)
	if len(f) > 0 {
		return nil, validation(f)
	}
	return v, nil
}

const planSel = `to_jsonb(t) - 'org_id' || jsonb_build_object('due', (SELECT ` + planDue + ` FROM assets a WHERE a.id=t.asset_id),
	'asset_name', (SELECT name FROM assets a WHERE a.id=t.asset_id))`

// planDue is dueCond for a plan aliased t and its asset aliased a.
const planDue = `(t.active AND t.deleted_at IS NULL AND (
	(t.every_hours IS NOT NULL AND a.hour_meter - coalesce(t.last_done_hours, 0) >= t.every_hours - t.lead_hours)
	OR (t.every_days IS NOT NULL AND org_today(t.org_id) >= coalesce(t.last_done_on, a.purchase_on, t.created_at::date) + t.every_days - t.lead_days)))`

const planFrom = ` FROM maintenance_plans t`

func (m *Module) fetchPlan(c fiber.Ctx, q db.Querier, id uuid.UUID) (json.RawMessage, error) {
	return fetch(c, q, planSel, planFrom, "t.deleted_at IS NULL", id, nil)
}

var planSpec = listquery.Spec{
	Filters:     map[string]listquery.Field{"asset_id": {Column: "t.asset_id", Type: listquery.UUID}, "active": {Column: "t.active", Type: listquery.Bool}},
	Sorts:       map[string]listquery.Field{"name": {Column: "t.name", Type: listquery.Text}, "updated_at": {Column: "t.updated_at", Type: listquery.Time}},
	DefaultSort: "name", IDColumn: "t.id",
}

func (m *Module) listPlans(c fiber.Ctx) error {
	return m.page(c, planSpec, planSel, planFrom, "t.org_id = $1 AND t.deleted_at IS NULL", nil)
}

func (m *Module) getPlan(c fiber.Ctx) error {
	id, err := idParam(c, "id")
	if err != nil {
		return err
	}
	j, err := m.fetchPlan(c, m.d.DB, id)
	if err != nil {
		return err
	}
	return sendJSON(c, 200, j)
}

func (m *Module) createPlan(c fiber.Ctx) error {
	var in planIn
	if err := c.Bind().Body(&in); err != nil {
		return bad()
	}
	v, err := m.checkPlan(c, &in, true)
	if err != nil {
		return err
	}
	return m.tx(c, 201, func(tx pgx.Tx) (json.RawMessage, error) {
		id, err := insertRow(c, tx, "maintenance_plans", in.ID, v)
		if err != nil {
			return nil, err
		}
		asset := v["asset_id"].(uuid.UUID)
		if err := Generate(c, tx, httpx.OrgID(c), &asset); err != nil {
			return nil, err
		}
		return m.fetchPlan(c, tx, id)
	})
}

func (m *Module) updatePlan(c fiber.Ctx) error {
	id, err := idParam(c, "id")
	if err != nil {
		return err
	}
	var in planIn
	if err := c.Bind().Body(&in); err != nil {
		return bad()
	}
	if in.Version == 0 {
		return validation(map[string]string{"version": "required"})
	}
	v, err := m.checkPlan(c, &in, false)
	if err != nil {
		return err
	}
	return send409(c, m.tx(c, 200, func(tx pgx.Tx) (json.RawMessage, error) {
		cur, err := lock(c, tx, "maintenance_plans", id)
		if err != nil {
			return nil, err
		}
		if err := updateRow(c, tx, "maintenance_plans", id, in.Version, cur, v, func(q db.Querier, id uuid.UUID) (json.RawMessage, error) { return m.fetchPlan(c, q, id) }); err != nil {
			return nil, err
		}
		var asset uuid.UUID
		if err := tx.QueryRow(c, `SELECT asset_id FROM maintenance_plans WHERE id=$1`, id).Scan(&asset); err != nil {
			return nil, err
		}
		if err := Generate(c, tx, httpx.OrgID(c), &asset); err != nil {
			return nil, err
		}
		return m.fetchPlan(c, tx, id)
	}))
}

func (m *Module) deletePlan(c fiber.Ctx) error { return m.softDelete(c, "maintenance_plans", nil) }

// planDone records a service done now (or on date at hours): closes the open task as done.
func (m *Module) planDone(c fiber.Ctx) error {
	id, err := idParam(c, "id")
	if err != nil {
		return err
	}
	var in struct {
		Date  opt[string]  `json:"date"`
		Hours opt[float64] `json:"hours"`
	}
	if len(c.Body()) > 0 {
		if err := c.Bind().Body(&in); err != nil {
			return bad()
		}
	}
	f, v := map[string]string{}, map[string]any{}
	if err := dateField(c, m.d.DB, in.Date, true, "last_done_on", f, v); err != nil {
		return err
	}
	nonNeg(in.Hours, "hours", 1e7, f, v)
	if len(f) > 0 {
		return validation(f)
	}
	return m.tx(c, 200, func(tx pgx.Tx) (json.RawMessage, error) {
		ver, err := lock(c, tx, "maintenance_plans", id)
		if err != nil {
			return nil, err
		}
		var open *uuid.UUID
		if err := tx.QueryRow(c, `SELECT open_activity_id FROM maintenance_plans WHERE id=$1`, id).Scan(&open); err != nil {
			return nil, err
		}
		if open != nil {
			if _, err := tx.Exec(c, `UPDATE activities SET status='done', done_at=now(), version=version+1, updated_by=$3
				WHERE id=$1 AND org_id=$2 AND status NOT IN ('done','cancelled')`, *open, httpx.OrgID(c), httpx.UserID(c)); err != nil {
				return nil, err
			}
		}
		set := map[string]any{"last_done_on": v["last_done_on"], "open_activity_id": nil}
		if h, ok := v["hours"]; ok && h != nil {
			set["last_done_hours"] = h
		} else {
			var hm float64
			if err := tx.QueryRow(c, `SELECT a.hour_meter FROM assets a JOIN maintenance_plans p ON p.asset_id=a.id WHERE p.id=$1`, id).Scan(&hm); err != nil {
				return nil, err
			}
			set["last_done_hours"] = hm
		}
		if err := updateRow(c, tx, "maintenance_plans", id, ver, ver, set, nil); err != nil {
			return nil, err
		}
		return m.fetchPlan(c, tx, id)
	})
}

// ---------------------------------------------------------------- breakdowns

type breakdownIn struct {
	ID            opt[uuid.UUID] `json:"id"`
	AssetID       opt[uuid.UUID] `json:"asset_id"`
	Date          opt[string]    `json:"date"`
	Description   opt[string]    `json:"description"`
	Severity      opt[string]    `json:"severity"`
	Status        opt[string]    `json:"status"`
	FixedOn       opt[string]    `json:"fixed_on"`
	RepairCost    opt[float64]   `json:"repair_cost"`
	DowntimeHours opt[float64]   `json:"downtime_hours"`
	CreateTask    bool           `json:"create_task"`
	DeviceTime    opt[string]    `json:"device_time"`
	Notes         opt[string]    `json:"notes"`
	Version       int            `json:"version"`
}

func (m *Module) checkBreakdown(c fiber.Ctx, in *breakdownIn, creating bool) (map[string]any, error) {
	f, v := map[string]string{}, map[string]any{}
	q := m.d.DB
	if creating {
		if err := ref(c, q, "assets", in.AssetID, true, "asset_id", f, v); err != nil {
			return nil, err
		}
	}
	if err := dateField(c, q, in.Date, creating, "date", f, v); err != nil {
		return nil, err
	}
	text(in.Description, "description", 2000, f, v)
	text(in.Notes, "notes", 2000, f, v)
	if in.Severity.Set {
		if in.Severity.V != "minor" && in.Severity.V != "normal" && in.Severity.V != "stopped" {
			f["severity"] = "invalid"
		} else {
			v["severity"] = in.Severity.V
		}
	}
	if in.Status.Set {
		if in.Status.V != "open" && in.Status.V != "fixed" {
			f["status"] = "invalid"
		} else {
			v["status"] = in.Status.V
		}
	}
	optDate(in.FixedOn, "fixed_on", f, v)
	nonNeg(in.RepairCost, "repair_cost", 1e12, f, v)
	nonNeg(in.DowntimeHours, "downtime_hours", 1e6, f, v)
	deviceTime(in.DeviceTime, v)
	if len(f) > 0 {
		return nil, validation(f)
	}
	return v, nil
}

const breakdownSel = `to_jsonb(t) - 'org_id' || jsonb_build_object('asset_name', (SELECT name FROM assets a WHERE a.id=t.asset_id))`
const breakdownFrom = ` FROM breakdowns t`

func (m *Module) fetchBreakdown(c fiber.Ctx, q db.Querier, id uuid.UUID) (json.RawMessage, error) {
	return fetch(c, q, breakdownSel, breakdownFrom, "t.deleted_at IS NULL", id, moneyPost(c, "repair_cost"))
}

var breakdownSpec = listquery.Spec{
	Filters: map[string]listquery.Field{"asset_id": {Column: "t.asset_id", Type: listquery.UUID}, "status": {Column: "t.status", Type: listquery.Text},
		"date": {Column: "t.date", Type: listquery.Time}},
	Sorts:       map[string]listquery.Field{"date": {Column: "t.date", Type: listquery.Time}, "updated_at": {Column: "t.updated_at", Type: listquery.Time}},
	DefaultSort: "-date", IDColumn: "t.id",
}

func (m *Module) listBreakdowns(c fiber.Ctx) error {
	return m.page(c, breakdownSpec, breakdownSel, breakdownFrom, "t.org_id = $1 AND t.deleted_at IS NULL", moneyPost(c, "repair_cost"))
}

func (m *Module) getBreakdown(c fiber.Ctx) error {
	id, err := idParam(c, "id")
	if err != nil {
		return err
	}
	j, err := m.fetchBreakdown(c, m.d.DB, id)
	if err != nil {
		return err
	}
	return sendJSON(c, 200, j)
}

// assetStatusFor keeps the asset's status in step: a stopping breakdown puts it in repair,
// fixing the last open one makes it active again.
func assetStatusFor(c fiber.Ctx, tx pgx.Tx, asset uuid.UUID) error {
	_, err := tx.Exec(c, `UPDATE assets a SET status = CASE WHEN EXISTS(SELECT 1 FROM breakdowns b WHERE b.asset_id=a.id
			AND b.deleted_at IS NULL AND b.status='open' AND b.severity='stopped') THEN 'in_repair' ELSE 'active' END, version=version+1
		WHERE a.id=$1 AND a.org_id=$2 AND a.status IN ('active','in_repair')
		  AND a.status <> CASE WHEN EXISTS(SELECT 1 FROM breakdowns b WHERE b.asset_id=a.id
			AND b.deleted_at IS NULL AND b.status='open' AND b.severity='stopped') THEN 'in_repair' ELSE 'active' END`, asset, httpx.OrgID(c))
	return err
}

func (m *Module) createBreakdown(c fiber.Ctx) error {
	var in breakdownIn
	if err := c.Bind().Body(&in); err != nil {
		return bad()
	}
	v, err := m.checkBreakdown(c, &in, true)
	if err != nil {
		return err
	}
	if _, ok := v["repair_cost"]; ok && !perm.FromCtx(c).SeeMoney {
		return perm.ErrDenied
	}
	if in.CreateTask && !perm.FromCtx(c).Can("activities.create") {
		return perm.ErrDenied
	}
	return m.tx(c, 201, func(tx pgx.Tx) (json.RawMessage, error) {
		asset := v["asset_id"].(uuid.UUID)
		if in.CreateTask {
			var act uuid.UUID
			if err := tx.QueryRow(c, `INSERT INTO activities(org_id, farm_id, type, title, assignee_id, priority, due_at, status, notes, asset_id, created_by, updated_by)
				SELECT a.org_id, a.farm_id, (SELECT id FROM lookup_values WHERE list_key='activity_type' AND code='repair'),
					left('Repair: ' || a.name, 200), a.operator_id, CASE WHEN $3='stopped' THEN 'urgent' ELSE 'high' END, now(), 'todo', $4, a.id, $5, $5
				FROM assets a WHERE a.id=$1 AND a.org_id=$2 RETURNING id`,
				asset, httpx.OrgID(c), in.Severity.V, in.Description.V, httpx.UserID(c)).Scan(&act); err != nil {
				return nil, err
			}
			v["activity_id"] = act
		}
		id, err := insertRow(c, tx, "breakdowns", in.ID, v)
		if err != nil {
			return nil, err
		}
		if err := assetStatusFor(c, tx, asset); err != nil {
			return nil, err
		}
		return m.fetchBreakdown(c, tx, id)
	})
}

func (m *Module) updateBreakdown(c fiber.Ctx) error {
	id, err := idParam(c, "id")
	if err != nil {
		return err
	}
	var in breakdownIn
	if err := c.Bind().Body(&in); err != nil {
		return bad()
	}
	if in.Version == 0 {
		return validation(map[string]string{"version": "required"})
	}
	v, err := m.checkBreakdown(c, &in, false)
	if err != nil {
		return err
	}
	if _, ok := v["repair_cost"]; ok && !perm.FromCtx(c).SeeMoney {
		return perm.ErrDenied
	}
	if v["status"] == "fixed" && !in.FixedOn.Set {
		d, err := orgToday(c, m.d.DB, httpx.OrgID(c))
		if err != nil {
			return err
		}
		v["fixed_on"] = d
	}
	return send409(c, m.tx(c, 200, func(tx pgx.Tx) (json.RawMessage, error) {
		cur, err := lock(c, tx, "breakdowns", id)
		if err != nil {
			return nil, err
		}
		if err := updateRow(c, tx, "breakdowns", id, in.Version, cur, v, func(q db.Querier, id uuid.UUID) (json.RawMessage, error) { return m.fetchBreakdown(c, q, id) }); err != nil {
			return nil, err
		}
		var asset uuid.UUID
		if err := tx.QueryRow(c, `SELECT asset_id FROM breakdowns WHERE id=$1`, id).Scan(&asset); err != nil {
			return nil, err
		}
		if err := assetStatusFor(c, tx, asset); err != nil {
			return nil, err
		}
		return m.fetchBreakdown(c, tx, id)
	}))
}

func (m *Module) deleteBreakdown(c fiber.Ctx) error {
	return m.softDelete(c, "breakdowns", nil)
}

// ---------------------------------------------------------------- small validators

// ref validates an optional (or required) id of a live row of table in the caller's org.
func ref(c fiber.Ctx, q db.Querier, table string, o opt[uuid.UUID], required bool, key string, f map[string]string, v map[string]any) error {
	if !o.Set || o.Null {
		if required {
			f[key] = "required"
		} else if o.Set {
			v[key] = nil
		}
		return nil
	}
	ok, err := inOrg(c, q, table, o.V)
	if err != nil {
		return err
	}
	if !ok {
		f[key] = "invalid"
		return nil
	}
	if ok, err := inScope(c, q, table, o.V); err != nil {
		return err
	} else if !ok {
		f[key] = "out_of_scope"
		return nil
	}
	v[key] = o.V
	return nil
}

// lookupField validates a lookup value id of list.
func lookupField(c fiber.Ctx, q db.Querier, list string, o opt[uuid.UUID], required bool, key string, f map[string]string, v map[string]any) error {
	if !o.Set || o.Null {
		if required {
			f[key] = "required"
		} else if o.Set {
			v[key] = nil
		}
		return nil
	}
	ok, err := lookupOK(c, q, list, o.V)
	if err != nil {
		return err
	}
	if !ok {
		f[key] = "invalid"
		return nil
	}
	v[key] = o.V
	return nil
}

func nonNeg(o opt[float64], key string, max float64, f map[string]string, v map[string]any) {
	if !o.Set {
		return
	}
	if !o.Null && (o.V < 0 || o.V > max) {
		f[key] = "invalid"
	}
	v[key] = o.val()
}

func isMember(c fiber.Ctx, q db.Querier, user uuid.UUID) (bool, error) {
	return exists(c, q, `SELECT 1 FROM memberships WHERE org_id=$2 AND user_id=$1 AND active AND deleted_at IS NULL`, user, httpx.OrgID(c))
}
