package money

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"slices"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"app/internal/platform/db"
	"app/internal/platform/history"
	"app/internal/platform/httpx"
	"app/internal/platform/listquery"
	"app/internal/platform/perm"
	"app/internal/stock"
)

// M10c-B5 (TODO 26): sale returns and complaints, lot merge, and the harvest ↔ stock link.
//
// A lot linked to a stock item (lots.item_id) keeps that item's ledger in step: recording the
// lot posts harvest_in, a sale line posts sale_out, a cancelled/rejected sale or a restocked
// return posts return, spoiling or processing posts damage. Splits and merges move nothing
// (same item, same quantity). Quantities are converted from the lot's unit to the item's.

// lotStock posts the stock move for qty (in the lot's unit) of a lot that is linked to an item.
func lotStock(ctx context.Context, tx pgx.Tx, org, by, lot uuid.UUID, qty float64, kind, refEntity string, refID uuid.UUID, date any) error {
	var item *uuid.UUID
	var unit string
	var store *uuid.UUID
	if err := tx.QueryRow(ctx, `SELECT item_id, unit, store_id FROM lots WHERE id=$1 AND org_id=$2`, lot, org).Scan(&item, &unit, &store); err != nil {
		return err
	}
	if item == nil {
		return nil
	}
	q, err := stock.Convert(ctx, tx, org, *item, qty, unit)
	if err != nil {
		return err
	}
	d, _ := date.(string)
	_, err = stock.Post(ctx, tx, org, by, stock.Move{ItemID: *item, Kind: kind, Qty: q, StoreID: store, RefEntity: refEntity, RefID: &refID, Date: d})
	return err
}

// itemForLot checks a lot's stock item: in the org, its unit convertible from the lot's unit.
func itemForLot(ctx context.Context, q db.Querier, org, item uuid.UUID, lotUnit string) (string, error) {
	ok, err := exists(ctx, q, `SELECT 1 FROM items WHERE id=$1 AND org_id=$2 AND deleted_at IS NULL`, item, org)
	if err != nil || !ok {
		return "invalid", err
	}
	if _, err := stock.Convert(ctx, q, org, item, 1, lotUnit); errors.Is(err, stock.ErrUnitMismatch) {
		return "unit_mismatch", nil
	} else if err != nil {
		return "", err
	}
	return "", nil
}

// ---- returns --------------------------------------------------------------------

type returnIn struct {
	SaleLineID uuid.UUID   `json:"sale_line_id"`
	Qty        float64     `json:"qty"`
	Credit     float64     `json:"credit"`
	Restock    *bool       `json:"restock"`
	Reason     opt[string] `json:"reason"`
	Date       opt[string] `json:"date"`
	// Refund pays back, as an outgoing payment linked to the return, the part of the credit the buyer
	// already paid. Without it a credit cannot be more than the buyer still owes.
	Refund *struct {
		Method opt[string] `json:"method"`
		Ref    opt[string] `json:"ref"`
	} `json:"refund"`
}

// createReturn records goods a buyer sent back on a confirmed or paid sale. Restocked goods go
// back on the lot (and the item's stock); the rest are written off. The credit lowers the sale's
// total; past what the buyer still owes it needs `refund`, which posts the outgoing payment (linked
// to the return by payments.sale_return_id) and lowers the sale's paid.
func (m *Module) createReturn(c fiber.Ctx) error {
	id, err := idParam(c, "id")
	if err != nil {
		return err
	}
	var in returnIn
	if err := c.Bind().Body(&in); err != nil {
		return bad()
	}
	a := perm.FromCtx(c)
	if !a.SeeMoney && in.Credit != 0 {
		return httpx.Err(403, "forbidden", "You cannot record money")
	}
	org, by := httpx.OrgID(c), httpx.UserID(c)
	f, v := map[string]string{}, map[string]any{}
	if in.Qty <= 0 || math.IsInf(in.Qty, 0) || math.IsNaN(in.Qty) || in.Qty > 1e12 {
		f["qty"] = "invalid"
	}
	if in.Credit < 0 || math.IsInf(in.Credit, 0) || math.IsNaN(in.Credit) || in.Credit > 1e12 {
		f["credit"] = "invalid"
	}
	credit := math.Round(in.Credit*100) / 100
	if err := dateField(c, m.d.DB, in.Date, true, "date", f, v); err != nil {
		return err
	}
	text(in.Reason, "reason", 500, f, v)
	if in.Refund != nil {
		if in.Refund.Method.Set && !in.Refund.Method.Null && !slices.Contains(payMethods, in.Refund.Method.V) {
			f["refund.method"] = "invalid"
		}
		if len([]rune(in.Refund.Ref.V)) > 120 {
			f["refund.ref"] = "too_long"
		}
	}
	if len(f) > 0 {
		return validation(f)
	}
	restock := in.Restock == nil || *in.Restock
	return m.tx(c, 201, func(tx pgx.Tx) (json.RawMessage, error) {
		var status string
		if _, err := lock(c, tx, "sales", id, &status); err != nil {
			return nil, err
		}
		if status != "confirmed" && status != "paid" {
			return nil, httpx.Err(409, "not_returnable", "Only a confirmed or paid sale can take a return")
		}
		var lot uuid.UUID
		var party *uuid.UUID
		var lineQty, lineAmount, total, paid, doneQty, doneCredit float64
		err := tx.QueryRow(c, `SELECT sl.lot_id, s.party_id, sl.qty::float8, sl.amount::float8, s.total::float8, s.paid::float8,
			coalesce((SELECT sum(qty) FROM sale_returns WHERE sale_line_id=sl.id), 0)::float8,
			coalesce((SELECT sum(credit) FROM sale_returns WHERE sale_line_id=sl.id), 0)::float8
			FROM sale_lines sl JOIN sales s ON s.id=sl.sale_id WHERE sl.id=$1 AND sl.sale_id=$2 AND sl.org_id=$3`,
			in.SaleLineID, id, org).Scan(&lot, &party, &lineQty, &lineAmount, &total, &paid, &doneQty, &doneCredit)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, validation(map[string]string{"sale_line_id": "invalid"})
		}
		if err != nil {
			return nil, err
		}
		if in.Qty > lineQty-doneQty+1e-9 {
			return nil, validation(map[string]string{"qty": "over_sold"})
		}
		if credit > lineAmount-doneCredit+0.005 {
			return nil, validation(map[string]string{"credit": "over_line"})
		}
		refund := 0.0
		if owed := math.Max(total-paid, 0); credit > owed+0.005 {
			if in.Refund == nil {
				return nil, validation(map[string]string{"credit": "over_owed"})
			}
			if party == nil {
				return nil, validation(map[string]string{"refund": "no_party"}) // a walk-in sale has no one to pay back
			}
			refund = math.Round((credit-owed)*100) / 100
		}
		var rid uuid.UUID
		if err := tx.QueryRow(c, `INSERT INTO sale_returns(org_id, sale_id, sale_line_id, date, qty, credit, refund, restock, reason, created_by)
			VALUES ($1,$2,$3,$4,$5,$6,$7,$8,coalesce($9,''),$10) RETURNING id`, org, id, in.SaleLineID, v["date"], in.Qty, credit, refund, restock, v["reason"], by).Scan(&rid); err != nil {
			return nil, err
		}
		if refund > 0 {
			var method any
			if in.Refund.Method.Set && !in.Refund.Method.Null {
				method = in.Refund.Method.V
			}
			var pid uuid.UUID
			if err := tx.QueryRow(c, `INSERT INTO payments(org_id, party_id, direction, amount, date, method, ref, notes, sale_return_id, created_by, updated_by)
				VALUES ($1,$2,'out',$3,$4,$5,$6,'refund for a sale return',$7,$8,$8) RETURNING id`,
				org, *party, refund, v["date"], method, in.Refund.Ref.V, rid, by).Scan(&pid); err != nil {
				return nil, err
			}
			if _, err := tx.Exec(c, `UPDATE sales SET paid=paid-$2 WHERE id=$1`, id, refund); err != nil {
				return nil, err
			}
			if err := history.Record(c, tx, history.Entry{OrgID: org, Entity: "payments", EntityID: pid, Op: "create", By: by,
				Diff: map[string]any{"direction": "out", "amount": refund, "sale_return_id": rid}}); err != nil {
				return nil, err
			}
		}
		notes := "written off"
		if restock {
			notes = ""
			if err := takeFromLot(c, tx, lot, -in.Qty, "sale", by); err != nil {
				return nil, err
			}
			if err := lotStock(c, tx, org, by, lot, in.Qty, "return", "sales", id, v["date"]); err != nil {
				return nil, err
			}
		}
		if _, err := tx.Exec(c, `INSERT INTO lot_moves(org_id, lot_id, kind, qty, date, ref_id, notes, created_by) VALUES ($1,$2,'sale_return',$3,$4,$5,$6,$7)`,
			org, lot, in.Qty, v["date"], in.SaleLineID, notes, by); err != nil {
			return nil, err
		}
		if _, err := tx.Exec(c, `UPDATE sales SET returned=returned+$2, total=total-$2,
			status=CASE WHEN status='confirmed' AND paid >= total-$2 - 0.005 AND total-$2 > 0 THEN 'paid' ELSE status END,
			version=version+1, updated_by=$3 WHERE id=$1`, id, credit, by); err != nil {
			return nil, err
		}
		if err := history.Record(c, tx, history.Entry{OrgID: org, Entity: "sales", EntityID: id, Op: "update", By: by,
			Diff: map[string]any{"return": rid, "qty": in.Qty, "credit": credit, "refund": refund, "restock": restock}}); err != nil {
			return nil, err
		}
		return m.fetchSale(c, tx, id)
	})
}

// ---- complaints -------------------------------------------------------------------

var complaintKinds = []string{"quality", "quantity", "damage", "residue", "late", "other"}

type complaintIn struct {
	SaleID     uuid.UUID      `json:"sale_id"`
	LotID      opt[uuid.UUID] `json:"lot_id"`
	Kind       opt[string]    `json:"kind"`
	Details    opt[string]    `json:"details"`
	Status     opt[string]    `json:"status"`
	Resolution opt[string]    `json:"resolution"`
	Date       opt[string]    `json:"date"`
	ID         opt[uuid.UUID] `json:"id"`
	Version    int            `json:"version"`
}

const complaintSel = `to_jsonb(t) - 'org_id' || jsonb_build_object('lot_code', (SELECT code FROM lots WHERE id=t.lot_id),
	'party_name', (SELECT pa.name FROM sales s JOIN parties pa ON pa.id=s.party_id WHERE s.id=t.sale_id),
	'sale_date', (SELECT date FROM sales WHERE id=t.sale_id))`
const complaintFrom = ` FROM sale_complaints t`

var complaintSpec = listquery.Spec{
	Filters: map[string]listquery.Field{"sale_id": {Column: "t.sale_id", Type: listquery.UUID}, "status": {Column: "t.status", Type: listquery.Text},
		"kind": {Column: "t.kind", Type: listquery.Text}, "lot_id": {Column: "t.lot_id", Type: listquery.UUID}},
	Sorts:       map[string]listquery.Field{"date": {Column: "t.date", Type: listquery.Time}, "updated_at": {Column: "t.updated_at", Type: listquery.Time}},
	DefaultSort: "-date", IDColumn: "t.id",
}

func (m *Module) fetchComplaint(c fiber.Ctx, q db.Querier, id uuid.UUID) (json.RawMessage, error) {
	if err := scoped404(c, q, "sale_complaints", id); err != nil {
		return nil, err
	}
	return fetch(c, q, complaintSel, complaintFrom, "t.deleted_at IS NULL", id, nil)
}

func (m *Module) listComplaints(c fiber.Ctx) error {
	sc, args := scopeCond(c, "sale_complaints", 2)
	return m.page(c, complaintSpec, complaintSel, complaintFrom, "t.org_id = $1 AND t.deleted_at IS NULL"+sc, nil, args...)
}

func (m *Module) checkComplaint(c fiber.Ctx, in *complaintIn, creating bool) (map[string]any, error) {
	f, v := map[string]string{}, map[string]any{}
	q := m.d.DB
	if creating {
		if ok, err := inOrg(c, q, "sales", in.SaleID); err != nil {
			return nil, err
		} else if ok2, err := inScope(c, q, "sales", in.SaleID); err != nil {
			return nil, err
		} else if !ok || !ok2 {
			f["sale_id"] = "invalid"
		}
		v["sale_id"] = in.SaleID
	}
	if err := dateField(c, q, in.Date, creating, "date", f, v); err != nil {
		return nil, err
	}
	if in.Kind.Set || creating {
		if !slices.Contains(complaintKinds, in.Kind.V) {
			f["kind"] = "invalid"
		}
		v["kind"] = in.Kind.V
	}
	if in.Status.Set {
		if in.Status.V != "open" && in.Status.V != "resolved" {
			f["status"] = "invalid"
		}
		v["status"] = in.Status.V
	}
	if in.LotID.Set {
		if !in.LotID.Null {
			// the lot must be on this sale
			ok, err := exists(c, q, `SELECT 1 FROM sale_lines WHERE lot_id=$1 AND org_id=$2 AND sale_id=coalesce($3::uuid, (SELECT sale_id FROM sale_complaints WHERE id=$4::uuid))`,
				in.LotID.V, httpx.OrgID(c), nilUUID(creating, in.SaleID), in.ID.V)
			if err != nil {
				return nil, err
			}
			if !ok {
				f["lot_id"] = "invalid"
			}
		}
		v["lot_id"] = in.LotID.val()
	}
	text(in.Details, "details", 2000, f, v)
	text(in.Resolution, "resolution", 2000, f, v)
	if len(f) > 0 {
		return nil, validation(f)
	}
	return v, nil
}

func nilUUID(set bool, id uuid.UUID) any {
	if !set {
		return nil
	}
	return id
}

func (m *Module) createComplaint(c fiber.Ctx) error {
	var in complaintIn
	if err := c.Bind().Body(&in); err != nil {
		return bad()
	}
	v, err := m.checkComplaint(c, &in, true)
	if err != nil {
		return err
	}
	return m.tx(c, 201, func(tx pgx.Tx) (json.RawMessage, error) {
		id, err := insertRow(c, tx, "sale_complaints", in.ID, v)
		if err != nil {
			return nil, err
		}
		return m.fetchComplaint(c, tx, id)
	})
}

func (m *Module) updateComplaint(c fiber.Ctx) error {
	id, err := idParam(c, "id")
	if err != nil {
		return err
	}
	var in complaintIn
	if err := c.Bind().Body(&in); err != nil {
		return bad()
	}
	if in.Version == 0 {
		return validation(map[string]string{"version": "required"})
	}
	in.ID = opt[uuid.UUID]{Set: true, V: id}
	v, err := m.checkComplaint(c, &in, false)
	if err != nil {
		return err
	}
	return send409(c, m.tx(c, 200, func(tx pgx.Tx) (json.RawMessage, error) {
		cur, err := lock(c, tx, "sale_complaints", id)
		if err != nil {
			return nil, err
		}
		fetchFn := func(q db.Querier, id uuid.UUID) (json.RawMessage, error) { return m.fetchComplaint(c, q, id) }
		if err := updateRow(c, tx, "sale_complaints", id, in.Version, cur, v, fetchFn); err != nil {
			return nil, err
		}
		return m.fetchComplaint(c, tx, id)
	}))
}

func (m *Module) deleteComplaint(c fiber.Ctx) error {
	return m.softDelete(c, "sale_complaints", func(tx pgx.Tx, id uuid.UUID) error { return scoped404(c, tx, "sale_complaints", id) })
}

// ---- lot merge --------------------------------------------------------------------

type mergeIn struct {
	ID      opt[uuid.UUID] `json:"id"`
	LotIDs  []uuid.UUID    `json:"lot_ids"`
	Code    opt[string]    `json:"code"`
	Grade   opt[uuid.UUID] `json:"grade"`
	StoreID opt[uuid.UUID] `json:"store_id"`
	Date    opt[string]    `json:"date"`
	Notes   opt[string]    `json:"notes"`
}

// mergeLots puts what is left of 2–50 lots (same farm, crop, unit and stock item) into a new lot.
// The new lot's parents are the merged lots (trace follows them), PHI is fine only if it was fine
// on all of them, and its places are all of theirs. The merged lots end as `merged`.
func (m *Module) mergeLots(c fiber.Ctx) error {
	var in mergeIn
	if err := c.Bind().Body(&in); err != nil {
		return bad()
	}
	org, by := httpx.OrgID(c), httpx.UserID(c)
	f, v := map[string]string{}, map[string]any{}
	if len(in.LotIDs) < 2 || len(in.LotIDs) > 50 {
		f["lot_ids"] = "invalid"
	}
	if err := dateField(c, m.d.DB, in.Date, true, "date", f, v); err != nil {
		return err
	}
	if in.Grade.Set && !in.Grade.Null {
		if ok, err := lookupOK(c, m.d.DB, "grade", in.Grade.V); err != nil {
			return err
		} else if !ok {
			f["grade"] = "invalid"
		}
	}
	if in.StoreID.Set && !in.StoreID.Null {
		if ok, err := inOrg(c, m.d.DB, "features", in.StoreID.V); err != nil {
			return err
		} else if !ok {
			f["store_id"] = "invalid"
		}
	}
	text(in.Code, "code", 40, f, v)
	text(in.Notes, "notes", 2000, f, v)
	if len(f) > 0 {
		return validation(f)
	}
	return m.tx(c, 201, func(tx pgx.Tx) (json.RawMessage, error) {
		sc, sargs := lotScope(c, 3)
		rows, err := tx.Query(c, `SELECT t.id, t.qty_left::float8, t.status, t.farm_id, t.crop_id, t.unit, t.item_id, t.crop_batch_id, t.grade, t.store_id, t.phi_ok
			FROM lots t WHERE t.id = ANY($1) AND t.org_id=$2 AND t.deleted_at IS NULL`+sc+` ORDER BY t.date, t.id FOR UPDATE`,
			append([]any{in.LotIDs, org}, sargs...)...)
		if err != nil {
			return nil, err
		}
		type lotRow struct {
			ID                       uuid.UUID
			Left                     float64
			Status                   string
			Farm                     uuid.UUID
			Crop, Item, Batch, Grade *uuid.UUID
			Store                    *uuid.UUID
			Unit                     string
			PHI                      bool
		}
		lots, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (lotRow, error) {
			var x lotRow
			return x, r.Scan(&x.ID, &x.Left, &x.Status, &x.Farm, &x.Crop, &x.Unit, &x.Item, &x.Batch, &x.Grade, &x.Store, &x.PHI)
		})
		if err != nil {
			return nil, err
		}
		if len(lots) != len(in.LotIDs) {
			return nil, validation(map[string]string{"lot_ids": "invalid"})
		}
		eq := func(a, b *uuid.UUID) bool { return (a == nil && b == nil) || (a != nil && b != nil && *a == *b) }
		first := lots[0]
		total, phi := 0.0, true
		batch, grade, store := first.Batch, first.Grade, first.Store
		for _, l := range lots {
			if l.Left <= 0 || (l.Status != "in_store" && l.Status != "part_sold") {
				return nil, validation(map[string]string{"lot_ids": "not_available"})
			}
			if l.Farm != first.Farm || l.Unit != first.Unit || !eq(l.Crop, first.Crop) || !eq(l.Item, first.Item) {
				return nil, validation(map[string]string{"lot_ids": "not_alike"})
			}
			total += l.Left
			phi = phi && l.PHI
			if !eq(batch, l.Batch) {
				batch = nil
			}
			if !eq(grade, l.Grade) {
				grade = nil
			}
			if !eq(store, l.Store) {
				store = nil
			}
		}
		if in.Grade.Set {
			grade = nil
			if !in.Grade.Null {
				grade = &in.Grade.V
			}
		}
		if in.StoreID.Set {
			store = nil
			if !in.StoreID.Null {
				store = &in.StoreID.V
			}
		}
		code, _ := v["code"].(string)
		if code == "" {
			if code, err = nextLotCode(c, tx, org, v["date"].(string)); err != nil {
				return nil, err
			}
		}
		ids := make([]uuid.UUID, len(lots))
		for i, l := range lots {
			ids[i] = l.ID
		}
		nv := map[string]any{"code": code, "farm_id": first.Farm, "crop_id": first.Crop, "item_id": first.Item, "crop_batch_id": batch,
			"grade": grade, "store_id": store, "date": v["date"], "qty": total, "qty_left": total, "unit": first.Unit, "phi_ok": phi,
			"parent_ids": ids, "notes": v["notes"]}
		if nv["notes"] == nil {
			nv["notes"] = ""
		}
		nid, err := insertRow(c, tx, "lots", in.ID, nv)
		if err != nil {
			if ae := (*httpx.APIError)(nil); errors.As(err, &ae) && ae.Code == "already_exists" && in.Code.Set && !in.ID.Set {
				return nil, validation(map[string]string{"code": "taken"})
			}
			return nil, err
		}
		if _, err := tx.Exec(c, `INSERT INTO lot_sources(org_id, lot_id, farm_id, block_id, field_id, plot_id, plant_id)
			SELECT DISTINCT org_id, $2::uuid, farm_id, block_id, field_id, plot_id, plant_id FROM lot_sources WHERE lot_id = ANY($1)`, ids, nid); err != nil {
			return nil, err
		}
		for _, l := range lots {
			if err := takeFromLot(c, tx, l.ID, l.Left, "merge", by); err != nil {
				return nil, err
			}
			if _, err := tx.Exec(c, `INSERT INTO lot_moves(org_id, lot_id, kind, qty, date, to_lot, created_by) VALUES ($1,$2,'merge',$3,$4,$5,$6)`,
				org, l.ID, l.Left, v["date"], nid, by); err != nil {
				return nil, err
			}
			if err := history.Record(c, tx, history.Entry{OrgID: org, Entity: "lots", EntityID: l.ID, Op: "update", By: by,
				Diff: map[string]any{"merged_into": nid, "qty": l.Left}}); err != nil {
				return nil, err
			}
		}
		return m.fetchLot(c, tx, nid)
	})
}
