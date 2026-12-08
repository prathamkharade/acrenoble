// Package catalog is the shared catalogue (RULES.md §9): crops, varieties, inputs,
// machines, pests… Farmers search approved items plus their own org's private
// ones and may add new items, which are usable at once by their org and queued
// "pending" for platform catalogue editors to approve, reject or merge.
// Per-org data (price, supplier) never lives here.
package catalog

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"app/internal/platform/audit"
	"app/internal/platform/db"
	"app/internal/platform/history"
	"app/internal/platform/httpx"
	"app/internal/platform/kit"
	"app/internal/platform/listquery"
	"app/internal/platform/perm"
	"app/internal/platform/refs"
)

func init() {
	// Varieties/rootstocks point at their crop; a crop merge re-points them.
	refs.Declare(refs.Catalog, refs.Column{Table: "catalog_items", Column: "parent_id"})
}

type Item struct {
	ID           uuid.UUID      `json:"id"`
	Kind         string         `json:"kind"`
	Name         string         `json:"name"`
	Brand        string         `json:"brand"`
	Manufacturer string         `json:"manufacturer"`
	ParentID     *uuid.UUID     `json:"parent_id"`
	Attrs        map[string]any `json:"attrs"`
	RegStatus    string         `json:"reg_status"`
	Status       string         `json:"status"`
	OriginOrgID  *uuid.UUID     `json:"origin_org_id"`
	MergedInto   *uuid.UUID     `json:"merged_into"`
	ReviewNote   string         `json:"review_note"`
	Version      int            `json:"version"`
	CreatedAt    time.Time      `json:"created_at"`
	UpdatedAt    time.Time      `json:"updated_at"`
}

const cols = `c.id, c.kind, c.name, c.brand, c.manufacturer, c.parent_id, c.attrs, c.reg_status, c.status,
	c.origin_org_id, c.merged_into, c.review_note, c.version, c.created_at, c.updated_at`

func scan(r pgx.Row) (Item, error) {
	var x Item
	err := r.Scan(&x.ID, &x.Kind, &x.Name, &x.Brand, &x.Manufacturer, &x.ParentID, &x.Attrs, &x.RegStatus, &x.Status,
		&x.OriginOrgID, &x.MergedInto, &x.ReviewNote, &x.Version, &x.CreatedAt, &x.UpdatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return x, httpx.ErrNotFound
	}
	return x, err
}

func collect(rows pgx.Rows, err error) ([]Item, error) {
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (Item, error) { return scan(r) })
}

var listSpec = listquery.Spec{
	Filters: map[string]listquery.Field{
		"kind":          {Column: "c.kind", Type: listquery.Text},
		"status":        {Column: "c.status", Type: listquery.Text},
		"reg_status":    {Column: "c.reg_status", Type: listquery.Text},
		"parent_id":     {Column: "c.parent_id", Type: listquery.UUID},
		"origin_org_id": {Column: "c.origin_org_id", Type: listquery.UUID},
	},
	Sorts: map[string]listquery.Field{
		"created_at": {Column: "c.created_at", Type: listquery.Time},
		"name":       {Column: "c.name", Type: listquery.Text},
	},
	DefaultSort:  "name",
	SearchColumn: "c.search",
	FuzzyColumn:  "c.name",
	IDColumn:     "c.id",
}

func page(c fiber.Ctx, q listquery.Query, items []Item) error {
	return c.JSON(listquery.MakePage(q, items, func(x Item) (any, string) {
		if q.SortColumn() == "c.name" {
			return x.Name, x.ID.String()
		}
		return x.CreatedAt, x.ID.String()
	}))
}

type input struct {
	Kind         *string        `json:"kind"`
	Name         *string        `json:"name" validate:"omitempty,min=1,max=160"`
	Brand        *string        `json:"brand" validate:"omitempty,max=120"`
	Manufacturer *string        `json:"manufacturer" validate:"omitempty,max=120"`
	ParentID     *uuid.UUID     `json:"parent_id"`
	Attrs        map[string]any `json:"attrs"`
	RegStatus    *string        `json:"reg_status" validate:"omitempty,oneof=registered restricted banned unknown"`
	Submit       *bool          `json:"submit"` // org create: false keeps the item private (not queued)
	Version      int            `json:"version"`
}

func trim(p *string) {
	if p != nil {
		*p = strings.TrimSpace(*p)
	}
}

// check validates kind, attrs and parent. visibleTo limits the parent to items the org can see (nil = admin).
func check(ctx context.Context, q db.Querier, kind string, in *input, visibleTo *uuid.UUID) error {
	fields := map[string]string{}
	if in.Attrs != nil {
		for k, v := range validateAttrs(kind, in.Attrs) {
			fields[k] = v
		}
	}
	if _, ok := Schemas[kind]; !ok {
		fields["kind"] = "oneof"
	}
	if in.ParentID != nil {
		var ok bool
		if err := q.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM catalog_items WHERE id=$1 AND kind=$3
			AND (status='approved' OR ($2::uuid IS NOT NULL AND origin_org_id=$2 AND status IN ('private','pending'))
			     OR $2::uuid IS NULL AND status<>'merged'))`, *in.ParentID, visibleTo, parentKind(kind)).Scan(&ok); err != nil {
			return err
		}
		if !ok {
			fields["parent_id"] = "invalid"
		}
	} else if needsParent(kind) && in.Kind != nil {
		fields["parent_id"] = "required"
	}
	if len(fields) > 0 {
		return &httpx.APIError{Status: 422, Code: "validation_failed", Message: "Check the highlighted fields", Fields: fields}
	}
	return nil
}

// ============================================================ org (farmer) side

type orgModule struct{ d *kit.Deps }

// Register mounts /v1/catalog. The group must already run Auth + perm.Load.
func Register(r fiber.Router, d *kit.Deps) {
	m := &orgModule{d}
	r.Get("/kinds", m.kinds)
	r.Get("/", perm.Require("catalog.view"), m.list)
	r.Post("/", perm.Require("catalog.create"), m.create)
	r.Get("/:id", perm.Require("catalog.view"), m.get)
	r.Post("/:id/submit", perm.Require("catalog.create"), m.submit)
}

func (m *orgModule) kinds(c fiber.Ctx) error {
	out := map[string][]string{}
	for k, s := range Schemas {
		keys := make([]string, 0, len(s))
		for a := range s {
			keys = append(keys, a)
		}
		out[k] = keys
	}
	return c.JSON(fiber.Map{"kinds": Kinds(), "attrs": out})
}

// hideOrigin keeps other orgs' ids out of farmer responses.
func hideOrigin(org uuid.UUID, x *Item) {
	if x.OriginOrgID != nil && *x.OriginOrgID != org {
		x.OriginOrgID = nil
	}
	if x.OriginOrgID == nil || *x.OriginOrgID != org {
		x.ReviewNote = ""
	}
}

// list is the typeahead: approved items plus this org's private/pending ones. Banned products are not offered.
func (m *orgModule) list(c fiber.Ctx) error {
	q, err := listquery.Parse(c.Query, listSpec)
	if err != nil {
		return httpx.Err(400, "invalid_query", err.Error())
	}
	org := httpx.OrgID(c)
	sql, args := q.SQL("SELECT "+cols+" FROM catalog_items c",
		`(c.status='approved' OR (c.origin_org_id=$1 AND c.status IN ('private','pending'))) AND c.reg_status<>'banned'`, org)
	items, err := collect(m.d.DB.Query(c, sql, args...))
	if err != nil {
		return err
	}
	for i := range items {
		hideOrigin(org, &items[i])
	}
	return page(c, q, items)
}

// load returns an item the org may see (approved, merged, or its own); others answer 404.
func (m *orgModule) load(c fiber.Ctx) (Item, error) {
	id, err := uuid.Parse(c.Params("id"))
	if err != nil {
		return Item{}, httpx.ErrNotFound
	}
	org := httpx.OrgID(c)
	x, err := scan(m.d.DB.QueryRow(c, `SELECT `+cols+` FROM catalog_items c WHERE c.id=$1
		AND (c.status IN ('approved','merged') OR c.origin_org_id=$2)`, id, org))
	if err == nil {
		hideOrigin(org, &x)
	}
	return x, err
}

func (m *orgModule) get(c fiber.Ctx) error {
	x, err := m.load(c)
	if err != nil {
		return err
	}
	return c.JSON(x)
}

func (m *orgModule) create(c fiber.Ctx) error {
	var in input
	if err := httpx.Bind(c, &in); err != nil {
		return err
	}
	trim(in.Name)
	trim(in.Brand)
	trim(in.Manufacturer)
	if in.Kind == nil || in.Name == nil || *in.Name == "" {
		return &httpx.APIError{Status: 422, Code: "validation_failed", Message: "Kind and name are required",
			Fields: map[string]string{"kind": "required", "name": "required"}}
	}
	org, by := httpx.OrgID(c), httpx.UserID(c)
	if err := check(c, m.d.DB, *in.Kind, &in, &org); err != nil {
		return err
	}
	status := "pending"
	if in.Submit != nil && !*in.Submit {
		status = "private"
	}
	if in.Attrs == nil {
		in.Attrs = map[string]any{}
	}
	tx, err := m.d.DB.Begin(c)
	if err != nil {
		return err
	}
	defer tx.Rollback(c) //nolint:errcheck
	// Farmers cannot set registration status: a farmer-added product is "unknown" until reviewed.
	x, err := scan(tx.QueryRow(c, `INSERT INTO catalog_items AS c (kind, name, brand, manufacturer, parent_id, attrs, status,
			origin_org_id, created_by, updated_by)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$9) RETURNING `+cols,
		*in.Kind, *in.Name, deref(in.Brand), deref(in.Manufacturer), in.ParentID, in.Attrs, status, org, by))
	if err != nil {
		return err
	}
	if err := history.Record(c, tx, history.Entry{OrgID: org, Entity: "catalog_items", EntityID: x.ID, Op: "create", By: by,
		Diff: map[string]any{"kind": x.Kind, "name": x.Name, "status": status}}); err != nil {
		return err
	}
	if err := tx.Commit(c); err != nil {
		return err
	}
	return c.Status(201).JSON(x)
}

func (m *orgModule) submit(c fiber.Ctx) error {
	x, err := m.load(c)
	if err != nil {
		return err
	}
	org := httpx.OrgID(c)
	if x.OriginOrgID == nil || *x.OriginOrgID != org {
		return httpx.ErrNotFound
	}
	if x.Status != "private" {
		return httpx.Err(409, "invalid_state", "Only private items can be submitted for review")
	}
	if _, err := m.d.DB.Exec(c, `UPDATE catalog_items SET status='pending', version=version+1, updated_by=$2 WHERE id=$1`,
		x.ID, httpx.UserID(c)); err != nil {
		return err
	}
	_ = history.Record(c, m.d.DB, history.Entry{OrgID: org, Entity: "catalog_items", EntityID: x.ID, Op: "update",
		By: httpx.UserID(c), Diff: map[string]any{"status": "pending"}})
	return m.get(c)
}

// ============================================================ admin side

type adminModule struct{ d *kit.Deps }

// RegisterAdmin mounts /v1/admin/catalog for super_admin and catalog_editor.
func RegisterAdmin(r fiber.Router, d *kit.Deps) {
	m := &adminModule{d}
	g := r.Group("/catalog", httpx.RequireRole("super_admin", "catalog_editor"))
	g.Get("/", m.list)
	g.Post("/", m.create)
	g.Get("/:id", m.get)
	g.Patch("/:id", m.update)
	g.Post("/:id/approve", m.approve)
	g.Post("/:id/reject", m.reject)
	g.Post("/:id/merge", m.merge)
}

func (m *adminModule) list(c fiber.Ctx) error {
	q, err := listquery.Parse(c.Query, listSpec)
	if err != nil {
		return httpx.Err(400, "invalid_query", err.Error())
	}
	sql, args := q.SQL("SELECT "+cols+" FROM catalog_items c", "true")
	items, err := collect(m.d.DB.Query(c, sql, args...))
	if err != nil {
		return err
	}
	return page(c, q, items)
}

func (m *adminModule) load(ctx context.Context, q db.Querier, raw string) (Item, error) {
	id, err := uuid.Parse(raw)
	if err != nil {
		return Item{}, httpx.ErrNotFound
	}
	return scan(q.QueryRow(ctx, `SELECT `+cols+` FROM catalog_items c WHERE c.id=$1`, id))
}

func (m *adminModule) get(c fiber.Ctx) error {
	x, err := m.load(c, m.d.DB, c.Params("id"))
	if err != nil {
		return err
	}
	return c.JSON(x)
}

func (m *adminModule) create(c fiber.Ctx) error {
	var in input
	if err := httpx.Bind(c, &in); err != nil {
		return err
	}
	trim(in.Name)
	if in.Kind == nil || in.Name == nil || *in.Name == "" {
		return &httpx.APIError{Status: 422, Code: "validation_failed", Message: "Kind and name are required",
			Fields: map[string]string{"kind": "required", "name": "required"}}
	}
	if err := check(c, m.d.DB, *in.Kind, &in, nil); err != nil {
		return err
	}
	if in.Attrs == nil {
		in.Attrs = map[string]any{}
	}
	by := httpx.UserID(c)
	x, err := scan(m.d.DB.QueryRow(c, `INSERT INTO catalog_items AS c (kind, name, brand, manufacturer, parent_id, attrs, reg_status,
			status, reviewed_by, reviewed_at, created_by, updated_by)
		VALUES ($1,$2,$3,$4,$5,$6,coalesce($7,'unknown'),'approved',$8,now(),$8,$8) RETURNING `+cols,
		*in.Kind, *in.Name, deref(in.Brand), deref(in.Manufacturer), in.ParentID, in.Attrs, in.RegStatus, by))
	if err != nil {
		return err
	}
	_ = history.Record(c, m.d.DB, history.Entry{Entity: "catalog_items", EntityID: x.ID, Op: "create", By: by,
		Diff: map[string]any{"kind": x.Kind, "name": x.Name}})
	return c.Status(201).JSON(x)
}

func (m *adminModule) update(c fiber.Ctx) error {
	var in input
	if err := httpx.Bind(c, &in); err != nil {
		return err
	}
	if in.Version == 0 {
		return &httpx.APIError{Status: 422, Code: "validation_failed", Message: "version is required", Fields: map[string]string{"version": "required"}}
	}
	trim(in.Name)
	x, err := m.load(c, m.d.DB, c.Params("id"))
	if err != nil {
		return err
	}
	if x.Status == "merged" {
		return httpx.Err(409, "invalid_state", "A merged item cannot be edited")
	}
	in.Kind = nil // kind is fixed after creation
	if err := check(c, m.d.DB, x.Kind, &in, nil); err != nil {
		return err
	}
	if in.ParentID != nil && *in.ParentID == x.ID {
		return &httpx.APIError{Status: 422, Code: "validation_failed", Message: "An item cannot be its own parent", Fields: map[string]string{"parent_id": "invalid"}}
	}
	by := httpx.UserID(c)
	y, err := scan(m.d.DB.QueryRow(c, `UPDATE catalog_items c SET name=coalesce($3,name), brand=coalesce($4,brand),
			manufacturer=coalesce($5,manufacturer), parent_id=coalesce($6,parent_id), attrs=coalesce($7,attrs),
			reg_status=coalesce($8,reg_status), version=version+1, updated_by=$9
		WHERE id=$1 AND version=$2 RETURNING `+cols,
		x.ID, in.Version, in.Name, in.Brand, in.Manufacturer, in.ParentID, in.Attrs, in.RegStatus, by))
	if errors.Is(err, httpx.ErrNotFound) {
		return httpx.ErrConflict
	}
	if err != nil {
		return err
	}
	_ = history.Record(c, m.d.DB, history.Entry{OrgID: orgOf(x), Entity: "catalog_items", EntityID: x.ID, Op: "update", By: by,
		Diff: map[string]any{"name": in.Name, "attrs": in.Attrs, "reg_status": in.RegStatus}})
	return c.JSON(y)
}

func orgOf(x Item) uuid.UUID {
	if x.OriginOrgID == nil {
		return uuid.Nil
	}
	return *x.OriginOrgID
}

// review moves a private/pending item to approved or rejected.
func (m *adminModule) review(c fiber.Ctx, to string) error {
	var in struct {
		Note string `json:"note" validate:"max=500"`
	}
	if len(c.Body()) > 0 {
		if err := httpx.Bind(c, &in); err != nil {
			return err
		}
	}
	x, err := m.load(c, m.d.DB, c.Params("id"))
	if err != nil {
		return err
	}
	if x.Status != "pending" && x.Status != "private" && !(to == "approved" && x.Status == "rejected") {
		return httpx.Err(409, "invalid_state", "Only pending items can be reviewed")
	}
	by := httpx.UserID(c)
	tx, err := m.d.DB.Begin(c)
	if err != nil {
		return err
	}
	defer tx.Rollback(c) //nolint:errcheck
	y, err := scan(tx.QueryRow(c, `UPDATE catalog_items c SET status=$2, review_note=$3, reviewed_by=$4, reviewed_at=now(),
		version=version+1, updated_by=$4 WHERE id=$1 RETURNING `+cols, x.ID, to, in.Note, by))
	if err != nil {
		return err
	}
	if err := history.Record(c, tx, history.Entry{OrgID: orgOf(x), Entity: "catalog_items", EntityID: x.ID, Op: "update", By: by,
		Diff: map[string]any{"status": to}}); err != nil {
		return err
	}
	audit.Log(c, tx, m.d.Log, by, audit.CatalogReviewed, m.d.IPHash(c), map[string]any{"item": x.ID, "status": to})
	if err := tx.Commit(c); err != nil {
		return err
	}
	return c.JSON(y)
}

func (m *adminModule) approve(c fiber.Ctx) error { return m.review(c, "approved") }
func (m *adminModule) reject(c fiber.Ctx) error  { return m.review(c, "rejected") }

// merge folds a duplicate into an approved item of the same kind and re-points references in a job.
func (m *adminModule) merge(c fiber.Ctx) error {
	var in struct {
		Into uuid.UUID `json:"into" validate:"required"`
	}
	if err := httpx.Bind(c, &in); err != nil {
		return err
	}
	by := httpx.UserID(c)
	tx, err := m.d.DB.Begin(c)
	if err != nil {
		return err
	}
	defer tx.Rollback(c) //nolint:errcheck
	src, err := m.load(c, tx, c.Params("id"))
	if err != nil {
		return err
	}
	dst, err := m.load(c, tx, in.Into.String())
	if errors.Is(err, httpx.ErrNotFound) {
		return &httpx.APIError{Status: 422, Code: "validation_failed", Message: "Target item not found", Fields: map[string]string{"into": "invalid"}}
	}
	if err != nil {
		return err
	}
	switch {
	case src.ID == dst.ID:
		return &httpx.APIError{Status: 422, Code: "validation_failed", Message: "Choose a different item", Fields: map[string]string{"into": "same"}}
	case src.Status == "merged":
		return httpx.Err(409, "invalid_state", "This item is already merged")
	case dst.Status != "approved":
		return &httpx.APIError{Status: 422, Code: "merge_target_not_approved", Message: "Merge into an approved item", Fields: map[string]string{"into": "status"}}
	case src.Kind != dst.Kind:
		return &httpx.APIError{Status: 422, Code: "merge_kind_mismatch", Message: "Both items must be of the same kind", Fields: map[string]string{"into": "kind"}}
	}
	if _, err := tx.Exec(c, `UPDATE catalog_items SET status='merged', merged_into=$2, reviewed_by=$3, reviewed_at=now(),
		version=version+1, updated_by=$3 WHERE id=$1`, src.ID, dst.ID, by); err != nil {
		return err
	}
	// flatten chains: anything merged into src now points at dst
	if _, err := tx.Exec(c, `UPDATE catalog_items SET merged_into=$2 WHERE merged_into=$1`, src.ID, dst.ID); err != nil {
		return err
	}
	if err := refs.Enqueue(c, tx, refs.Catalog, src.ID, dst.ID); err != nil {
		return err
	}
	if err := history.Record(c, tx, history.Entry{OrgID: orgOf(src), Entity: "catalog_items", EntityID: src.ID, Op: "merge", By: by,
		Diff: map[string]any{"merged_into": dst.ID}}); err != nil {
		return err
	}
	audit.Log(c, tx, m.d.Log, by, audit.CatalogMerged, m.d.IPHash(c), map[string]any{"from": src.ID, "into": dst.ID})
	if err := tx.Commit(c); err != nil {
		return err
	}
	y, err := m.load(c, m.d.DB, src.ID.String())
	if err != nil {
		return err
	}
	return c.JSON(y)
}

func deref(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}
