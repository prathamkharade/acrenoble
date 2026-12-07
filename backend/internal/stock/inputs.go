package stock

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"app/internal/platform/db"
	"app/internal/platform/history"
	"app/internal/platform/httpx"
	"app/internal/platform/perm"
)

// Activity inputs (DATA_MODEL §Work activity_inputs): what an activity uses from stock.
// Inputs are issued (stock move `issue`, FIFO cost) when the activity is done, and
// returned (move `return` at the same cost) if it is reopened or the input is removed.

// activityVisible: the activity is in the org, the member's scope and (visibility=assigned) theirs.
func activityVisible(c fiber.Ctx, q db.Querier, id uuid.UUID) error {
	a := perm.FromCtx(c)
	cond, args := "", []any{id, httpx.OrgID(c)}
	if a != nil && !a.IsOwner {
		if sc, sargs := perm.ScopeSQL(a, perm.ScopeCols{Farm: "t.farm_id", Block: "t.block_id", Field: "t.field_id"}, 3); sc != "" {
			cond, args = " AND "+sc, append(args, sargs...)
		}
		if a.Visibility == "assigned" {
			args = append(args, a.UserID)
			cond += " AND (t.assignee_id = $" + itoa(len(args)) + " OR t.created_by = $" + itoa(len(args)) + ")"
		}
	}
	ok, err := exists(c, q, `SELECT 1 FROM activities t WHERE t.id=$1 AND t.org_id=$2 AND t.deleted_at IS NULL`+cond, args...)
	if err != nil {
		return err
	}
	if !ok {
		return httpx.ErrNotFound
	}
	return nil
}

func (m *Module) inputsJSON(c fiber.Ctx, q db.Querier, id uuid.UUID) (json.RawMessage, error) {
	var j json.RawMessage
	err := q.QueryRow(c, `SELECT coalesce(jsonb_agg(to_jsonb(t) - 'org_id' - 'deleted_at'`+moneyless(perm.FromCtx(c), "cost")+
		` || jsonb_build_object('item_name', i.name, 'unit', i.unit) ORDER BY t.created_at), '[]'::jsonb)
		FROM activity_inputs t JOIN items i ON i.id=t.item_id WHERE t.activity_id=$1 AND t.org_id=$2 AND t.deleted_at IS NULL`, id, httpx.OrgID(c)).Scan(&j)
	return j, err
}

func (m *Module) listInputs(c fiber.Ctx) error {
	id, err := idParam(c, "id")
	if err != nil {
		return err
	}
	if err := activityVisible(c, m.d.DB, id); err != nil {
		return err
	}
	j, err := m.inputsJSON(c, m.d.DB, id)
	if err != nil {
		return err
	}
	return sendJSON(c, 200, json.RawMessage(`{"items":`+string(j)+`}`))
}

func (m *Module) addInput(c fiber.Ctx) error {
	id, err := idParam(c, "id")
	if err != nil {
		return err
	}
	var in struct {
		ItemID uuid.UUID `json:"item_id"`
		Qty    float64   `json:"qty"`
		Unit   string    `json:"unit"`
	}
	if err := c.Bind().Body(&in); err != nil {
		return bad()
	}
	org, by := httpx.OrgID(c), httpx.UserID(c)
	tx, err := m.d.DB.Begin(c)
	if err != nil {
		return err
	}
	defer tx.Rollback(c)
	if err := activityVisible(c, tx, id); err != nil {
		return err
	}
	if f, err := InsertInput(c, tx, org, by, id, in.ItemID, in.Qty, in.Unit); err != nil {
		return err
	} else if f != "" {
		return validation(map[string]string{f: "invalid"})
	}
	if err := SyncActivity(c, tx, org, id, by); err != nil {
		return err
	}
	if err := history.Record(c, tx, history.Entry{OrgID: org, Entity: "activities", EntityID: id, Op: "update", By: by,
		Diff: map[string]any{"input_added": in.ItemID, "qty": in.Qty}}); err != nil {
		return err
	}
	j, err := m.inputsJSON(c, tx, id)
	if err != nil {
		return err
	}
	if err := tx.Commit(c); err != nil {
		return err
	}
	return sendJSON(c, 201, json.RawMessage(`{"items":`+string(j)+`}`))
}

func (m *Module) deleteInput(c fiber.Ctx) error {
	id, err := idParam(c, "id")
	if err != nil {
		return err
	}
	iid, err := idParam(c, "input")
	if err != nil {
		return err
	}
	org, by := httpx.OrgID(c), httpx.UserID(c)
	tx, err := m.d.DB.Begin(c)
	if err != nil {
		return err
	}
	defer tx.Rollback(c)
	if err := activityVisible(c, tx, id); err != nil {
		return err
	}
	var issued bool
	var item uuid.UUID
	var qty float64
	var cost *float64
	err = tx.QueryRow(c, `UPDATE activity_inputs SET deleted_at=now() WHERE id=$1 AND activity_id=$2 AND org_id=$3 AND deleted_at IS NULL
		RETURNING issued, item_id, qty, cost`, iid, id, org).Scan(&issued, &item, &qty, &cost)
	if errors.Is(err, pgx.ErrNoRows) {
		return httpx.ErrNotFound
	}
	if err != nil {
		return err
	}
	if issued {
		if err := returnInput(c, tx, org, by, id, item, qty, cost); err != nil {
			return err
		}
	}
	if err := history.Record(c, tx, history.Entry{OrgID: org, Entity: "activities", EntityID: id, Op: "update", By: by,
		Diff: map[string]any{"input_removed": item}}); err != nil {
		return err
	}
	if err := tx.Commit(c); err != nil {
		return err
	}
	return c.SendStatus(204)
}

// InsertInput adds one input line to an activity (the caller checked the activity and runs SyncActivity).
// Returns the invalid field ("qty", "item_id", "unit") instead of an error when the input is not acceptable.
// unit (optional) is converted to the item's unit.
func InsertInput(ctx context.Context, tx db.Querier, org, by, activity, item uuid.UUID, qty float64, unit string) (string, error) {
	if qty <= 0 || qty > 1e12 {
		return "qty", nil
	}
	if ok, err := exists(ctx, tx, `SELECT 1 FROM items WHERE id=$1 AND org_id=$2 AND deleted_at IS NULL`, item, org); err != nil {
		return "", err
	} else if !ok {
		return "item_id", nil
	}
	qty, err := Convert(ctx, tx, org, item, qty, unit)
	if errors.Is(err, ErrUnitMismatch) {
		return "unit", nil
	} else if err != nil {
		return "", err
	}
	if qty <= 0 {
		return "qty", nil
	}
	_, err = tx.Exec(ctx, `INSERT INTO activity_inputs(org_id, activity_id, item_id, qty, created_by) VALUES ($1,$2,$3,$4,$5)`,
		org, activity, item, qty, by)
	return "", err
}

func returnInput(ctx context.Context, tx db.Querier, org, by, activity, item uuid.UUID, qty float64, cost *float64) error {
	var unit *float64
	if cost != nil {
		u := *cost / qty
		unit = &u
	}
	_, err := Post(ctx, tx, org, by, Move{ItemID: item, Kind: "return", Qty: qty, UnitCost: unit, RefEntity: "activities", RefID: &activity})
	return err
}

// SyncActivity issues the activity's inputs when it is done and returns them when it is
// not (reopened or cancelled). Call it inside the transaction that changed the activity.
func SyncActivity(ctx context.Context, tx db.Querier, org, activity, by uuid.UUID) error {
	var status string
	var doneDate *string
	err := tx.QueryRow(ctx, `SELECT a.status, to_char((a.done_at AT TIME ZONE co.timezone)::date, 'YYYY-MM-DD')
		FROM activities a JOIN orgs o ON o.id=a.org_id JOIN countries co ON co.code=o.country_code
		WHERE a.id=$1 AND a.org_id=$2`, activity, org).Scan(&status, &doneDate)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	done := status == "done"
	rows, err := tx.Query(ctx, `SELECT id, item_id, qty, cost FROM activity_inputs
		WHERE activity_id=$1 AND org_id=$2 AND deleted_at IS NULL AND issued <> $3 FOR UPDATE`, activity, org, done)
	if err != nil {
		return err
	}
	type in struct {
		id, item uuid.UUID
		qty      float64
		cost     *float64
	}
	list, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (in, error) {
		var x in
		return x, r.Scan(&x.id, &x.item, &x.qty, &x.cost)
	})
	if err != nil {
		return err
	}
	for _, x := range list {
		if done {
			date := ""
			if doneDate != nil {
				date = *doneDate
			}
			unit, err := Post(ctx, tx, org, by, Move{ItemID: x.item, Kind: "issue", Qty: x.qty, RefEntity: "activities", RefID: &activity, Date: date})
			if err != nil {
				return err
			}
			var cost *float64
			if unit != nil {
				c := *unit * x.qty
				cost = &c
			}
			if _, err := tx.Exec(ctx, `UPDATE activity_inputs SET issued=true, cost=$2 WHERE id=$1`, x.id, cost); err != nil {
				return err
			}
		} else {
			if err := returnInput(ctx, tx, org, by, activity, x.item, x.qty, x.cost); err != nil {
				return err
			}
			if _, err := tx.Exec(ctx, `UPDATE activity_inputs SET issued=false, cost=NULL WHERE id=$1`, x.id); err != nil {
				return err
			}
		}
	}
	return nil
}

// ReturnInputs runs when an activity is deleted: its issued inputs go back to stock (a
// `return` move at the cost they were issued at) and every input line is removed with it.
func ReturnInputs(ctx context.Context, tx db.Querier, org, activity, by uuid.UUID) error {
	rows, err := tx.Query(ctx, `SELECT item_id, qty, cost FROM activity_inputs
		WHERE activity_id=$1 AND org_id=$2 AND deleted_at IS NULL AND issued FOR UPDATE`, activity, org)
	if err != nil {
		return err
	}
	type in struct {
		item uuid.UUID
		qty  float64
		cost *float64
	}
	list, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (in, error) {
		var x in
		return x, r.Scan(&x.item, &x.qty, &x.cost)
	})
	if err != nil {
		return err
	}
	for _, x := range list {
		if err := returnInput(ctx, tx, org, by, activity, x.item, x.qty, x.cost); err != nil {
			return err
		}
	}
	_, err = tx.Exec(ctx, `UPDATE activity_inputs SET issued=false, deleted_at=now() WHERE activity_id=$1 AND org_id=$2 AND deleted_at IS NULL`, activity, org)
	return err
}
