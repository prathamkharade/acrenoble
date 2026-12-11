package stock

import (
	"context"
	"encoding/json"
	"errors"
	"math"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"app/internal/platform/db"
	"app/internal/platform/history"
	"app/internal/platform/httpx"
	"app/internal/platform/listquery"
	"app/internal/platform/perm"
)

// Goods receipts (GRN, M13-B3): an approved or ordered purchase is received in parts. Each receipt line takes the
// quantity delivered and how much of it was rejected; the accepted rest goes to stock at the line's unit cost
// (price incl. tax + freight share per unit) and to the ledger (event grn:<receipt id> on the purchase). When every
// line is fully accepted — or the order is closed short — the purchase is received and its total becomes the
// accepted value. Each receipt writes an automatic vendor review (RULES §17).

type receiptLineIn struct {
	PurchaseLineID uuid.UUID `json:"purchase_line_id"`
	QtyReceived    float64   `json:"qty_received"`
	QtyRejected    float64   `json:"qty_rejected"`
	Reason         string    `json:"reason"`
}

type receiptIn struct {
	ID         *uuid.UUID      `json:"id"`
	Date       string          `json:"date"`
	Notes      string          `json:"notes"`
	DocumentID *uuid.UUID      `json:"document_id"`
	Lines      []receiptLineIn `json:"lines"`
}

type poLine struct {
	ID       uuid.UUID
	ItemID   uuid.UUID
	Qty      float64
	Price    *float64
	TaxPct   float64
	Freight  float64
	BatchNo  string
	ExpiryOn *string
	Accepted float64
}

// unitCost: price incl. tax plus the line's freight share per unit (nil when the line has no price and no freight).
func (l poLine) unitCost() *float64 {
	if l.Price == nil && l.Freight == 0 {
		return nil
	}
	x := l.Freight / l.Qty
	if l.Price != nil {
		x += *l.Price * (1 + l.TaxPct/100)
	}
	return &x
}

func poLines(ctx context.Context, q db.Querier, purchase uuid.UUID) ([]poLine, error) {
	rows, err := q.Query(ctx, `SELECT l.id, l.item_id, l.qty::float8, l.price::float8, l.tax_pct::float8, l.freight::float8, l.batch_no, l.expiry_on::text,
			coalesce((SELECT sum(rl.qty_received - rl.qty_rejected) FROM purchase_receipt_lines rl WHERE rl.purchase_line_id=l.id), 0)::float8
		FROM purchase_lines l WHERE l.purchase_id=$1 ORDER BY l.sort, l.id`, purchase)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (poLine, error) {
		var l poLine
		return l, r.Scan(&l.ID, &l.ItemID, &l.Qty, &l.Price, &l.TaxPct, &l.Freight, &l.BatchNo, &l.ExpiryOn, &l.Accepted)
	})
}

// acceptedValue is the money of what was accepted so far (the payable of a received-in-parts purchase).
func acceptedValue(lines []poLine) float64 {
	t := 0.0
	for _, l := range lines {
		if c := l.unitCost(); c != nil {
			t += l.Accepted * *c
		}
	}
	return round2(t)
}

func (m *Module) createReceipt(c fiber.Ctx) error {
	a := perm.FromCtx(c)
	if !a.Can("purchases.edit") && !a.Can("stock.create") {
		return perm.ErrDenied
	}
	var in receiptIn
	if err := c.Bind().Body(&in); err != nil {
		return bad()
	}
	f := map[string]string{}
	if in.Date != "" && !validDate(in.Date) {
		f["date"] = "invalid"
	}
	if len([]rune(in.Notes)) > 2000 {
		f["notes"] = "too_long"
	}
	if len(in.Lines) == 0 || len(in.Lines) > 200 {
		f["lines"] = "required"
	}
	org, by := httpx.OrgID(c), httpx.UserID(c)
	if in.DocumentID != nil {
		ok, err := exists(c, m.d.DB, `SELECT 1 FROM documents WHERE id=$1 AND org_id=$2 AND deleted_at IS NULL`, *in.DocumentID, org)
		if err != nil {
			return err
		}
		if !ok {
			f["document_id"] = "invalid"
		}
	}
	if len(f) > 0 {
		return validation(f)
	}
	if in.ID != nil { // an offline retry of a receipt already saved: return the purchase as it is
		var pid uuid.UUID
		err := m.d.DB.QueryRow(c, `SELECT purchase_id FROM purchase_receipts WHERE id=$1 AND org_id=$2`, *in.ID, org).Scan(&pid)
		if err == nil {
			j, err := m.fetchPurchase(c, m.d.DB, pid)
			if err != nil {
				return err
			}
			return sendJSON(c, 200, j)
		} else if !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
	}
	return m.transition(c, "receipt", func(tx pgx.Tx, id uuid.UUID, status string) (map[string]any, error) {
		switch status {
		case "approved", "ordered":
		case "pending":
			return nil, errPending
		case "draft", "rejected":
			return nil, httpx.Err(409, "not_submitted", "Submit this purchase first")
		default:
			return nil, httpx.Err(409, "already_received", "This purchase was already received or cancelled")
		}
		var isAsset bool
		var party *uuid.UUID
		var expected *string
		var quote *uuid.UUID
		if err := tx.QueryRow(c, `SELECT is_asset, party_id, expected_on::text, quote_id FROM purchases WHERE id=$1`, id).Scan(&isAsset, &party, &expected, &quote); err != nil {
			return nil, err
		}
		if isAsset {
			return nil, httpx.Err(409, "asset_purchase", "Machines and tools are received in one go; use Receive")
		}
		lines, err := poLines(c, tx, id)
		if err != nil {
			return nil, err
		}
		byID := map[uuid.UUID]*poLine{}
		for i := range lines {
			byID[lines[i].ID] = &lines[i]
		}
		seen := map[uuid.UUID]bool{}
		for i, l := range in.Lines {
			k := "lines." + itoa(i) + "."
			pl := byID[l.PurchaseLineID]
			if pl == nil || seen[l.PurchaseLineID] {
				f[k+"purchase_line_id"] = "invalid"
				continue
			}
			seen[l.PurchaseLineID] = true
			if l.QtyReceived <= 0 || l.QtyReceived > 1e12 {
				f[k+"qty_received"] = "invalid"
			}
			if l.QtyRejected < 0 || l.QtyRejected > l.QtyReceived {
				f[k+"qty_rejected"] = "invalid"
			}
			if len([]rune(l.Reason)) > 200 {
				f[k+"reason"] = "too_long"
			}
			if l.QtyReceived-l.QtyRejected > pl.Qty-pl.Accepted+1e-9 {
				f[k+"qty_received"] = "over_ordered"
			}
		}
		if len(f) > 0 {
			return nil, validation(f)
		}
		date := in.Date
		if date == "" {
			if date, err = orgToday(c, tx, org); err != nil {
				return nil, err
			}
		}
		var rid uuid.UUID
		cols, args := []string{"org_id", "purchase_id", "no", "date", "received_by", "document_id", "notes", "created_by"},
			[]any{org, id, nil, date, by, in.DocumentID, in.Notes, by}
		var no string
		if err := tx.QueryRow(c, `SELECT doc_next_no($1, 'GRN', $2::date)`, org, date).Scan(&no); err != nil {
			return nil, err
		}
		args[2] = no
		if in.ID != nil {
			cols, args = append(cols, "id"), append(args, *in.ID)
		}
		if rid, err = insertRow(c, tx, "purchase_receipts", cols, args, nil); err != nil {
			return nil, err
		}
		recv, rej := 0.0, 0.0
		for _, l := range in.Lines {
			pl := byID[l.PurchaseLineID]
			if _, err := tx.Exec(c, `INSERT INTO purchase_receipt_lines(org_id, receipt_id, purchase_line_id, qty_received, qty_rejected, reason)
				VALUES ($1,$2,$3,$4,$5,$6)`, org, rid, l.PurchaseLineID, l.QtyReceived, l.QtyRejected, l.Reason); err != nil {
				return nil, err
			}
			recv, rej = recv+l.QtyReceived, rej+l.QtyRejected
			acc := l.QtyReceived - l.QtyRejected
			pl.Accepted += acc
			if acc > 0 {
				if _, err := Post(c, tx, org, by, Move{ItemID: pl.ItemID, Kind: "purchase_in", Qty: acc, UnitCost: pl.unitCost(), BatchNo: pl.BatchNo,
					ExpiryOn: pl.ExpiryOn, RefEntity: "purchases", RefID: &id, Date: date}); err != nil {
					return nil, err
				}
			}
		}
		done := true
		for _, l := range lines {
			if l.Accepted < l.Qty-1e-9 {
				done = false
			}
		}
		if err := completeReceipts(c, tx, id, by, lines, done); err != nil {
			return nil, err
		}
		if party != nil {
			if err := m.autoReview(c, tx, org, by, *party, id, rid, date, expected, quote, recv, rej); err != nil {
				return nil, err
			}
		}
		return map[string]any{"receipt": no, "date": date, "lines": len(in.Lines), "complete": done}, nil
	})
}

// completeReceipts moves a purchase received in parts on: complete → received (paid when covered) at the accepted
// value; else ordered.
func completeReceipts(ctx context.Context, tx pgx.Tx, id, by uuid.UUID, lines []poLine, complete bool) error {
	if !complete {
		_, err := tx.Exec(ctx, `UPDATE purchases SET status='ordered', version=version+1, updated_by=$2 WHERE id=$1`, id, by)
		return err
	}
	total := acceptedValue(lines)
	_, err := tx.Exec(ctx, `UPDATE purchases SET total=$2, status=CASE WHEN paid >= $2 AND $2 > 0 THEN 'paid' ELSE 'received' END,
		received_at=now(), received_on=(SELECT max(date) FROM purchase_receipts WHERE purchase_id=$1), version=version+1, updated_by=$3 WHERE id=$1`,
		id, total, by)
	return err
}

// closePurchase ends a purchase received in parts: what was not delivered is no longer expected or owed.
func (m *Module) closePurchase(c fiber.Ctx) error {
	return m.transition(c, "close", func(tx pgx.Tx, id uuid.UUID, status string) (map[string]any, error) {
		if status != "approved" && status != "ordered" {
			return nil, httpx.Err(409, "not_open", "Only an ordered purchase can be closed")
		}
		ok, err := exists(c, tx, `SELECT 1 FROM purchase_receipts WHERE purchase_id=$1`, id)
		if err != nil {
			return nil, err
		}
		if !ok {
			return nil, httpx.Err(409, "no_receipts", "Nothing was received yet; cancel the purchase instead")
		}
		lines, err := poLines(c, tx, id)
		if err != nil {
			return nil, err
		}
		if err := completeReceipts(c, tx, id, httpx.UserID(c), lines, true); err != nil {
			return nil, err
		}
		return map[string]any{"total": acceptedValue(lines)}, nil
	})
}

// ---------------------------------------------------------------- vendor reviews

// onTimeScore: on or before the expected date 5; 1–2 days late 4; 3–5 → 3; 6–10 → 2; later 1.
func onTimeScore(daysLate int) int {
	switch {
	case daysLate <= 0:
		return 5
	case daysLate <= 2:
		return 4
	case daysLate <= 5:
		return 3
	case daysLate <= 10:
		return 2
	}
	return 1
}

// qualityScore from the share rejected: none 5; ≤ 2 % 4; ≤ 5 % 3; ≤ 10 % 2; more 1.
func qualityScore(rejectPct float64) int {
	switch {
	case rejectPct <= 0:
		return 5
	case rejectPct <= 2:
		return 4
	case rejectPct <= 5:
		return 3
	case rejectPct <= 10:
		return 2
	}
	return 1
}

// priceScore from the awarded landed cost ÷ the best landed cost of the same lines: lowest 5; ≤ +5 % 4; ≤ +10 % 3;
// ≤ +20 % 2; more 1.
func priceScore(ratio float64) int {
	switch {
	case ratio <= 1.0001:
		return 5
	case ratio <= 1.05:
		return 4
	case ratio <= 1.10:
		return 3
	case ratio <= 1.20:
		return 2
	}
	return 1
}

func (m *Module) autoReview(ctx context.Context, tx pgx.Tx, org, by, party, purchase, receipt uuid.UUID, date string, expected *string, quote *uuid.UUID,
	recv, rej float64) error {
	var onTime, price *int
	var daysLate *int
	if expected != nil {
		var d int
		if err := tx.QueryRow(ctx, `SELECT $1::date - $2::date`, date, *expected).Scan(&d); err != nil {
			return err
		}
		s := onTimeScore(d)
		onTime, daysLate = &s, &d
	}
	rejectPct := 0.0
	if recv > 0 {
		rejectPct = math.Round(rej/recv*10000) / 100
	}
	quality := qualityScore(rejectPct)
	if quote != nil {
		var rfq uuid.UUID
		if err := tx.QueryRow(ctx, `SELECT rfq_id FROM quotes WHERE id=$1`, *quote).Scan(&rfq); err != nil {
			return err
		}
		v, err := m.loadRFQ(ctx, tx, org, rfq)
		if err != nil {
			return err
		}
		best := map[uuid.UUID]float64{}
		for _, l := range v.Lines {
			if l.BestUnit != nil {
				best[l.ID] = *l.BestUnit * l.Qty
			}
		}
		got, low := 0.0, 0.0
		for _, q := range v.Quotes {
			if q.ID != *quote {
				continue
			}
			for _, ql := range q.Lines {
				if ql.Awarded {
					got += ql.LineLanded
					low += best[ql.RFQLineID]
				}
			}
		}
		if low > 0 {
			s := priceScore(got / low)
			price = &s
		}
	}
	var id uuid.UUID
	if err := tx.QueryRow(ctx, `INSERT INTO vendor_reviews(org_id, party_id, purchase_id, receipt_id, date, on_time, quality, price, days_late, reject_pct, created_by, updated_by)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$11) RETURNING id`, org, party, purchase, receipt, date, onTime, quality, price, daysLate, rejectPct, by).Scan(&id); err != nil {
		return err
	}
	return history.Record(ctx, tx, history.Entry{OrgID: org, Entity: "vendor_reviews", EntityID: id, Op: "create", By: by,
		Diff: map[string]any{"on_time": onTime, "quality": quality, "price": price, "auto": true}})
}

const reviewJSON = `to_jsonb(t) - 'org_id' || jsonb_build_object('party_name', p.name, 'po_no', pu.po_no, 'receipt_no', g.no)`
const reviewFrom = ` FROM vendor_reviews t JOIN parties p ON p.id=t.party_id LEFT JOIN purchases pu ON pu.id=t.purchase_id
	LEFT JOIN purchase_receipts g ON g.id=t.receipt_id`

var reviewSpec = listquery.Spec{
	Filters: map[string]listquery.Field{"party_id": {Column: "t.party_id", Type: listquery.UUID}, "purchase_id": {Column: "t.purchase_id", Type: listquery.UUID},
		"date": {Column: "t.date", Type: listquery.Time}},
	Sorts:       map[string]listquery.Field{"date": {Column: "t.date", Type: listquery.Time}},
	DefaultSort: "-date", IDColumn: "t.id",
}

func (m *Module) listReviews(c fiber.Ctx) error {
	return m.page(c, reviewSpec, "SELECT ("+reviewJSON+")", reviewFrom, "t.org_id = $1 AND t.deleted_at IS NULL", nil)
}

func (m *Module) fetchReview(c fiber.Ctx, q db.Querier, id uuid.UUID) (json.RawMessage, error) {
	var j json.RawMessage
	err := q.QueryRow(c, `SELECT `+reviewJSON+reviewFrom+` WHERE t.id=$1 AND t.org_id=$2 AND t.deleted_at IS NULL`, id, httpx.OrgID(c)).Scan(&j)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, httpx.ErrNotFound
	}
	return j, err
}

// updateReview corrects the automatic scores (1–5, or null for "not rated") and adds a note.
func (m *Module) updateReview(c fiber.Ctx) error {
	id, err := idParam(c, "id")
	if err != nil {
		return err
	}
	var in struct {
		OnTime  opt[int]    `json:"on_time"`
		Quality opt[int]    `json:"quality"`
		Price   opt[int]    `json:"price"`
		Note    opt[string] `json:"note"`
		Version int         `json:"version"`
	}
	if err := c.Bind().Body(&in); err != nil {
		return bad()
	}
	if in.Version == 0 {
		return validation(map[string]string{"version": "required"})
	}
	f, v := map[string]string{}, map[string]any{}
	for k, o := range map[string]opt[int]{"on_time": in.OnTime, "quality": in.Quality, "price": in.Price} {
		if !o.Set {
			continue
		}
		if !o.Null && (o.V < 1 || o.V > 5) {
			f[k] = "invalid"
		}
		v[k] = o.val()
	}
	textField(f, v, "note", in.Note, 500)
	if len(f) > 0 {
		return validation(f)
	}
	v["edited"] = true
	return m.update(c, "vendor_reviews", id, in.Version, v, func(q db.Querier, id uuid.UUID) (json.RawMessage, error) { return m.fetchReview(c, q, id) })
}
