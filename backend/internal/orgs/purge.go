package orgs

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

// DemoCode is the org code reserved for the demo org (internal/demo); admins cannot enrol it.
const DemoCode = "demo"

// Purge erases an org and every row that belongs to it, in one transaction: every table with an org_id
// column, every table that reaches one of those through a foreign key without ON DELETE (CASCADE and SET NULL
// are left to Postgres), and the org's user accounts. The table list is read from the catalogue, so new
// tables are covered without code changes. It returns the object-storage keys of the users' media for the
// caller to delete after the commit. Used by the nightly demo reset; org deletion after the grace period
// (COMPLIANCE.md) uses the same function.
func Purge(ctx context.Context, pool *pgxpool.Pool, orgID uuid.UUID) ([]string, error) {
	tx, err := pool.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(ctx) //nolint:errcheck

	if _, err := tx.Exec(ctx, `SELECT set_config('app.purging', 'on', true)`); err != nil { // lets the immutable journal go
		return nil, err
	}
	preds, fks, err := orgPredicates(ctx, tx)
	if err != nil {
		return nil, err
	}
	var keys []string
	rows, err := tx.Query(ctx, `SELECT m.storage_key, coalesce(array(SELECT v->>'key' FROM jsonb_each(m.variants) e(k, v)
		WHERE v->>'key' IS NOT NULL), '{}') FROM media m JOIN users u ON u.id=m.owner_id WHERE u.org_id=$1`, orgID)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var k string
		var vs []string
		if err := rows.Scan(&k, &vs); err != nil {
			rows.Close()
			return nil, err
		}
		keys = append(keys, k)
		keys = append(keys, vs...)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}

	left := make([]string, 0, len(preds))
	for t := range preds {
		left = append(left, t)
	}
	slices.Sort(left) // deterministic order
	var lastErr error
	for len(left) > 0 {
		var next []string
		for _, t := range left {
			sp, err := tx.Begin(ctx) // savepoint: a delete blocked by a child row is retried after the child goes
			if err != nil {
				return nil, err
			}
			_, err = sp.Exec(ctx, `DELETE FROM `+pgx.Identifier{t}.Sanitize()+` WHERE `+preds[t], orgID)
			var pe *pgconn.PgError
			if errors.As(err, &pe) && pe.Code == "23503" {
				_ = sp.Rollback(ctx)
				next = append(next, t)
				lastErr = err
				continue
			}
			if err != nil {
				_ = sp.Rollback(ctx)
				return nil, fmt.Errorf("purge %s: %w", t, err)
			}
			if err := sp.Commit(ctx); err != nil {
				return nil, err
			}
		}
		if len(next) == len(left) {
			// a cycle (task ↔ maintenance plan, asset ↔ its purchase task): clear the nullable links between the
			// remaining tables, then try again
			cleared := false
			for _, f := range fks {
				if !f.nullable || !slices.Contains(next, f.child) || !slices.Contains(next, f.parent) {
					continue
				}
				set := make([]string, len(f.ccols))
				for i, c := range sanitized(f.ccols) {
					set[i] = c + " = NULL"
				}
				sp, err := tx.Begin(ctx)
				if err != nil {
					return nil, err
				}
				tag, err := sp.Exec(ctx, `UPDATE `+pgx.Identifier{f.child}.Sanitize()+` SET `+strings.Join(set, ", ")+
					` WHERE `+preds[f.child]+` AND `+cols(f.ccols)+` IS NOT NULL`, orgID)
				if err != nil {
					_ = sp.Rollback(ctx)
					continue
				}
				if err := sp.Commit(ctx); err != nil {
					return nil, err
				}
				cleared = cleared || tag.RowsAffected() > 0
			}
			if !cleared {
				return nil, fmt.Errorf("purge: no progress on %s: %w", strings.Join(next, ", "), lastErr)
			}
		}
		left = next
	}
	return keys, tx.Commit(ctx)
}

// orgPredicates maps each table that holds org rows to a WHERE clause selecting them ($1 = org id).
type fk struct {
	child, parent string
	ccols, pcols  []string
	nullable      bool // every child column may be NULL
}

func cols(cs []string) string { return "(" + strings.Join(sanitized(cs), ", ") + ")" }

func orgPredicates(ctx context.Context, tx pgx.Tx) (map[string]string, []fk, error) {
	rows, err := tx.Query(ctx, `SELECT c.relname FROM pg_class c JOIN pg_namespace n ON n.oid=c.relnamespace
		JOIN pg_attribute a ON a.attrelid=c.oid AND a.attname='org_id' AND NOT a.attisdropped
		WHERE n.nspname='public' AND c.relkind IN ('r','p') AND NOT c.relispartition`)
	if err != nil {
		return nil, nil, err
	}
	direct, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return nil, nil, err
	}
	preds := map[string]string{"orgs": "id = $1"}
	for _, t := range direct {
		preds[t] = "org_id = $1"
	}
	rows, err = tx.Query(ctx, `SELECT cr.relname, pr.relname,
		  array(SELECT a.attname::text FROM unnest(c.conkey) WITH ORDINALITY k(n, i)
		        JOIN pg_attribute a ON a.attrelid=c.conrelid AND a.attnum=k.n ORDER BY k.i),
		  array(SELECT a.attname::text FROM unnest(c.confkey) WITH ORDINALITY k(n, i)
		        JOIN pg_attribute a ON a.attrelid=c.confrelid AND a.attnum=k.n ORDER BY k.i),
		  NOT EXISTS(SELECT 1 FROM unnest(c.conkey) k(n) JOIN pg_attribute a ON a.attrelid=c.conrelid AND a.attnum=k.n WHERE a.attnotnull)
		FROM pg_constraint c JOIN pg_class cr ON cr.oid=c.conrelid JOIN pg_class pr ON pr.oid=c.confrelid
		JOIN pg_namespace n ON n.oid=cr.relnamespace
		WHERE c.contype='f' AND c.conparentid=0 AND n.nspname='public' AND c.confdeltype IN ('a','r')
		ORDER BY cr.relname, c.conname`)
	if err != nil {
		return nil, nil, err
	}
	var fks []fk
	for rows.Next() {
		var f fk
		if err := rows.Scan(&f.child, &f.parent, &f.ccols, &f.pcols, &f.nullable); err != nil {
			rows.Close()
			return nil, nil, err
		}
		fks = append(fks, f)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, nil, err
	}
	// Tables without org_id (lines, links, users) are reached through a parent; one clause per FK path, OR-ed.
	for changed := true; changed; {
		changed = false
		extra := map[string][]string{}
		for _, f := range fks {
			if _, has := preds[f.child]; has || f.child == f.parent {
				continue
			}
			if pp, ok := preds[f.parent]; ok {
				extra[f.child] = append(extra[f.child], cols(f.ccols)+" IN (SELECT "+strings.Join(sanitized(f.pcols), ", ")+
					" FROM "+pgx.Identifier{f.parent}.Sanitize()+" WHERE "+pp+")")
			}
		}
		for t, ors := range extra {
			preds[t] = "(" + strings.Join(ors, " OR ") + ")"
			changed = true
		}
	}
	return preds, fks, nil
}

func sanitized(cs []string) []string {
	out := make([]string, len(cs))
	for i, c := range cs {
		out[i] = pgx.Identifier{c}.Sanitize()
	}
	return out
}
