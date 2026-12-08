package work

import (
	"context"
	"errors"
	"slices"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"app/internal/platform/db"
	"app/internal/platform/httpx"
)

// rule is a schedule's recurrence: daily / every_n_days (interval days) or weekly
// (interval weeks, on ISO weekdays 1=Mon…7=Sun; empty = the start date's weekday).
type rule struct {
	Freq     string
	Interval int
	Weekdays []int
}

func parseRule(m map[string]any) (rule, error) {
	r := rule{Interval: 1}
	bad := errors.New("invalid rrule")
	f, _ := m["freq"].(string)
	if !slices.Contains([]string{"daily", "every_n_days", "weekly"}, f) {
		return r, bad
	}
	r.Freq = f
	if v, ok := m["interval"]; ok {
		n, ok := v.(float64)
		if !ok || n < 1 || n > 365 || n != float64(int(n)) {
			return r, bad
		}
		r.Interval = int(n)
	}
	if v, ok := m["weekdays"]; ok {
		arr, ok := v.([]any)
		if !ok || len(arr) > 7 {
			return r, bad
		}
		for _, x := range arr {
			n, ok := x.(float64)
			if !ok || n < 1 || n > 7 || n != float64(int(n)) {
				return r, bad
			}
			r.Weekdays = append(r.Weekdays, int(n))
		}
	}
	for k := range m {
		if !slices.Contains([]string{"freq", "interval", "weekdays"}, k) {
			return r, bad
		}
	}
	return r, nil
}

func isoDow(d time.Time) int {
	w := int(d.Weekday())
	if w == 0 {
		return 7
	}
	return w
}

// next returns the occurrence after d.
func (r rule) next(d time.Time) time.Time {
	if r.Freq != "weekly" {
		return d.AddDate(0, 0, r.Interval)
	}
	if len(r.Weekdays) == 0 {
		return d.AddDate(0, 0, 7*r.Interval)
	}
	for i := 1; i <= 7; i++ {
		n := d.AddDate(0, 0, i)
		if isoDow(n) == 1 && r.Interval > 1 { // crossed into a new week: skip interval-1 weeks
			n = n.AddDate(0, 0, 7*(r.Interval-1))
			for j := 0; j < 7; j++ {
				if slices.Contains(r.Weekdays, isoDow(n.AddDate(0, 0, j))) {
					return n.AddDate(0, 0, j)
				}
			}
		}
		if slices.Contains(r.Weekdays, isoDow(n)) {
			return n
		}
	}
	return d.AddDate(0, 0, 7)
}

// first aligns a weekly rule's start to one of its weekdays.
func (r rule) first(d time.Time) time.Time {
	if r.Freq != "weekly" || len(r.Weekdays) == 0 || slices.Contains(r.Weekdays, isoDow(d)) {
		return d
	}
	for i := 1; i <= 7; i++ {
		if n := d.AddDate(0, 0, i); slices.Contains(r.Weekdays, isoDow(n)) {
			return n
		}
	}
	return d
}

// horizonDays: occurrences up to tomorrow (org local) exist as tasks, so Today and the
// offline pack show them; later ones are generated as the dates approach.
const horizonDays = 1

// generate creates the due occurrences of one schedule (id != nil) or of every active
// schedule. Idempotent: (schedule_id, run_date) is unique.
func generate(ctx context.Context, q db.Querier, id *uuid.UUID) error {
	rows, err := q.Query(ctx, `SELECT s.id, s.org_id, s.rrule, s.next_run, s.until_date, co.timezone,
			((now() AT TIME ZONE co.timezone)::date + $2::int)
		FROM schedules s JOIN orgs o ON o.id=s.org_id JOIN countries co ON co.code=o.country_code
		WHERE s.active AND s.deleted_at IS NULL AND ($1::uuid IS NULL OR s.id=$1)
		  AND s.next_run <= (now() AT TIME ZONE co.timezone)::date + $2::int
		FOR UPDATE OF s SKIP LOCKED`, id, horizonDays)
	if err != nil {
		return err
	}
	type due struct {
		id, org       uuid.UUID
		rr            map[string]any
		next, horizon time.Time
		until         *time.Time
		tz            string
	}
	list, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (due, error) {
		var x due
		return x, r.Scan(&x.id, &x.org, &x.rr, &x.next, &x.until, &x.tz, &x.horizon)
	})
	if err != nil {
		return err
	}
	for _, s := range list {
		r, err := parseRule(s.rr)
		if err != nil {
			continue
		}
		d := r.first(s.next)
		for n := 0; n < 400 && !d.After(s.horizon) && (s.until == nil || !d.After(*s.until)); n++ {
			var act uuid.UUID
			err := q.QueryRow(ctx, `INSERT INTO activities(org_id, farm_id, block_id, field_id, plot_id, plant_id, type, title,
					crop_batch_id, assignee_id, priority, due_at, schedule_id, run_date, created_by, updated_by, notes, animal_group_id)
				SELECT org_id, farm_id, block_id, field_id, plot_id, plant_id, type, title, crop_batch_id, assignee_id, priority,
					($2::date + time '18:00') AT TIME ZONE $3, id, $2::date, created_by, created_by, notes, animal_group_id
				FROM schedules WHERE id=$1
				ON CONFLICT (schedule_id, run_date) DO NOTHING RETURNING id`, s.id, d, s.tz).Scan(&act)
			if err == nil {
				err = addRation(ctx, q, s.id, act) // a ration: the schedule's feed lines become the task's inputs
			}
			if err != nil && !errors.Is(err, pgx.ErrNoRows) {
				return err
			}
			d = r.next(d)
		}
		active := s.until == nil || !d.After(*s.until)
		if _, err := q.Exec(ctx, `UPDATE schedules SET next_run=$2, active=$3 WHERE id=$1`, s.id, d, active); err != nil {
			return err
		}
	}
	return nil
}

// GenerateAll is the periodic job (registered in server.NewWorker).
func GenerateAll(pool db.Querier) func(context.Context) error {
	return func(ctx context.Context) error { return generate(ctx, pool, nil) }
}

// runSchedulesNow lets a client force generation for the org (e.g. after coming online).
func (m *Module) runSchedulesNow(c fiber.Ctx) error {
	tx, err := m.d.DB.Begin(c)
	if err != nil {
		return err
	}
	defer tx.Rollback(c)
	ids := []uuid.UUID{}
	rows, err := tx.Query(c, `SELECT id FROM schedules WHERE org_id=$1 AND active AND deleted_at IS NULL`, httpx.OrgID(c))
	if err != nil {
		return err
	}
	if ids, err = pgx.CollectRows(rows, pgx.RowTo[uuid.UUID]); err != nil {
		return err
	}
	for _, id := range ids {
		if err := generate(c, tx, &id); err != nil {
			return err
		}
	}
	if err := tx.Commit(c); err != nil {
		return err
	}
	return c.SendStatus(204)
}
