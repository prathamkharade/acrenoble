package money

import (
	"encoding/json"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"app/internal/platform/db"
	"app/internal/platform/listquery"
	"app/internal/platform/perm"
)

// Budgets: an amount for a period, optionally for one expense category and/or one cost
// target. `actual` = posted expenses in the period that match (category, and target: a
// farm budget includes its fields' and batches' expenses through expenses.farm_id).
// Worker wages and purchases join the actual in M8 (metric_facts).

type budgetIn struct {
	ID         opt[uuid.UUID] `json:"id"`
	Name       opt[string]    `json:"name"`
	PeriodFrom opt[string]    `json:"period_from"`
	PeriodTo   opt[string]    `json:"period_to"`
	Category   opt[uuid.UUID] `json:"category"`
	TargetType opt[string]    `json:"target_type"`
	TargetID   opt[uuid.UUID] `json:"target_id"`
	Amount     opt[float64]   `json:"amount"`
	Notes      opt[string]    `json:"notes"`
	Version    int            `json:"version"`
}

func (m *Module) checkBudget(c fiber.Ctx, in *budgetIn, creating bool) (map[string]any, error) {
	f, v := map[string]string{}, map[string]any{}
	q := m.d.DB
	for key, o := range map[string]opt[string]{"period_from": in.PeriodFrom, "period_to": in.PeriodTo} {
		if (creating && !o.Set) || (o.Set && (o.Null || !validDate(o.V))) {
			f[key] = "required"
		} else if o.Set {
			v[key] = o.V
		}
	}
	if in.PeriodFrom.Set && in.PeriodTo.Set && in.PeriodFrom.V > in.PeriodTo.V {
		f["period_to"] = "invalid"
	}
	if in.Amount.Set || creating {
		if !in.Amount.Set || in.Amount.Null || in.Amount.V < 0 || in.Amount.V > 1e13 {
			f["amount"] = "invalid"
		} else {
			v["amount"] = in.Amount.V
		}
	}
	text(in.Name, "name", 120, f, v)
	text(in.Notes, "notes", 2000, f, v)
	if in.Category.Set {
		if !in.Category.Null {
			if ok, err := lookupOK(c, q, "expense_category", in.Category.V); err != nil {
				return nil, err
			} else if !ok {
				f["category"] = "invalid"
			}
		}
		v["category"] = in.Category.val()
	}
	if err := checkTarget(c, q, in.TargetType, in.TargetID, f, v); err != nil {
		return nil, err
	}
	delete(v, "farm_id") // budgets match expenses by target; farm is not stored
	if len(f) > 0 {
		return nil, validation(f)
	}
	return v, nil
}

// actual: posted expenses in the period matching category (if set) and target (if set).
const budgetSel = `to_jsonb(t) - 'org_id' || jsonb_build_object('actual', (SELECT coalesce(sum(e.amount),0) FROM expenses e
	WHERE e.org_id=t.org_id AND e.deleted_at IS NULL AND e.status='posted' AND e.date BETWEEN t.period_from AND t.period_to
	  AND (t.category IS NULL OR e.category=t.category)
	  AND (t.target_type IS NULL OR (t.target_type='farm' AND e.farm_id=t.target_id)
	       OR (e.target_type=t.target_type AND e.target_id=t.target_id))))`
const budgetFrom = ` FROM budgets t`

func (m *Module) fetchBudget(c fiber.Ctx, q db.Querier, id uuid.UUID) (json.RawMessage, error) {
	return fetch(c, q, budgetSel, budgetFrom, "t.deleted_at IS NULL", id, moneyPost(c, "amount", "actual"))
}

var budgetSpec = listquery.Spec{
	Filters: map[string]listquery.Field{"category": {Column: "t.category", Type: listquery.UUID}, "period_from": {Column: "t.period_from", Type: listquery.Time},
		"target_type": {Column: "t.target_type", Type: listquery.Text}, "target_id": {Column: "t.target_id", Type: listquery.UUID}},
	Sorts:       map[string]listquery.Field{"period_from": {Column: "t.period_from", Type: listquery.Time}, "updated_at": {Column: "t.updated_at", Type: listquery.Time}},
	DefaultSort: "-period_from", IDColumn: "t.id",
}

func (m *Module) listBudgets(c fiber.Ctx) error {
	return m.page(c, budgetSpec, budgetSel, budgetFrom, "t.org_id = $1 AND t.deleted_at IS NULL", moneyPost(c, "amount", "actual"))
}

func (m *Module) getBudget(c fiber.Ctx) error {
	id, err := idParam(c, "id")
	if err != nil {
		return err
	}
	j, err := m.fetchBudget(c, m.d.DB, id)
	if err != nil {
		return err
	}
	return sendJSON(c, 200, j)
}

func (m *Module) createBudget(c fiber.Ctx) error {
	var in budgetIn
	if err := c.Bind().Body(&in); err != nil {
		return bad()
	}
	v, err := m.checkBudget(c, &in, true)
	if err != nil {
		return err
	}
	if !perm.FromCtx(c).SeeMoney {
		return perm.ErrDenied
	}
	return m.tx(c, 201, func(tx pgx.Tx) (json.RawMessage, error) {
		id, err := insertRow(c, tx, "budgets", in.ID, v)
		if err != nil {
			return nil, err
		}
		return m.fetchBudget(c, tx, id)
	})
}

func (m *Module) updateBudget(c fiber.Ctx) error {
	id, err := idParam(c, "id")
	if err != nil {
		return err
	}
	var in budgetIn
	if err := c.Bind().Body(&in); err != nil {
		return bad()
	}
	if in.Version == 0 {
		return validation(map[string]string{"version": "required"})
	}
	v, err := m.checkBudget(c, &in, false)
	if err != nil {
		return err
	}
	if !perm.FromCtx(c).SeeMoney {
		return perm.ErrDenied
	}
	return send409(c, m.tx(c, 200, func(tx pgx.Tx) (json.RawMessage, error) {
		cur, err := lock(c, tx, "budgets", id)
		if err != nil {
			return nil, err
		}
		if err := updateRow(c, tx, "budgets", id, in.Version, cur, v, func(q db.Querier, id uuid.UUID) (json.RawMessage, error) { return m.fetchBudget(c, q, id) }); err != nil {
			return nil, err
		}
		return m.fetchBudget(c, tx, id)
	}))
}

func (m *Module) deleteBudget(c fiber.Ctx) error { return m.softDelete(c, "budgets", nil) }
