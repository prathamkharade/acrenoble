package money

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"slices"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"app/internal/platform/db"
	"app/internal/platform/httpx"
	"app/internal/platform/listquery"
	"app/internal/platform/perm"
)

// Loans (M13-B2, RULES §17 Loans). A loan holds its terms; its schedule (loan_installments) is derived by
// rebuildLoan: generated from the terms and replayed with every posted repayment (loan_schedule.go). Money moves
// only through payments: a payment in from the lender allocated to the loan is a disbursement, a payment out
// allocated to it a repayment ({"loan_id", "amount", "prepay", "reschedule"}); the replay writes each
// repayment's principal/interest split into its allocation and the ledger trigger posts it (Dr loan:<id> /
// Dr interest / Cr cash). Any change to the loan or to one of its payments rebuilds the schedule.

var (
	loanKinds   = []string{"term", "crop", "kcc", "gold", "equipment", "informal"}
	loanMethods = []string{"flat", "reducing", "emi", "bullet"}
	loanStatus  = []string{"active", "closed", "written_off"}
	loanMoney   = []string{"principal", "disbursed", "outstanding", "next_due_amount", "overdue_amount", "installments"}
)

type loanIn struct {
	ID         opt[uuid.UUID] `json:"id"`
	LenderID   opt[uuid.UUID] `json:"lender_id"`
	Kind       opt[string]    `json:"kind"`
	Principal  opt[float64]   `json:"principal"`
	RatePct    opt[float64]   `json:"rate_pct"`
	Method     opt[string]    `json:"method"`
	Tenure     opt[int]       `json:"tenure_months"`
	Moratorium opt[int]       `json:"moratorium_months"`
	StartOn    opt[string]    `json:"start_on"`
	Purpose    opt[string]    `json:"purpose"`
	AssetID    opt[uuid.UUID] `json:"asset_id"`
	DocumentID opt[uuid.UUID] `json:"document_id"`
	Status     opt[string]    `json:"status"`
	Notes      opt[string]    `json:"notes"`
	Version    int            `json:"version"`
}

// loanSel adds the lender, the next installment and what is overdue (unpaid and past its due date).
const loanSel = `to_jsonb(t) - 'org_id' || jsonb_build_object('lender_name', pa.name,
	'next_due_on', (SELECT i.due_on FROM loan_installments i WHERE i.loan_id=t.id AND i.status<>'paid' ORDER BY i.due_on, i.no LIMIT 1),
	'next_due_amount', (SELECT (i.principal+i.interest-i.paid_principal-i.paid_interest)::float8 FROM loan_installments i
		WHERE i.loan_id=t.id AND i.status<>'paid' ORDER BY i.due_on, i.no LIMIT 1),
	'overdue_amount', (SELECT coalesce(sum(i.principal+i.interest-i.paid_principal-i.paid_interest), 0)::float8 FROM loan_installments i
		WHERE i.loan_id=t.id AND i.status<>'paid' AND i.due_on < org_today(t.org_id)),
	'payments', (SELECT count(*) FROM payments y WHERE y.org_id=t.org_id AND y.deleted_at IS NULL
		AND y.allocations @> jsonb_build_array(jsonb_build_object('loan_id', t.id))))`
const loanFrom = ` FROM loans t JOIN parties pa ON pa.id=t.lender_id`

const instSel = `SELECT coalesce(jsonb_agg(jsonb_build_object('id', i.id, 'no', i.no, 'due_on', i.due_on, 'principal', i.principal,
	'interest', i.interest, 'paid_principal', i.paid_principal, 'paid_interest', i.paid_interest, 'paid_on', i.paid_on,
	'prepayment', i.prepayment,
	'status', CASE WHEN i.status<>'paid' AND i.due_on < org_today(i.org_id) THEN 'overdue' ELSE i.status END) ORDER BY i.no), '[]')
	FROM loan_installments i WHERE i.loan_id=$1`

func (m *Module) fetchLoan(c fiber.Ctx, q db.Querier, id uuid.UUID, withSchedule bool) (json.RawMessage, error) {
	post := moneyPost(c, loanMoney...)
	j, err := fetch(c, q, loanSel, loanFrom, "t.deleted_at IS NULL", id, nil)
	if err != nil || !withSchedule {
		if err == nil && post != nil {
			return post(j)
		}
		return j, err
	}
	var row map[string]json.RawMessage
	if err := json.Unmarshal(j, &row); err != nil {
		return nil, err
	}
	var inst json.RawMessage
	if err := q.QueryRow(c, instSel, id).Scan(&inst); err != nil {
		return nil, err
	}
	row["installments"] = inst
	if j, err = json.Marshal(row); err != nil {
		return nil, err
	}
	if post != nil {
		return post(j)
	}
	return j, nil
}

var loanSpec = listquery.Spec{
	Filters: map[string]listquery.Field{"lender_id": {Column: "t.lender_id", Type: listquery.UUID}, "status": {Column: "t.status", Type: listquery.Text},
		"kind": {Column: "t.kind", Type: listquery.Text}},
	Sorts:       map[string]listquery.Field{"start_on": {Column: "t.start_on", Type: listquery.Time}, "updated_at": {Column: "t.updated_at", Type: listquery.Time}},
	DefaultSort: "-start_on", IDColumn: "t.id",
}

func (m *Module) listLoans(c fiber.Ctx) error {
	return m.page(c, loanSpec, loanSel, loanFrom, "t.org_id = $1 AND t.deleted_at IS NULL", moneyPost(c, loanMoney...))
}

func (m *Module) getLoan(c fiber.Ctx) error {
	id, err := idParam(c, "id")
	if err != nil {
		return err
	}
	j, err := m.fetchLoan(c, m.d.DB, id, true)
	if err != nil {
		return err
	}
	return sendJSON(c, 200, j)
}

// checkLoan validates the terms; on update cur holds the stored ones (merged for the cross-field checks).
func (m *Module) checkLoan(c fiber.Ctx, in *loanIn, creating bool, cur *loanTerms) (map[string]any, error) {
	f, v := map[string]string{}, map[string]any{}
	q := m.d.DB
	if in.LenderID.Set || creating {
		if !in.LenderID.Set || in.LenderID.Null {
			f["lender_id"] = "required"
		} else if ok, err := inOrg(c, q, "parties", in.LenderID.V); err != nil {
			return nil, err
		} else if !ok {
			f["lender_id"] = "invalid"
		} else {
			v["lender_id"] = in.LenderID.V
		}
	}
	enum := func(o opt[string], key string, list []string) {
		if o.Set {
			if o.Null || !slices.Contains(list, o.V) {
				f[key] = "invalid"
			} else {
				v[key] = o.V
			}
		}
	}
	enum(in.Kind, "kind", loanKinds)
	enum(in.Method, "method", loanMethods)
	enum(in.Status, "status", loanStatus)
	if creating && !in.Method.Set {
		f["method"] = "required"
	}
	if in.Principal.Set || creating {
		if !in.Principal.Set || in.Principal.Null || in.Principal.V <= 0 || in.Principal.V > 1e12 || math.IsNaN(in.Principal.V) {
			f["principal"] = "invalid"
		} else {
			v["principal"] = r2(in.Principal.V)
		}
	}
	if in.RatePct.Set || creating {
		if !in.RatePct.Set || in.RatePct.Null || in.RatePct.V < 0 || in.RatePct.V > 100 || math.IsNaN(in.RatePct.V) {
			f["rate_pct"] = "invalid"
		} else {
			v["rate_pct"] = in.RatePct.V
		}
	}
	if in.Tenure.Set || creating {
		if !in.Tenure.Set || in.Tenure.Null || in.Tenure.V < 1 || in.Tenure.V > 480 {
			f["tenure_months"] = "invalid"
		} else {
			v["tenure_months"] = in.Tenure.V
		}
	}
	if in.Moratorium.Set {
		if in.Moratorium.Null || in.Moratorium.V < 0 || in.Moratorium.V > 479 {
			f["moratorium_months"] = "invalid"
		} else {
			v["moratorium_months"] = in.Moratorium.V
		}
	}
	if in.StartOn.Set || creating {
		if err := dateField(c, q, in.StartOn, creating, "start_on", f, v); err != nil {
			return nil, err
		}
	}
	text(in.Purpose, "purpose", 200, f, v)
	text(in.Notes, "notes", 2000, f, v)
	for _, ref := range []struct {
		o          opt[uuid.UUID]
		key, table string
	}{{in.AssetID, "asset_id", "assets"}, {in.DocumentID, "document_id", "documents"}} {
		if !ref.o.Set {
			continue
		}
		if !ref.o.Null {
			if ok, err := inOrg(c, q, ref.table, ref.o.V); err != nil {
				return nil, err
			} else if !ok {
				f[ref.key] = "invalid"
			}
		}
		v[ref.key] = ref.o.val()
	}
	ten, mor := 0, 0
	if cur != nil {
		ten, mor = cur.Tenure, cur.Moratorium
	}
	if x, ok := v["tenure_months"].(int); ok {
		ten = x
	}
	if x, ok := v["moratorium_months"].(int); ok {
		mor = x
	}
	if ten > 0 && mor >= ten {
		f["moratorium_months"] = "not_below_tenure"
	}
	if len(f) > 0 {
		return nil, validation(f)
	}
	return v, nil
}

func (m *Module) createLoan(c fiber.Ctx) error {
	var in loanIn
	if err := c.Bind().Body(&in); err != nil {
		return bad()
	}
	if !perm.FromCtx(c).SeeMoney {
		return httpx.Err(403, "forbidden", "You cannot record money")
	}
	v, err := m.checkLoan(c, &in, true, nil)
	if err != nil {
		return err
	}
	return m.tx(c, 201, func(tx pgx.Tx) (json.RawMessage, error) {
		id, err := insertRow(c, tx, "loans", in.ID, v)
		if err != nil {
			return nil, err
		}
		if err := rebuildLoan(c, tx, httpx.OrgID(c), id, nil); err != nil {
			return nil, err
		}
		return m.fetchLoan(c, tx, id, true)
	})
}

func (m *Module) updateLoan(c fiber.Ctx) error {
	id, err := idParam(c, "id")
	if err != nil {
		return err
	}
	var in loanIn
	if err := c.Bind().Body(&in); err != nil {
		return bad()
	}
	if in.Version == 0 {
		return validation(map[string]string{"version": "required"})
	}
	if !perm.FromCtx(c).SeeMoney {
		return httpx.Err(403, "forbidden", "You cannot record money")
	}
	org := httpx.OrgID(c)
	cur, lender, err := loadLoan(c, m.d.DB, org, id)
	if err != nil {
		return err
	}
	v, err := m.checkLoan(c, &in, false, &cur)
	if err != nil {
		return err
	}
	return send409(c, m.tx(c, 200, func(tx pgx.Tx) (json.RawMessage, error) {
		ver, err := lock(c, tx, "loans", id)
		if err != nil {
			return nil, err
		}
		if l, ok := v["lender_id"].(uuid.UUID); ok && l != lender {
			if n, err := loanPayments(c, tx, org, id); err != nil {
				return nil, err
			} else if n > 0 {
				return nil, validation(map[string]string{"lender_id": "has_payments"})
			}
		}
		fetchFn := func(q db.Querier, id uuid.UUID) (json.RawMessage, error) { return m.fetchLoan(c, q, id, true) }
		if err := updateRow(c, tx, "loans", id, in.Version, ver, v, fetchFn); err != nil {
			return nil, err
		}
		if err := rebuildLoan(c, tx, org, id, nil); err != nil {
			return nil, err
		}
		return m.fetchLoan(c, tx, id, true)
	}))
}

// deleteLoan: only a loan with no payments (delete those first).
func (m *Module) deleteLoan(c fiber.Ctx) error {
	return m.softDelete(c, "loans", func(tx pgx.Tx, id uuid.UUID) error {
		n, err := loanPayments(c, tx, httpx.OrgID(c), id)
		if err != nil {
			return err
		}
		if n > 0 {
			return httpx.Err(409, "loan_has_payments", "Delete this loan's payments first")
		}
		_, err = tx.Exec(c, `DELETE FROM loan_installments WHERE loan_id=$1`, id)
		return err
	})
}

// previewLoan returns the schedule the terms would give (the loan form shows it before saving).
func (m *Module) previewLoan(c fiber.Ctx) error {
	var in loanIn
	if err := c.Bind().Body(&in); err != nil {
		return bad()
	}
	if !in.Moratorium.Set {
		in.Moratorium = opt[int]{Set: true}
	}
	in.LenderID = opt[uuid.UUID]{}
	f := map[string]string{}
	t := loanTerms{Principal: in.Principal.V, RatePct: in.RatePct.V, Method: in.Method.V, Tenure: in.Tenure.V, Moratorium: in.Moratorium.V}
	if in.Principal.V <= 0 || in.Principal.V > 1e12 {
		f["principal"] = "invalid"
	}
	if in.RatePct.V < 0 || in.RatePct.V > 100 {
		f["rate_pct"] = "invalid"
	}
	if !slices.Contains(loanMethods, t.Method) {
		f["method"] = "invalid"
	}
	if t.Tenure < 1 || t.Tenure > 480 {
		f["tenure_months"] = "invalid"
	}
	if t.Moratorium < 0 || t.Moratorium >= max(t.Tenure, 1) {
		f["moratorium_months"] = "not_below_tenure"
	}
	start, err := time.Parse("2006-01-02", in.StartOn.V)
	if err != nil {
		f["start_on"] = "invalid"
	}
	if len(f) > 0 {
		return validation(f)
	}
	t.Principal, t.Start = r2(t.Principal), start
	type line struct {
		No        int     `json:"no"`
		DueOn     string  `json:"due_on"`
		Principal float64 `json:"principal"`
		Interest  float64 `json:"interest"`
	}
	out := []line{}
	ti := 0.0
	for _, x := range loanSchedule(t) {
		out = append(out, line{x.No, x.Due.Format("2006-01-02"), x.Principal, x.Interest})
		ti = r2(ti + x.Interest)
	}
	return c.JSON(fiber.Map{"installments": out, "total_interest": ti, "total": r2(t.Principal + ti)})
}

func loanPayments(ctx context.Context, q db.Querier, org, id uuid.UUID) (int, error) {
	var n int
	err := q.QueryRow(ctx, `SELECT count(*) FROM payments WHERE org_id=$1 AND deleted_at IS NULL
		AND allocations @> jsonb_build_array(jsonb_build_object('loan_id', $2::uuid))`, org, id).Scan(&n)
	return n, err
}

func loadLoan(ctx context.Context, q db.Querier, org, id uuid.UUID) (loanTerms, uuid.UUID, error) {
	var t loanTerms
	var lender uuid.UUID
	err := q.QueryRow(ctx, `SELECT principal::float8, rate_pct::float8, method, tenure_months, moratorium_months, start_on, lender_id
		FROM loans WHERE id=$1 AND org_id=$2 AND deleted_at IS NULL`, id, org).
		Scan(&t.Principal, &t.RatePct, &t.Method, &t.Tenure, &t.Moratorium, &t.Start, &lender)
	if errors.Is(err, pgx.ErrNoRows) {
		return t, lender, httpx.ErrNotFound
	}
	return t, lender, err
}

// loanAlloc is a payment allocation to a loan as stored in payments.allocations.
type loanAlloc struct {
	LoanID     *uuid.UUID `json:"loan_id,omitempty"`
	Amount     float64    `json:"amount"`
	Principal  float64    `json:"principal"`
	Interest   float64    `json:"interest"`
	Prepay     bool       `json:"prepay,omitempty"`
	Reschedule string     `json:"reschedule,omitempty"`
}

// rebuildLoan regenerates a loan's schedule, replays its posted repayments (skipping payment `skip`, one being
// taken back), writes each repayment's principal/interest split into its allocation and refreshes the cached
// totals. A payment worth more than the loan can take → 422 allocations over_open_amount.
func rebuildLoan(ctx context.Context, tx pgx.Tx, org, id uuid.UUID, skip *uuid.UUID) error {
	t, _, err := loadLoan(ctx, tx, org, id)
	if errors.Is(err, httpx.ErrNotFound) {
		return nil // deleted: nothing to keep in step
	}
	if err != nil {
		return err
	}
	rows, err := tx.Query(ctx, `SELECT y.id, y.direction, y.date, a.x FROM payments y, jsonb_array_elements(y.allocations) a(x)
		WHERE y.org_id=$1 AND y.deleted_at IS NULL AND y.status='posted' AND a.x->>'loan_id' = $2::text
		  AND ($3::uuid IS NULL OR y.id <> $3)
		ORDER BY y.date, y.created_at, y.id FOR UPDATE OF y`, org, id, skip)
	if err != nil {
		return err
	}
	type payRow struct {
		id    uuid.UUID
		dir   string
		date  time.Time
		alloc loanAlloc
	}
	pays, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (payRow, error) {
		var x payRow
		var raw []byte
		if err := r.Scan(&x.id, &x.dir, &x.date, &raw); err != nil {
			return x, err
		}
		return x, json.Unmarshal(raw, &x.alloc)
	})
	if err != nil {
		return err
	}
	disbursed := 0.0
	var reps []repayment
	var repIDs []uuid.UUID
	for _, p := range pays {
		if p.dir == "in" {
			disbursed = r2(disbursed + p.alloc.Amount)
			continue
		}
		reps = append(reps, repayment{Date: p.date, Amount: p.alloc.Amount, Prepay: p.alloc.Prepay, Reschedule: p.alloc.Reschedule})
		repIDs = append(repIDs, p.id)
	}
	if disbursed > t.Principal+0.005 {
		return validation(map[string]string{"allocations": "over_open_amount", "principal": "below_disbursed"})
	}
	insts := replayLoan(t, reps)
	for i, r := range reps {
		if r.Left > 0.005 {
			return validation(map[string]string{"allocations": "over_open_amount"})
		}
		// write the split back into the allocation (no version bump: it is derived, not an edit)
		if _, err := tx.Exec(ctx, `UPDATE payments SET allocations = (SELECT jsonb_agg(CASE WHEN a->>'loan_id' = $2::text
				THEN a || jsonb_build_object('principal', $3::numeric, 'interest', $4::numeric) ELSE a END ORDER BY o)
				FROM jsonb_array_elements(allocations) WITH ORDINALITY e(a, o))
			WHERE id=$1 AND EXISTS (SELECT 1 FROM jsonb_array_elements(allocations) a WHERE a->>'loan_id' = $2::text
				AND ((a->>'principal')::numeric IS DISTINCT FROM $3::numeric OR (a->>'interest')::numeric IS DISTINCT FROM $4::numeric))`,
			repIDs[i], id, r.Principal, r.Interest); err != nil {
			return err
		}
	}
	if _, err := tx.Exec(ctx, `DELETE FROM loan_installments WHERE loan_id=$1`, id); err != nil {
		return err
	}
	outstanding := 0.0
	nos, dues, ps, is, pps, pis, status := []int{}, []time.Time{}, []float64{}, []float64{}, []float64{}, []float64{}, []string{}
	paidOn, pre := []*time.Time{}, []bool{}
	for _, x := range insts {
		st := "due"
		switch {
		case x.PaidOn != nil:
			st = "paid"
		case x.PaidPrincipal > 0 || x.PaidInterest > 0:
			st = "part"
		}
		outstanding = r2(outstanding + x.Principal - x.PaidPrincipal)
		nos, dues, ps, is, pps, pis = append(nos, x.No), append(dues, x.Due), append(ps, x.Principal), append(is, x.Interest), append(pps, x.PaidPrincipal), append(pis, x.PaidInterest)
		status, paidOn, pre = append(status, st), append(paidOn, x.PaidOn), append(pre, x.Prepayment)
	}
	if _, err := tx.Exec(ctx, `INSERT INTO loan_installments(org_id, loan_id, no, due_on, principal, interest, paid_principal, paid_interest, status, paid_on, prepayment)
		SELECT $1, $2, * FROM unnest($3::int[], $4::date[], $5::numeric[], $6::numeric[], $7::numeric[], $8::numeric[], $9::text[], $10::date[], $11::bool[])`,
		org, id, nos, dues, ps, is, pps, pis, status, paidOn, pre); err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `UPDATE loans SET disbursed=$3::numeric, outstanding=$4::numeric,
		status = CASE WHEN status='active' AND $4::numeric <= 0.005 AND $3::numeric > 0 THEN 'closed'
		              WHEN status='closed' AND $4::numeric > 0.005 THEN 'active' ELSE status END
		WHERE id=$1 AND org_id=$2`, id, org, disbursed, outstanding)
	return err
}

// checkLoanAllocation validates one allocation to a loan: the party is the lender; a disbursement (in) is at
// most the principal not yet received, a repayment (out) at most what the schedule still holds (a prepayment:
// what is due plus the outstanding principal). The replay re-checks it in order (rebuildLoan).
func checkLoanAllocation(ctx context.Context, tx pgx.Tx, org, party uuid.UUID, direction string, al loanAlloc) (loanAlloc, string) {
	var lender uuid.UUID
	var principal, disbursed, open, dueOpen, outstanding float64
	var status string
	err := tx.QueryRow(ctx, `SELECT l.lender_id, l.principal::float8, l.disbursed::float8, l.status,
			coalesce((SELECT sum(i.principal+i.interest-i.paid_principal-i.paid_interest) FROM loan_installments i WHERE i.loan_id=l.id), 0)::float8,
			coalesce((SELECT sum(i.principal+i.interest-i.paid_principal-i.paid_interest) FROM loan_installments i
				WHERE i.loan_id=l.id AND i.due_on <= org_today(l.org_id)), 0)::float8,
			l.outstanding::float8
		FROM loans l WHERE l.id=$1 AND l.org_id=$2 AND l.deleted_at IS NULL FOR UPDATE`, *al.LoanID, org).
		Scan(&lender, &principal, &disbursed, &status, &open, &dueOpen, &outstanding)
	if err != nil || lender != party || status == "written_off" {
		return al, "not_payable"
	}
	al.Amount = r2(al.Amount)
	al.Principal, al.Interest = 0, 0
	if al.Reschedule != "" && al.Reschedule != "tenure" && al.Reschedule != "emi" {
		return al, "invalid"
	}
	if direction == "in" {
		al.Prepay, al.Reschedule = false, ""
		if al.Amount > principal-disbursed+0.005 {
			return al, "over_open_amount"
		}
		al.Principal = al.Amount
		return al, ""
	}
	limit := open
	if al.Prepay {
		limit = math.Max(open, dueOpen+outstanding)
	}
	if al.Amount > limit+0.005 {
		return al, "over_open_amount"
	}
	return al, ""
}
