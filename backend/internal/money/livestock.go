package money

import (
	"context"
	"math"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"app/internal/platform/db"
	"app/internal/platform/httpx"
)

// Livestock (M12-B3) makes its lots and sales through these, so lot codes, lot moves, stock and the sale rows stay
// exactly as for crops. The work package imports money; money never imports work.

// NextLotCode is the next free L<yymmdd>-NNN of the org for date (locks the day's numbering until the tx ends).
func NextLotCode(ctx context.Context, tx db.Querier, org uuid.UUID, date string) (string, error) {
	return nextLotCode(ctx, tx, org, date)
}

// SaleOfLot is one sale with a single line on one lot.
type SaleOfLot struct {
	PartyID   *uuid.UUID
	Date      string
	LotID     uuid.UUID
	Qty       float64
	Price     float64 // per unit of the lot
	InvoiceNo string
	Notes     string
}

// SellLot records a confirmed sale of qty from a lot (same rows and moves as POST /v1/sales). The caller checks that
// the member may see money.
func SellLot(c fiber.Ctx, tx pgx.Tx, s SaleOfLot) (uuid.UUID, error) {
	org, by := httpx.OrgID(c), httpx.UserID(c)
	amount := math.Round(s.Qty*s.Price*100) / 100
	v := map[string]any{"date": s.Date, "subtotal": amount, "discount": 0.0, "total": amount}
	if s.PartyID != nil {
		v["party_id"] = *s.PartyID
	}
	if s.InvoiceNo != "" {
		v["invoice_no"] = s.InvoiceNo
	}
	if s.Notes != "" {
		v["notes"] = s.Notes
	}
	id, err := insertRow(c, tx, "sales", opt[uuid.UUID]{}, v)
	if err != nil {
		return id, err
	}
	var lineID uuid.UUID
	if err := tx.QueryRow(c, `INSERT INTO sale_lines(org_id, sale_id, lot_id, qty, price) VALUES ($1,$2,$3,$4,$5) RETURNING id`,
		org, id, s.LotID, s.Qty, s.Price).Scan(&lineID); err != nil {
		return id, err
	}
	if err := takeFromLot(c, tx, s.LotID, s.Qty, "sale", by); err != nil {
		return id, err
	}
	if _, err := tx.Exec(c, `INSERT INTO lot_moves(org_id, lot_id, kind, qty, date, ref_id, created_by) VALUES ($1,$2,'sale',$3,$4,$5,$6)`,
		org, s.LotID, s.Qty, s.Date, lineID, by); err != nil {
		return id, err
	}
	return id, lotStock(c, tx, org, by, s.LotID, s.Qty, "sale_out", "sales", id, s.Date)
}

// saleReturned run after a sale's quantities went back to its lots (cancelled or rejected).
var saleReturned []func(ctx context.Context, tx pgx.Tx, org, sale, by uuid.UUID) error

// OnSaleReturned registers fn (at start-up): livestock puts sold animals back on the farm.
func OnSaleReturned(fn func(ctx context.Context, tx pgx.Tx, org, sale, by uuid.UUID) error) {
	saleReturned = append(saleReturned, fn)
}
