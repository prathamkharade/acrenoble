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
