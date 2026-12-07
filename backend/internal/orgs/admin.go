package orgs

import (
	"errors"
	"strings"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"app/internal/platform/audit"
	"app/internal/platform/history"
	"app/internal/platform/httpx"
	"app/internal/platform/kit"
	"app/internal/platform/listquery"
)

// Org is the admin view: farm *metadata* only (support staff never see farm records).
type Org struct {
	ID              uuid.UUID  `json:"id"`
	Code            string     `json:"code"`
	Name            string     `json:"name"`
	CountryCode     string     `json:"country_code"`
	RegionID        uuid.UUID  `json:"region_id"`
	DistrictID      *uuid.UUID `json:"district_id"`
	Language        string     `json:"language"`
	Status          string     `json:"status"`
	PlanID          *uuid.UUID `json:"plan_id"`
	PlanExpiresAt   *time.Time `json:"plan_expires_at"`
	ApprovalEnabled bool       `json:"approval_enabled"`
	Members         int        `json:"members"`
	Version         int        `json:"version"`
	CreatedAt       time.Time  `json:"created_at"`
}

const orgCols = `o.id, o.code, o.name, o.country_code, o.region_id, o.district_id, o.language, o.status,
	o.plan_id, o.plan_expires_at, o.approval_enabled,
	(SELECT count(*) FROM memberships m WHERE m.org_id=o.id AND m.deleted_at IS NULL)::int, o.version, o.created_at`

func scanOrg(r pgx.Row) (Org, error) {
	var o Org
	err := r.Scan(&o.ID, &o.Code, &o.Name, &o.CountryCode, &o.RegionID, &o.DistrictID, &o.Language, &o.Status,
		&o.PlanID, &o.PlanExpiresAt, &o.ApprovalEnabled, &o.Members, &o.Version, &o.CreatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return o, httpx.ErrNotFound
	}
	return o, err
}

var orgListSpec = listquery.Spec{
	Filters: map[string]listquery.Field{
		"status":          {Column: "o.status", Type: listquery.Text},
		"country_code":    {Column: "o.country_code", Type: listquery.Text},
		"plan_expires_at": {Column: "o.plan_expires_at", Type: listquery.Time},
		"plan_id":         {Column: "o.plan_id", Type: listquery.UUID},
	},
	Sorts: map[string]listquery.Field{
		"created_at": {Column: "o.created_at", Type: listquery.Time},
		"name":       {Column: "o.name", Type: listquery.Text},
	},
	DefaultSort:  "-created_at",
	SearchColumn: "o.search",
	FuzzyColumn:  "o.name",
	IDColumn:     "o.id",
}

type adminModule struct{ d *kit.Deps }

// RegisterAdmin mounts /v1/admin/orgs and /v1/admin/plans (super_admin, support;
// writes to plans and org plan/status are super_admin only). The group must already require auth.
func RegisterAdmin(r fiber.Router, d *kit.Deps) {
	m := &adminModule{d}
	registerPlans(r.Group("/plans", httpx.RequireRole("super_admin", "support")), d)
	g := r.Group("/orgs", httpx.RequireRole("super_admin", "support"))
	g.Get("/", m.list)
	g.Post("/", m.enrol)
	g.Get("/:id", m.get)
	g.Patch("/:id", httpx.RequireRole("super_admin"), m.update)
	g.Get("/:id/owners", m.owners)
	g.Post("/:id/owners/:uid/reset-password", m.resetOwnerPassword)
}

func (m *adminModule) list(c fiber.Ctx) error {
	q, err := listquery.Parse(c.Query, orgListSpec)
	if err != nil {
		return httpx.Err(400, "invalid_query", err.Error())
	}
	sql, args := q.SQL("SELECT "+orgCols+" FROM orgs o", "o.deleted_at IS NULL")
	rows, err := m.d.DB.Query(c, sql, args...)
	if err != nil {
		return err
	}
	items, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (Org, error) { return scanOrg(r) })
	if err != nil {
		return err
	}
	return c.JSON(listquery.MakePage(q, items, func(o Org) (any, string) {
		if q.SortColumn() == "o.name" {
			return o.Name, o.ID.String()
		}
		return o.CreatedAt, o.ID.String()
	}))
}

func (m *adminModule) load(c fiber.Ctx) (Org, error) {
	id, err := uuid.Parse(c.Params("id"))
	if err != nil {
		return Org{}, httpx.ErrNotFound
	}
	return scanOrg(m.d.DB.QueryRow(c, `SELECT `+orgCols+` FROM orgs o WHERE o.id=$1 AND o.deleted_at IS NULL`, id))
}

func (m *adminModule) get(c fiber.Ctx) error {
	o, err := m.load(c)
	if err != nil {
		return err
	}
	return c.JSON(o)
}

type enrolInput struct {
	Code        string     `json:"code" validate:"required"`
	Name        string     `json:"name" validate:"required,min=2,max=120"`
	CountryCode string     `json:"country_code" validate:"required,len=2"`
	RegionID    uuid.UUID  `json:"region_id" validate:"required"`
	DistrictID  *uuid.UUID `json:"district_id"`
	Language    string     `json:"language" validate:"omitempty,oneof=en hi"`
	PlanID      *uuid.UUID `json:"plan_id"` // default: the "free" plan
	Owner       struct {
		Name  string `json:"name" validate:"required,min=1,max=100"`
		Login string `json:"login" validate:"required"`
	} `json:"owner"`
	AgeConfirmed bool `json:"age_confirmed"` // admin confirms the owner is an adult (DPDP: no children's data)
}

// enrol creates the org, its role templates and the first owner with a temporary password.
func (m *adminModule) enrol(c fiber.Ctx) error {
	var in enrolInput
	if err := httpx.Bind(c, &in); err != nil {
		return err
	}
	in.Code = strings.ToLower(strings.TrimSpace(in.Code))
	if !reOrgCode.MatchString(in.Code) {
		return &httpx.APIError{Status: 422, Code: "validation_failed", Message: "Farm code: 3–20 lowercase letters or digits, starting with a letter",
			Fields: map[string]string{"code": "format"}}
	}
	if !in.AgeConfirmed {
		return &httpx.APIError{Status: 422, Code: "age_confirmation_required", Message: "Confirm the owner is 18 or older",
			Fields: map[string]string{"age_confirmed": "required"}}
	}
	if in.Code == DemoCode && httpx.UserID(c) != uuid.Nil { // reserved for the demo seed (internal/demo)
		return &httpx.APIError{Status: 409, Code: "org_code_taken", Message: "This farm code is already in use", Fields: map[string]string{"code": "unique"}}
	}
	username, err := Username(in.Code, in.Owner.Login)
	if err != nil {
		return err
	}
	if in.Language == "" {
		in.Language = "en"
	}
	admin := httpx.UserID(c)
	tx, err := m.d.DB.Begin(c)
	if err != nil {
		return err
	}
	defer tx.Rollback(c) //nolint:errcheck

	var ok bool
	if err := tx.QueryRow(c, `SELECT EXISTS(SELECT 1 FROM regions WHERE id=$1 AND country_code=$2 AND level='state')
		AND ($3::uuid IS NULL OR EXISTS(SELECT 1 FROM regions WHERE id=$3 AND parent_id=$1 AND level='district'))`,
		in.RegionID, in.CountryCode, in.DistrictID).Scan(&ok); err != nil {
		return err
	}
	if !ok {
		return &httpx.APIError{Status: 422, Code: "validation_failed", Message: "Choose a state (and district) of the selected country",
			Fields: map[string]string{"region_id": "invalid"}}
	}
	var orgID uuid.UUID
	err = tx.QueryRow(c, `INSERT INTO orgs(code, name, country_code, region_id, district_id, language, plan_id, created_by, updated_by)
		VALUES ($1,$2,$3,$4,$5,$6,coalesce($8,(SELECT id FROM plans WHERE code='free')),$7,$7) RETURNING id`,
		in.Code, in.Name, in.CountryCode, in.RegionID, in.DistrictID, in.Language, admin, in.PlanID).Scan(&orgID)
	if isFK(err) {
		return &httpx.APIError{Status: 422, Code: "validation_failed", Message: "Unknown plan", Fields: map[string]string{"plan_id": "invalid"}}
	}
	if isUnique(err) {
		return &httpx.APIError{Status: 409, Code: "org_code_taken", Message: "This farm code is already in use", Fields: map[string]string{"code": "unique"}}
	}
	if err != nil {
		return err
	}
	ownerRole, err := seedRoles(c, tx, orgID, admin)
	if err != nil {
		return err
	}
	uid, pw, err := createAccount(c, tx, orgID, username, in.Owner.Name, admin)
	if err != nil {
		return err
	}
	if _, err := tx.Exec(c, `INSERT INTO memberships(org_id, user_id, role_id, title, created_by, updated_by)
		VALUES ($1,$2,$3,'Owner',$4,$4)`, orgID, uid, ownerRole, admin); err != nil {
		return err
	}
	if err := history.Record(c, tx, history.Entry{OrgID: orgID, Entity: "orgs", EntityID: orgID, Op: "create", By: admin,
		Diff: map[string]any{"code": in.Code, "country_code": in.CountryCode}}); err != nil {
		return err
	}
	audit.Log(c, tx, m.d.Log, admin, audit.OrgEnrolled, m.d.IPHash(c), map[string]any{"org_id": orgID})
	audit.Log(c, tx, m.d.Log, admin, audit.TempPasswordIssued, m.d.IPHash(c), map[string]any{"target": uid})
	if err := tx.Commit(c); err != nil {
		return err
	}
	o, err := scanOrg(m.d.DB.QueryRow(c, `SELECT `+orgCols+` FROM orgs o WHERE o.id=$1`, orgID))
	if err != nil {
		return err
	}
	c.Set(fiber.HeaderCacheControl, "no-store")
	return c.Status(201).JSON(fiber.Map{"org": o,
		"owner": fiber.Map{"id": uid, "username": username, "temporary_password": pw}})
}

func (m *adminModule) update(c fiber.Ctx) error {
	o, err := m.load(c)
	if err != nil {
		return err
	}
	var in struct {
		Name            *string    `json:"name" validate:"omitempty,min=2,max=120"`
		Status          *string    `json:"status" validate:"omitempty,oneof=active suspended closed"`
		PlanID          *uuid.UUID `json:"plan_id"`
		PlanExpiresAt   *time.Time `json:"plan_expires_at"`
		ClearExpiry     bool       `json:"clear_plan_expiry"`
		ApprovalEnabled *bool      `json:"approval_enabled"`
		Version         int        `json:"version" validate:"required"`
	}
	if err := httpx.Bind(c, &in); err != nil {
		return err
	}
	if (in.Status != nil || in.PlanID != nil || in.PlanExpiresAt != nil || in.ClearExpiry) && httpx.Role(c) != "super_admin" {
		return httpx.Err(403, "forbidden", "Only a super admin can change plan or status")
	}
	tag, err := m.d.DB.Exec(c, `UPDATE orgs SET name=coalesce($3,name), status=coalesce($4,status),
		plan_expires_at=CASE WHEN $9 THEN NULL ELSE coalesce($5,plan_expires_at) END,
		approval_enabled=coalesce($6,approval_enabled), plan_id=coalesce($8,plan_id),
		version=version+1, updated_by=$7 WHERE id=$1 AND version=$2`,
		o.ID, in.Version, in.Name, in.Status, in.PlanExpiresAt, in.ApprovalEnabled, httpx.UserID(c), in.PlanID, in.ClearExpiry)
	if isFK(err) {
		return &httpx.APIError{Status: 422, Code: "validation_failed", Message: "Unknown plan", Fields: map[string]string{"plan_id": "invalid"}}
	}
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return httpx.ErrConflict
	}
	_ = history.Record(c, m.d.DB, history.Entry{OrgID: o.ID, Entity: "orgs", EntityID: o.ID, Op: "update", By: httpx.UserID(c),
		Diff: map[string]any{"status": in.Status, "plan_id": in.PlanID, "plan_expires_at": in.PlanExpiresAt, "approval_enabled": in.ApprovalEnabled}})
	audit.Log(c, m.d.DB, m.d.Log, httpx.UserID(c), audit.OrgUpdated, m.d.IPHash(c), map[string]any{"org_id": o.ID})
	return m.get(c)
}

func (m *adminModule) owners(c fiber.Ctx) error {
	o, err := m.load(c)
	if err != nil {
		return err
	}
	rows, err := m.d.DB.Query(c, `SELECT u.id, u.username, u.name, u.must_change_password, m.active
		FROM memberships m JOIN roles r ON r.id=m.role_id JOIN users u ON u.id=m.user_id
		WHERE m.org_id=$1 AND r.is_owner AND m.deleted_at IS NULL ORDER BY m.created_at`, o.ID)
	if err != nil {
		return err
	}
	type owner struct {
		ID                 uuid.UUID `json:"id"`
		Username           string    `json:"username"`
		Name               string    `json:"name"`
		MustChangePassword bool      `json:"must_change_password"`
		Active             bool      `json:"active"`
	}
	list, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (owner, error) {
		var x owner
		return x, r.Scan(&x.ID, &x.Username, &x.Name, &x.MustChangePassword, &x.Active)
	})
	if err != nil {
		return err
	}
	return c.JSON(fiber.Map{"items": list})
}

// resetOwnerPassword: support staff can unlock an owner who forgot their password. Members are reset by their owner.
func (m *adminModule) resetOwnerPassword(c fiber.Ctx) error {
	o, err := m.load(c)
	if err != nil {
		return err
	}
	uid, err := uuid.Parse(c.Params("uid"))
	if err != nil {
		return httpx.ErrNotFound
	}
	var isOwner bool
	err = m.d.DB.QueryRow(c, `SELECT r.is_owner FROM memberships m JOIN roles r ON r.id=m.role_id
		WHERE m.org_id=$1 AND m.user_id=$2 AND m.deleted_at IS NULL`, o.ID, uid).Scan(&isOwner)
	if errors.Is(err, pgx.ErrNoRows) || (err == nil && !isOwner) {
		return httpx.ErrNotFound
	}
	if err != nil {
		return err
	}
	pw, err := resetPassword(c, m.d.DB, uid)
	if err != nil {
		return err
	}
	audit.Log(c, m.d.DB, m.d.Log, httpx.UserID(c), audit.TempPasswordIssued, m.d.IPHash(c), map[string]any{"target": uid})
	c.Set(fiber.HeaderCacheControl, "no-store")
	return c.JSON(fiber.Map{"temporary_password": pw})
}
