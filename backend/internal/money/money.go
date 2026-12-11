// Package money is people & money (DATA_MODEL.md §People & money): people without login
// (labourers, family, contract workers), attendance, the append-only worker money ledger with
// settle/cross-off and reversing corrections, expenses, payments to/from parties (allocated to
// purchases and sales) and budgets vs actual; harvest lots, sales, receivables, trace and recall
// (lots.go, sales.go, trace.go). Advances, expenses and outgoing payments go through the
// approval engine (RULES §2): while pending their money effect is not posted.
//
// The helpers below mirror internal/stock (same request/response contract).
package money

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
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
	"app/internal/platform/refs"
)

type Module struct{ d *kit.Deps }

func init() {
	refs.Declare(refs.Lookup, refs.Column{Table: "people", Column: "job"})
	refs.Declare(refs.Lookup, refs.Column{Table: "people", Column: "skills", Array: true}) // TODO 25
	refs.Declare(refs.Lookup, refs.Column{Table: "expenses", Column: "category"})
	refs.Declare(refs.Lookup, refs.Column{Table: "budgets", Column: "category"})
	refs.Declare(refs.Lookup, refs.Column{Table: "lots", Column: "grade"})
	refs.Declare(refs.Catalog, refs.Column{Table: "lots", Column: "crop_id"})
}

// Register mounts people, attendance, worker ledger, expenses, payments and budgets.
// group(prefix) must return a router that already runs Auth + perm.Load + Idempotency.
func Register(group func(prefix string) fiber.Router, d *kit.Deps) {
	m := &Module{d}
	r := group("/people")
	r.Get("/", perm.Require("people.view"), m.listPeople)
	r.Post("/", perm.Require("people.create"), m.createPerson)
	r.Get("/:id", perm.Require("people.view"), m.getPerson)
	r.Patch("/:id", perm.Require("people.edit"), m.updatePerson)
	r.Delete("/:id", perm.Require("people.delete"), m.deletePerson)
	r.Post("/:id/wages", perm.Require("worker_money.create"), m.computeWages)

	r = group("/attendance")
	r.Get("/", perm.Require("attendance.view"), m.listAttendance)
	r.Post("/", perm.Require("attendance.create"), m.markAttendance)
	r.Put("/day", perm.Require("attendance.create"), m.markDay)
	r.Delete("/:id", perm.Require("attendance.delete"), m.deleteAttendance)

	r = group("/worker-ledger")
	r.Get("/", perm.Require("worker_money.view"), m.listLedger)
	r.Post("/", perm.Require("worker_money.create"), m.createEntry)
	r.Get("/:id", perm.Require("worker_money.view"), m.getEntry)
	r.Post("/:id/reverse", perm.Require("worker_money.edit"), m.reverseEntry)

	r = group("/expenses")
	r.Get("/", perm.Require("expenses.view"), m.listExpenses)
	r.Post("/", perm.Require("expenses.create"), m.createExpense)
	r.Get("/:id", perm.Require("expenses.view"), m.getExpense)
	r.Patch("/:id", perm.Require("expenses.edit"), m.updateExpense)
	r.Delete("/:id", perm.Require("expenses.delete"), m.deleteExpense)

	r = group("/payments")
	r.Get("/", perm.Require("payments.view"), m.listPayments)
	r.Post("/", perm.Require("payments.create"), m.createPayment)
	r.Get("/:id", perm.Require("payments.view"), m.getPayment)
	r.Patch("/:id", perm.Require("payments.edit"), m.updatePayment)
	r.Delete("/:id", perm.Require("payments.delete"), m.deletePayment)

	r = group("/loans")
	r.Get("/", perm.Require("loans.view"), m.listLoans)
	r.Post("/", perm.Require("loans.create"), m.createLoan)
	r.Post("/preview", perm.Require("loans.view"), m.previewLoan)
	r.Get("/:id", perm.Require("loans.view"), m.getLoan)
	r.Patch("/:id", perm.Require("loans.edit"), m.updateLoan)
	r.Delete("/:id", perm.Require("loans.delete"), m.deleteLoan)

	r = group("/finance-records")
	r.Get("/", perm.Require("finance_records.view"), m.listFinance)
	r.Post("/", perm.Require("finance_records.create"), m.createFinance)
	r.Get("/:id", perm.Require("finance_records.view"), m.getFinance)
	r.Patch("/:id", perm.Require("finance_records.edit"), m.updateFinance)
	r.Delete("/:id", perm.Require("finance_records.delete"), m.deleteFinance)

	r = group("/trips") // M13-B4
	r.Get("/", perm.Require("trips.view"), m.listTrips)
	r.Post("/", perm.Require("trips.create"), m.createTrip)
	r.Get("/:id", perm.Require("trips.view"), m.getTrip)
	r.Patch("/:id", perm.Require("trips.edit"), m.updateTrip)
	r.Delete("/:id", perm.Require("trips.delete"), m.deleteTrip)
	r.Post("/:id/depart", perm.Require("trips.edit"), m.departTrip)
	r.Post("/:id/deliver", perm.Require("trips.edit"), m.deliverTrip)
	r.Post("/:id/cancel", perm.Require("trips.edit"), m.cancelTrip)
	r.Post("/:id/loads", perm.Require("trips.edit"), m.addTripLoad)
	r.Delete("/:id/loads/:lid", perm.Require("trips.edit"), m.deleteTripLoad)
	r.Get("/:id/readings", perm.Require("trips.view"), m.tripReadings)
	r.Post("/:id/readings", perm.Require("trips.edit"), m.addTripReading)
	r = group("/nursery-batches") // M13-B5
	r.Get("/", perm.Require("crops.view"), m.listNursery)
	r.Post("/", perm.Require("crops.create"), m.createNursery)
	r.Get("/:id", perm.Require("crops.view"), m.getNursery)
	r.Patch("/:id", perm.Require("crops.edit"), m.updateNursery)
	r.Delete("/:id", perm.Require("crops.delete"), m.deleteNursery)
	r.Post("/:id/logs", perm.Require("crops.edit"), m.addNurseryLogHandler)
	r.Delete("/:id/logs/:lid", perm.Require("crops.edit"), m.deleteNurseryLog)
	r = group("/incident-impacts") // M13-B5 weather damage
	r.Get("/", perm.Require("risks.view"), m.listImpacts)
	r.Post("/", perm.Require("risks.create"), m.createImpact)
	r.Patch("/:id", perm.Require("risks.edit"), m.updateImpact)
	r.Delete("/:id", perm.Require("risks.delete"), m.deleteImpact)

	r = group("/utility-bills") // M13-B6 electricity bills (amounts need see_money)
	r.Get("/", perm.Require("energy.view"), m.listBills)
	r.Post("/", perm.Require("energy.create"), m.createBill)
	r.Get("/:id", perm.Require("energy.view"), m.getBill)
	r.Patch("/:id", perm.Require("energy.edit"), m.updateBill)
	r.Delete("/:id", perm.Require("energy.delete"), m.deleteBill)

	r = group("/payables")
	r.Get("/", perm.Require("payments.view"), m.payables)

	r = group("/budgets")
	r.Get("/", perm.Require("budgets.view"), m.listBudgets)
	r.Post("/", perm.Require("budgets.create"), m.createBudget)
	r.Get("/:id", perm.Require("budgets.view"), m.getBudget)
	r.Patch("/:id", perm.Require("budgets.edit"), m.updateBudget)
	r.Delete("/:id", perm.Require("budgets.delete"), m.deleteBudget)

	r = group("/lots")
	r.Get("/", perm.Require("harvest.view"), m.listLots)
	r.Post("/", perm.Require("harvest.create"), m.createLot)
	r.Get("/:id", perm.Require("harvest.view"), m.getLot)
	r.Patch("/:id", perm.Require("harvest.edit"), m.updateLot)
	r.Delete("/:id", perm.Require("harvest.delete"), m.deleteLot)
	r.Get("/:id/moves", perm.Require("harvest.view"), m.lotMoves)
	r.Post("/:id/moves", perm.Require("harvest.edit"), m.moveLot)
	r.Post("/merge", perm.Require("harvest.edit"), m.mergeLots)

	r.Get("/:id/trace", perm.Require("harvest.view"), m.traceLotHandler)

	r = group("/sales")
	r.Get("/", perm.Require("sales.view"), m.listSales)
	r.Post("/", perm.Require("sales.create"), m.createSale)
	r.Get("/:id", perm.Require("sales.view"), m.getSale)
	r.Post("/:id/cancel", perm.Require("sales.edit"), m.cancelSale)
	r.Post("/:id/returns", perm.Require("sales.edit"), m.createReturn)

	r = group("/sale-complaints")
	r.Get("/", perm.Require("sales.view"), m.listComplaints)
	r.Post("/", perm.Require("sales.create"), m.createComplaint)
	r.Patch("/:id", perm.Require("sales.edit"), m.updateComplaint)
	r.Delete("/:id", perm.Require("sales.delete"), m.deleteComplaint)

	r = group("/sale-lines")
	r.Get("/:id/trace", perm.Require("sales.view"), perm.Require("harvest.view"), m.traceSaleLine)

	r = group("/receivables")
	r.Get("/", perm.Require("sales.view"), m.receivables)

	r = group("/recall")
	r.Get("/", perm.Require("harvest.view"), perm.Require("sales.view"), m.recall)

	approvals.OnDecision("sales", decideSale)
	approvals.OnDecision("worker_ledger", decideStatus("worker_ledger", nil))
	approvals.OnDecision("expenses", decideStatus("expenses", nil))
	approvals.OnDecision("payments", decideStatus("payments", applyAllocations))
}

// decideStatus moves a pending row to posted/rejected; after runs once it is posted.
func decideStatus(table string, after func(ctx context.Context, tx pgx.Tx, org, id uuid.UUID, sign float64) error) approvals.Applier {
	return func(ctx context.Context, tx pgx.Tx, org, id, by uuid.UUID, approved bool) error {
		status := "rejected"
		if approved {
			status = "posted"
		}
		tag, err := tx.Exec(ctx, `UPDATE `+table+` SET status=$3, version=version+1, updated_by=$4 WHERE id=$1 AND org_id=$2 AND status='pending'`, id, org, status, by)
		if err != nil || tag.RowsAffected() == 0 || !approved || after == nil {
			return err
		}
		return after(ctx, tx, org, id, 1)
	}
}

// ---- shared helpers (same contract as internal/stock) ---------------------

func validation(fields map[string]string) error {
	return &httpx.APIError{Status: 422, Code: "validation_failed", Message: "Check the highlighted fields", Fields: fields}
}

func idParam(c fiber.Ctx, key string) (uuid.UUID, error) {
	id, err := uuid.Parse(c.Params(key))
	if err != nil {
		return id, httpx.ErrNotFound
	}
	return id, nil
}

func bad() error { return httpx.Err(400, "bad_request", "Malformed request body") }

// opt is an optional JSON field: absent (Set=false), null (Null=true) or a value.
type opt[T any] struct {
	Set, Null bool
	V         T
}

func (o *opt[T]) UnmarshalJSON(b []byte) error {
	o.Set = true
	if string(b) == "null" {
		o.Null = true
		return nil
	}
	return json.Unmarshal(b, &o.V)
}

func (o opt[T]) val() any {
	if o.Null {
		return nil
	}
	return o.V
}

func exists(ctx context.Context, q db.Querier, sql string, args ...any) (bool, error) {
	var ok bool
	err := q.QueryRow(ctx, `SELECT EXISTS(`+sql+`)`, args...).Scan(&ok)
	return ok, err
}

func itoa(n int) string { return strconv.Itoa(n) }

func orgToday(ctx context.Context, q db.Querier, org uuid.UUID) (string, error) {
	var d string
	err := q.QueryRow(ctx, `SELECT to_char((now() AT TIME ZONE co.timezone)::date, 'YYYY-MM-DD')
		FROM orgs o JOIN countries co ON co.code=o.country_code WHERE o.id=$1`, org).Scan(&d)
	return d, err
}

func validDate(s string) bool { _, err := time.Parse("2006-01-02", s); return err == nil }

// dateField validates a required date; when creating without one it defaults to the org's today.
func dateField(c fiber.Ctx, q db.Querier, o opt[string], creating bool, key string, f map[string]string, v map[string]any) error {
	switch {
	case o.Set && (o.Null || !validDate(o.V)):
		f[key] = "invalid"
	case o.Set:
		v[key] = o.V
	case creating:
		d, err := orgToday(c, q, httpx.OrgID(c))
		if err != nil {
			return err
		}
		v[key] = d
	}
	return nil
}

// deviceTime stores when an offline write was made on the device (RFC 3339; ignored if malformed).
func deviceTime(o opt[string], v map[string]any) {
	if !o.Set || o.Null {
		return
	}
	if t, err := time.Parse(time.RFC3339, o.V); err == nil {
		v["device_time"] = t
	}
}

// optDate validates a nullable date.
func optDate(o opt[string], key string, f map[string]string, v map[string]any) {
	if !o.Set {
		return
	}
	if !o.Null && !validDate(o.V) {
		f[key] = "invalid"
	}
	v[key] = o.val()
}

// text validates a trimmed optional text field.
func text(o opt[string], key string, max int, f map[string]string, v map[string]any) {
	if !o.Set {
		return
	}
	s := strings.TrimSpace(o.V)
	if len([]rune(s)) > max {
		f[key] = "too_long"
	}
	v[key] = s
}

func sendJSON(c fiber.Ctx, status int, j json.RawMessage) error {
	c.Status(status).Set(fiber.HeaderContentType, fiber.MIMEApplicationJSON)
	return c.Send(j)
}

// strip removes keys from a JSON object (amounts for roles without see_money).
func strip(j json.RawMessage, keys ...string) (json.RawMessage, error) {
	var row map[string]any
	if err := json.Unmarshal(j, &row); err != nil {
		return nil, err
	}
	for _, k := range keys {
		delete(row, k)
	}
	return json.Marshal(row)
}

// moneyPost returns a post-processor hiding keys when the caller lacks see_money.
func moneyPost(c fiber.Ctx, keys ...string) func(json.RawMessage) (json.RawMessage, error) {
	if perm.FromCtx(c).SeeMoney {
		return nil
	}
	return func(j json.RawMessage) (json.RawMessage, error) { return strip(j, keys...) }
}

func chain(fs ...func(json.RawMessage) (json.RawMessage, error)) func(json.RawMessage) (json.RawMessage, error) {
	return func(j json.RawMessage) (json.RawMessage, error) {
		var err error
		for _, f := range fs {
			if f != nil {
				if j, err = f(j); err != nil {
					return nil, err
				}
			}
		}
		return j, nil
	}
}

// fetch loads one row as JSON (404 when not in the org) and applies post.
func fetch(c fiber.Ctx, q db.Querier, sel, from, cond string, id uuid.UUID, post func(json.RawMessage) (json.RawMessage, error)) (json.RawMessage, error) {
	var j json.RawMessage
	err := q.QueryRow(c, `SELECT (`+sel+`)`+from+` WHERE t.id=$1 AND t.org_id=$2 AND `+cond, id, httpx.OrgID(c)).Scan(&j)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, httpx.ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	if post != nil {
		return post(j)
	}
	return j, nil
}

// assignedOnly limits rows to the caller's own entries for visibility=assigned roles.
func assignedOnly(c fiber.Ctx, cond string, args []any) (string, []any) {
	if a := perm.FromCtx(c); !a.IsOwner && a.Visibility == "assigned" {
		args = append(args, a.UserID)
		cond += " AND t.created_by = $" + itoa(len(args)+1)
	}
	return cond, args
}

func (m *Module) page(c fiber.Ctx, spec listquery.Spec, sel, from, cond string, post func(json.RawMessage) (json.RawMessage, error), args ...any) error {
	q, err := listquery.Parse(c.Query, spec)
	if err != nil {
		return httpx.Err(400, "invalid_query", err.Error())
	}
	type row struct {
		J    json.RawMessage
		Sort any
		ID   uuid.UUID
	}
	sql, qargs := q.SQL("SELECT ("+sel+"), "+q.SortColumn()+", t.id"+from, cond, append([]any{httpx.OrgID(c)}, args...)...)
	rows, err := m.d.DB.Query(c, sql, qargs...)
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
		if post != nil {
			if x.J, err = post(x.J); err != nil {
				return err
			}
		}
		out.Items[i] = x.J
	}
	return c.JSON(out)
}

// insertRow inserts v (+ org/created_by/updated_by and a client id) and returns the id.
func insertRow(c fiber.Ctx, tx pgx.Tx, table string, id opt[uuid.UUID], v map[string]any) (uuid.UUID, error) {
	org, by := httpx.OrgID(c), httpx.UserID(c)
	cols, args := []string{"org_id", "created_by", "updated_by"}, []any{org, by, by}
	if id.Set && !id.Null {
		cols, args = append(cols, "id"), append(args, id.V)
	}
	for k, x := range v {
		cols, args = append(cols, k), append(args, x)
	}
	phs := make([]string, len(args))
	for i := range args {
		phs[i] = "$" + itoa(i+1)
	}
	var out uuid.UUID
	err := tx.QueryRow(c, `INSERT INTO `+table+`(`+strings.Join(cols, ",")+`) VALUES (`+strings.Join(phs, ",")+`) RETURNING id`, args...).Scan(&out)
	if err != nil && strings.Contains(err.Error(), "SQLSTATE 23505") {
		return out, httpx.Err(409, "already_exists", "This record already exists")
	}
	if err != nil {
		return out, err
	}
	return out, history.Record(c, tx, history.Entry{OrgID: org, Entity: table, EntityID: out, Op: "create", By: by, Diff: redact(v)})
}

// redact keeps encrypted values out of record_history.
func redact(v map[string]any) map[string]any {
	out := map[string]any{}
	for k, x := range v {
		if strings.HasSuffix(k, "_enc") {
			out[strings.TrimSuffix(k, "_enc")] = "changed"
			continue
		}
		out[k] = x
	}
	return out
}

// tx runs fn in a transaction and sends its JSON with status.
func (m *Module) tx(c fiber.Ctx, status int, fn func(tx pgx.Tx) (json.RawMessage, error)) error {
	tx, err := m.d.DB.Begin(c)
	if err != nil {
		return err
	}
	defer tx.Rollback(c)
	j, err := fn(tx)
	if err != nil {
		return err
	}
	if err := tx.Commit(c); err != nil {
		return err
	}
	return sendJSON(c, status, j)
}

// lock loads the version of a live row for update (404 when not in the org).
func lock(c fiber.Ctx, tx pgx.Tx, table string, id uuid.UUID, extra ...any) (int, error) {
	var ver int
	dest := append([]any{&ver}, extra...)
	cols := "version"
	if len(extra) > 0 {
		cols += ", status"
	}
	err := tx.QueryRow(c, `SELECT `+cols+` FROM `+table+` WHERE id=$1 AND org_id=$2 AND deleted_at IS NULL FOR UPDATE`, id, httpx.OrgID(c)).Scan(dest...)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, httpx.ErrNotFound
	}
	return ver, err
}

// updateRow applies v at version (409 with the current row on a stale version).
func updateRow(c fiber.Ctx, tx pgx.Tx, table string, id uuid.UUID, version, cur int, v map[string]any, fetch func(db.Querier, uuid.UUID) (json.RawMessage, error)) error {
	if cur != version {
		j, err := fetch(tx, id)
		if err != nil {
			return err
		}
		return &conflict{j}
	}
	org, by := httpx.OrgID(c), httpx.UserID(c)
	sets, args := []string{"version = version + 1", "updated_by = $3"}, []any{id, org, by}
	for k, x := range v {
		args = append(args, x)
		sets = append(sets, k+" = $"+itoa(len(args)))
	}
	if _, err := tx.Exec(c, `UPDATE `+table+` SET `+strings.Join(sets, ", ")+` WHERE id=$1 AND org_id=$2`, args...); err != nil {
		return err
	}
	return history.Record(c, tx, history.Entry{OrgID: org, Entity: table, EntityID: id, Op: "update", By: by, Diff: redact(v)})
}

// conflict is a stale-version error carrying the current row.
type conflict struct{ current json.RawMessage }

func (e *conflict) Error() string { return "conflict" }

// send409 turns a *conflict into the standard 409 body; other errors pass through.
func send409(c fiber.Ctx, err error) error {
	var cf *conflict
	if errors.As(err, &cf) {
		return c.Status(409).JSON(fiber.Map{"error": httpx.ErrConflict, "current": cf.current})
	}
	return err
}

// softDelete marks a row deleted; before runs in the same tx (status must allow it).
func (m *Module) softDelete(c fiber.Ctx, table string, before func(tx pgx.Tx, id uuid.UUID) error) error {
	id, err := idParam(c, "id")
	if err != nil {
		return err
	}
	org, by := httpx.OrgID(c), httpx.UserID(c)
	tx, err := m.d.DB.Begin(c)
	if err != nil {
		return err
	}
	defer tx.Rollback(c)
	if _, err := lock(c, tx, table, id); err != nil {
		return err
	}
	if before != nil {
		if err := before(tx, id); err != nil {
			return err
		}
	}
	if _, err := tx.Exec(c, `UPDATE `+table+` SET deleted_at=now(), updated_by=$3, version=version+1 WHERE id=$1 AND org_id=$2`, id, org, by); err != nil {
		return err
	}
	if err := approvals.Cancel(c, tx, table, id); err != nil {
		return err
	}
	if err := history.Record(c, tx, history.Entry{OrgID: org, Entity: table, EntityID: id, Op: "delete", By: by}); err != nil {
		return err
	}
	if err := tx.Commit(c); err != nil {
		return err
	}
	return c.SendStatus(204)
}

// encryptPhone validates and encrypts an optional phone into v[key].
func (m *Module) encryptPhone(o opt[string], key string, f map[string]string, v map[string]any) error {
	if !o.Set {
		return nil
	}
	p := strings.TrimSpace(o.V)
	switch {
	case o.Null || p == "":
		v[key] = nil
	case !phoneRe.MatchString(p):
		f[strings.TrimSuffix(key, "_enc")] = "invalid"
	default:
		enc, err := m.d.Keys.Encrypt([]byte(p))
		if err != nil {
			return err
		}
		v[key] = enc
	}
	return nil
}

// decrypt swaps base64 ciphertext keys (<name>_enc) for plain values (<name>).
func (m *Module) decrypt(keys ...string) func(json.RawMessage) (json.RawMessage, error) {
	return func(j json.RawMessage) (json.RawMessage, error) {
		var row map[string]any
		if err := json.Unmarshal(j, &row); err != nil {
			return nil, err
		}
		for _, k := range keys {
			row[k] = nil
			if s, ok := row[k+"_enc"].(string); ok && s != "" {
				if b, err := base64.StdEncoding.DecodeString(strings.ReplaceAll(s, "\n", "")); err == nil {
					if pt, err := m.d.Keys.Decrypt(b); err == nil {
						row[k] = string(pt)
					}
				}
			}
			delete(row, k+"_enc")
		}
		return json.Marshal(row)
	}
}

// inOrg checks that id is a live row of table in the caller's org.
func inOrg(c fiber.Ctx, q db.Querier, table string, id uuid.UUID) (bool, error) {
	return exists(c, q, `SELECT 1 FROM `+table+` WHERE id=$1 AND org_id=$2 AND deleted_at IS NULL`, id, httpx.OrgID(c))
}

func lookupOK(c fiber.Ctx, q db.Querier, list string, id uuid.UUID) (bool, error) {
	return exists(c, q, `SELECT 1 FROM lookup_values WHERE id=$1 AND list_key=$2 AND active AND merged_into IS NULL`, id, list)
}
