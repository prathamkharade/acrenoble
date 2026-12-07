package money

import (
	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"

	"app/internal/platform/db"
	"app/internal/platform/httpx"
	"app/internal/platform/perm"
)

// Farm scope for records without a place of their own (M10c-B11): a scoped member sees people whose farm
// is in their scope (directly or through a scoped block/field; a person without a farm is org-wide and
// hidden from scoped members), attendance of those people, and complaints on a sale with a lot from one
// of those farms. Out of scope = 404, like another org's id.

func ids(x []uuid.UUID) []uuid.UUID {
	if x == nil {
		return []uuid.UUID{}
	}
	return x
}

// farmScope returns " AND (<col> is a farm in scope)" with placeholders from next, or "" for org-wide members.
func farmScope(c fiber.Ctx, col string, next int) (string, []any) {
	a := perm.FromCtx(c)
	if a == nil || a.IsOwner || a.Scope == nil {
		return "", nil
	}
	n := func(i int) string { return "$" + itoa(next+i) }
	return " AND (" + col + " = ANY(" + n(0) + "::uuid[]) OR " + col + " IN (SELECT farm_id FROM blocks WHERE id = ANY(" + n(1) +
			"::uuid[])) OR " + col + " IN (SELECT farm_id FROM fields WHERE id = ANY(" + n(2) + "::uuid[])))",
		[]any{ids(a.Scope.Farms), ids(a.Scope.Blocks), ids(a.Scope.Fields)}
}

// scopeCond is the farm-scope condition of a scoped table (alias t), or "" when the member sees all.
func scopeCond(c fiber.Ctx, table string, next int) (string, []any) {
	switch table {
	case "people":
		return farmScope(c, "t.farm_id", next)
	case "attendance":
		return farmScope(c, "(SELECT farm_id FROM people WHERE id=t.person_id)", next)
	case "sale_complaints":
		f, args := farmScope(c, "l.farm_id", next)
		if f == "" {
			return "", nil
		}
		return " AND EXISTS(SELECT 1 FROM sale_lines sl JOIN lots l ON l.id=sl.lot_id WHERE sl.sale_id=t.sale_id" + f + ")", args
	case "sales":
		f, args := farmScope(c, "l.farm_id", next)
		if f == "" {
			return "", nil
		}
		return " AND EXISTS(SELECT 1 FROM sale_lines sl JOIN lots l ON l.id=sl.lot_id WHERE sl.sale_id=t.id" + f + ")", args
	case "farms":
		return farmScope(c, "t.id", next)
	}
	panic("scopeCond: " + table)
}

// inScope reports whether row id of table is in the member's farm scope (true for org-wide members).
func inScope(c fiber.Ctx, q db.Querier, table string, id uuid.UUID) (bool, error) {
	f, args := scopeCond(c, table, 3)
	if f == "" {
		return true, nil
	}
	return exists(c, q, `SELECT 1 FROM `+table+` t WHERE t.id=$1 AND t.org_id=$2`+f, append([]any{id, httpx.OrgID(c)}, args...)...)
}

// scoped404 turns an out-of-scope row into 404.
func scoped404(c fiber.Ctx, q db.Querier, table string, id uuid.UUID) error {
	ok, err := inScope(c, q, table, id)
	if err != nil {
		return err
	}
	if !ok {
		return httpx.ErrNotFound
	}
	return nil
}
