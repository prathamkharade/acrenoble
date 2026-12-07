package stock

import (
	"context"
	"errors"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"app/internal/platform/db"
)

// Unit conversion (M10c-B5, TODO 21): a quantity may be entered in any active unit of the
// same kind as the item's unit (g for a kg item, ml for a litre item); it is stored in the
// item's unit. Different kinds (kg for a litre item) are refused: density is not known.

// ErrUnitMismatch: the entered unit is unknown or of another kind than the item's unit.
var ErrUnitMismatch = errors.New("unit_mismatch")

// Convert returns qty (entered in unit) in the item's own unit. An empty unit or the
// item's own unit returns qty unchanged.
func Convert(ctx context.Context, q db.Querier, org, item uuid.UUID, qty float64, unit string) (float64, error) {
	if unit == "" {
		return qty, nil
	}
	var factor float64
	err := q.QueryRow(ctx, `SELECT u.to_base / iu.to_base FROM items i JOIN units iu ON iu.code=i.unit
		JOIN units u ON u.code=$3 AND u.kind=iu.kind AND u.active
		WHERE i.id=$1 AND i.org_id=$2`, item, org, unit).Scan(&factor)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, ErrUnitMismatch
	}
	if err != nil {
		return 0, err
	}
	return ConvertBy(qty, factor), nil
}

// ConvertBy multiplies and rounds to 6 decimals so 250 g → 0.25 kg exactly.
func ConvertBy(qty, factor float64) float64 {
	x := qty * factor
	const p = 1e6
	if x >= 0 {
		return float64(int64(x*p+0.5)) / p
	}
	return -float64(int64(-x*p+0.5)) / p
}
