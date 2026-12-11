package records

import (
	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// incidentAfter: a weather event's end is not before its start (M13-B5).
func incidentAfter(c fiber.Ctx, tx pgx.Tx, id uuid.UUID, _ string) error {
	var bad bool
	if err := tx.QueryRow(c, `SELECT coalesce(end_on < start_on, false) FROM incidents WHERE id=$1`, id).Scan(&bad); err != nil {
		return err
	}
	if bad {
		return validation(map[string]string{"end_on": "before_start"})
	}
	return nil
}
