package server

// TODO 7: record_history gets monthly partitions like readings; rows waiting in DEFAULT are moved out.

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"app/internal/platform/partition"
)

func TestHistoryPartitions(t *testing.T) {
	_, d := setup(t)
	ctx := context.Background()
	old := time.Now().UTC().AddDate(0, -5, 0)
	_, err := d.DB.Exec(ctx, `INSERT INTO record_history(entity, entity_id, op, at) VALUES ('test', $1, 'create', $2), ('test', $1, 'update', now())`,
		uuid.New(), old)
	require.NoError(t, err)
	require.NoError(t, partition.Ensure(ctx, d.DB, partition.History, time.Now()))
	require.NoError(t, partition.Ensure(ctx, d.DB, partition.History, time.Now()), "idempotent")
	var inDefault int
	require.NoError(t, d.DB.QueryRow(ctx, `SELECT count(*) FROM record_history_default`).Scan(&inDefault))
	require.Zero(t, inDefault, "every row moved to its month")
	var n int
	require.NoError(t, d.DB.QueryRow(ctx, `SELECT count(*) FROM `+partition.Name(partition.History, old)).Scan(&n))
	require.GreaterOrEqual(t, n, 1)
	ahead := time.Now().UTC().AddDate(0, 2, 0)
	var ok bool
	require.NoError(t, d.DB.QueryRow(ctx, `SELECT to_regclass($1) IS NOT NULL`, partition.Name(partition.History, ahead)).Scan(&ok))
	require.True(t, ok, "two months ahead exist")
	// new rows land in the month partition
	_, err = d.DB.Exec(ctx, `INSERT INTO record_history(entity, entity_id, op) VALUES ('test', $1, 'create')`, uuid.New())
	require.NoError(t, err)
	require.NoError(t, d.DB.QueryRow(ctx, `SELECT count(*) FROM record_history_default`).Scan(&inDefault))
	require.Zero(t, inDefault)
}

// TODO 2: India's districts are seeded under their states, each with a forecast centroid inside India.
func TestDistrictsSeeded(t *testing.T) {
	_, d := setup(t)
	ctx := context.Background()
	var n, orphan, outside int
	require.NoError(t, d.DB.QueryRow(ctx, `SELECT count(*), count(*) FILTER (WHERE parent_id IS NULL),
		count(*) FILTER (WHERE forecast_lat NOT BETWEEN 6 AND 37.5 OR forecast_lon NOT BETWEEN 68 AND 97.5 OR forecast_lat IS NULL)
		FROM regions WHERE country_code='IN' AND level='district'`).Scan(&n, &orphan, &outside))
	require.GreaterOrEqual(t, n, 750)
	require.Zero(t, orphan)
	require.Zero(t, outside)
	var states int
	require.NoError(t, d.DB.QueryRow(ctx, `SELECT count(DISTINCT parent_id) FROM regions WHERE level='district'`).Scan(&states))
	require.GreaterOrEqual(t, states, 35, "every state and UT")
	var lat float64
	require.NoError(t, d.DB.QueryRow(ctx, `SELECT r.forecast_lat FROM regions r JOIN regions s ON s.id=r.parent_id
		WHERE s.code='IN-MH' AND r.name='Nashik'`).Scan(&lat))
	require.InDelta(t, 20.0, lat, 0.3)
}
