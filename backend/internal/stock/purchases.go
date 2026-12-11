package stock

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"strings"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"app/internal/approvals"
	"app/internal/platform/db"
	"app/internal/platform/history"
	"app/internal/platform/httpx"
	"app/internal/platform/listquery"
	"app/internal/platform/perm"
)

// Purchases: draft → submit → pending (approval rule matched) or approved → received
// (purchase_in stock moves at price incl. tax) → paid. A pending purchase can still be
// edited (it is re-requested); its stock effect is posted only after approval (RULES §2).

type lineIn struct {
	ItemID   uuid.UUID `json:"item_id"`
	Qty      float64   `json:"qty"`
	Price    *float64  `json:"price"`
	TaxPct   float64   `json:"tax_pct"`
	BatchNo  string    `json:"batch_no"`
	ExpiryOn *string   `json:"expiry_on"`
	Unit     string    `json:"unit"` // optional: qty (and price per unit) entered in this unit, stored in the item's unit
}

type purchaseIn struct {
	ID        opt[uuid.UUID] `json:"id"`
	PartyID   opt[uuid.UUID] `json:"party_id"`
	Date      opt[string]    `json:"date"`
	InvoiceNo opt[string]    `json:"invoice_no"`
	IsAsset   opt[bool]      `json:"is_asset"`
	Notes     opt[string]    `json:"notes"`
	Lines     *[]lineIn      `json:"lines"`
	Submit    bool           `json:"submit"`
	Version   int            `json:"version"`
}

func orgToday(ctx context.Context, q db.Querier, org uuid.UUID) (string, error) {
	var d string
	err := q.QueryRow(ctx, `SELECT to_char((now() AT TIME ZONE co.timezone)::date, 'YYYY-MM-DD')
		FROM orgs o JOIN countries co ON co.code=o.country_code WHERE o.id=$1`, org).Scan(&d)
	return d, err
}

func validDate(s string) bool { _, err := time.Parse("2006-01-02", s); return err == nil }

func (m *Module) checkPurchase(c fiber.Ctx, in *purchaseIn, creating bool) (map[string]any, error) {
	org := httpx.OrgID(c)
	f, v := map[string]string{}, map[string]any{}
	if in.PartyID.Set {
		if !in.PartyID.Null {
			ok, err := exists(c, m.d.DB, `SELECT 1 FROM parties WHERE id=$1 AND org_id=$2 AND deleted_at IS NULL`, in.PartyID.V, org)
			if err != nil {
				return nil, err
			}
			if !ok {
				f["party_id"] = "invalid"
			}
		}
		v["party_id"] = in.PartyID.val()
	}
	if in.Date.Set {
		if in.Date.Null || !validDate(in.Date.V) {
			f["date"] = "invalid"
		}
		v["date"] = in.Date.V
	} else if creating {
		d, err := orgToday(c, m.d.DB, org)
		if err != nil {
			return nil, err
		}
		v["date"] = d
	}
	if in.InvoiceNo.Set {
		if len(in.InvoiceNo.V) > 60 {
			f["invoice_no"] = "too_long"
		}
		v["invoice_no"] = strings.TrimSpace(in.InvoiceNo.V)
	}
	if in.Notes.Set {
		if len([]rune(in.Notes.V)) > 4000 {
			f["notes"] = "too_long"
		}
		v["notes"] = in.Notes.V
	}
	if in.IsAsset.Set {
		v["is_asset"] = in.IsAsset.V
	}
	if in.Lines != nil {
		if len(*in.Lines) > 200 {
			f["lines"] = "too_long"
		}
		for i, l := range *in.Lines {
			k := "lines." + itoa(i) + "."
			if l.Qty <= 0 || l.Qty > 1e12 {
				f[k+"qty"] = "invalid"
			}
			if l.Price != nil && (*l.Price < 0 || *l.Price > 1e12) {
				f[k+"price"] = "invalid"
			}
			if l.TaxPct < 0 || l.TaxPct > 100 {
				f[k+"tax_pct"] = "invalid"
			}
			if len(l.BatchNo) > 60 {
				f[k+"batch_no"] = "too_long"
			}
			if l.ExpiryOn != nil && !validDate(*l.ExpiryOn) {
				f[k+"expiry_on"] = "invalid"
			}
			ok, err := exists(c, m.d.DB, `SELECT 1 FROM items WHERE id=$1 AND org_id=$2 AND deleted_at IS NULL`, l.ItemID, org)
			if err != nil {
				return nil, err
			}
			if !ok {
				f[k+"item_id"] = "invalid"
				continue
			}
			if l.Unit != "" && f[k+"qty"] == "" {
				q, err := Convert(c, m.d.DB, org, l.ItemID, l.Qty, l.Unit)
				if errors.Is(err, ErrUnitMismatch) || q == 0 {
					f[k+"unit"] = "unit_mismatch"
					continue
				} else if err != nil {
					return nil, err
				}
				if l.Price != nil { // same money for the line: price per item unit
					p := *l.Price * l.Qty / q
					(*in.Lines)[i].Price = &p
				}
				(*in.Lines)[i].Qty, (*in.Lines)[i].Unit = q, ""
			}
		}
	}

	if len(f) > 0 {
		return nil, validation(f)
	}
	return v, nil
}

func lineTotal(qty float64, price *float64, tax float64) float64 {
	if price == nil {
		return 0
	}
	return qty * *price * (1 + tax/100)
}

// writeLines replaces the purchase's lines and returns the new total.
func writeLines(ctx context.Context, tx pgx.Tx, org, id uuid.UUID, lines []lineIn) (float64, error) {
	if _, err := tx.Exec(ctx, `DELETE FROM purchase_lines WHERE purchase_id=$1`, id); err != nil {
		return 0, err
	}
	total := 0.0
	for i, l := range lines {
		if _, err := tx.Exec(ctx, `INSERT INTO purchase_lines(org_id, purchase_id, item_id, qty, price, tax_pct, batch_no, expiry_on, sort)
			VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9)`, org, id, l.ItemID, l.Qty, l.Price, l.TaxPct, l.BatchNo, l.ExpiryOn, i); err != nil {
			return 0, err
		}
		total += lineTotal(l.Qty, l.Price, l.TaxPct)
	}
	return math.Round(total*100) / 100, nil
}

const purchaseJSON = `to_jsonb(t) - 'org_id' || jsonb_build_object('party_name', p.name,
	'lines', coalesce((SELECT jsonb_agg(to_jsonb(l) - 'org_id' - 'purchase_id' || jsonb_build_object('item_name', i.name, 'unit', i.unit) ORDER BY l.sort)
		FROM purchase_lines l JOIN items i ON i.id=l.item_id WHERE l.purchase_id=t.id), '[]'::jsonb),
	'approval_id', (SELECT ap.id FROM approvals ap WHERE ap.entity_type='purchases' AND ap.entity_id=t.id AND ap.status='pending'))`
const purchaseFrom = ` FROM purchases t LEFT JOIN parties p ON p.id=t.party_id`

// hideMoney removes amounts for roles without see_money.
func hideMoney(a *perm.Access) func(json.RawMessage) (json.RawMessage, error) {
	if a.SeeMoney {
		return nil
	}
	return func(j json.RawMessage) (json.RawMessage, error) {
		var row map[string]any
		if err := json.Unmarshal(j, &row); err != nil {
			return nil, err
		}
		delete(row, "total")
		delete(row, "paid")
		if ls, ok := row["lines"].([]any); ok {
			for _, l := range ls {
				if lm, ok := l.(map[string]any); ok {
					delete(lm, "price")
					delete(lm, "tax_pct")
				}
			}
		}
		return json.Marshal(row)
	}
}

func (m *Module) fetchPurchase(c fiber.Ctx, q db.Querier, id uuid.UUID) (json.RawMessage, error) {
	var j json.RawMessage
	err := q.QueryRow(c, `SELECT `+purchaseJSON+purchaseFrom+` WHERE t.id=$1 AND t.org_id=$2 AND t.deleted_at IS NULL`, id, httpx.OrgID(c)).Scan(&j)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, httpx.ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	if h := hideMoney(perm.FromCtx(c)); h != nil {
		return h(j)
	}
	return j, nil
}

var purchaseSpec = listquery.Spec{
	Filters: map[string]listquery.Field{"status": {Column: "t.status", Type: listquery.Text}, "party_id": {Column: "t.party_id", Type: listquery.UUID},
		"date": {Column: "t.date", Type: listquery.Time}, "is_asset": {Column: "t.is_asset", Type: listquery.Bool}},
	Sorts:       map[string]listquery.Field{"date": {Column: "t.date", Type: listquery.Time}, "updated_at": {Column: "t.updated_at", Type: listquery.Time}},
	DefaultSort: "-date", IDColumn: "t.id",
}

func (m *Module) listPurchases(c fiber.Ctx) error {
	cond := "t.org_id = $1 AND t.deleted_at IS NULL"
	if c.Query("unpaid") == "true" {
		cond += " AND t.status IN ('approved','ordered','received') AND t.paid < t.total"
	}
	return m.page(c, purchaseSpec, "SELECT ("+purchaseJSON+")", purchaseFrom, cond, hideMoney(perm.FromCtx(c)))
}

func (m *Module) getPurchase(c fiber.Ctx) error {
	id, err := idParam(c, "id")
	if err != nil {
		return err
	}
	j, err := m.fetchPurchase(c, m.d.DB, id)
	if err != nil {
		return err
	}
	return sendJSON(c, 200, j)
}

// submit asks for approval when a rule matches; else the purchase is approved at once.
func submit(ctx context.Context, tx pgx.Tx, a *perm.Access, id uuid.UUID) error {
	var total float64
	var isAsset bool
	var n int
	if err := tx.QueryRow(ctx, `SELECT total, is_asset, (SELECT count(*) FROM purchase_lines WHERE purchase_id=$1) FROM purchases WHERE id=$1`, id).
		Scan(&total, &isAsset, &n); err != nil {
		return err
	}
	if n == 0 {
		return validation(map[string]string{"lines": "required"})
	}
	kind := "purchase"
	if isAsset {
		kind = "asset_purchase"
	}
	pending, err := approvals.Request(ctx, tx, a, approvals.Req{Kind: kind, EntityType: "purchases", EntityID: id, Amount: total,
		Summary: "Purchase of " + itoa(n) + " line(s)"})
	if err != nil {
		return err
	}
	status := "approved"
	if pending {
		status = "pending"
	}
	_, err = tx.Exec(ctx, `UPDATE purchases SET status=$2, version=version+1, updated_by=$3 WHERE id=$1`, id, status, a.UserID)
	return err
}

func decidePurchase(ctx context.Context, tx pgx.Tx, org, id, by uuid.UUID, approved bool) error {
	status := "rejected"
	if approved {
		status = "approved"
	}
	_, err := tx.Exec(ctx, `UPDATE purchases SET status=$3, version=version+1, updated_by=$4 WHERE id=$1 AND org_id=$2 AND status='pending'`, id, org, status, by)
	return err
}

func (m *Module) createPurchase(c fiber.Ctx) error {
	var in purchaseIn
	if err := c.Bind().Body(&in); err != nil {
		return bad()
	}
	v, err := m.checkPurchase(c, &in, true)
	if err != nil {
		return err
	}
	a := perm.FromCtx(c)
	org, by := httpx.OrgID(c), httpx.UserID(c)
	tx, err := m.d.DB.Begin(c)
	if err != nil {
		return err
	}
	defer tx.Rollback(c)
	cols, args := []string{"org_id", "created_by", "updated_by"}, []any{org, by, by}
	if in.ID.Set && !in.ID.Null {
		cols, args = append(cols, "id"), append(args, in.ID.V)
	}
	for k, x := range v {
		cols, args = append(cols, k), append(args, x)
	}
	phs := make([]string, len(args))
	for i := range args {
		phs[i] = "$" + itoa(i+1)
	}
	var id uuid.UUID
	err = tx.QueryRow(c, `INSERT INTO purchases(`+strings.Join(cols, ",")+`) VALUES (`+strings.Join(phs, ",")+`) RETURNING id`, args...).Scan(&id)
	if err != nil && strings.Contains(err.Error(), "SQLSTATE 23505") {
		return httpx.Err(409, "already_exists", "This record already exists")
	}
	if err != nil {
		return err
	}
	if in.Lines != nil {
		total, err := writeLines(c, tx, org, id, *in.Lines)
		if err != nil {
			return err
		}
		if _, err := tx.Exec(c, `UPDATE purchases SET total=$2 WHERE id=$1`, id, total); err != nil {
			return err
		}
		v["lines"] = len(*in.Lines)
	}
	if in.Submit {
		if err := submit(c, tx, a, id); err != nil {
			return err
		}
	}
	if err := history.Record(c, tx, history.Entry{OrgID: org, Entity: "purchases", EntityID: id, Op: "create", By: by, Diff: v}); err != nil {
		return err
	}
	j, err := m.fetchPurchase(c, tx, id)
	if err != nil {
		return err
	}
	if err := tx.Commit(c); err != nil {
		return err
	}
	return sendJSON(c, 201, j)
}

// lockPurchase loads the status for a state change (404 when not in the org).
func lockPurchase(c fiber.Ctx, tx pgx.Tx, id uuid.UUID) (status string, version int, err error) {
	err = tx.QueryRow(c, `SELECT status, version FROM purchases WHERE id=$1 AND org_id=$2 AND deleted_at IS NULL FOR UPDATE`, id, httpx.OrgID(c)).Scan(&status, &version)
	if errors.Is(err, pgx.ErrNoRows) {
		err = httpx.ErrNotFound
	}
	return
}

func (m *Module) updatePurchase(c fiber.Ctx) error {
	id, err := idParam(c, "id")
	if err != nil {
		return err
	}
	var in purchaseIn
	if err := c.Bind().Body(&in); err != nil {
		return bad()
	}
	if in.Version == 0 {
		return validation(map[string]string{"version": "required"})
	}
	v, err := m.checkPurchase(c, &in, false)
	if err != nil {
		return err
	}
	a := perm.FromCtx(c)
	org, by := httpx.OrgID(c), httpx.UserID(c)
	tx, err := m.d.DB.Begin(c)
	if err != nil {
		return err
	}
	defer tx.Rollback(c)
	status, version, err := lockPurchase(c, tx, id)
	if err != nil {
		return err
	}
	if version != in.Version {
		j, err := m.fetchPurchase(c, tx, id)
		if err != nil {
			return err
		}
		return c.Status(409).JSON(fiber.Map{"error": httpx.ErrConflict, "current": j})
	}
	if status != "draft" && status != "pending" && status != "rejected" {
		return httpx.Err(409, "purchase_locked", "An approved or received purchase cannot be changed")
	}
	sets, args := []string{"version = version + 1", "updated_by = $3"}, []any{id, org, by}
	for k, x := range v {
		args = append(args, x)
		sets = append(sets, k+" = $"+itoa(len(args)))
	}
	if status == "rejected" {
		sets = append(sets, "status = 'draft'")
	}
	if _, err := tx.Exec(c, `UPDATE purchases SET `+strings.Join(sets, ", ")+` WHERE id=$1 AND org_id=$2`, args...); err != nil {
		return err
	}
	if in.Lines != nil {
		total, err := writeLines(c, tx, org, id, *in.Lines)
		if err != nil {
			return err
		}
		if _, err := tx.Exec(c, `UPDATE purchases SET total=$2 WHERE id=$1`, id, total); err != nil {
			return err
		}
		v["lines"] = len(*in.Lines)
	}
	if status == "pending" || in.Submit { // an edited pending purchase is re-requested
		if err := submit(c, tx, a, id); err != nil {
			return err
		}
	}
	if err := history.Record(c, tx, history.Entry{OrgID: org, Entity: "purchases", EntityID: id, Op: "update", By: by, Diff: v}); err != nil {
		return err
	}
	j, err := m.fetchPurchase(c, tx, id)
	if err != nil {
		return err
	}
	if err := tx.Commit(c); err != nil {
		return err
	}
	return sendJSON(c, 200, j)
}

// transition runs fn on a locked purchase in one transaction and returns the fetched row.
func (m *Module) transition(c fiber.Ctx, op string, fn func(tx pgx.Tx, id uuid.UUID, status string) (map[string]any, error)) error {
	id, err := idParam(c, "id")
	if err != nil {
		return err
	}
	tx, err := m.d.DB.Begin(c)
	if err != nil {
		return err
	}
	defer tx.Rollback(c)
	status, _, err := lockPurchase(c, tx, id)
	if err != nil {
		return err
	}
	diff, err := fn(tx, id, status)
	if err != nil {
		return err
	}
	diff["action"] = op
	if err := history.Record(c, tx, history.Entry{OrgID: httpx.OrgID(c), Entity: "purchases", EntityID: id, Op: "update", By: httpx.UserID(c), Diff: diff}); err != nil {
		return err
	}
	j, err := m.fetchPurchase(c, tx, id)
	if err != nil {
		return err
	}
	if err := tx.Commit(c); err != nil {
		return err
	}
	return sendJSON(c, 200, j)
}

var errPending = httpx.Err(409, "approval_pending", "This purchase is waiting for approval")

func (m *Module) submitPurchase(c fiber.Ctx) error {
	return m.transition(c, "submit", func(tx pgx.Tx, id uuid.UUID, status string) (map[string]any, error) {
		if status != "draft" && status != "rejected" {
			return nil, httpx.Err(409, "already_submitted", "This purchase was already submitted")
		}
		return map[string]any{}, submit(c, tx, perm.FromCtx(c), id)
	})
}

func (m *Module) receivePurchase(c fiber.Ctx) error {
	a := perm.FromCtx(c)
	if !a.Can("purchases.edit") && !a.Can("stock.create") {
		return perm.ErrDenied
	}
	var in struct {
		Date string `json:"date"`
	}
	_ = c.Bind().Body(&in)
	if in.Date != "" && !validDate(in.Date) {
		return validation(map[string]string{"date": "invalid"})
	}
	return m.transition(c, "receive", func(tx pgx.Tx, id uuid.UUID, status string) (map[string]any, error) {
		switch status {
		case "approved", "ordered":
		case "pending":
			return nil, errPending
		case "draft", "rejected":
			return nil, httpx.Err(409, "not_submitted", "Submit this purchase first")
		default:
			return nil, httpx.Err(409, "already_received", "This purchase was already received or cancelled")
		}
		org := httpx.OrgID(c)
		date := in.Date
		if date == "" {
			var err error
			if date, err = orgToday(c, tx, org); err != nil {
				return nil, err
			}
		}
		rows, err := tx.Query(c, `SELECT item_id, qty, price, tax_pct, batch_no, expiry_on::text FROM purchase_lines WHERE purchase_id=$1 ORDER BY sort`, id)
		if err != nil {
			return nil, err
		}
		lines, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (lineIn, error) {
			var l lineIn
			return l, r.Scan(&l.ItemID, &l.Qty, &l.Price, &l.TaxPct, &l.BatchNo, &l.ExpiryOn)
		})
		if err != nil {
			return nil, err
		}
		var isAsset bool
		if err := tx.QueryRow(c, `SELECT is_asset FROM purchases WHERE id=$1`, id).Scan(&isAsset); err != nil {
			return nil, err
		}
		if isAsset { // machines and tools become assets, not stock
			n, err := receiveAssets(c, tx, org, a.UserID, id, date, lines)
			if err != nil {
				return nil, err
			}
			_, err = tx.Exec(c, `UPDATE purchases SET status=CASE WHEN paid >= total AND total > 0 THEN 'paid' ELSE 'received' END,
				received_at=now(), received_on=$3, version=version+1, updated_by=$2 WHERE id=$1`, id, a.UserID, date)
			return map[string]any{"date": date, "assets": n}, err
		}
		for _, l := range lines {
			var cost *float64
			if l.Price != nil {
				x := *l.Price * (1 + l.TaxPct/100)
				cost = &x
			}
			if _, err := Post(c, tx, org, a.UserID, Move{ItemID: l.ItemID, Kind: "purchase_in", Qty: l.Qty, UnitCost: cost, BatchNo: l.BatchNo,
				ExpiryOn: l.ExpiryOn, RefEntity: "purchases", RefID: &id, Date: date}); err != nil {
				return nil, err
			}
		}
		_, err = tx.Exec(c, `UPDATE purchases SET status=CASE WHEN paid >= total AND total > 0 THEN 'paid' ELSE 'received' END,
			received_at=now(), received_on=$3, version=version+1, updated_by=$2 WHERE id=$1`, id, a.UserID, date)
		return map[string]any{"date": date}, err
	})
}

// receiveAssets creates one asset per line of a received asset purchase (TODO 27): named after
// the item, typed from its category (tool → tool, else other), on the org's first farm, cost =
// the line total incl. tax; a line of several units is one pooled asset. Returns how many.
func receiveAssets(ctx context.Context, tx pgx.Tx, org, by, purchase uuid.UUID, date string, lines []lineIn) (int, error) {
	var farm uuid.UUID
	err := tx.QueryRow(ctx, `SELECT id FROM farms WHERE org_id=$1 AND deleted_at IS NULL ORDER BY created_at, id LIMIT 1`, org).Scan(&farm)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, httpx.Err(409, "no_farm", "Add a farm before receiving machines or tools")
	}
	if err != nil {
		return 0, err
	}
	for _, l := range lines {
		var pooled *int
		if l.Qty > 1 {
			n := int(math.Round(l.Qty))
			pooled = &n
		}
		var cost *float64
		if l.Price != nil {
			x := math.Round(lineTotal(l.Qty, l.Price, l.TaxPct)*100) / 100
			cost = &x
		}
		var aid uuid.UUID
		if err := tx.QueryRow(ctx, `INSERT INTO assets(org_id, farm_id, type, name, purchase_on, purchase_id, cost, pooled_qty, created_by, updated_by)
			SELECT $1, $2, (SELECT id FROM lookup_values WHERE list_key='asset_type'
				AND code = CASE WHEN (SELECT code FROM lookup_values WHERE id=i.category)='tool' THEN 'tool' ELSE 'other' END),
				left(i.name, 120), $4::date, $5, $6, $7, $8, $8
			FROM items i WHERE i.id=$3 RETURNING id`, org, farm, l.ItemID, date, purchase, cost, pooled, by).Scan(&aid); err != nil {
			return 0, err
		}
		if err := history.Record(ctx, tx, history.Entry{OrgID: org, Entity: "assets", EntityID: aid, Op: "create", By: by,
			Diff: map[string]any{"purchase_id": purchase}}); err != nil {
			return 0, err
		}
	}
	return len(lines), nil
}

func (m *Module) payPurchase(c fiber.Ctx) error {

	var in struct {
		Amount float64 `json:"amount"`
	}
	if err := c.Bind().Body(&in); err != nil || in.Amount <= 0 || in.Amount > 1e12 {
		return validation(map[string]string{"amount": "invalid"})
	}
	if !perm.FromCtx(c).SeeMoney {
		return perm.ErrDenied
	}
	return m.transition(c, "pay", func(tx pgx.Tx, id uuid.UUID, status string) (map[string]any, error) {
		switch status {
		case "approved", "ordered", "received":
		case "pending":
			return nil, errPending
		default:
			return nil, httpx.Err(409, "not_payable", "This purchase cannot take a payment now")
		}
		_, err := tx.Exec(c, `UPDATE purchases SET paid=paid+$2, paid_direct=paid_direct+$2, paid_direct_on=org_today(org_id),
			status=CASE WHEN status='received' AND paid+$2 >= total THEN 'paid' ELSE status END, version=version+1, updated_by=$3 WHERE id=$1`,
			id, in.Amount, httpx.UserID(c))
		return map[string]any{"paid": in.Amount}, err
	})
}

func (m *Module) cancelPurchase(c fiber.Ctx) error {
	return m.transition(c, "cancel", func(tx pgx.Tx, id uuid.UUID, status string) (map[string]any, error) {
		if status == "received" || status == "paid" || status == "cancelled" {
			return nil, httpx.Err(409, "already_received", "A received purchase cannot be cancelled; post a stock adjustment instead")
		}
		if err := approvals.Cancel(c, tx, "purchases", id); err != nil {
			return nil, err
		}
		_, err := tx.Exec(c, `UPDATE purchases SET status='cancelled', version=version+1, updated_by=$2 WHERE id=$1`, id, httpx.UserID(c))
		return map[string]any{}, err
	})
}

func (m *Module) deletePurchase(c fiber.Ctx) error {
	return m.softDelete(c, "purchases", ` AND status IN ('draft','cancelled','rejected')`)
}
