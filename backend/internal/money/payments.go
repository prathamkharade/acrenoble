package money

import (
	"context"
	"encoding/json"
	"math"
	"slices"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"app/internal/approvals"
	"app/internal/platform/db"
	"app/internal/platform/httpx"
	"app/internal/platform/listquery"
	"app/internal/platform/perm"
)

// Payments to (out) or from (in) a party. An outgoing payment may be allocated to that
// party's purchases: once posted, each allocation raises purchases.paid (a received purchase
// paid in full becomes `paid`); deleting a posted payment takes the allocations back.
// An incoming payment may be allocated to that buyer's confirmed sales (raises sales.paid; paid
// in full → `paid`). Outgoing payments over a `payment` rule wait for approval.
// M10c-B5: one payment may mix purchase and sale allocations to net off a party that is both
// supplier and buyer: for `out`, purchases count up and sales count down (they owe us that much
// less), the reverse for `in`; the net must be ≥ 0 and ≤ the amount. Payments can be edited
// (PATCH): the old allocations are taken back, the new ones checked and posted (or re-approved).

var payMethods = []string{"cash", "bank", "upi", "cheque"}

type allocation struct {
	PurchaseID *uuid.UUID `json:"purchase_id,omitempty"`
	SaleID     *uuid.UUID `json:"sale_id,omitempty"`
	BillID     *uuid.UUID `json:"bill_id,omitempty"` // M13-B6: an electricity bill of this provider (out only)
	Amount     float64    `json:"amount"`
	// M13-B2: a loan (in = disbursement, out = repayment); principal/interest are written by the loan replay
	LoanID     *uuid.UUID `json:"loan_id,omitempty"`
	Principal  *float64   `json:"principal,omitempty"`
	Interest   *float64   `json:"interest,omitempty"`
	Prepay     bool       `json:"prepay,omitempty"`
	Reschedule string     `json:"reschedule,omitempty"`
}

type paymentIn struct {
	ID          opt[uuid.UUID] `json:"id"`
	PartyID     uuid.UUID      `json:"party_id"`
	Direction   string         `json:"direction"`
	Amount      opt[float64]   `json:"amount"`
	Date        opt[string]    `json:"date"`
	Method      opt[string]    `json:"method"`
	Ref         opt[string]    `json:"ref"`
	Notes       opt[string]    `json:"notes"`
	Allocations []allocation   `json:"allocations"`
	Version     int            `json:"version"`
}

const paymentSel = `to_jsonb(t) - 'org_id' || jsonb_build_object('party_name', pa.name,
	'approval_id', (SELECT ap.id FROM approvals ap WHERE ap.entity_type='payments' AND ap.entity_id=t.id AND ap.status='pending'))`
const paymentFrom = ` FROM payments t JOIN parties pa ON pa.id=t.party_id`

func (m *Module) fetchPayment(c fiber.Ctx, q db.Querier, id uuid.UUID) (json.RawMessage, error) {
	return fetch(c, q, paymentSel, paymentFrom, "t.deleted_at IS NULL", id, moneyPost(c, "amount", "allocations"))
}

var paymentSpec = listquery.Spec{
	Filters: map[string]listquery.Field{"party_id": {Column: "t.party_id", Type: listquery.UUID}, "direction": {Column: "t.direction", Type: listquery.Text},
		"status": {Column: "t.status", Type: listquery.Text}, "date": {Column: "t.date", Type: listquery.Time}},
	Sorts:       map[string]listquery.Field{"date": {Column: "t.date", Type: listquery.Time}, "updated_at": {Column: "t.updated_at", Type: listquery.Time}},
	DefaultSort: "-date", IDColumn: "t.id",
}

func (m *Module) listPayments(c fiber.Ctx) error {
	return m.page(c, paymentSpec, paymentSel, paymentFrom, "t.org_id = $1 AND t.deleted_at IS NULL", moneyPost(c, "amount", "allocations"))
}

func (m *Module) getPayment(c fiber.Ctx) error {
	id, err := idParam(c, "id")
	if err != nil {
		return err
	}
	j, err := m.fetchPayment(c, m.d.DB, id)
	if err != nil {
		return err
	}
	return sendJSON(c, 200, j)
}

func (m *Module) createPayment(c fiber.Ctx) error {
	var in paymentIn
	if err := c.Bind().Body(&in); err != nil {
		return bad()
	}
	a := perm.FromCtx(c)
	if !a.SeeMoney {
		return httpx.Err(403, "forbidden", "You cannot record money")
	}
	f, v := map[string]string{}, map[string]any{}
	if in.Direction != "in" && in.Direction != "out" {
		f["direction"] = "invalid"
	}
	amountField(in.Amount, true, f, v)
	if err := dateField(c, m.d.DB, in.Date, true, "date", f, v); err != nil {
		return err
	}
	if in.Method.Set {
		if !in.Method.Null && !slices.Contains(payMethods, in.Method.V) {
			f["method"] = "invalid"
		}
		v["method"] = in.Method.val()
	}
	text(in.Ref, "ref", 120, f, v)
	text(in.Notes, "notes", 2000, f, v)
	if ok, err := inOrg(c, m.d.DB, "parties", in.PartyID); err != nil {
		return err
	} else if !ok {
		f["party_id"] = "invalid"
	}
	if len(in.Allocations) > 50 {
		f["allocations"] = "too_long"
	}
	if len(f) > 0 {
		return validation(f)
	}
	amount := v["amount"].(float64)
	return m.tx(c, 201, func(tx pgx.Tx) (json.RawMessage, error) {
		allocs, err := checkAllocations(c, tx, in.PartyID, in.Direction, amount, in.Allocations)
		if err != nil {
			return nil, err
		}
		v["party_id"], v["direction"], v["allocations"] = in.PartyID, in.Direction, allocs
		id, err := insertRow(c, tx, "payments", in.ID, v)
		if err != nil {
			return nil, err
		}
		pending := false
		if in.Direction == "out" {
			if pending, err = approvals.Request(c, tx, a, approvals.Req{Kind: "payment", EntityType: "payments", EntityID: id,
				Amount: amount, Summary: "Payment out"}); err != nil {
				return nil, err
			}
		}
		if pending {
			_, err = tx.Exec(c, `UPDATE payments SET status='pending' WHERE id=$1`, id)
		} else {
			err = applyAllocations(c, tx, a.OrgID, id, 1)
		}
		if err != nil {
			return nil, err
		}
		return m.fetchPayment(c, tx, id)
	})
}

// checkAllocations: each allocation is one of the party's payable purchases or confirmed sales,
// not over its open amount; the net (allocations in the payment's direction minus the others)
// is between 0 and the amount.
func checkAllocations(c fiber.Ctx, tx pgx.Tx, party uuid.UUID, direction string, amount float64, in []allocation) ([]allocation, error) {
	out := []allocation{}
	sum := 0.0
	seen := map[uuid.UUID]bool{}
	for i, al := range in {
		key := "allocations." + itoa(i)
		if al.LoanID != nil {
			if al.PurchaseID != nil || al.SaleID != nil || al.BillID != nil || seen[*al.LoanID] || al.Amount <= 0 || math.IsInf(al.Amount, 0) || math.IsNaN(al.Amount) {
				return nil, validation(map[string]string{key: "invalid"})
			}
			seen[*al.LoanID] = true
			la, bad := checkLoanAllocation(c, tx, httpx.OrgID(c), party, direction, loanAlloc{LoanID: al.LoanID, Amount: al.Amount,
				Prepay: al.Prepay, Reschedule: al.Reschedule})
			if bad != "" {
				return nil, validation(map[string]string{key: bad})
			}
			al = allocation{LoanID: la.LoanID, Amount: la.Amount, Prepay: la.Prepay, Reschedule: la.Reschedule}
			if direction == "in" {
				p := la.Amount
				al.Principal = &p
			}
			sum += al.Amount
			out = append(out, al)
			continue
		}
		if al.BillID != nil {
			if al.PurchaseID != nil || al.SaleID != nil || direction != "out" || seen[*al.BillID] || !(al.Amount > 0) || math.IsInf(al.Amount, 0) {
				return nil, validation(map[string]string{key: "invalid"})
			}
			seen[*al.BillID] = true
			var open float64
			err := tx.QueryRow(c, `SELECT total-paid FROM utility_bills WHERE id=$1 AND org_id=$2 AND provider_id=$3 AND deleted_at IS NULL FOR UPDATE`,
				*al.BillID, httpx.OrgID(c), party).Scan(&open)
			if err == pgx.ErrNoRows {
				return nil, validation(map[string]string{key: "not_payable"})
			}
			if err != nil {
				return nil, err
			}
			al = allocation{BillID: al.BillID, Amount: math.Round(al.Amount*100) / 100}
			if al.Amount > open+0.005 {
				return nil, validation(map[string]string{key: "over_open_amount"})
			}
			sum += al.Amount
			out = append(out, al)
			continue
		}
		target, table, ok := al.PurchaseID, "purchases", []string{"approved", "ordered", "received"}
		if al.SaleID != nil {
			target, table, ok = al.SaleID, "sales", []string{"confirmed"}
		}
		if target == nil || (al.PurchaseID != nil && al.SaleID != nil) || seen[*target] || al.Amount <= 0 || math.IsInf(al.Amount, 0) {
			return nil, validation(map[string]string{key: "invalid"})
		}
		sign := 1.0
		if (direction == "out") != (al.PurchaseID != nil) {
			sign = -1 // nets off the other way
		}
		seen[*target] = true
		var open float64
		var status string
		err := tx.QueryRow(c, `SELECT total-paid, status FROM `+table+` WHERE id=$1 AND org_id=$2 AND party_id=$3 AND deleted_at IS NULL FOR UPDATE`,
			*target, httpx.OrgID(c), party).Scan(&open, &status)
		if err == pgx.ErrNoRows || (err == nil && !slices.Contains(ok, status)) {
			return nil, validation(map[string]string{key: "not_payable"})
		}
		if err != nil {
			return nil, err
		}
		al.Amount = math.Round(al.Amount*100) / 100
		if al.Amount > open+0.005 {
			return nil, validation(map[string]string{key: "over_open_amount"})
		}
		sum += sign * al.Amount
		out = append(out, al)
	}
	if sum > amount+0.005 {
		return nil, validation(map[string]string{"allocations": "over_amount"})
	}
	if sum < -0.005 {
		return nil, validation(map[string]string{"allocations": "net_negative"})
	}
	return out, nil
}

// updatePayment edits a posted, pending or rejected payment (party and direction stay).
// Allocations, when sent, replace the old ones; an outgoing payment is re-checked against the
// approval rules.
func (m *Module) updatePayment(c fiber.Ctx) error {
	id, err := idParam(c, "id")
	if err != nil {
		return err
	}
	var in struct {
		paymentIn
		Allocations *[]allocation `json:"allocations"`
	}
	if err := c.Bind().Body(&in); err != nil {
		return bad()
	}
	if in.Version == 0 {
		return validation(map[string]string{"version": "required"})
	}
	a := perm.FromCtx(c)
	if !a.SeeMoney {
		return httpx.Err(403, "forbidden", "You cannot record money")
	}
	f, v := map[string]string{}, map[string]any{}
	amountField(in.Amount, false, f, v)
	if err := dateField(c, m.d.DB, in.Date, false, "date", f, v); err != nil {
		return err
	}
	if in.Method.Set {
		if !in.Method.Null && !slices.Contains(payMethods, in.Method.V) {
			f["method"] = "invalid"
		}
		v["method"] = in.Method.val()
	}
	text(in.Ref, "ref", 120, f, v)
	text(in.Notes, "notes", 2000, f, v)
	if in.Allocations != nil && len(*in.Allocations) > 50 {
		f["allocations"] = "too_long"
	}
	if len(f) > 0 {
		return validation(f)
	}
	return send409(c, m.tx(c, 200, func(tx pgx.Tx) (json.RawMessage, error) {
		var status, direction string
		var party uuid.UUID
		var amount float64
		var raw []byte
		cur, err := lock(c, tx, "payments", id, &status)
		if err != nil {
			return nil, err
		}
		if err := refundLocked(c, tx, id); err != nil {
			return nil, err
		}
		if err := tx.QueryRow(c, `SELECT direction, party_id, amount::float8, allocations FROM payments WHERE id=$1`, id).
			Scan(&direction, &party, &amount, &raw); err != nil {
			return nil, err
		}
		if cur != in.Version {
			j, err := m.fetchPayment(c, tx, id)
			if err != nil {
				return nil, err
			}
			return nil, &conflict{j}
		}
		if status == "posted" {
			if err := applyAllocations(c, tx, a.OrgID, id, -1); err != nil {
				return nil, err
			}
		}
		if err := approvals.Cancel(c, tx, "payments", id); err != nil {
			return nil, err
		}
		if x, ok := v["amount"].(float64); ok {
			amount = x
		}
		allocs := []allocation{}
		if in.Allocations != nil {
			allocs = *in.Allocations
		} else if err := json.Unmarshal(raw, &allocs); err != nil {
			return nil, err
		}
		checked, err := checkAllocations(c, tx, party, direction, amount, allocs)
		if err != nil {
			return nil, err
		}
		v["allocations"], v["status"] = checked, "posted"
		fetchFn := func(q db.Querier, id uuid.UUID) (json.RawMessage, error) { return m.fetchPayment(c, q, id) }
		if err := updateRow(c, tx, "payments", id, in.Version, cur, v, fetchFn); err != nil {
			return nil, err
		}
		pending := false
		if direction == "out" {
			if pending, err = approvals.Request(c, tx, a, approvals.Req{Kind: "payment", EntityType: "payments", EntityID: id,
				Amount: amount, Summary: "Payment out (edited)"}); err != nil {
				return nil, err
			}
		}
		if pending {
			_, err = tx.Exec(c, `UPDATE payments SET status='pending' WHERE id=$1`, id)
		} else {
			err = applyAllocations(c, tx, a.OrgID, id, 1)
		}
		if err != nil {
			return nil, err
		}
		return m.fetchPayment(c, tx, id)
	}))
}

// applyAllocations posts (sign 1) or takes back (sign −1) a payment's purchase allocations.
func applyAllocations(ctx context.Context, tx pgx.Tx, org, id uuid.UUID, sign float64) error {
	var raw []byte
	var by *uuid.UUID
	if err := tx.QueryRow(ctx, `SELECT allocations, updated_by FROM payments WHERE id=$1 AND org_id=$2`, id, org).Scan(&raw, &by); err != nil {
		return err
	}
	var allocs []allocation
	if err := json.Unmarshal(raw, &allocs); err != nil {
		return err
	}
	for _, al := range allocs {
		if al.LoanID != nil {
			var skip *uuid.UUID
			if sign < 0 {
				skip = &id
			}
			if err := rebuildLoan(ctx, tx, org, *al.LoanID, skip); err != nil {
				return err
			}
			continue
		}
		if al.BillID != nil {
			if _, err := tx.Exec(ctx, `UPDATE utility_bills SET paid=greatest(paid+$3, 0),
				status=CASE WHEN paid+$3 >= total - 0.005 THEN 'paid' ELSE 'unpaid' END,
				version=version+1, updated_by=$4 WHERE id=$1 AND org_id=$2`, *al.BillID, org, sign*al.Amount, by); err != nil {
				return err
			}
			continue
		}
		if al.SaleID != nil {
			if _, err := tx.Exec(ctx, `UPDATE sales SET paid=greatest(paid+$3, 0),
				status=CASE WHEN status='confirmed' AND paid+$3 >= total THEN 'paid'
				            WHEN status='paid' AND paid+$3 < total THEN 'confirmed' ELSE status END,
				version=version+1, updated_by=$4 WHERE id=$1 AND org_id=$2`, *al.SaleID, org, sign*al.Amount, by); err != nil {
				return err
			}
			continue
		}
		if _, err := tx.Exec(ctx, `UPDATE purchases SET paid=greatest(paid+$3, 0),
			status=CASE WHEN status='received' AND paid+$3 >= total THEN 'paid'
			            WHEN status='paid' AND paid+$3 < total THEN 'received' ELSE status END,
			version=version+1, updated_by=$4 WHERE id=$1 AND org_id=$2`, *al.PurchaseID, org, sign*al.Amount, by); err != nil {
			return err
		}
	}
	return nil
}

// deletePayment takes back a posted payment's allocations.
func (m *Module) deletePayment(c fiber.Ctx) error {
	return m.softDelete(c, "payments", func(tx pgx.Tx, id uuid.UUID) error {
		if err := refundLocked(c, tx, id); err != nil {
			return err
		}
		var status string
		if err := tx.QueryRow(c, `SELECT status FROM payments WHERE id=$1`, id).Scan(&status); err != nil {
			return err
		}
		if status == "posted" {
			return applyAllocations(c, tx, httpx.OrgID(c), id, -1)
		}
		return nil
	})
}

// refundLocked: a refund belongs to its sale return (the sale's paid was lowered with it); it is not edited
// or deleted on its own.
func refundLocked(c fiber.Ctx, tx pgx.Tx, id uuid.UUID) error {
	if ok, err := exists(c, tx, `SELECT 1 FROM payments WHERE id=$1 AND sale_return_id IS NOT NULL`, id); err != nil {
		return err
	} else if ok {
		return httpx.Err(409, "refund_locked", "This refund belongs to a sale return and cannot be changed")
	}
	return nil
}

// payables: what the farm owes each supplier (approved/ordered/received purchases not fully paid).
// Receivables: GET /v1/receivables (sales.go).
func (m *Module) payables(c fiber.Ctx) error {
	if !perm.FromCtx(c).SeeMoney {
		return httpx.Err(403, "forbidden", "You cannot see amounts")
	}
	rows, err := m.d.DB.Query(c, `SELECT pa.id, pa.name, sum(p.total-p.paid)::float8, count(*)::int, min(p.date)::text
		FROM purchases p JOIN parties pa ON pa.id=p.party_id
		WHERE p.org_id=$1 AND p.deleted_at IS NULL AND p.status IN ('approved','ordered','received') AND p.paid < p.total
		GROUP BY pa.id, pa.name ORDER BY 3 DESC LIMIT 500`, httpx.OrgID(c))
	if err != nil {
		return err
	}
	type row struct {
		PartyID   uuid.UUID `json:"party_id"`
		PartyName string    `json:"party_name"`
		Owed      float64   `json:"owed"`
		Purchases int       `json:"purchases"`
		Oldest    string    `json:"oldest_date"`
	}
	items, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (row, error) {
		var x row
		return x, r.Scan(&x.PartyID, &x.PartyName, &x.Owed, &x.Purchases, &x.Oldest)
	})
	if err != nil {
		return err
	}
	if items == nil {
		items = []row{}
	}
	return c.JSON(fiber.Map{"items": items})
}
