package records

import (
	"errors"
	"fmt"
	"slices"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"app/internal/platform/history"
	"app/internal/platform/httpx"
	"app/internal/platform/push"
)

// Cover plans + absences. An absence moves the member's open tasks due inside [from_date, to_date] (org-local
// days) to a cover person: the absence's cover_user_id if given, else the first backup of the member's own
// cover plan, else of their role's plan, who is an active member and not away on any of those days. Moved
// tasks remember the absence and their original assignee; changing the absence puts them back first and
// moves them again; deleting it gives back every task that is still open and still with the cover person.

var openStatuses = []string{"todo", "in_progress", "blocked"}

// datesAfter rejects a row whose end date is before its start date.
func datesAfter(table, from, to string) func(fiber.Ctx, pgx.Tx, uuid.UUID, string) error {
	return func(c fiber.Ctx, tx pgx.Tx, id uuid.UUID, _ string) error {
		ok, err := exists(c, tx, `SELECT 1 FROM `+table+` WHERE id=$1 AND (`+from+` IS NULL OR `+to+` IS NULL OR `+to+` >= `+from+`)`, id)
		if err != nil {
			return err
		}
		if !ok {
			return validation(map[string]string{to: "before_start"})
		}
		return nil
	}
}

func coverPlanAfter(c fiber.Ctx, tx pgx.Tx, id uuid.UUID, op string) error {
	var user, role *uuid.UUID
	var backups []uuid.UUID
	if err := tx.QueryRow(c, `SELECT user_id, role_id, backups FROM cover_plans WHERE id=$1`, id).Scan(&user, &role, &backups); err != nil {
		return err
	}
	if (user == nil) == (role == nil) {
		return validation(map[string]string{"user_id": "required"})
	}
	if user != nil && slices.Contains(backups, *user) {
		return validation(map[string]string{"backups": "self"})
	}
	return nil
}

type absence struct {
	user, cover *uuid.UUID
	from, to    string
}

func loadAbsence(c fiber.Ctx, tx pgx.Tx, id uuid.UUID) (absence, error) {
	var a absence
	var u uuid.UUID
	err := tx.QueryRow(c, `SELECT user_id, cover_user_id, from_date::text, to_date::text FROM absences WHERE id=$1`, id).Scan(&u, &a.cover, &a.from, &a.to)
	a.user = &u
	return a, err
}

// available: an active member who is not away on any day of [from, to] (other than through absence id).
func available(c fiber.Ctx, tx pgx.Tx, user uuid.UUID, a absence, id uuid.UUID) (bool, error) {
	return exists(c, tx, `SELECT 1 FROM memberships m WHERE m.user_id=$1 AND m.org_id=$2 AND m.active AND m.deleted_at IS NULL
		AND NOT EXISTS (SELECT 1 FROM absences x WHERE x.org_id=$2 AND x.user_id=$1 AND x.deleted_at IS NULL AND x.id <> $3
		  AND x.from_date <= $5::date AND x.to_date >= $4::date)`, user, httpx.OrgID(c), id, a.from, a.to)
}

// pickCover walks the member's plan, then their role's plan.
func pickCover(c fiber.Ctx, tx pgx.Tx, a absence, id uuid.UUID) (*uuid.UUID, error) {
	org := httpx.OrgID(c)
	rows, err := tx.Query(c, `SELECT p.backups FROM cover_plans p WHERE p.org_id=$1 AND p.deleted_at IS NULL AND (p.user_id=$2
		OR p.role_id=(SELECT role_id FROM memberships WHERE user_id=$2 AND org_id=$1 AND deleted_at IS NULL))
		ORDER BY p.user_id IS NULL`, org, *a.user)
	if err != nil {
		return nil, err
	}
	plans, err := pgx.CollectRows(rows, pgx.RowTo[[]uuid.UUID])
	if err != nil {
		return nil, err
	}
	for _, backups := range plans {
		for _, b := range backups {
			if b == *a.user {
				continue
			}
			ok, err := available(c, tx, b, a, id)
			if err != nil {
				return nil, err
			}
			if ok {
				return &b, nil
			}
		}
	}
	return nil, nil
}

// giveBack returns the open tasks this absence moved and that are still with its cover person.
func giveBack(c fiber.Ctx, tx pgx.Tx, id uuid.UUID) error {
	org, by := httpx.OrgID(c), httpx.UserID(c)
	rows, err := tx.Query(c, `UPDATE activities t SET assignee_id = t.covered_user_id, cover_absence_id = NULL, covered_user_id = NULL,
		version = t.version + 1, updated_by = $3
		FROM absences a WHERE a.id = $1 AND t.cover_absence_id = a.id AND t.org_id = $2 AND t.deleted_at IS NULL
		  AND t.status = ANY($4) AND t.assignee_id IS NOT DISTINCT FROM a.cover_user_id
		RETURNING t.id, t.assignee_id`, id, org, by, openStatuses)
	if err != nil {
		return err
	}
	type moved struct {
		ID, To uuid.UUID
	}
	list, err := pgx.CollectRows(rows, pgx.RowToStructByPos[moved])
	if err != nil {
		return err
	}
	for _, x := range list {
		if err := history.Record(c, tx, history.Entry{OrgID: org, Entity: "activities", EntityID: x.ID, Op: "update", By: by,
			Diff: map[string]any{"assignee_id": x.To, "cover_absence_id": nil}}); err != nil {
			return err
		}
	}
	// tasks done or moved by hand in the meantime keep their assignee but drop the link
	_, err = tx.Exec(c, `UPDATE activities SET cover_absence_id = NULL WHERE cover_absence_id = $1 AND status = ANY($2)`, id, openStatuses)
	return err
}

func absenceAfter(c fiber.Ctx, tx pgx.Tx, id uuid.UUID, op string) error {
	a, err := loadAbsence(c, tx, id)
	if err != nil {
		return err
	}
	if a.to < a.from {
		return validation(map[string]string{"to_date": "before_start"})
	}
	if op == "update" {
		if err := giveBack(c, tx, id); err != nil {
			return err
		}
	}
	cover := a.cover
	if cover != nil {
		if *cover == *a.user {
			return validation(map[string]string{"cover_user_id": "self"})
		}
		ok, err := available(c, tx, *cover, a, id)
		if err != nil {
			return err
		}
		if !ok {
			if op == "create" {
				return validation(map[string]string{"cover_user_id": "away"})
			}
			cover = nil // the chosen cover is now away too: pick again
		}
	}
	if cover == nil {
		if cover, err = pickCover(c, tx, a, id); err != nil {
			return err
		}
	}
	n := 0
	if cover != nil {
		org, by := httpx.OrgID(c), httpx.UserID(c)
		rows, err := tx.Query(c, `UPDATE activities t SET assignee_id = $3, cover_absence_id = $4, covered_user_id = t.assignee_id,
			version = t.version + 1, updated_by = $5
			FROM orgs o JOIN countries co ON co.code = o.country_code
			WHERE o.id = t.org_id AND t.org_id = $1 AND t.assignee_id = $2 AND t.deleted_at IS NULL AND t.status = ANY($6)
			  AND (t.due_at AT TIME ZONE co.timezone)::date BETWEEN $7::date AND $8::date
			RETURNING t.id`, org, *a.user, *cover, id, by, openStatuses, a.from, a.to)
		if err != nil {
			return err
		}
		ids, err := pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
		if err != nil {
			return err
		}
		for _, t := range ids {
			if err := history.Record(c, tx, history.Entry{OrgID: org, Entity: "activities", EntityID: t, Op: "update", By: by,
				Diff: map[string]any{"assignee_id": *cover, "cover_absence_id": id}}); err != nil {
				return err
			}
		}
		n = len(ids)
		if n > 0 { // TODO 29: tell the cover person (no names in the push: it passes through Google)
			if err := push.Notify(c, tx, push.SendJob{Org: org, Users: []uuid.UUID{*cover}, Kind: push.KindTasks,
				Msg: push.Message{Title: "Tasks moved to you",
					Body: fmt.Sprintf("%d %s while a teammate is away (%s to %s)", n, map[bool]string{true: "task", false: "tasks"}[n == 1], a.from, a.to),
					Data: map[string]string{"type": "cover", "absence_id": id.String()}}}); err != nil {
				return err
			}
		}
	}
	_, err = tx.Exec(c, `UPDATE absences SET cover_user_id = $2, reassigned = $3 WHERE id = $1`, id, cover, n)
	return err
}

func absenceDelete(c fiber.Ctx, tx pgx.Tx, id uuid.UUID) error {
	if err := giveBack(c, tx, id); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		return err
	}
	return nil
}
