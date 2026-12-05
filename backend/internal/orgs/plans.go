package orgs

import (
	"context"
	"errors"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"app/internal/platform/audit"
	"app/internal/platform/db"
	"app/internal/platform/httpx"
	"app/internal/platform/kit"
)

// Plan limits: NULL = unlimited. max_members is enforced on member creation (M1);
// area and plants from M2, sensors from M10.
type Plan struct {
	ID         uuid.UUID `json:"id"`
	Code       string    `json:"code"`
	Name       string    `json:"name"`
	MaxMembers *int      `json:"max_members"`
	MaxAreaM2  *float64  `json:"max_area_m2"`
	MaxPlants  *int      `json:"max_plants"`
	StorageMB  *int      `json:"storage_mb"`
	MaxSensors *int      `json:"max_sensors"`
	Features   []string  `json:"features"`
	Active     bool      `json:"active"`
	Orgs       int       `json:"orgs"`
	Version    int       `json:"version"`
	UpdatedAt  time.Time `json:"updated_at"`
}

const planCols = `p.id, p.code, p.name, p.max_members, p.max_area_m2::float8, p.max_plants, p.storage_mb, p.max_sensors,
	p.features, p.active, (SELECT count(*) FROM orgs o WHERE o.plan_id=p.id AND o.deleted_at IS NULL)::int, p.version, p.updated_at`

func scanPlan(r pgx.Row) (Plan, error) {
	var p Plan
	err := r.Scan(&p.ID, &p.Code, &p.Name, &p.MaxMembers, &p.MaxAreaM2, &p.MaxPlants, &p.StorageMB, &p.MaxSensors,
		&p.Features, &p.Active, &p.Orgs, &p.Version, &p.UpdatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return p, httpx.ErrNotFound
	}
	return p, err
}

type planModule struct{ d *kit.Deps }

func registerPlans(g fiber.Router, d *kit.Deps) {
	m := &planModule{d}
	g.Get("/", m.list)
	g.Post("/", httpx.RequireRole("super_admin"), m.create)
	g.Patch("/:id", httpx.RequireRole("super_admin"), m.update)
}

func (m *planModule) list(c fiber.Ctx) error {
	rows, err := m.d.DB.Query(c, `SELECT `+planCols+` FROM plans p ORDER BY p.active DESC, p.max_members NULLS LAST, p.name`)
	if err != nil {
		return err
	}
	items, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (Plan, error) { return scanPlan(r) })
	if err != nil {
		return err
	}
	return c.JSON(fiber.Map{"items": items})
}

type planInput struct {
	Code       *string   `json:"code" validate:"omitempty,min=2,max=31"`
	Name       *string   `json:"name" validate:"omitempty,min=1,max=60"`
	MaxMembers *int      `json:"max_members" validate:"omitempty,min=1"`
	MaxAreaM2  *float64  `json:"max_area_m2" validate:"omitempty,gt=0"`
	MaxPlants  *int      `json:"max_plants" validate:"omitempty,min=1"`
	StorageMB  *int      `json:"storage_mb" validate:"omitempty,min=1"`
	MaxSensors *int      `json:"max_sensors" validate:"omitempty,min=0"`
	Features   *[]string `json:"features"`
	Active     *bool     `json:"active"`
	// Unlimited lists limit fields to set back to NULL (no limit).
	Unlimited []string `json:"unlimited" validate:"dive,oneof=max_members max_area_m2 max_plants storage_mb max_sensors"`
	Version   int      `json:"version"`
}

func (m *planModule) create(c fiber.Ctx) error {
	var in planInput
	if err := httpx.Bind(c, &in); err != nil {
		return err
	}
	if in.Code == nil || in.Name == nil {
		return &httpx.APIError{Status: 422, Code: "validation_failed", Message: "Code and name are required",
			Fields: map[string]string{"code": "required", "name": "required"}}
	}
	features := []string{}
	if in.Features != nil {
		features = *in.Features
	}
	var id uuid.UUID
	err := m.d.DB.QueryRow(c, `INSERT INTO plans(code, name, max_members, max_area_m2, max_plants, storage_mb, max_sensors, features)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8) RETURNING id`, *in.Code, *in.Name, in.MaxMembers, in.MaxAreaM2, in.MaxPlants,
		in.StorageMB, in.MaxSensors, features).Scan(&id)
	if isUnique(err) {
		return &httpx.APIError{Status: 409, Code: "plan_code_taken", Message: "This plan code is already in use", Fields: map[string]string{"code": "unique"}}
	}
	if isCheck(err) {
		return &httpx.APIError{Status: 422, Code: "validation_failed", Message: "Code: lowercase letters, digits, underscore", Fields: map[string]string{"code": "format"}}
	}
	if err != nil {
		return err
	}
	audit.Log(c, m.d.DB, m.d.Log, httpx.UserID(c), audit.PlanChanged, m.d.IPHash(c), map[string]any{"plan": id, "op": "create"})
	p, err := scanPlan(m.d.DB.QueryRow(c, `SELECT `+planCols+` FROM plans p WHERE p.id=$1`, id))
	if err != nil {
		return err
	}
	return c.Status(201).JSON(p)
}

func (m *planModule) update(c fiber.Ctx) error {
	id, err := uuid.Parse(c.Params("id"))
	if err != nil {
		return httpx.ErrNotFound
	}
	var in planInput
	if err := httpx.Bind(c, &in); err != nil {
		return err
	}
	if in.Code != nil {
		return &httpx.APIError{Status: 422, Code: "validation_failed", Message: "A plan code cannot change", Fields: map[string]string{"code": "immutable"}}
	}
	unl := map[string]bool{}
	for _, f := range in.Unlimited {
		unl[f] = true
	}
	p, err := scanPlan(m.d.DB.QueryRow(c, `UPDATE plans p SET name=coalesce($3,name),
			max_members=CASE WHEN $10 THEN NULL ELSE coalesce($4,max_members) END,
			max_area_m2=CASE WHEN $11 THEN NULL ELSE coalesce($5,max_area_m2) END,
			max_plants=CASE WHEN $12 THEN NULL ELSE coalesce($6,max_plants) END,
			storage_mb=CASE WHEN $13 THEN NULL ELSE coalesce($7,storage_mb) END,
			max_sensors=CASE WHEN $14 THEN NULL ELSE coalesce($8,max_sensors) END,
			features=coalesce($9,features), active=coalesce($15,active), version=version+1
		WHERE id=$1 AND version=$2 RETURNING `+planCols,
		id, in.Version, in.Name, in.MaxMembers, in.MaxAreaM2, in.MaxPlants, in.StorageMB, in.MaxSensors, in.Features,
		unl["max_members"], unl["max_area_m2"], unl["max_plants"], unl["storage_mb"], unl["max_sensors"], in.Active))
	if errors.Is(err, httpx.ErrNotFound) {
		var exists bool
		_ = m.d.DB.QueryRow(c, `SELECT EXISTS(SELECT 1 FROM plans WHERE id=$1)`, id).Scan(&exists)
		if exists {
			return httpx.ErrConflict
		}
	}
	if err != nil {
		return err
	}
	audit.Log(c, m.d.DB, m.d.Log, httpx.UserID(c), audit.PlanChanged, m.d.IPHash(c), map[string]any{"plan": id, "op": "update"})
	return c.JSON(p)
}

var errMemberLimit = &httpx.APIError{Status: 422, Code: "plan_limit_reached",
	Message: "Your plan's member limit is reached. Ask us to upgrade the plan.", Fields: map[string]string{"plan": "max_members"}}

// checkMemberLimit locks the org row so two concurrent creates cannot both pass.
func checkMemberLimit(ctx context.Context, q db.Querier, org uuid.UUID) error {
	var limit *int
	var n int
	if err := q.QueryRow(ctx, `SELECT p.max_members FROM orgs o LEFT JOIN plans p ON p.id=o.plan_id WHERE o.id=$1 FOR UPDATE OF o`,
		org).Scan(&limit); err != nil {
		return err
	}
	if limit == nil {
		return nil
	}
	if err := q.QueryRow(ctx, `SELECT count(*) FROM memberships WHERE org_id=$1 AND deleted_at IS NULL`, org).Scan(&n); err != nil {
		return err
	}
	if n >= *limit {
		return errMemberLimit
	}
	return nil
}
