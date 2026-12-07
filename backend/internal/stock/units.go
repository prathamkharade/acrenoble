package stock

import (
	"context"
	"errors"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"app/internal/platform/db"
)

// Unit conversion (M10c-B5, TODO 21; packs and density M10c-B10): a quantity may be entered in any
// active unit of the same kind as the item's unit (g for a kg item, ml for a litre item); it is stored in
// the item's unit. "pack" means the item's pack (pack_qty of its unit: "bag of 50 kg"). A weight for a
// volume item (or the other way round) needs the item's density (kg per litre); without it it is refused.

// PackUnit is the unit code for "one pack of this item".
const PackUnit = "pack"

// ErrUnitMismatch: the entered unit is unknown, the item has no pack, or the unit is of another kind
// than the item's unit and no density bridges them.
var ErrUnitMismatch = errors.New("unit_mismatch")

// Convert returns qty (entered in unit) in the item's own unit. An empty unit or the
// item's own unit returns qty unchanged.
func Convert(ctx context.Context, q db.Querier, org, item uuid.UUID, qty float64, unit string) (float64, error) {
	if unit == "" {
		return qty, nil
	}
	var factor *float64
	err := q.QueryRow(ctx, `SELECT CASE
			WHEN $3::text = 'pack' THEN i.pack_qty
			WHEN u.kind = iu.kind THEN u.to_base / iu.to_base
			WHEN u.kind = 'weight' AND iu.kind = 'volume' THEN u.to_base / i.density / iu.to_base
			WHEN u.kind = 'volume' AND iu.kind = 'weight' THEN u.to_base * i.density / iu.to_base
		END
		FROM items i JOIN units iu ON iu.code=i.unit LEFT JOIN units u ON u.code=$3::text AND u.active
		WHERE i.id=$1 AND i.org_id=$2 AND ($3::text = 'pack' OR u.code IS NOT NULL)`, item, org, unit).Scan(&factor)
	if errors.Is(err, pgx.ErrNoRows) || (err == nil && factor == nil) {
		return 0, ErrUnitMismatch
	}
	if err != nil {
		return 0, err
	}
	return ConvertBy(qty, *factor), nil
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
