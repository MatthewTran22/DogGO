package dbtests

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"watchemgo/db/sqlc"
)

// Heartbeat updates must be HOT (in place): an index on any column a
// heartbeat changes would make every heartbeat rewrite every index (#153).
func TestHeartbeatUpdatesAreHOT(t *testing.T) {
	q, pool := testSetup(t)
	ctx := context.Background()
	user := createTestUser(t, q, "hot@example.com")
	monitor := createTestMonitor(t, q, user.ID, "hot")

	// Table statistics are kept per backend until flushed, so record and read
	// them on one connection.
	conn, err := pool.Acquire(ctx)
	require.NoError(t, err)
	defer conn.Release()
	stats := func() (updates, hot int64) {
		t.Helper()
		_, err := conn.Exec(ctx, "SELECT pg_stat_force_next_flush()")
		require.NoError(t, err)
		_, err = conn.Exec(ctx, "SELECT pg_stat_clear_snapshot()")
		require.NoError(t, err)
		require.NoError(t, conn.QueryRow(ctx,
			"SELECT n_tup_upd, n_tup_hot_upd FROM pg_stat_user_tables WHERE relname = 'monitors'").Scan(&updates, &hot))
		return updates, hot
	}

	updatesBefore, hotBefore := stats()
	heartbeats := sqlc.New(conn)
	at := time.Now()
	for i := range 5 {
		_, err := heartbeats.RecordHeartbeat(ctx, sqlc.RecordHeartbeatParams{
			ApiKey: monitor.ApiKey, HeartbeatAt: at.Add(time.Duration(i) * time.Second),
		})
		require.NoError(t, err)
	}
	updatesAfter, hotAfter := stats()

	require.GreaterOrEqual(t, updatesAfter-updatesBefore, int64(5))
	assert.Equal(t, updatesAfter-updatesBefore, hotAfter-hotBefore, "every heartbeat update should be HOT")

	var options []string
	require.NoError(t, conn.QueryRow(ctx, "SELECT coalesce(reloptions, '{}') FROM pg_class WHERE relname = 'monitors'").Scan(&options))
	assert.Contains(t, options, "fillfactor=90")
}
