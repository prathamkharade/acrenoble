// Package ledger is the double-entry books (M13-B1, DATA_MODEL "M13", RULES §17). The entries of every
// money write are posted by the database itself (migration 0033: deferred triggers call ledger_sync_<table>
// at commit, in the writer's transaction), so this package only serves the chart of accounts, manual
// journals (approval kind `journal`), fiscal periods with locks, the reports and the exports.
// Every route needs `see_money` on top of its `ledger.*` code.
package ledger

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"strconv"
	"strings"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"app/internal/approvals"
	"app/internal/platform/db"
	"app/internal/platform/history"
	"app/internal/platform/httpx"
	"app/internal/platform/kit"
	"app/internal/platform/listquery"
	"app/internal/platform/perm"
)

type Module struct{ d *kit.Deps }

// Register mounts /ledger. group(prefix) must return a router that already runs Auth + perm.Load + Idempotency.
func Register(group func(prefix string) fiber.Router, d *kit.Deps) {
	m := &Module{d}
	r := group("/ledger")
	r.Use(seeMoney)
	r.Get("/accounts", perm.Require("ledger.view"), m.listAccounts)
	r.Post("/accounts", perm.Require("ledger.edit"), m.createAccount)
	r.Patch("/accounts/:id", perm.Require("ledger.edit"), m.updateAccount)
	r.Delete("/accounts/:id", perm.Require("ledger.edit"), m.deleteAccount)
	r.Get("/journals", perm.Require("ledger.view"), m.listJournals)
	r.Post("/journals", perm.Require("ledger.create"), m.createJournal)
	r.Get("/journals/:id", perm.Require("ledger.view"), m.getJournal)
	r.Post("/journals/:id/reverse", perm.Require("ledger.create"), m.reverseJournal)
	r.Get("/periods", perm.Require("ledger.view"), m.listPeriods)
	r.Post("/periods", perm.Require("ledger.edit"), m.createPeriod)
	r.Post("/periods/:id/lock", perm.Require("ledger.approve"), m.lockPeriod(true))
	r.Post("/periods/:id/unlock", perm.Require("ledger.approve"), m.lockPeriod(false))
	r.Delete("/periods/:id", perm.Require("ledger.edit"), m.deletePeriod)
	r.Get("/reports/trial-balance", perm.Require("ledger.view"), m.trialBalance)
	r.Get("/reports/profit-loss", perm.Require("ledger.view"), m.profitLoss)
	r.Get("/reports/balance-sheet", perm.Require("ledger.view"), m.balanceSheet)
	r.Get("/reports/account/:id", perm.Require("ledger.view"), m.accountLedger)
	r.Get("/reports/cash-book", perm.Require("ledger.view"), m.cashBook)
	r.Get("/export", perm.Require("ledger.export"), m.export)
	r.Post("/backfill", perm.Require("ledger.edit"), m.backfill)

	approvals.OnDecision("journal_entries", decideJournal)
}

func seeMoney(c fiber.Ctx) error {
	if a := perm.FromCtx(c); a == nil || !a.SeeMoney {
		return httpx.Err(403, "forbidden", "You cannot see amounts")
	}
	return c.Next()
}

func validation(fields map[string]string) error {
	return &httpx.APIError{Status: 422, Code: "validation_failed", Message: "Check the highlighted fields", Fields: fields}
}

func idParam(c fiber.Ctx) (uuid.UUID, error) {
	id, err := uuid.Parse(c.Params("id"))
	if err != nil {
		return id, httpx.ErrNotFound
	}
	return id, nil
}

func validDate(s string) bool { _, err := time.Parse("2006-01-02", s); return err == nil }

func round2(x float64) float64 { return math.Round(x*100) / 100 }

// EnsureAccounts seeds the chart of accounts of an org (no-op when it has one).
func EnsureAccounts(ctx context.Context, q db.Querier, org uuid.UUID) error {
	_, err := q.Exec(ctx, `SELECT ledger_ensure_accounts($1)`, org)
	return err
}

// Backfill posts every missing or stale entry of an org (idempotent) and returns how many source events changed.
func Backfill(ctx context.Context, q db.Querier, org uuid.UUID) (int, error) {
	var n int
	err := q.QueryRow(ctx, `SELECT ledger_sync_all($1)`, org).Scan(&n)
	return n, err
}

// Depreciate posts the straight-line depreciation of every completed month up to the org's today.
func Depreciate(ctx context.Context, q db.Querier, org uuid.UUID) error {
	_, err := q.Exec(ctx, `SELECT ledger_depreciate($1, org_today($1))`, org)
	return err
}

// ---- accounts ----------------------------------------------------------------

var accountTypes = []string{"asset", "liability", "equity", "income", "expense"}

const accountSel = `SELECT jsonb_build_object('id', a.id, 'code', a.code, 'name', a.name, 'type', a.type, 'parent_id', a.parent_id,
	'system_key', a.system_key, 'party_id', a.party_id, 'active', a.active, 'notes', a.notes, 'version', a.version,
	'debit', coalesce(b.dr, 0), 'credit', coalesce(b.cr, 0),
	'balance', CASE WHEN a.type IN ('asset','expense') THEN coalesce(b.dr, 0) - coalesce(b.cr, 0) ELSE coalesce(b.cr, 0) - coalesce(b.dr, 0) END)
	FROM accounts a LEFT JOIN (SELECT l.account_id, sum(l.debit) dr, sum(l.credit) cr FROM journal_lines l
		JOIN journal_entries e ON e.id = l.entry_id WHERE l.org_id = $1 AND e.status = 'posted' GROUP BY 1) b ON b.account_id = a.id
	WHERE a.org_id = $1`

func (m *Module) listAccounts(c fiber.Ctx) error {
	org := httpx.OrgID(c)
	if err := EnsureAccounts(c, m.d.DB, org); err != nil {
		return err
	}
	rows, err := m.d.DB.Query(c, accountSel+` ORDER BY a.code`, org)
	if err != nil {
		return err
	}
	items, err := pgx.CollectRows(rows, pgx.RowTo[json.RawMessage])
	if err != nil {
		return err
	}
	if items == nil {
		items = []json.RawMessage{}
	}
	return c.JSON(fiber.Map{"items": items})
}

func (m *Module) fetchAccount(c fiber.Ctx, q db.Querier, id uuid.UUID) (json.RawMessage, error) {
	var j json.RawMessage
	err := q.QueryRow(c, accountSel+` AND a.id = $2`, httpx.OrgID(c), id).Scan(&j)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, httpx.ErrNotFound
	}
	return j, err
}

type accountIn struct {
	Code     *string    `json:"code"`
	Name     *string    `json:"name"`
	Type     *string    `json:"type"`
	ParentID *uuid.UUID `json:"parent_id"`
	PartyID  *uuid.UUID `json:"party_id"`
	Active   *bool      `json:"active"`
	Notes    *string    `json:"notes"`
	Version  int        `json:"version"`
}

func (m *Module) checkAccount(c fiber.Ctx, q db.Querier, in *accountIn, self *uuid.UUID) (map[string]string, error) {
	f := map[string]string{}
	org := httpx.OrgID(c)
	if in.Code != nil {
		*in.Code = strings.TrimSpace(*in.Code)
		if l := len(*in.Code); l < 1 || l > 20 {
			f["code"] = "invalid"
		} else {
			var dup bool
			if err := q.QueryRow(c, `SELECT EXISTS(SELECT 1 FROM accounts WHERE org_id=$1 AND code=$2 AND id IS DISTINCT FROM $3)`, org, *in.Code, self).Scan(&dup); err != nil {
				return nil, err
			}
			if dup {
				f["code"] = "taken"
			}
		}
	}
	if in.Name != nil {
		*in.Name = strings.TrimSpace(*in.Name)
		if l := len([]rune(*in.Name)); l < 1 || l > 120 {
			f["name"] = "invalid"
		}
	}
	if in.Type != nil && !contains(accountTypes, *in.Type) {
		f["type"] = "invalid"
	}
	if in.Notes != nil && len(*in.Notes) > 2000 {
		f["notes"] = "too_long"
	}
	if in.ParentID != nil {
		var ok bool
		if err := q.QueryRow(c, `SELECT EXISTS(SELECT 1 FROM accounts WHERE org_id=$1 AND id=$2 AND id IS DISTINCT FROM $3)`, org, *in.ParentID, self).Scan(&ok); err != nil {
			return nil, err
		}
		if !ok {
			f["parent_id"] = "invalid"
		}
	}
	if in.PartyID != nil {
		var ok bool
		if err := q.QueryRow(c, `SELECT EXISTS(SELECT 1 FROM parties WHERE org_id=$1 AND id=$2 AND deleted_at IS NULL)`, org, *in.PartyID).Scan(&ok); err != nil {
			return nil, err
		}
		if !ok {
			f["party_id"] = "invalid"
		}
	}
	return f, nil
}

func contains(xs []string, s string) bool {
	for _, x := range xs {
		if x == s {
			return true
		}
	}
	return false
}

func (m *Module) createAccount(c fiber.Ctx) error {
	var in accountIn
	if err := c.Bind().Body(&in); err != nil {
		return httpx.Err(400, "bad_request", "Malformed request body")
	}
	org, by := httpx.OrgID(c), httpx.UserID(c)
	if err := EnsureAccounts(c, m.d.DB, org); err != nil {
		return err
	}
	f, err := m.checkAccount(c, m.d.DB, &in, nil)
	if err != nil {
		return err
	}
	if in.Code == nil {
		f["code"] = "required"
	}
	if in.Name == nil {
		f["name"] = "required"
	}
	if in.Type == nil {
		f["type"] = "required"
	}
	if len(f) > 0 {
		return validation(f)
	}
	notes := ""
	if in.Notes != nil {
		notes = *in.Notes
	}
	return m.tx(c, 201, func(tx pgx.Tx) (json.RawMessage, error) {
		var id uuid.UUID
		if err := tx.QueryRow(c, `INSERT INTO accounts(org_id, code, name, type, parent_id, party_id, notes, created_by, updated_by)
			VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$8) RETURNING id`, org, *in.Code, *in.Name, *in.Type, in.ParentID, in.PartyID, notes, by).Scan(&id); err != nil {
			return nil, err
		}
		if err := history.Record(c, tx, history.Entry{OrgID: org, Entity: "accounts", EntityID: id, Op: "create", By: by,
			Diff: map[string]any{"code": *in.Code, "name": *in.Name, "type": *in.Type}}); err != nil {
			return nil, err
		}
		return m.fetchAccount(c, tx, id)
	})
}

// updateAccount renames, re-codes, re-parents or (for a user account) deactivates. A system account keeps its
// type and stays active; a user account changes type only while nothing is posted to it.
func (m *Module) updateAccount(c fiber.Ctx) error {
	id, err := idParam(c)
	if err != nil {
		return err
	}
	var in accountIn
	if err := c.Bind().Body(&in); err != nil {
		return httpx.Err(400, "bad_request", "Malformed request body")
	}
	if in.Version == 0 {
		return validation(map[string]string{"version": "required"})
	}
	org, by := httpx.OrgID(c), httpx.UserID(c)
	return m.tx(c, 200, func(tx pgx.Tx) (json.RawMessage, error) {
		var version int
		var sys *string
		var used bool
		err := tx.QueryRow(c, `SELECT version, system_key, EXISTS(SELECT 1 FROM journal_lines WHERE account_id=a.id)
			FROM accounts a WHERE id=$1 AND org_id=$2 FOR UPDATE`, id, org).Scan(&version, &sys, &used)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, httpx.ErrNotFound
		}
		if err != nil {
			return nil, err
		}
		if version != in.Version {
			return nil, httpx.ErrConflict
		}
		f, err := m.checkAccount(c, tx, &in, &id)
		if err != nil {
			return nil, err
		}
		if in.Type != nil && (sys != nil || used) {
			f["type"] = "locked"
		}
		if in.Active != nil && !*in.Active && sys != nil {
			f["active"] = "system_account"
		}
		if len(f) > 0 {
			return nil, validation(f)
		}
		diff := map[string]any{}
		sets, args := []string{"version = version + 1", "updated_by = $3"}, []any{id, org, by}
		add := func(col string, v any) {
			args = append(args, v)
			sets = append(sets, col+" = $"+itoa(len(args)))
			diff[col] = v
		}
		if in.Code != nil {
			add("code", *in.Code)
		}
		if in.Name != nil {
			add("name", *in.Name)
		}
		if in.Type != nil {
			add("type", *in.Type)
		}
		if in.ParentID != nil {
			add("parent_id", *in.ParentID)
		}
		if in.PartyID != nil {
			add("party_id", *in.PartyID)
		}
		if in.Active != nil {
			add("active", *in.Active)
		}
		if in.Notes != nil {
			add("notes", *in.Notes)
		}
		if _, err := tx.Exec(c, `UPDATE accounts SET `+strings.Join(sets, ", ")+` WHERE id=$1 AND org_id=$2`, args...); err != nil {
			return nil, err
		}
		if err := history.Record(c, tx, history.Entry{OrgID: org, Entity: "accounts", EntityID: id, Op: "update", By: by, Diff: diff}); err != nil {
			return nil, err
		}
		return m.fetchAccount(c, tx, id)
	})
}

// deleteAccount removes a user account nothing was ever posted to.
func (m *Module) deleteAccount(c fiber.Ctx) error {
	id, err := idParam(c)
	if err != nil {
		return err
	}
	org, by := httpx.OrgID(c), httpx.UserID(c)
	return m.tx(c, 204, func(tx pgx.Tx) (json.RawMessage, error) {
		var sys *string
		var used bool
		err := tx.QueryRow(c, `SELECT system_key, EXISTS(SELECT 1 FROM journal_lines WHERE account_id=a.id)
				OR EXISTS(SELECT 1 FROM accounts ch WHERE ch.parent_id=a.id)
			FROM accounts a WHERE id=$1 AND org_id=$2 FOR UPDATE`, id, org).Scan(&sys, &used)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, httpx.ErrNotFound
		}
		if err != nil {
			return nil, err
		}
		if sys != nil {
			return nil, httpx.Err(409, "system_account", "A system account can be renamed but not deleted")
		}
		if used {
			return nil, httpx.Err(409, "account_in_use", "This account has entries or sub-accounts; make it inactive instead")
		}
		if _, err := tx.Exec(c, `DELETE FROM accounts WHERE id=$1`, id); err != nil {
			return nil, err
		}
		return nil, history.Record(c, tx, history.Entry{OrgID: org, Entity: "accounts", EntityID: id, Op: "delete", By: by})
	})
}

// ---- journals ----------------------------------------------------------------

const journalSel = `jsonb_build_object('id', t.id, 'no', t.no, 'date', t.date, 'narration', t.narration,
	'source_entity', t.source_entity, 'source_id', t.source_id, 'source_event', t.source_event, 'status', t.status,
	'reverses', t.reverses, 'reversed_by', t.reversed_by, 'created_at', t.created_at,
	'amount', (SELECT coalesce(sum(debit), 0) FROM journal_lines WHERE entry_id = t.id),
	'approval_id', (SELECT ap.id FROM approvals ap WHERE ap.entity_type='journal_entries' AND ap.entity_id=t.id AND ap.status='pending'))`

var journalSpec = listquery.Spec{
	Filters: map[string]listquery.Field{
		"date":          {Column: "t.date", Type: listquery.Time},
		"status":        {Column: "t.status", Type: listquery.Text},
		"source_entity": {Column: "t.source_entity", Type: listquery.Text},
		"source_id":     {Column: "t.source_id", Type: listquery.UUID},
		"account_id":    {Column: "ARRAY(SELECT account_id FROM journal_lines WHERE entry_id = t.id)", Type: listquery.UUIDArray},
		"party_id":      {Column: "ARRAY(SELECT party_id FROM journal_lines WHERE entry_id = t.id AND party_id IS NOT NULL)", Type: listquery.UUIDArray},
	},
	Sorts:       map[string]listquery.Field{"date": {Column: "t.date", Type: listquery.Time}, "created_at": {Column: "t.created_at", Type: listquery.Time}},
	DefaultSort: "-date", IDColumn: "t.id",
}

func (m *Module) listJournals(c fiber.Ctx) error {
	q, err := listquery.Parse(c.Query, journalSpec)
	if err != nil {
		return httpx.Err(400, "invalid_query", err.Error())
	}
	type row struct {
		J    json.RawMessage
		Sort any
		ID   uuid.UUID
	}
	sql, args := q.SQL("SELECT "+journalSel+", "+q.SortColumn()+", t.id FROM journal_entries t", "t.org_id = $1", httpx.OrgID(c))
	rows, err := m.d.DB.Query(c, sql, args...)
	if err != nil {
		return err
	}
	items, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (row, error) {
		var x row
		return x, r.Scan(&x.J, &x.Sort, &x.ID)
	})
	if err != nil {
		return err
	}
	p := listquery.MakePage(q, items, func(x row) (any, string) { return x.Sort, x.ID.String() })
	out := listquery.Page[json.RawMessage]{Items: make([]json.RawMessage, len(p.Items)), NextCursor: p.NextCursor, HasMore: p.HasMore}
	for i, x := range p.Items {
		out.Items[i] = x.J
	}
	return c.JSON(out)
}

func (m *Module) fetchJournal(c fiber.Ctx, q db.Querier, id uuid.UUID) (json.RawMessage, error) {
	var j json.RawMessage
	err := q.QueryRow(c, `SELECT `+journalSel+` || jsonb_build_object('lines', coalesce((SELECT jsonb_agg(jsonb_build_object(
			'account_id', l.account_id, 'account_code', a.code, 'account_name', a.name, 'debit', l.debit, 'credit', l.credit,
			'party_id', l.party_id, 'party_name', pa.name, 'person_id', l.person_id, 'person_name', pe.name,
			'target_type', l.target_type, 'target_id', l.target_id, 'memo', l.memo) ORDER BY l.sort, l.id)
		FROM journal_lines l JOIN accounts a ON a.id = l.account_id LEFT JOIN parties pa ON pa.id = l.party_id
		LEFT JOIN people pe ON pe.id = l.person_id WHERE l.entry_id = t.id), '[]'))
		FROM journal_entries t WHERE t.id = $1 AND t.org_id = $2`, id, httpx.OrgID(c)).Scan(&j)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, httpx.ErrNotFound
	}
	return j, err
}

func (m *Module) getJournal(c fiber.Ctx) error {
	id, err := idParam(c)
	if err != nil {
		return err
	}
	j, err := m.fetchJournal(c, m.d.DB, id)
	if err != nil {
		return err
	}
	return send(c, 200, j)
}

type lineIn struct {
	AccountID uuid.UUID  `json:"account_id"`
	Debit     float64    `json:"debit"`
	Credit    float64    `json:"credit"`
	PartyID   *uuid.UUID `json:"party_id"`
	Memo      string     `json:"memo"`
}

// createJournal records a manual journal: ≥ 2 lines, each a debit or a credit, Σdebit = Σcredit, on active
// accounts. It waits for approval when an enabled `journal` rule matches the amount.
func (m *Module) createJournal(c fiber.Ctx) error {
	var in struct {
		ID        *uuid.UUID `json:"id"`
		Date      string     `json:"date"`
		Narration string     `json:"narration"`
		Lines     []lineIn   `json:"lines"`
	}
	if err := c.Bind().Body(&in); err != nil {
		return httpx.Err(400, "bad_request", "Malformed request body")
	}
	a := perm.FromCtx(c)
	org, by := httpx.OrgID(c), httpx.UserID(c)
	f := map[string]string{}
	if !validDate(in.Date) {
		f["date"] = "invalid"
	}
	in.Narration = strings.TrimSpace(in.Narration)
	if in.Narration == "" {
		f["narration"] = "required"
	} else if len([]rune(in.Narration)) > 500 {
		f["narration"] = "too_long"
	}
	if len(in.Lines) < 2 || len(in.Lines) > 100 {
		f["lines"] = "invalid"
	}
	var dr, cr float64
	for i, l := range in.Lines {
		k := "lines." + itoa(i)
		l.Debit, l.Credit = round2(l.Debit), round2(l.Credit)
		in.Lines[i] = l
		if l.Debit < 0 || l.Credit < 0 || (l.Debit > 0) == (l.Credit > 0) || l.Debit > 1e12 || l.Credit > 1e12 || math.IsNaN(l.Debit+l.Credit) {
			f[k] = "invalid"
		}
		if len([]rune(l.Memo)) > 200 {
			f[k+".memo"] = "too_long"
		}
		dr += l.Debit
		cr += l.Credit
	}
	if len(f) == 0 && math.Abs(dr-cr) >= 0.005 {
		f["lines"] = "not_balanced"
	}
	if len(f) > 0 {
		return validation(f)
	}
	return m.tx(c, 201, func(tx pgx.Tx) (json.RawMessage, error) {
		if err := EnsureAccounts(c, tx, org); err != nil {
			return nil, err
		}
		for i, l := range in.Lines {
			var ok bool
			if err := tx.QueryRow(c, `SELECT EXISTS(SELECT 1 FROM accounts WHERE id=$1 AND org_id=$2 AND active)`, l.AccountID, org).Scan(&ok); err != nil {
				return nil, err
			}
			if !ok {
				return nil, validation(map[string]string{"lines." + itoa(i) + ".account_id": "invalid"})
			}
			if l.PartyID != nil {
				if err := tx.QueryRow(c, `SELECT EXISTS(SELECT 1 FROM parties WHERE id=$1 AND org_id=$2 AND deleted_at IS NULL)`, *l.PartyID, org).Scan(&ok); err != nil {
					return nil, err
				}
				if !ok {
					return nil, validation(map[string]string{"lines." + itoa(i) + ".party_id": "invalid"})
				}
			}
		}
		if _, err := tx.Exec(c, `SELECT ledger_check_open($1, $2::date)`, org, in.Date); err != nil {
			return nil, err
		}
		id := uuid.Must(uuid.NewV7())
		if in.ID != nil {
			id = *in.ID
		}
		pending, err := approvals.Request(c, tx, a, approvals.Req{Kind: "journal", EntityType: "journal_entries", EntityID: id,
			Amount: round2(dr), Summary: "Manual journal: " + in.Narration})
		if err != nil {
			return nil, err
		}
		status := "posted"
		if pending {
			status = "pending"
		}
		if _, err := tx.Exec(c, `INSERT INTO journal_entries(id, org_id, no, date, narration, source_entity, source_id, source_event, status, created_by)
			VALUES ($1,$2,ledger_next_no($2,$3::date),$3,$4,'journal',$1,'manual',$6,$5)`, id, org, in.Date, in.Narration, by, status); err != nil {
			return nil, err
		}
		for i, l := range in.Lines {
			if _, err := tx.Exec(c, `INSERT INTO journal_lines(org_id, entry_id, account_id, debit, credit, party_id, memo, sort)
				VALUES ($1,$2,$3,$4,$5,$6,$7,$8)`, org, id, l.AccountID, l.Debit, l.Credit, l.PartyID, l.Memo, i); err != nil {
				return nil, err
			}
		}
		if err := history.Record(c, tx, history.Entry{OrgID: org, Entity: "journal_entries", EntityID: id, Op: "create", By: by,
			Diff: map[string]any{"date": in.Date, "amount": round2(dr), "lines": len(in.Lines)}}); err != nil {
			return nil, err
		}
		return m.fetchJournal(c, tx, id)
	})
}

// decideJournal posts (approved: the period must still be open) or rejects a pending manual journal.
func decideJournal(ctx context.Context, tx pgx.Tx, org, id, by uuid.UUID, approved bool) error {
	status := "rejected"
	if approved {
		status = "posted"
		var date time.Time
		if err := tx.QueryRow(ctx, `SELECT date FROM journal_entries WHERE id=$1 AND org_id=$2`, id, org).Scan(&date); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `SELECT ledger_check_open($1, $2::date)`, org, date); err != nil {
			return err
		}
	}
	_, err := tx.Exec(ctx, `UPDATE journal_entries SET status=$3 WHERE id=$1 AND org_id=$2 AND status='pending'`, id, org, status)
	return err
}

// reverseJournal reverses a posted manual journal (entries posted from other records are corrected by
// changing that record).
func (m *Module) reverseJournal(c fiber.Ctx) error {
	id, err := idParam(c)
	if err != nil {
		return err
	}
	org, by := httpx.OrgID(c), httpx.UserID(c)
	return m.tx(c, 201, func(tx pgx.Tx) (json.RawMessage, error) {
		var src, status string
		var reversed bool
		err := tx.QueryRow(c, `SELECT source_entity, status, reversed_by IS NOT NULL OR reverses IS NOT NULL FROM journal_entries
			WHERE id=$1 AND org_id=$2 FOR UPDATE`, id, org).Scan(&src, &status, &reversed)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, httpx.ErrNotFound
		}
		if err != nil {
			return nil, err
		}
		if src != "journal" {
			return nil, httpx.Err(409, "not_manual", "This entry comes from another record; change that record instead")
		}
		if status != "posted" || reversed {
			return nil, httpx.Err(409, "not_reversible", "Only a posted journal that was not reversed can be reversed")
		}
		var rid uuid.UUID
		if err := tx.QueryRow(c, `SELECT ledger_reverse($1, $2)`, id, by).Scan(&rid); err != nil {
			return nil, err
		}
		if err := history.Record(c, tx, history.Entry{OrgID: org, Entity: "journal_entries", EntityID: id, Op: "update", By: by,
			Diff: map[string]any{"reversed_by": rid}}); err != nil {
			return nil, err
		}
		return m.fetchJournal(c, tx, rid)
	})
}

// ---- fiscal periods ------------------------------------------------------------

const periodSel = `SELECT jsonb_build_object('id', p.id, 'name', p.name, 'from_on', p.from_on, 'to_on', p.to_on,
	'locked_at', p.locked_at, 'locked_by', p.locked_by, 'locked_by_name', u.name, 'version', p.version)
	FROM fiscal_periods p LEFT JOIN users u ON u.id = p.locked_by WHERE p.org_id = $1`

func (m *Module) listPeriods(c fiber.Ctx) error {
	rows, err := m.d.DB.Query(c, periodSel+` ORDER BY p.from_on DESC`, httpx.OrgID(c))
	if err != nil {
		return err
	}
	items, err := pgx.CollectRows(rows, pgx.RowTo[json.RawMessage])
	if err != nil {
		return err
	}
	if items == nil {
		items = []json.RawMessage{}
	}
	return c.JSON(fiber.Map{"items": items})
}

func (m *Module) fetchPeriod(c fiber.Ctx, q db.Querier, id uuid.UUID) (json.RawMessage, error) {
	var j json.RawMessage
	err := q.QueryRow(c, periodSel+` AND p.id = $2`, httpx.OrgID(c), id).Scan(&j)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, httpx.ErrNotFound
	}
	return j, err
}

func (m *Module) createPeriod(c fiber.Ctx) error {
	var in struct {
		Name   string `json:"name"`
		FromOn string `json:"from_on"`
		ToOn   string `json:"to_on"`
	}
	if err := c.Bind().Body(&in); err != nil {
		return httpx.Err(400, "bad_request", "Malformed request body")
	}
	f := map[string]string{}
	in.Name = strings.TrimSpace(in.Name)
	if l := len([]rune(in.Name)); l < 1 || l > 40 {
		f["name"] = "invalid"
	}
	if !validDate(in.FromOn) {
		f["from_on"] = "invalid"
	}
	if !validDate(in.ToOn) || (validDate(in.FromOn) && in.ToOn < in.FromOn) {
		f["to_on"] = "invalid"
	}
	if len(f) > 0 {
		return validation(f)
	}
	org, by := httpx.OrgID(c), httpx.UserID(c)
	return m.tx(c, 201, func(tx pgx.Tx) (json.RawMessage, error) {
		if _, err := tx.Exec(c, `SELECT pg_advisory_xact_lock(hashtextextended('fiscal_periods:' || $1::text, 0))`, org); err != nil {
			return nil, err
		}
		var overlap bool
		if err := tx.QueryRow(c, `SELECT EXISTS(SELECT 1 FROM fiscal_periods WHERE org_id=$1 AND from_on <= $3::date AND to_on >= $2::date)`,
			org, in.FromOn, in.ToOn).Scan(&overlap); err != nil {
			return nil, err
		}
		if overlap {
			return nil, validation(map[string]string{"from_on": "overlaps"})
		}
		var id uuid.UUID
		if err := tx.QueryRow(c, `INSERT INTO fiscal_periods(org_id, name, from_on, to_on, created_by) VALUES ($1,$2,$3,$4,$5) RETURNING id`,
			org, in.Name, in.FromOn, in.ToOn, by).Scan(&id); err != nil {
			return nil, err
		}
		if err := history.Record(c, tx, history.Entry{OrgID: org, Entity: "fiscal_periods", EntityID: id, Op: "create", By: by,
			Diff: map[string]any{"from_on": in.FromOn, "to_on": in.ToOn}}); err != nil {
			return nil, err
		}
		return m.fetchPeriod(c, tx, id)
	})
}

// lockPeriod closes (or reopens) a period: while locked, no posting may be dated in it (409 period_locked).
func (m *Module) lockPeriod(lock bool) fiber.Handler {
	return func(c fiber.Ctx) error {
		id, err := idParam(c)
		if err != nil {
			return err
		}
		org, by := httpx.OrgID(c), httpx.UserID(c)
		return m.tx(c, 200, func(tx pgx.Tx) (json.RawMessage, error) {
			var q string
			if lock {
				q = `UPDATE fiscal_periods SET locked_at=now(), locked_by=$3, version=version+1 WHERE id=$1 AND org_id=$2 AND locked_at IS NULL`
			} else {
				q = `UPDATE fiscal_periods SET locked_at=NULL, locked_by=NULL, version=version+1 WHERE id=$1 AND org_id=$2 AND locked_at IS NOT NULL AND $3::uuid IS NOT NULL`
			}
			tag, err := tx.Exec(c, q, id, org, by)
			if err != nil {
				return nil, err
			}
			if tag.RowsAffected() == 0 {
				if _, err := m.fetchPeriod(c, tx, id); err != nil {
					return nil, err
				}
				return nil, httpx.Err(409, "already_done", "The period is already in that state")
			}
			if err := history.Record(c, tx, history.Entry{OrgID: org, Entity: "fiscal_periods", EntityID: id, Op: "update", By: by,
				Diff: map[string]any{"locked": lock}}); err != nil {
				return nil, err
			}
			return m.fetchPeriod(c, tx, id)
		})
	}
}

func (m *Module) deletePeriod(c fiber.Ctx) error {
	id, err := idParam(c)
	if err != nil {
		return err
	}
	org, by := httpx.OrgID(c), httpx.UserID(c)
	return m.tx(c, 204, func(tx pgx.Tx) (json.RawMessage, error) {
		var locked bool
		err := tx.QueryRow(c, `SELECT locked_at IS NOT NULL FROM fiscal_periods WHERE id=$1 AND org_id=$2 FOR UPDATE`, id, org).Scan(&locked)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, httpx.ErrNotFound
		}
		if err != nil {
			return nil, err
		}
		if locked {
			return nil, httpx.Err(409, "period_locked", "Unlock the period before deleting it")
		}
		if _, err := tx.Exec(c, `DELETE FROM fiscal_periods WHERE id=$1`, id); err != nil {
			return nil, err
		}
		return nil, history.Record(c, tx, history.Entry{OrgID: org, Entity: "fiscal_periods", EntityID: id, Op: "delete", By: by})
	})
}

func (m *Module) backfill(c fiber.Ctx) error {
	org := httpx.OrgID(c)
	tx, err := m.d.DB.Begin(c)
	if err != nil {
		return err
	}
	defer tx.Rollback(c) //nolint:errcheck
	n, err := Backfill(c, tx, org)
	if err != nil {
		return err
	}
	if err := history.Record(c, tx, history.Entry{OrgID: org, Entity: "journal_entries", EntityID: org, Op: "update", By: httpx.UserID(c),
		Diff: map[string]any{"backfill": n}}); err != nil {
		return err
	}
	if err := tx.Commit(c); err != nil {
		return err
	}
	return c.JSON(fiber.Map{"changed": n})
}

// ---- helpers -----------------------------------------------------------------

// tx runs fn in a transaction and answers with its JSON (no body for 204).
func (m *Module) tx(c fiber.Ctx, status int, fn func(tx pgx.Tx) (json.RawMessage, error)) error {
	tx, err := m.d.DB.Begin(c)
	if err != nil {
		return err
	}
	defer tx.Rollback(c) //nolint:errcheck
	j, err := fn(tx)
	if err != nil {
		return err
	}
	if err := tx.Commit(c); err != nil {
		return err
	}
	if status == 204 {
		return c.SendStatus(204)
	}
	return send(c, status, j)
}

func send(c fiber.Ctx, status int, j json.RawMessage) error {
	c.Status(status).Set(fiber.HeaderContentType, fiber.MIMEApplicationJSON)
	return c.Send(j)
}

func itoa(i int) string { return strconv.Itoa(i) }
