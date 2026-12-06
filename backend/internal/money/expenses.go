package money

import (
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

// Expenses: day-to-day spending not bought as stock (fuel at the pump, repairs, transport…).
// An optional cost target (farm, field or crop batch) feeds cost per crop/field in M8; the
// farm is derived so scoped members see only their farms' expenses. Over an `expense`
// approval rule the expense stays pending and does not count as spent.

var (
	targetTypes = map[string]string{"farm": "farms", "field": "fields", "crop_batch": "crop_batches"}
	expMethods  = []string{"cash", "bank", "upi", "credit"}
)

type expenseIn struct {
	ID         opt[uuid.UUID] `json:"id"`
	Date       opt[string]    `json:"date"`
	Category   opt[uuid.UUID] `json:"category"`
	Amount     opt[float64]   `json:"amount"`
	PartyID    opt[uuid.UUID] `json:"party_id"`
	PaidBy     opt[uuid.UUID] `json:"paid_by"`
	Method     opt[string]    `json:"method"`
	TargetType opt[string]    `json:"target_type"`
	TargetID   opt[uuid.UUID] `json:"target_id"`
	Notes      opt[string]    `json:"notes"`
	DeviceTime opt[string]    `json:"device_time"`
	Version    int            `json:"version"`
}

// checkTarget validates target_type/target_id together and derives farm_id.
func checkTarget(c fiber.Ctx, q db.Querier, tt opt[string], tid opt[uuid.UUID], f map[string]string, v map[string]any) error {
	if !tt.Set && !tid.Set {
		return nil
	}
	if tt.Null || tt.V == "" || tid.Null {
		v["target_type"], v["target_id"], v["farm_id"] = nil, nil, nil
		return nil
	}
	table, ok := targetTypes[tt.V]
	if !ok || !tid.Set {
		f["target_type"] = "invalid"
		return nil
	}
	var farm uuid.UUID
	farmCol := "farm_id"
	if table == "farms" {
		farmCol = "id"
	}
	err := q.QueryRow(c, `SELECT `+farmCol+` FROM `+table+` WHERE id=$1 AND org_id=$2 AND deleted_at IS NULL`, tid.V, httpx.OrgID(c)).Scan(&farm)
	if err == pgx.ErrNoRows {
		f["target_id"] = "invalid"
		return nil
	}
	if err != nil {
		return err
	}
	v["target_type"], v["target_id"], v["farm_id"] = tt.V, tid.V, farm
	return nil
}

func amountField(o opt[float64], creating bool, f map[string]string, v map[string]any) {
	if !o.Set && !creating {
		return
	}
	if !o.Set || o.Null || o.V <= 0 || math.IsInf(o.V, 0) || o.V > 1e12 {
		f["amount"] = "invalid"
		return
	}
	v["amount"] = math.Round(o.V*100) / 100
}

func (m *Module) checkExpense(c fiber.Ctx, in *expenseIn, creating bool) (map[string]any, error) {
	f, v := map[string]string{}, map[string]any{}
	q := m.d.DB
	if err := dateField(c, q, in.Date, creating, "date", f, v); err != nil {
		return nil, err
	}
	amountField(in.Amount, creating, f, v)
	if in.Category.Set || creating {
		ok, err := lookupOK(c, q, "expense_category", in.Category.V)
		if err != nil {
			return nil, err
		}
		if !in.Category.Set || in.Category.Null || !ok {
			f["category"] = "required"
		}
		v["category"] = in.Category.V
	}
	if in.PartyID.Set {
		if !in.PartyID.Null {
			if ok, err := inOrg(c, q, "parties", in.PartyID.V); err != nil {
				return nil, err
			} else if !ok {
				f["party_id"] = "invalid"
			}
		}
		v["party_id"] = in.PartyID.val()
	}
	if in.PaidBy.Set {
		if !in.PaidBy.Null {
			if ok, err := exists(c, q, `SELECT 1 FROM memberships WHERE user_id=$1 AND org_id=$2`, in.PaidBy.V, httpx.OrgID(c)); err != nil {
				return nil, err
			} else if !ok {
				f["paid_by"] = "invalid"
			}
		}
		v["paid_by"] = in.PaidBy.val()
	} else if creating {
		v["paid_by"] = httpx.UserID(c)
	}
	if in.Method.Set {
		if !in.Method.Null && !slices.Contains(expMethods, in.Method.V) {
			f["method"] = "invalid"
		}
		v["method"] = in.Method.val()
	}
	text(in.Notes, "notes", 2000, f, v)
	deviceTime(in.DeviceTime, v)
	if err := checkTarget(c, q, in.TargetType, in.TargetID, f, v); err != nil {
		return nil, err
	}
	if len(f) > 0 {
		return nil, validation(f)
	}
	return v, nil
}

const expenseSel = `to_jsonb(t) - 'org_id' || jsonb_build_object('party_name', pa.name, 'paid_by_name', u.name,
	'approval_id', (SELECT ap.id FROM approvals ap WHERE ap.entity_type='expenses' AND ap.entity_id=t.id AND ap.status='pending'))`
const expenseFrom = ` FROM expenses t LEFT JOIN parties pa ON pa.id=t.party_id LEFT JOIN users u ON u.id=t.paid_by`

func (m *Module) fetchExpense(c fiber.Ctx, q db.Querier, id uuid.UUID) (json.RawMessage, error) {
	return fetch(c, q, expenseSel, expenseFrom, "t.deleted_at IS NULL", id, moneyPost(c, "amount"))
}

var expenseSpec = listquery.Spec{
	Filters: map[string]listquery.Field{"category": {Column: "t.category", Type: listquery.UUID}, "date": {Column: "t.date", Type: listquery.Time},
		"status": {Column: "t.status", Type: listquery.Text}, "target_type": {Column: "t.target_type", Type: listquery.Text},
		"target_id": {Column: "t.target_id", Type: listquery.UUID}, "farm_id": {Column: "t.farm_id", Type: listquery.UUID},
		"party_id": {Column: "t.party_id", Type: listquery.UUID}},
	Sorts:       map[string]listquery.Field{"date": {Column: "t.date", Type: listquery.Time}, "updated_at": {Column: "t.updated_at", Type: listquery.Time}},
	DefaultSort: "-date", IDColumn: "t.id",
}

func (m *Module) listExpenses(c fiber.Ctx) error {
	cond, args := "t.org_id = $1 AND t.deleted_at IS NULL", []any{}
	cond, args = assignedOnly(c, cond, args)
	if s, sa := perm.ScopeSQL(perm.FromCtx(c), perm.ScopeCols{Farm: "t.farm_id"}, len(args)+2); s != "" {
		cond, args = cond+" AND "+s, append(args, sa...)
	}
	return m.page(c, expenseSpec, expenseSel, expenseFrom, cond, moneyPost(c, "amount"), args...)
}

func (m *Module) getExpense(c fiber.Ctx) error {
	id, err := idParam(c, "id")
	if err != nil {
		return err
	}
	j, err := m.fetchExpense(c, m.d.DB, id)
	if err != nil {
		return err
	}
	return sendJSON(c, 200, j)
}

// requestExpense opens an approval when a rule matches and sets the status.
func requestExpense(c fiber.Ctx, tx pgx.Tx, id uuid.UUID) error {
	var amount float64
	if err := tx.QueryRow(c, `SELECT amount FROM expenses WHERE id=$1`, id).Scan(&amount); err != nil {
		return err
	}
	pending, err := approvals.Request(c, tx, perm.FromCtx(c), approvals.Req{Kind: "expense", EntityType: "expenses", EntityID: id,
		Amount: amount, Summary: "Expense"})
	if err != nil {
		return err
	}
	status := "posted"
	if pending {
		status = "pending"
	}
	_, err = tx.Exec(c, `UPDATE expenses SET status=$2 WHERE id=$1`, id, status)
	return err
}

func (m *Module) createExpense(c fiber.Ctx) error {
	var in expenseIn
	if err := c.Bind().Body(&in); err != nil {
		return bad()
	}
	if !perm.FromCtx(c).SeeMoney {
		return httpx.Err(403, "forbidden", "You cannot record money")
	}
	v, err := m.checkExpense(c, &in, true)
	if err != nil {
		return err
	}
	return m.tx(c, 201, func(tx pgx.Tx) (json.RawMessage, error) {
		id, err := insertRow(c, tx, "expenses", in.ID, v)
		if err != nil {
			return nil, err
		}
		if err := requestExpense(c, tx, id); err != nil {
			return nil, err
		}
		return m.fetchExpense(c, tx, id)
	})
}

// updateExpense: a changed amount asks for approval again (a rejected expense can be fixed and resubmitted).
func (m *Module) updateExpense(c fiber.Ctx) error {
	id, err := idParam(c, "id")
	if err != nil {
		return err
	}
	var in expenseIn
	if err := c.Bind().Body(&in); err != nil {
		return bad()
	}
	if in.Version == 0 {
		return validation(map[string]string{"version": "required"})
	}
	if !perm.FromCtx(c).SeeMoney {
		return httpx.Err(403, "forbidden", "You cannot record money")
	}
	v, err := m.checkExpense(c, &in, false)
	if err != nil {
		return err
	}
	return send409(c, m.tx(c, 200, func(tx pgx.Tx) (json.RawMessage, error) {
		var status string
		cur, err := lock(c, tx, "expenses", id, &status)
		if err != nil {
			return nil, err
		}
		fetchFn := func(q db.Querier, id uuid.UUID) (json.RawMessage, error) { return m.fetchExpense(c, q, id) }
		if err := updateRow(c, tx, "expenses", id, in.Version, cur, v, fetchFn); err != nil {
			return nil, err
		}
		if _, changed := v["amount"]; changed || status == "rejected" {
			if err := requestExpense(c, tx, id); err != nil {
				return nil, err
			}
		}
		return m.fetchExpense(c, tx, id)
	}))
}

func (m *Module) deleteExpense(c fiber.Ctx) error { return m.softDelete(c, "expenses", nil) }
