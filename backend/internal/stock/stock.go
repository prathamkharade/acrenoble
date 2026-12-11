// Package stock is stock & buying (DATA_MODEL.md §Stock & buying): items with their
// balance, the append-only stock ledger (FIFO issue cost), parties (suppliers, buyers…),
// purchases with approval (RULES §2) and activity inputs, which are issued from stock
// when their activity is done.
package stock

import (
	"context"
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
	refs.Declare(refs.Lookup, refs.Column{Table: "items", Column: "category"})
	refs.Declare(refs.Catalog, refs.Column{Table: "items", Column: "catalog_id"})
}

// Register mounts items, stock moves, parties, purchases and activity inputs.
// group(prefix) must return a router that already runs Auth + perm.Load + Idempotency.
func Register(group func(prefix string) fiber.Router, d *kit.Deps) {
	m := &Module{d}
	r := group("/items")
	r.Get("/", perm.Require("stock.view"), m.listItems)
	r.Post("/", perm.Require("stock.create"), m.createItem)
	r.Get("/:id", perm.Require("stock.view"), m.getItem)
	r.Patch("/:id", perm.Require("stock.edit"), m.updateItem)
	r.Delete("/:id", perm.Require("stock.delete"), m.deleteItem)

	r = group("/stock-moves")
	r.Get("/", perm.Require("stock.view"), m.listMoves)
	r.Post("/", perm.Require("stock.create"), m.createMove)

	r = group("/parties")
	r.Get("/", perm.Require("parties.view"), m.listParties)
	r.Post("/", perm.Require("parties.create"), m.createParty)
	r.Get("/:id", perm.Require("parties.view"), m.getParty)
	r.Patch("/:id", perm.Require("parties.edit"), m.updateParty)
	r.Delete("/:id", perm.Require("parties.delete"), m.deleteParty)

	r = group("/purchases")
	r.Get("/", perm.Require("purchases.view"), m.listPurchases)
	r.Post("/", perm.Require("purchases.create"), m.createPurchase)
	r.Get("/:id", perm.Require("purchases.view"), m.getPurchase)
	r.Patch("/:id", perm.Require("purchases.edit"), m.updatePurchase)
	r.Delete("/:id", perm.Require("purchases.delete"), m.deletePurchase)
	r.Post("/:id/submit", perm.Require("purchases.create"), m.submitPurchase)
	r.Post("/:id/receive", perm.Require("purchases.view"), m.receivePurchase) // purchases.edit or stock.create, checked inside
	r.Post("/:id/pay", perm.Require("purchases.edit"), m.payPurchase)
	r.Post("/:id/cancel", perm.Require("purchases.edit"), m.cancelPurchase)
	r.Post("/:id/order", perm.Require("purchases.edit"), m.orderPurchase)
	r.Post("/:id/receipts", perm.Require("purchases.view"), m.createReceipt) // purchases.edit or stock.create, checked inside
	r.Post("/:id/close", perm.Require("purchases.edit"), m.closePurchase)

	// procurement (M13-B3)
	r = group("/purchase-requests")
	r.Get("/", perm.Require("purchases.view"), m.listRequests)
	r.Post("/", perm.Require("purchases.create"), m.createRequest)
	r.Get("/:id", perm.Require("purchases.view"), m.getRequest)
	r.Patch("/:id", perm.Require("purchases.create"), m.updateRequest) // own request, or purchases.edit
	r.Delete("/:id", perm.Require("purchases.delete"), m.deleteRequest)
	r.Post("/:id/cancel", perm.Require("purchases.create"), m.cancelRequest)

	r = group("/rfqs")
	r.Get("/", perm.Require("purchases.view"), m.listRFQs)
	r.Post("/", perm.Require("purchases.edit"), m.createRFQ)
	r.Get("/:id", perm.Require("purchases.view"), m.getRFQ)
	r.Patch("/:id", perm.Require("purchases.edit"), m.updateRFQ)
	r.Delete("/:id", perm.Require("purchases.delete"), m.deleteRFQ)
	r.Post("/:id/cancel", perm.Require("purchases.edit"), m.cancelRFQ)
	r.Post("/:id/award", perm.Require("purchases.edit"), m.awardRFQ)

	r = group("/quotes")
	r.Post("/", perm.Require("purchases.edit"), m.createQuote)
	r.Patch("/:id", perm.Require("purchases.edit"), m.updateQuote)
	r.Delete("/:id", perm.Require("purchases.edit"), m.deleteQuote)

	r = group("/vendor-reviews")
	r.Get("/", perm.Require("parties.view"), m.listReviews)
	r.Patch("/:id", perm.Require("purchases.edit"), m.updateReview)

	// Under its own prefix: a second group on /activities would run the middleware twice.
	r = group("/activity-inputs")
	r.Get("/:id", perm.Require("activities.view"), m.listInputs)
	r.Post("/:id", perm.Require("activities.edit"), m.addInput)
	r.Delete("/:id/:input", perm.Require("activities.edit"), m.deleteInput)

	approvals.OnDecision("purchases", decidePurchase)
}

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

// val returns nil for null, else the value (for SQL binding).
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

// ---- items ------------------------------------------------------------------

type itemIn struct {
	Name         opt[string]    `json:"name"`
	Category     opt[uuid.UUID] `json:"category"`
	CatalogID    opt[uuid.UUID] `json:"catalog_id"`
	Unit         opt[string]    `json:"unit"`
	MinStock     opt[float64]   `json:"min_stock"`
	ReorderQty   opt[float64]   `json:"reorder_qty"`
	StoreID      opt[uuid.UUID] `json:"store_id"`
	DefaultPrice opt[float64]   `json:"default_price"`
	PackName     opt[string]    `json:"pack_name"`
	PackQty      opt[float64]   `json:"pack_qty"`
	Density      opt[float64]   `json:"density"`
	MilkWithdraw opt[int]       `json:"milk_withdrawal_days"` // drug label (M12-B2): milk and eggs
	MeatWithdraw opt[int]       `json:"meat_withdrawal_days"`
	RepeatDays   opt[int]       `json:"repeat_days"` // vaccine / dewormer: next dose after
	Notes        opt[string]    `json:"notes"`
	ID           opt[uuid.UUID] `json:"id"`
	Version      int            `json:"version"`
}

func (m *Module) checkItem(c fiber.Ctx, in *itemIn, creating bool) (map[string]any, error) {
	org := httpx.OrgID(c)
	f := map[string]string{}
	v := map[string]any{}
	if in.Name.Set {
		n := strings.TrimSpace(in.Name.V)
		if in.Name.Null || n == "" || len([]rune(n)) > 160 {
			f["name"] = "required"
		}
		v["name"] = n
	} else if creating {
		f["name"] = "required"
	}
	if in.Category.Set {
		ok, err := exists(c, m.d.DB, `SELECT 1 FROM lookup_values WHERE id=$1 AND list_key='item_category' AND active AND merged_into IS NULL`, in.Category.V)
		if err != nil {
			return nil, err
		}
		if in.Category.Null || !ok {
			f["category"] = "invalid"
		}
		v["category"] = in.Category.V
	} else if creating {
		f["category"] = "required"
	}
	if in.Unit.Set {
		ok, err := exists(c, m.d.DB, `SELECT 1 FROM units WHERE code=$1 AND active`, in.Unit.V)
		if err != nil {
			return nil, err
		}
		if in.Unit.Null || !ok {
			f["unit"] = "invalid"
		}
		v["unit"] = in.Unit.V
	} else if creating {
		f["unit"] = "required"
	}
	if in.CatalogID.Set {
		if !in.CatalogID.Null {
			ok, err := exists(c, m.d.DB, `SELECT 1 FROM catalog_items WHERE id=$1 AND merged_into IS NULL
				AND (status='approved' OR (origin_org_id=$2 AND status IN ('private','pending')))`, in.CatalogID.V, org)
			if err != nil {
				return nil, err
			}
			if !ok {
				f["catalog_id"] = "invalid"
			}
		}
		v["catalog_id"] = in.CatalogID.val()
	}
	if in.StoreID.Set {
		if !in.StoreID.Null {
			ok, err := exists(c, m.d.DB, `SELECT 1 FROM features WHERE id=$1 AND org_id=$2 AND deleted_at IS NULL`, in.StoreID.V, org)
			if err != nil {
				return nil, err
			}
			if !ok {
				f["store_id"] = "invalid"
			}
		}
		v["store_id"] = in.StoreID.val()
	}
	for k, o := range map[string]opt[float64]{"min_stock": in.MinStock, "reorder_qty": in.ReorderQty, "default_price": in.DefaultPrice} {
		if o.Set {
			if !o.Null && (o.V < 0 || o.V > 1e12) {
				f[k] = "invalid"
			}
			v[k] = o.val()
		}
	}
	if in.Notes.Set {
		if in.Notes.Null || len([]rune(in.Notes.V)) > 4000 {
			f["notes"] = "invalid"
		}
		v["notes"] = in.Notes.V
	}
	if in.PackName.Set { // "bag", "box": shown as "bag of 50 kg"
		n := strings.TrimSpace(in.PackName.V)
		if len([]rune(n)) > 40 {
			f["pack_name"] = "invalid"
		}
		v["pack_name"] = n
	}
	for k, o := range map[string]struct {
		x   opt[float64]
		max float64
	}{"pack_qty": {in.PackQty, 1e9}, "density": {in.Density, 100}} {
		if o.x.Set {
			if !o.x.Null && (o.x.V <= 0 || o.x.V > o.max) {
				f[k] = "invalid"
			}
			v[k] = o.x.val()
		}
	}
	for k, o := range map[string]struct {
		x        opt[int]
		min, max int
	}{"milk_withdrawal_days": {in.MilkWithdraw, 0, 365}, "meat_withdrawal_days": {in.MeatWithdraw, 0, 365},
		"repeat_days": {in.RepeatDays, 1, 3650}} {
		if o.x.Set {
			if !o.x.Null && (o.x.V < o.min || o.x.V > o.max) {
				f[k] = "invalid"
			}
			v[k] = o.x.val()
		}
	}
	if len(f) > 0 {
		return nil, validation(f)
	}
	return v, nil
}

// itemJSON includes the balance, the next expiry and a low-stock flag; prices are hidden
// without see_money.
const itemJSON = `to_jsonb(t) - 'search' - 'org_id' || jsonb_build_object('balance', coalesce(s.balance,0), 'next_expiry', s.next_expiry,
	'low', t.min_stock IS NOT NULL AND coalesce(s.balance,0) < t.min_stock)`
const itemFrom = ` FROM items t LEFT JOIN item_stock s ON s.item_id=t.id`

func moneyless(a *perm.Access, keys ...string) string {
	if a.SeeMoney {
		return ""
	}
	out := ""
	for _, k := range keys {
		out += " - '" + k + "'"
	}
	return out
}

func (m *Module) fetchItem(c fiber.Ctx, q db.Querier, id uuid.UUID) (json.RawMessage, error) {
	var j json.RawMessage
	err := q.QueryRow(c, `SELECT (`+itemJSON+`)`+moneyless(perm.FromCtx(c), "default_price")+itemFrom+` WHERE t.id=$1 AND t.org_id=$2 AND t.deleted_at IS NULL`,
		id, httpx.OrgID(c)).Scan(&j)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, httpx.ErrNotFound
	}
	return j, err
}

var itemSpec = listquery.Spec{
	Filters: map[string]listquery.Field{"category": {Column: "t.category", Type: listquery.UUID}, "catalog_id": {Column: "t.catalog_id", Type: listquery.UUID},
		"store_id": {Column: "t.store_id", Type: listquery.UUID}},
	Sorts:       map[string]listquery.Field{"name": {Column: "t.name", Type: listquery.Text}, "updated_at": {Column: "t.updated_at", Type: listquery.Time}},
	DefaultSort: "name", IDColumn: "t.id", SearchColumn: "t.search", FuzzyColumn: "t.name",
}

func (m *Module) listItems(c fiber.Ctx) error {
	cond := "t.org_id = $1 AND t.deleted_at IS NULL"
	switch c.Query("low_stock") {
	case "true":
		cond += " AND t.min_stock IS NOT NULL AND coalesce(s.balance,0) < t.min_stock"
	case "", "false":
	default:
		return httpx.Err(400, "invalid_query", "low_stock must be true or false")
	}
	if c.Query("expiring") == "true" {
		cond += " AND s.next_expiry <= org_today($1) + 30 AND coalesce(s.balance,0) > 0"
	}
	return m.page(c, itemSpec, "SELECT ("+itemJSON+")"+moneyless(perm.FromCtx(c), "default_price"), itemFrom, cond, nil)
}

// page runs a listquery over sel+from with cond, returning raw JSON items.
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
	sql, qargs := q.SQL(sel+", "+q.SortColumn()+", t.id"+from, cond, append([]any{httpx.OrgID(c)}, args...)...)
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

func sendJSON(c fiber.Ctx, status int, j json.RawMessage) error {
	c.Status(status).Set(fiber.HeaderContentType, fiber.MIMEApplicationJSON)
	return c.Send(j)
}

// getItem adds the balance per store (`stores`: [{store_id, store_name, balance}], non-zero only).
func (m *Module) getItem(c fiber.Ctx) error {
	id, err := idParam(c, "id")
	if err != nil {
		return err
	}
	j, err := m.fetchItem(c, m.d.DB, id)
	if err != nil {
		return err
	}
	var stores json.RawMessage
	if err := m.d.DB.QueryRow(c, `SELECT coalesce(jsonb_agg(jsonb_build_object('store_id', s.store_id, 'store_name', f.name, 'balance', s.balance)
		ORDER BY f.name NULLS FIRST), '[]') FROM item_store_stock s LEFT JOIN features f ON f.id=s.store_id
		WHERE s.item_id=$1 AND s.org_id=$2 AND s.balance <> 0`, id, httpx.OrgID(c)).Scan(&stores); err != nil {
		return err
	}
	var row map[string]json.RawMessage
	if err := json.Unmarshal(j, &row); err != nil {
		return err
	}
	row["stores"] = stores
	return c.JSON(row)
}

// transfer moves qty of an item from mv.StoreID (nil = not in a named store) to another store:
// the out leg takes the FIFO cost, the in leg carries the same cost. The source store must hold it.
func transfer(ctx context.Context, tx pgx.Tx, org, by uuid.UUID, mv Move, to uuid.UUID) error {
	if _, err := tx.Exec(ctx, `SELECT 1 FROM items WHERE id=$1 AND org_id=$2 FOR UPDATE`, mv.ItemID, org); err != nil {
		return err
	}
	var have float64
	if err := tx.QueryRow(ctx, `SELECT coalesce(sum(qty),0) FROM stock_moves WHERE org_id=$1 AND item_id=$2 AND store_id IS NOT DISTINCT FROM $3`,
		org, mv.ItemID, mv.StoreID).Scan(&have); err != nil {
		return err
	}
	if mv.Qty > have+1e-9 {
		return validation(map[string]string{"qty": "over_balance"})
	}
	tid := uuid.Must(uuid.NewV7())
	out := mv
	out.Qty, out.TransferID, out.UnitCost = -mv.Qty, &tid, nil
	cost, err := Post(ctx, tx, org, by, out)
	if err != nil {
		return err
	}
	in := mv
	in.Qty, in.TransferID, in.UnitCost, in.StoreID = mv.Qty, &tid, cost, &to
	_, err = Post(ctx, tx, org, by, in)
	return err
}

func (m *Module) createItem(c fiber.Ctx) error {
	var in itemIn
	if err := c.Bind().Body(&in); err != nil {
		return bad()
	}
	v, err := m.checkItem(c, &in, true)
	if err != nil {
		return err
	}
	if !perm.FromCtx(c).SeeMoney {
		delete(v, "default_price")
	}
	org, by := httpx.OrgID(c), httpx.UserID(c)
	cols, args := []string{"org_id", "created_by", "updated_by"}, []any{org, by, by}
	if in.ID.Set && !in.ID.Null {
		cols, args = append(cols, "id"), append(args, in.ID.V)
	}
	return m.insert(c, "items", cols, args, v, func(tx pgx.Tx, id uuid.UUID) (json.RawMessage, error) { return m.fetchItem(c, tx, id) })
}

// insert writes one row (fixed cols + checked values), records history and returns the fetched row.
func (m *Module) insert(c fiber.Ctx, table string, cols []string, args []any, v map[string]any, fetch func(pgx.Tx, uuid.UUID) (json.RawMessage, error)) error {
	for k, x := range v {
		cols, args = append(cols, k), append(args, x)
	}
	phs := make([]string, len(args))
	for i := range args {
		phs[i] = "$" + itoa(i+1)
	}
	tx, err := m.d.DB.Begin(c)
	if err != nil {
		return err
	}
	defer tx.Rollback(c)
	var id uuid.UUID
	err = tx.QueryRow(c, `INSERT INTO `+table+`(`+strings.Join(cols, ",")+`) VALUES (`+strings.Join(phs, ",")+`) RETURNING id`, args...).Scan(&id)
	if err != nil && strings.Contains(err.Error(), "SQLSTATE 23505") {
		return httpx.Err(409, "already_exists", "This record already exists")
	}
	if err != nil {
		return err
	}
	if err := history.Record(c, tx, history.Entry{OrgID: httpx.OrgID(c), Entity: table, EntityID: id, Op: "create", By: httpx.UserID(c), Diff: redact(v)}); err != nil {
		return err
	}
	j, err := fetch(tx, id)
	if err != nil {
		return err
	}
	if err := tx.Commit(c); err != nil {
		return err
	}
	return sendJSON(c, 201, j)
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

// update applies v to the row if version matches (409 with current row otherwise).
func (m *Module) update(c fiber.Ctx, table string, id uuid.UUID, version int, v map[string]any, fetch func(db.Querier, uuid.UUID) (json.RawMessage, error)) error {
	org, by := httpx.OrgID(c), httpx.UserID(c)
	tx, err := m.d.DB.Begin(c)
	if err != nil {
		return err
	}
	defer tx.Rollback(c)
	var cur int
	if err := tx.QueryRow(c, `SELECT version FROM `+table+` WHERE id=$1 AND org_id=$2 AND deleted_at IS NULL FOR UPDATE`, id, org).Scan(&cur); errors.Is(err, pgx.ErrNoRows) {
		return httpx.ErrNotFound
	} else if err != nil {
		return err
	}
	if cur != version {
		j, err := fetch(tx, id)
		if err != nil {
			return err
		}
		return c.Status(409).JSON(fiber.Map{"error": httpx.ErrConflict, "current": j})
	}
	sets, args := []string{"version = version + 1", "updated_by = $3"}, []any{id, org, by}
	for k, x := range v {
		args = append(args, x)
		sets = append(sets, k+" = $"+itoa(len(args)))
	}
	if _, err := tx.Exec(c, `UPDATE `+table+` SET `+strings.Join(sets, ", ")+` WHERE id=$1 AND org_id=$2`, args...); err != nil {
		return err
	}
	if err := history.Record(c, tx, history.Entry{OrgID: org, Entity: table, EntityID: id, Op: "update", By: by, Diff: redact(v)}); err != nil {
		return err
	}
	j, err := fetch(tx, id)
	if err != nil {
		return err
	}
	if err := tx.Commit(c); err != nil {
		return err
	}
	return sendJSON(c, 200, j)
}

func (m *Module) softDelete(c fiber.Ctx, table string, guard string) error {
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
	tag, err := tx.Exec(c, `UPDATE `+table+` SET deleted_at=now(), updated_by=$3, version=version+1 WHERE id=$1 AND org_id=$2 AND deleted_at IS NULL`+guard, id, org, by)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		ok, err := exists(c, tx, `SELECT 1 FROM `+table+` WHERE id=$1 AND org_id=$2 AND deleted_at IS NULL`, id, org)
		if err != nil {
			return err
		}
		if ok {
			return httpx.Err(409, "in_use", "This record cannot be deleted now")
		}
		return httpx.ErrNotFound
	}
	if table == "purchases" {
		if err := approvals.Cancel(c, tx, "purchases", id); err != nil {
			return err
		}
	}
	if err := history.Record(c, tx, history.Entry{OrgID: org, Entity: table, EntityID: id, Op: "delete", By: by}); err != nil {
		return err
	}
	if err := tx.Commit(c); err != nil {
		return err
	}
	return c.SendStatus(204)
}

func (m *Module) updateItem(c fiber.Ctx) error {
	id, err := idParam(c, "id")
	if err != nil {
		return err
	}
	var in itemIn
	if err := c.Bind().Body(&in); err != nil {
		return bad()
	}
	if in.Version == 0 {
		return validation(map[string]string{"version": "required"})
	}
	v, err := m.checkItem(c, &in, false)
	if err != nil {
		return err
	}
	if !perm.FromCtx(c).SeeMoney {
		delete(v, "default_price")
	}
	return m.update(c, "items", id, in.Version, v, func(q db.Querier, id uuid.UUID) (json.RawMessage, error) { return m.fetchItem(c, q, id) })
}

// deleteItem: an item with stock on hand cannot be deleted (adjust it to zero first).
func (m *Module) deleteItem(c fiber.Ctx) error {
	return m.softDelete(c, "items", ` AND coalesce((SELECT balance FROM item_stock WHERE item_id=$1),0) = 0`)
}

// ---- stock moves --------------------------------------------------------------

// sign is +1 for kinds that bring stock in, -1 for kinds that take it out, 0 = signed qty given (adjust).
var sign = map[string]float64{"purchase_in": 1, "return": 1, "harvest_in": 1, "issue": -1, "damage": -1, "sale_out": -1, "transfer": 0, "adjust": 0}

// manualKinds can be posted directly; the rest come from purchases, activities, harvest and sales.
// A transfer is posted as two moves (out of store_id, into to_store_id) sharing transfer_id.
var manualKinds = map[string]bool{"purchase_in": true, "issue": true, "return": true, "adjust": true, "damage": true, "transfer": true}

// Move is one stock ledger entry. Qty is positive for in-kinds and out-kinds (the
// ledger stores the signed value); adjust takes a signed qty.
type Move struct {
	ItemID    uuid.UUID
	Kind      string
	Qty       float64
	UnitCost  *float64
	BatchNo   string
	ExpiryOn  *string
	StoreID   *uuid.UUID
	RefEntity string
	RefID     *uuid.UUID
	Date      string
	Notes     string
	// TransferID pairs the two legs of a transfer; EnteredQty/EnteredUnit keep what was typed
	// when it was converted to the item's unit.
	TransferID  *uuid.UUID
	EnteredQty  *float64
	EnteredUnit string
}

// Post appends a move. Outgoing moves get the FIFO unit cost when none is given. The
// item row is locked so concurrent issues see each other's layers. Returns the unit cost.
func Post(ctx context.Context, tx db.Querier, org, by uuid.UUID, mv Move) (*float64, error) {
	qty := mv.Qty
	if s := sign[mv.Kind]; s != 0 {
		qty = s * mv.Qty
	}
	if _, err := tx.Exec(ctx, `SELECT 1 FROM items WHERE id=$1 AND org_id=$2 FOR UPDATE`, mv.ItemID, org); err != nil {
		return nil, err
	}
	cost := mv.UnitCost
	if qty < 0 && cost == nil {
		var err error
		if cost, err = fifoCost(ctx, tx, org, mv.ItemID, -qty); err != nil {
			return nil, err
		}
	}
	var refEntity *string
	if mv.RefEntity != "" {
		refEntity = &mv.RefEntity
	}
	_, err := tx.Exec(ctx, `INSERT INTO stock_moves(org_id, item_id, kind, qty, unit_cost, batch_no, expiry_on, store_id, ref_entity, ref_id, date, notes, created_by,
			transfer_id, entered_qty, entered_unit)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,coalesce($11::date, org_today($1)),$12,$13,$14,$15,$16)`,
		org, mv.ItemID, mv.Kind, qty, cost, mv.BatchNo, mv.ExpiryOn, mv.StoreID, refEntity, mv.RefID, nilIfEmpty(mv.Date), mv.Notes, by,
		mv.TransferID, mv.EnteredQty, nilIfEmpty(mv.EnteredUnit))
	return cost, err
}

func nilIfEmpty(s string) any {
	if s == "" {
		return nil
	}
	return s
}

// fifoCost is the average unit cost of taking qty out next: in-layers (oldest first) minus
// everything already taken out. Units beyond the known layers cost the last layer's price
// (else the item's default price); nil when nothing is known.
func fifoCost(ctx context.Context, tx db.Querier, org, item uuid.UUID, qty float64) (*float64, error) {
	var out float64
	var defPrice *float64
	if err := tx.QueryRow(ctx, `SELECT coalesce(-sum(qty) FILTER (WHERE qty < 0), 0), (SELECT default_price FROM items WHERE id=$2)
		FROM stock_moves WHERE org_id=$1 AND item_id=$2`, org, item).Scan(&out, &defPrice); err != nil {
		return nil, err
	}
	rows, err := tx.Query(ctx, `SELECT qty, unit_cost FROM stock_moves WHERE org_id=$1 AND item_id=$2 AND qty > 0 ORDER BY date, id`, org, item)
	if err != nil {
		return nil, err
	}
	type layer struct {
		q float64
		c *float64
	}
	layers, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (layer, error) {
		var l layer
		return l, r.Scan(&l.q, &l.c)
	})
	if err != nil {
		return nil, err
	}
	skip, need, total, last := out, qty, 0.0, defPrice
	known := false
	for _, l := range layers {
		if l.c != nil {
			last = l.c
		}
		take := l.q
		if skip > 0 {
			d := min(skip, take)
			skip, take = skip-d, take-d
		}
		if take <= 0 || need <= 0 {
			continue
		}
		d := min(take, need)
		if l.c != nil {
			total += d * *l.c
			known = true
		} else if last != nil {
			total += d * *last
			known = true
		}
		need -= d
	}
	if need > 0 && last != nil {
		total += need * *last
		known = true
	}
	if !known {
		return nil, nil
	}
	avg := total / qty
	return &avg, nil
}

type moveIn struct {
	ItemID   uuid.UUID  `json:"item_id"`
	Kind     string     `json:"kind"`
	Qty      float64    `json:"qty"`
	UnitCost *float64   `json:"unit_cost"`
	BatchNo  string     `json:"batch_no"`
	ExpiryOn *string    `json:"expiry_on"`
	StoreID  *uuid.UUID `json:"store_id"`
	ToStore  *uuid.UUID `json:"to_store_id"` // transfer only
	Unit     string     `json:"unit"`        // optional; converted to the item's unit
	Date     string     `json:"date"`
	Notes    string     `json:"notes"`
}

func (m *Module) createMove(c fiber.Ctx) error {
	var in moveIn
	if err := c.Bind().Body(&in); err != nil {
		return bad()
	}
	org, by := httpx.OrgID(c), httpx.UserID(c)
	f := map[string]string{}
	if !manualKinds[in.Kind] {
		f["kind"] = "invalid"
	}
	if in.Qty == 0 || in.Qty > 1e12 || in.Qty < -1e12 || (in.Kind != "adjust" && in.Qty < 0) {
		f["qty"] = "invalid"
	}
	if in.UnitCost != nil && (*in.UnitCost < 0 || *in.UnitCost > 1e12) {
		f["unit_cost"] = "invalid"
	}
	if in.Date != "" {
		if _, err := time.Parse("2006-01-02", in.Date); err != nil {
			f["date"] = "invalid"
		}
	}
	if in.ExpiryOn != nil {
		if _, err := time.Parse("2006-01-02", *in.ExpiryOn); err != nil {
			f["expiry_on"] = "invalid"
		}
	}
	if len(in.BatchNo) > 60 || len(in.Notes) > 2000 {
		f["batch_no"] = "too_long"
	}
	ok, err := exists(c, m.d.DB, `SELECT 1 FROM items WHERE id=$1 AND org_id=$2 AND deleted_at IS NULL`, in.ItemID, org)
	if err != nil {
		return err
	}
	if !ok {
		f["item_id"] = "invalid"
	}
	for k, st := range map[string]*uuid.UUID{"store_id": in.StoreID, "to_store_id": in.ToStore} {
		if st == nil {
			continue
		}
		if ok, err := exists(c, m.d.DB, `SELECT 1 FROM features WHERE id=$1 AND org_id=$2 AND deleted_at IS NULL`, *st, org); err != nil {
			return err
		} else if !ok {
			f[k] = "invalid"
		}
	}
	if in.Kind == "transfer" {
		if in.ToStore == nil {
			f["to_store_id"] = "required"
		} else if in.StoreID != nil && *in.StoreID == *in.ToStore {
			f["to_store_id"] = "same_store"
		}
	}
	entered := in.Qty
	if len(f) == 0 && in.Unit != "" {
		q, err := Convert(c, m.d.DB, org, in.ItemID, in.Qty, in.Unit)
		if errors.Is(err, ErrUnitMismatch) {
			f["unit"] = "unit_mismatch"
		} else if err != nil {
			return err
		} else if q == 0 {
			f["qty"] = "invalid"
		}
		in.Qty = q
	}
	if len(f) > 0 {
		return validation(f)
	}
	if !perm.FromCtx(c).SeeMoney {
		in.UnitCost = nil
	}
	tx, err := m.d.DB.Begin(c)
	if err != nil {
		return err
	}
	defer tx.Rollback(c)
	if in.Date == "" {
		if err := tx.QueryRow(c, `SELECT to_char((now() AT TIME ZONE co.timezone)::date, 'YYYY-MM-DD') FROM orgs o JOIN countries co ON co.code=o.country_code WHERE o.id=$1`, org).Scan(&in.Date); err != nil {
			return err
		}
	}
	mv := Move{ItemID: in.ItemID, Kind: in.Kind, Qty: in.Qty, UnitCost: in.UnitCost, BatchNo: in.BatchNo,
		ExpiryOn: in.ExpiryOn, StoreID: in.StoreID, Date: in.Date, Notes: in.Notes}
	if in.Unit != "" {
		mv.EnteredQty, mv.EnteredUnit = &entered, in.Unit
	}
	if in.Kind == "transfer" {
		if err := transfer(c, tx, org, by, mv, *in.ToStore); err != nil {
			return err
		}
	} else if _, err := Post(c, tx, org, by, mv); err != nil {
		return err
	}
	if err := history.Record(c, tx, history.Entry{OrgID: org, Entity: "items", EntityID: in.ItemID, Op: "update", By: by,
		Diff: map[string]any{"stock_move": in.Kind, "qty": in.Qty, "date": in.Date}}); err != nil {
		return err
	}
	j, err := m.fetchItem(c, tx, in.ItemID)
	if err != nil {
		return err
	}
	if err := tx.Commit(c); err != nil {
		return err
	}
	return sendJSON(c, 201, j)
}

var moveSpec = listquery.Spec{
	Filters: map[string]listquery.Field{"item_id": {Column: "t.item_id", Type: listquery.UUID}, "kind": {Column: "t.kind", Type: listquery.Text},
		"store_id": {Column: "t.store_id", Type: listquery.UUID},
		"date":     {Column: "t.date", Type: listquery.Time}, "ref_id": {Column: "t.ref_id", Type: listquery.UUID}},
	Sorts:       map[string]listquery.Field{"date": {Column: "t.date", Type: listquery.Time}},
	DefaultSort: "-date", IDColumn: "t.id",
}

func (m *Module) listMoves(c fiber.Ctx) error {
	return m.page(c, moveSpec, "SELECT (to_jsonb(t) - 'org_id'"+moneyless(perm.FromCtx(c), "unit_cost")+
		" || jsonb_build_object('store_name', (SELECT name FROM features WHERE id=t.store_id)))", " FROM stock_moves t", "t.org_id = $1", nil)
}

func itoa(n int) string { return strconv.Itoa(n) }
