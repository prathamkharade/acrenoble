package records

import (
	"context"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"app/internal/platform/db"
)

// visitAfter: check-out cannot be before check-in (a friendlier error than the table's CHECK).
func visitAfter(c fiber.Ctx, tx pgx.Tx, id uuid.UUID, _ string) error {
	var bad bool
	if err := tx.QueryRow(c, `SELECT out_at < in_at FROM visits WHERE id=$1 AND out_at IS NOT NULL`, id).Scan(&bad); err != nil && err != pgx.ErrNoRows {
		return err
	}
	if bad {
		return validation(map[string]string{"out_at": "before_in"})
	}
	return nil
}

// PurgeVisits hard-deletes visits (RULES §17 Visitors, DATA_CATALOG: kept 1 year) (and their record history) checked in more than a year ago. Runs hourly.
func PurgeVisits(pool db.Querier) func(context.Context) error {
	return func(ctx context.Context) error {
		_, err := pool.Exec(ctx, `WITH gone AS (DELETE FROM visits WHERE in_at < now() - interval '1 year' RETURNING id)
			DELETE FROM record_history WHERE entity='visits' AND entity_id IN (SELECT id FROM gone)`)
		return err
	}
}
