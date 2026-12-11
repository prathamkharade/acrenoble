// Package approvals is the approval engine (RULES.md §2). A module asks Request() inside
// its write transaction; when the org has approvals on, the requester is not an owner and
// an enabled rule of that kind matches the amount, an `approvals` row is opened and the
// module keeps the record pending (its money/stock effect is not posted). A decision calls
// the module's Applier in the same transaction, so the effect and the decision commit
// together. Every decision is written to record_history.
package approvals

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"sync"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"app/internal/platform/db"
	"app/internal/platform/history"
	"app/internal/platform/httpx"
	"app/internal/platform/kit"
	"app/internal/platform/listquery"
	"app/internal/platform/perm"
)

// Kinds an approval rule can cover.
var Kinds = []string{"purchase", "asset_purchase", "payment", "expense", "worker_advance", "chemical_application", "sale_discount", "journal"}

// Applier posts (approved) or releases (rejected) the effect of a decided request.
type Applier func(ctx context.Context, tx pgx.Tx, org, entityID, by uuid.UUID, approved bool) error

var (
	mu       sync.RWMutex
	appliers = map[string]Applier{}
)

// OnDecision registers the applier for an entity type (call from a module's Register).
func OnDecision(entityType string, fn Applier) {
	mu.Lock()
	defer mu.Unlock()
	appliers[entityType] = fn
}

// Req describes the record that may need approval.
type Req struct {
	Kind       string
	EntityType string
	EntityID   uuid.UUID
	Amount     float64
	Summary    string
}

// Request opens an approval when one is needed and reports whether the record must wait.
// Any earlier pending request for the same record is cancelled first (edits re-request).
func Request(ctx context.Context, tx db.Querier, a *perm.Access, r Req) (bool, error) {
	var enabled bool
	if err := tx.QueryRow(ctx, `SELECT approval_enabled FROM orgs WHERE id=$1`, a.OrgID).Scan(&enabled); err != nil {
		return false, err
	}
	if !enabled || a.IsOwner { // owners auto-approve their own
		return false, nil
	}
	var ruleID uuid.UUID
	var role, user *uuid.UUID
	err := tx.QueryRow(ctx, `SELECT id, approver_role_id, approver_user_id FROM approval_rules
		WHERE org_id=$1 AND kind=$2 AND enabled AND deleted_at IS NULL AND min_amount <= $3
		ORDER BY min_amount DESC LIMIT 1`, a.OrgID, r.Kind, r.Amount).Scan(&ruleID, &role, &user)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if _, err := tx.Exec(ctx, `UPDATE approvals SET status='cancelled', decided_at=now() WHERE entity_type=$1 AND entity_id=$2 AND status='pending'`,
		r.EntityType, r.EntityID); err != nil {
		return false, err
	}
	_, err = tx.Exec(ctx, `INSERT INTO approvals(org_id, kind, entity_type, entity_id, rule_id, amount, summary, requested_by, approver_role_id, approver_user_id)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10)`, a.OrgID, r.Kind, r.EntityType, r.EntityID, ruleID, r.Amount, r.Summary, a.UserID, role, user)
	return err == nil, err
}

// Cancel withdraws a pending request (record cancelled or deleted).
func Cancel(ctx context.Context, tx db.Querier, entityType string, id uuid.UUID) error {
	_, err := tx.Exec(ctx, `UPDATE approvals SET status='cancelled', decided_at=now() WHERE entity_type=$1 AND entity_id=$2 AND status='pending'`, entityType, id)
	return err
}

type Module struct{ d *kit.Deps }

// Register mounts /approvals and /approval-rules. group must run Auth + perm.Load + Idempotency.
func Register(group func(prefix string) fiber.Router, d *kit.Deps) {
	m := &Module{d}
	r := group("/approvals")
	r.Get("/", perm.Require("approvals.view"), m.list)
	r.Post("/:id/decide", perm.Require("approvals.approve"), m.decide)
	rr := group("/approval-rules")
	rr.Get("/", perm.Require("approvals.view"), m.listRules)
	rr.Post("/", perm.Require("settings.edit"), m.createRule)
	rr.Patch("/:id", perm.Require("settings.edit"), m.updateRule)
	rr.Delete("/:id", perm.Require("settings.edit"), m.deleteRule)
}

type item struct {
	ID          uuid.UUID  `json:"id"`
	Kind        string     `json:"kind"`
	EntityType  string     `json:"entity_type"`
	EntityID    uuid.UUID  `json:"entity_id"`
	Amount      *float64   `json:"amount"`
	Summary     string     `json:"summary"`
	RequestedBy uuid.UUID  `json:"requested_by"`
	Requester   string     `json:"requester_name"`
	Status      string     `json:"status"`
	DecidedBy   *uuid.UUID `json:"decided_by"`
	DecidedAt   *time.Time `json:"decided_at"`
	Comment     string     `json:"comment"`
	CreatedAt   time.Time  `json:"created_at"`
	CanDecide   bool       `json:"can_decide"`
	role, user  *uuid.UUID
	reportsTo   *uuid.UUID
}

const itemSel = `SELECT t.id, t.kind, t.entity_type, t.entity_id, t.amount, t.summary, t.requested_by, u.name, t.status, t.decided_by,
	t.decided_at, t.comment, t.created_at, t.approver_role_id, t.approver_user_id, ms.reports_to
	FROM approvals t JOIN users u ON u.id=t.requested_by
	LEFT JOIN memberships ms ON ms.user_id=t.requested_by AND ms.org_id=t.org_id`

func scanItem(r pgx.Row, x *item) error {
	return r.Scan(&x.ID, &x.Kind, &x.EntityType, &x.EntityID, &x.Amount, &x.Summary, &x.RequestedBy, &x.Requester, &x.Status,
		&x.DecidedBy, &x.DecidedAt, &x.Comment, &x.CreatedAt, &x.role, &x.user, &x.reportsTo)
}

// canDecide: owners always; never your own request; else the rule's user, the rule's role,
// or (no approver named) the requester's reports_to — anyone with approvals.approve when
// the requester reports to nobody.
func canDecide(a *perm.Access, x *item) bool {
	if x.Status != "pending" || !a.Can("approvals.approve") {
		return false
	}
	if a.IsOwner {
		return true
	}
	if x.RequestedBy == a.UserID {
		return false
	}
	switch {
	case x.user != nil:
		return *x.user == a.UserID
	case x.role != nil:
		return *x.role == a.RoleID
	case x.reportsTo != nil:
		return *x.reportsTo == a.UserID
	}
	return true
}

var listSpec = listquery.Spec{
	Filters: map[string]listquery.Field{"status": {Column: "t.status", Type: listquery.Text}, "kind": {Column: "t.kind", Type: listquery.Text},
		"requested_by": {Column: "t.requested_by", Type: listquery.UUID}, "entity_id": {Column: "t.entity_id", Type: listquery.UUID}},
	Sorts:       map[string]listquery.Field{"created_at": {Column: "t.created_at", Type: listquery.Time}},
	DefaultSort: "-created_at", IDColumn: "t.id",
}

func (m *Module) list(c fiber.Ctx) error {
	q, err := listquery.Parse(c.Query, listSpec)
	if err != nil {
		return httpx.Err(400, "invalid_query", err.Error())
	}
	a := perm.FromCtx(c)
	sql, args := q.SQL(itemSel, "t.org_id = $1", httpx.OrgID(c))
	rows, err := m.d.DB.Query(c, sql, args...)
	if err != nil {
		return err
	}
	defer rows.Close()
	var items []item
	for rows.Next() {
		var x item
		if err := scanItem(rows, &x); err != nil {
			return err
		}
		x.CanDecide = canDecide(a, &x)
		if !a.SeeMoney {
			x.Amount = nil
		}
		items = append(items, x)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	if c.Query("mine") == "true" { // inbox: only what I can decide
		out := items[:0]
		for _, x := range items {
			if x.CanDecide {
				out = append(out, x)
			}
		}
		items = out
	}
	p := listquery.MakePage(q, items, func(x item) (any, string) { return x.CreatedAt, x.ID.String() })
	if p.Items == nil {
		p.Items = []item{}
	}
	return c.JSON(p)
}

func (m *Module) decide(c fiber.Ctx) error {
	id, err := uuid.Parse(c.Params("id"))
	if err != nil {
		return httpx.ErrNotFound
	}
	var in struct {
		Decision string `json:"decision"`
		Comment  string `json:"comment"`
	}
	if err := c.Bind().Body(&in); err != nil || (in.Decision != "approve" && in.Decision != "reject") || len(in.Comment) > 1000 {
		return httpx.Err(422, "validation_failed", "decision must be approve or reject")
	}
	a := perm.FromCtx(c)
	org := httpx.OrgID(c)
	tx, err := m.d.DB.Begin(c)
	if err != nil {
		return err
	}
	defer tx.Rollback(c)
	var x item
	err = scanItem(tx.QueryRow(c, itemSel+` WHERE t.id=$1 AND t.org_id=$2 FOR UPDATE OF t`, id, org), &x)
	if errors.Is(err, pgx.ErrNoRows) {
		return httpx.ErrNotFound
	}
	if err != nil {
		return err
	}
	if x.Status != "pending" {
		return httpx.Err(409, "already_decided", "This request was already decided")
	}
	if !canDecide(a, &x) {
		return httpx.Err(403, "not_your_approval", "This request is waiting for someone else")
	}
	status := map[string]string{"approve": "approved", "reject": "rejected"}[in.Decision]
	if _, err := tx.Exec(c, `UPDATE approvals SET status=$2, decided_by=$3, decided_at=now(), comment=$4 WHERE id=$1`, id, status, a.UserID, in.Comment); err != nil {
		return err
	}
	mu.RLock()
	fn := appliers[x.EntityType]
	mu.RUnlock()
	if fn != nil {
		if err := fn(c, tx, org, x.EntityID, a.UserID, status == "approved"); err != nil {
			return err
		}
	}
	if err := history.Record(c, tx, history.Entry{OrgID: org, Entity: "approvals", EntityID: id, Op: "update", By: a.UserID,
		Diff: map[string]any{"status": status, "entity_type": x.EntityType, "entity_id": x.EntityID}}); err != nil {
		return err
	}
	if err := tx.Commit(c); err != nil {
		return err
	}
	x.Status, x.DecidedBy, x.Comment, x.CanDecide = status, &a.UserID, in.Comment, false
	now := time.Now()
	x.DecidedAt = &now
	return c.JSON(x)
}

// ---- rules ------------------------------------------------------------------

type rule struct {
	ID             uuid.UUID  `json:"id"`
	Kind           string     `json:"kind"`
	MinAmount      float64    `json:"min_amount"`
	ApproverRoleID *uuid.UUID `json:"approver_role_id"`
	ApproverUserID *uuid.UUID `json:"approver_user_id"`
	Enabled        bool       `json:"enabled"`
	Version        int        `json:"version"`
}

const ruleSel = `SELECT id, kind, min_amount, approver_role_id, approver_user_id, enabled, version FROM approval_rules`

func (m *Module) listRules(c fiber.Ctx) error {
	rows, err := m.d.DB.Query(c, ruleSel+` WHERE org_id=$1 AND deleted_at IS NULL ORDER BY kind, min_amount`, httpx.OrgID(c))
	if err != nil {
		return err
	}
	list, err := pgx.CollectRows(rows, pgx.RowToStructByPos[rule])
	if err != nil {
		return err
	}
	if list == nil {
		list = []rule{}
	}
	return c.JSON(fiber.Map{"items": list})
}

type ruleIn struct {
	Kind           *string          `json:"kind"`
	MinAmount      *float64         `json:"min_amount"`
	ApproverRoleID *json.RawMessage `json:"approver_role_id"`
	ApproverUserID *json.RawMessage `json:"approver_user_id"`
	Enabled        *bool            `json:"enabled"`
	Version        int              `json:"version"`
}

// approver decodes an optional id (absent = keep, null = clear) and checks it is in the org.
func (m *Module) approver(c fiber.Ctx, raw *json.RawMessage, table string, fields map[string]string, key string) (set bool, id *uuid.UUID, err error) {
	if raw == nil {
		return false, nil, nil
	}
	if string(*raw) == "null" {
		return true, nil, nil
	}
	var u uuid.UUID
	if json.Unmarshal(*raw, &u) != nil {
		fields[key] = "invalid"
		return false, nil, nil
	}
	var ok bool
	q := `SELECT EXISTS(SELECT 1 FROM roles WHERE id=$1 AND org_id=$2 AND deleted_at IS NULL)`
	if table == "users" {
		q = `SELECT EXISTS(SELECT 1 FROM memberships WHERE user_id=$1 AND org_id=$2 AND active AND deleted_at IS NULL)`
	}
	if err := m.d.DB.QueryRow(c, q, u, httpx.OrgID(c)).Scan(&ok); err != nil {
		return false, nil, err
	}
	if !ok {
		fields[key] = "invalid"
	}
	return true, &u, nil
}

func (m *Module) saveRule(c fiber.Ctx, id *uuid.UUID) error {
	var in ruleIn
	if err := c.Bind().Body(&in); err != nil {
		return httpx.Err(400, "bad_request", "Malformed request body")
	}
	fields := map[string]string{}
	if in.Kind != nil && !slices.Contains(Kinds, *in.Kind) {
		fields["kind"] = "invalid"
	}
	if id == nil && in.Kind == nil {
		fields["kind"] = "required"
	}
	if in.MinAmount != nil && (*in.MinAmount < 0 || *in.MinAmount > 1e12) {
		fields["min_amount"] = "invalid"
	}
	setRole, role, err := m.approver(c, in.ApproverRoleID, "roles", fields, "approver_role_id")
	if err != nil {
		return err
	}
	setUser, user, err := m.approver(c, in.ApproverUserID, "users", fields, "approver_user_id")
	if err != nil {
		return err
	}
	if len(fields) > 0 {
		return &httpx.APIError{Status: 422, Code: "validation_failed", Message: "Check the highlighted fields", Fields: fields}
	}
	org, by := httpx.OrgID(c), httpx.UserID(c)
	tx, err := m.d.DB.Begin(c)
	if err != nil {
		return err
	}
	defer tx.Rollback(c)
	var r rule
	if id == nil {
		err = tx.QueryRow(c, `INSERT INTO approval_rules(org_id, kind, min_amount, approver_role_id, approver_user_id, enabled, created_by, updated_by)
			VALUES ($1,$2,coalesce($3,0),$4,$5,coalesce($6,true),$7,$7) RETURNING id`, org, *in.Kind, in.MinAmount, role, user, in.Enabled, by).Scan(&r.ID)
	} else {
		r.ID = *id
		var tag interface{ RowsAffected() int64 }
		tag, err = tx.Exec(c, `UPDATE approval_rules SET kind=coalesce($3,kind), min_amount=coalesce($4,min_amount),
			approver_role_id=CASE WHEN $5 THEN $6 ELSE approver_role_id END, approver_user_id=CASE WHEN $7 THEN $8 ELSE approver_user_id END,
			enabled=coalesce($9,enabled), version=version+1, updated_by=$10
			WHERE id=$1 AND org_id=$2 AND deleted_at IS NULL AND version=$11`,
			*id, org, in.Kind, in.MinAmount, setRole, role, setUser, user, in.Enabled, by, in.Version)
		if err == nil && tag.RowsAffected() == 0 {
			var exists bool
			if err := tx.QueryRow(c, `SELECT EXISTS(SELECT 1 FROM approval_rules WHERE id=$1 AND org_id=$2 AND deleted_at IS NULL)`, *id, org).Scan(&exists); err != nil {
				return err
			}
			if !exists {
				return httpx.ErrNotFound
			}
			return httpx.ErrConflict
		}
	}
	if err != nil {
		return err
	}
	op := map[bool]string{true: "create", false: "update"}[id == nil]
	if err := history.Record(c, tx, history.Entry{OrgID: org, Entity: "approval_rules", EntityID: r.ID, Op: op, By: by,
		Diff: map[string]any{"kind": in.Kind, "min_amount": in.MinAmount, "approver_role_id": role, "approver_user_id": user, "enabled": in.Enabled}}); err != nil {
		return err
	}
	row, err := tx.Query(c, ruleSel+` WHERE id=$1`, r.ID)
	if err != nil {
		return err
	}
	r, err = pgx.CollectExactlyOneRow(row, pgx.RowToStructByPos[rule])
	if err != nil {
		return err
	}
	if err := tx.Commit(c); err != nil {
		return err
	}
	return c.Status(map[bool]int{true: 201, false: 200}[id == nil]).JSON(r)
}

func (m *Module) createRule(c fiber.Ctx) error { return m.saveRule(c, nil) }

func (m *Module) updateRule(c fiber.Ctx) error {
	id, err := uuid.Parse(c.Params("id"))
	if err != nil {
		return httpx.ErrNotFound
	}
	return m.saveRule(c, &id)
}

func (m *Module) deleteRule(c fiber.Ctx) error {
	id, err := uuid.Parse(c.Params("id"))
	if err != nil {
		return httpx.ErrNotFound
	}
	org, by := httpx.OrgID(c), httpx.UserID(c)
	tag, err := m.d.DB.Exec(c, `UPDATE approval_rules SET deleted_at=now(), updated_by=$3 WHERE id=$1 AND org_id=$2 AND deleted_at IS NULL`, id, org, by)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return httpx.ErrNotFound
	}
	if err := history.Record(c, m.d.DB, history.Entry{OrgID: org, Entity: "approval_rules", EntityID: id, Op: "delete", By: by}); err != nil {
		return err
	}
	return c.SendStatus(204)
}
