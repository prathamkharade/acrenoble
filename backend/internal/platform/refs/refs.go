// Package refs re-points references after an admin merges two lookup values or
// catalogue items. Modules declare the columns that hold such ids (at init or in
// Register); a merge enqueues one JobRepoint, which updates every declared column.
// Table and column names come from code, never from requests.
package refs

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"sync"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"app/internal/platform/db"
	"app/internal/platform/jobs"
)

const JobRepoint = "refs.repoint"

// Target tables whose ids other tables store.
const (
	Lookup  = "lookup_values"
	Catalog = "catalog_items"
)

// Column is a uuid (or uuid[]) column that stores ids of a Target.
type Column struct {
	Table, Column string
	Array         bool
}

var (
	mu      sync.RWMutex
	columns = map[string][]Column{}
	ident   = regexp.MustCompile(`^[a-z][a-z0-9_]{0,62}$`)
)

// Declare registers a referencing column. Panics on a bad identifier (caught at startup).
func Declare(target string, c Column) {
	if !ident.MatchString(c.Table) || !ident.MatchString(c.Column) {
		panic("refs.Declare: bad identifier " + c.Table + "." + c.Column)
	}
	mu.Lock()
	defer mu.Unlock()
	columns[target] = append(columns[target], c)
}

// Columns lists the declared columns for a target.
func Columns(target string) []Column {
	mu.RLock()
	defer mu.RUnlock()
	return append([]Column(nil), columns[target]...)
}

type payload struct {
	Target string    `json:"target"`
	From   uuid.UUID `json:"from"`
	To     uuid.UUID `json:"to"`
}

// Enqueue schedules re-pointing from → to inside the caller's transaction.
func Enqueue(ctx context.Context, q db.Querier, target string, from, to uuid.UUID) error {
	return jobs.Enqueue(ctx, q, JobRepoint, payload{Target: target, From: from, To: to})
}

// Job is the worker handler for JobRepoint.
func Job(pool *pgxpool.Pool) jobs.Handler {
	return func(ctx context.Context, raw json.RawMessage) error {
		var p payload
		if err := json.Unmarshal(raw, &p); err != nil {
			return jobs.Permanent{Err: err}
		}
		_, err := Repoint(ctx, pool, p.Target, p.From, p.To)
		return err
	}
}

// Repoint updates every declared column and returns the number of rows changed.
func Repoint(ctx context.Context, q db.Querier, target string, from, to uuid.UUID) (int64, error) {
	var n int64
	for _, c := range Columns(target) {
		sql := fmt.Sprintf(`UPDATE %s SET %s=$2 WHERE %s=$1`, c.Table, c.Column, c.Column)
		if c.Array {
			// replace, then drop the duplicate when the row already held both ids (order kept)
			sql = fmt.Sprintf(`UPDATE %s SET %s=ARRAY(SELECT x FROM unnest(array_replace(%s,$1,$2)) WITH ORDINALITY u(x, i)
				GROUP BY x ORDER BY min(i)) WHERE $1=ANY(%s)`, c.Table, c.Column, c.Column, c.Column)
		}
		tag, err := q.Exec(ctx, sql, from, to)
		if err != nil {
			return n, fmt.Errorf("repoint %s.%s: %w", c.Table, c.Column, err)
		}
		n += tag.RowsAffected()
	}
	return n, nil
}
