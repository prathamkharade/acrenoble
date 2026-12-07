// Package partition keeps range-partitioned tables in monthly (UTC) partitions: it creates them from the oldest
// row still in the DEFAULT partition (at most 36 months back) to two months ahead, moving rows out of DEFAULT as
// it goes. Used for readings (M10) and record_history (TODO 7). Idempotent; run hourly by the worker.
package partition

import (
	"context"
	"fmt"
	"regexp"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

// Table names a partitioned table, its DEFAULT partition and the timestamptz partition key.
type Table struct{ Name, Column string }

var (
	Readings = Table{"readings", "ts"}
	History  = Table{"record_history", "at"}
)

var ident = regexp.MustCompile(`^[a-z_]+$`)

// Ensure makes the monthly partitions of t around now.
func Ensure(ctx context.Context, pool *pgxpool.Pool, t Table, now time.Time) error {
	if !ident.MatchString(t.Name) || !ident.MatchString(t.Column) {
		return fmt.Errorf("partition: bad table %q", t.Name)
	}
	now = now.UTC()
	start := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, time.UTC)
	var oldest *time.Time
	if err := pool.QueryRow(ctx, `SELECT min(`+t.Column+`) FROM `+t.Name+`_default`).Scan(&oldest); err != nil {
		return err
	}
	if oldest != nil {
		o := oldest.UTC()
		if s := time.Date(o.Year(), o.Month(), 1, 0, 0, 0, 0, time.UTC); s.Before(start) {
			start = s
		}
		if floor := time.Date(now.Year(), now.Month()-36, 1, 0, 0, 0, 0, time.UTC); start.Before(floor) {
			start = floor
		}
	}
	end := time.Date(now.Year(), now.Month()+3, 1, 0, 0, 0, 0, time.UTC)
	for m := start; m.Before(end); m = m.AddDate(0, 1, 0) {
		if err := month(ctx, pool, t, m); err != nil {
			return err
		}
	}
	return nil
}

// Name is the partition holding month from.
func Name(t Table, from time.Time) string {
	return fmt.Sprintf("%s_y%04dm%02d", t.Name, from.Year(), int(from.Month()))
}

func month(ctx context.Context, pool *pgxpool.Pool, t Table, from time.Time) error {
	name := Name(t, from)
	var ok bool
	if err := pool.QueryRow(ctx, `SELECT to_regclass($1) IS NOT NULL`, name).Scan(&ok); err != nil || ok {
		return err
	}
	to := from.AddDate(0, 1, 0)
	tx, err := pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	// names and bounds are generated here, never user input
	lo, hi := from.Format("2006-01-02 15:04:05+00"), to.Format("2006-01-02 15:04:05+00")
	rng := t.Column + ` >= '` + lo + `' AND ` + t.Column + ` < '` + hi + `'`
	for _, s := range []string{
		`LOCK TABLE ` + t.Name + ` IN SHARE ROW EXCLUSIVE MODE`,
		`CREATE TABLE ` + name + ` (LIKE ` + t.Name + ` INCLUDING DEFAULTS INCLUDING CONSTRAINTS)`,
		`INSERT INTO ` + name + ` SELECT * FROM ` + t.Name + `_default WHERE ` + rng,
		`DELETE FROM ` + t.Name + `_default WHERE ` + rng,
		`ALTER TABLE ` + t.Name + ` ATTACH PARTITION ` + name + ` FOR VALUES FROM ('` + lo + `') TO ('` + hi + `')`,
	} {
		if _, err := tx.Exec(ctx, s); err != nil {
			return err
		}
	}
	return tx.Commit(ctx)
}
