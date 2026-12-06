package sensors

import (
	"context"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// RawDays is how long raw sensor readings are kept (RULES §13); reading_daily keeps the days forever.
// The rollup job recomputes the last RawDays−1 local days from raw rows each run, so a late or deleted
// reading inside that window is reflected; older days are frozen in reading_daily.
const RawDays = 90

// Job (hourly): partitions first, then every active org once per local day after 00:30 org time:
// roll up yesterday's window into reading_daily, then drop raw sensor rows older than RawDays.
func Job(pool *pgxpool.Pool) func(context.Context) error {
	return func(ctx context.Context) error {
		if err := EnsurePartitions(ctx, pool, time.Now()); err != nil {
			return err
		}
		rows, err := pool.Query(ctx, `SELECT o.id FROM orgs o JOIN countries co ON co.code=o.country_code
			WHERE o.status='active' AND (now() AT TIME ZONE co.timezone)::time >= '00:30'
			  AND (o.sensors_rolled_on IS NULL OR o.sensors_rolled_on < (now() AT TIME ZONE co.timezone)::date)`)
		if err != nil {
			return err
		}
		ids, err := pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
		if err != nil {
			return err
		}
		for _, id := range ids {
			if err := RollupOrg(ctx, pool, id); err != nil {
				return err
			}
		}
		return nil
	}
}

// RollupOrg upserts reading_daily for the org's last RawDays−1 complete local days, removes rows for days whose
// readings were all deleted, deletes raw sensor readings older than RawDays and marks the org done for today.
func RollupOrg(ctx context.Context, pool *pgxpool.Pool, org uuid.UUID) error {
	tx, err := pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	const win = `WITH tz AS (SELECT co.timezone AS z, (now() AT TIME ZONE co.timezone)::date AS today
		FROM orgs o JOIN countries co ON co.code=o.country_code WHERE o.id=$1)`
	if _, err := tx.Exec(ctx, win+`
		INSERT INTO reading_daily(org_id, meter_id, day, min, max, avg, sum, count, first, last)
		SELECT $1, r.meter_id, (r.ts AT TIME ZONE tz.z)::date, min(r.value), max(r.value), round(avg(r.value), 4), sum(r.value), count(*),
			(array_agg(r.value ORDER BY r.ts))[1], (array_agg(r.value ORDER BY r.ts DESC))[1]
		FROM readings r, tz WHERE r.org_id=$1 AND r.deleted_at IS NULL
		  AND r.ts >= ((tz.today - $2::int) AT TIME ZONE tz.z) AND r.ts < (tz.today AT TIME ZONE tz.z)
		GROUP BY r.meter_id, 3
		ON CONFLICT (meter_id, day) DO UPDATE SET min=EXCLUDED.min, max=EXCLUDED.max, avg=EXCLUDED.avg, sum=EXCLUDED.sum,
			count=EXCLUDED.count, first=EXCLUDED.first, last=EXCLUDED.last`, org, RawDays-1); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, win+`
		DELETE FROM reading_daily d USING tz WHERE d.org_id=$1 AND d.day >= tz.today - $2::int AND d.day < tz.today
		  AND NOT EXISTS (SELECT 1 FROM readings r WHERE r.org_id=$1 AND r.meter_id=d.meter_id AND r.deleted_at IS NULL
		    AND r.ts >= (d.day AT TIME ZONE tz.z) AND r.ts < ((d.day + 1) AT TIME ZONE tz.z))`, org, RawDays-1); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, win+`
		DELETE FROM readings r USING tz WHERE r.org_id=$1 AND r.source='sensor' AND r.ts < ((tz.today - $2::int) AT TIME ZONE tz.z)`,
		org, RawDays); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `UPDATE orgs o SET sensors_rolled_on=(now() AT TIME ZONE co.timezone)::date
		FROM countries co WHERE co.code=o.country_code AND o.id=$1`, org); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// EnsurePartitions makes monthly partitions of readings (UTC months) from the oldest row still in the DEFAULT
// partition (at most 36 months back) to two months ahead, moving rows out of DEFAULT as it goes.
func EnsurePartitions(ctx context.Context, pool *pgxpool.Pool, now time.Time) error {
	now = now.UTC()
	start := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, time.UTC)
	var oldest *time.Time
	if err := pool.QueryRow(ctx, `SELECT min(ts) FROM readings_default`).Scan(&oldest); err != nil {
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
		if err := partition(ctx, pool, m); err != nil {
			return err
		}
	}
	return nil
}

func partition(ctx context.Context, pool *pgxpool.Pool, from time.Time) error {
	name := fmt.Sprintf("readings_y%04dm%02d", from.Year(), int(from.Month()))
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
	{
		// name and bounds are generated above, never user input
		lo, hi := from.Format("2006-01-02 15:04:05+00"), to.Format("2006-01-02 15:04:05+00")
		stmts := []string{
			`LOCK TABLE readings IN SHARE ROW EXCLUSIVE MODE`,
			`CREATE TABLE ` + name + ` (LIKE readings INCLUDING DEFAULTS INCLUDING CONSTRAINTS)`,
			`INSERT INTO ` + name + ` SELECT * FROM readings_default WHERE ts >= '` + lo + `' AND ts < '` + hi + `'`,
			`DELETE FROM readings_default WHERE ts >= '` + lo + `' AND ts < '` + hi + `'`,
			`ALTER TABLE readings ATTACH PARTITION ` + name + ` FOR VALUES FROM ('` + lo + `') TO ('` + hi + `')`,
		}
		for _, s := range stmts {
			if _, err := tx.Exec(ctx, s); err != nil {
				return err
			}
		}
	}
	return tx.Commit(ctx)
}
