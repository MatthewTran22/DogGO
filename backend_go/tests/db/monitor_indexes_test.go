package dbtests

import (
	"context"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Every heartbeat updates monitors.last_ping_at and trigger_at, and every
// index on monitors costs a write per heartbeat. Migration 000018 keeps only
// the indexes queries use, and leaves trigger_at unindexed so heartbeat
// updates can be HOT (in place). See #153.
func TestMonitorsKeepOnlyTheIndexesHeartbeatsNeed(t *testing.T) {
	_, pool := testSetup(t)
	ctx := context.Background()

	rows, err := pool.Query(ctx, `SELECT indexname, indexdef FROM pg_indexes WHERE tablename = 'monitors' ORDER BY indexname`)
	require.NoError(t, err)
	defs := map[string]string{}
	for rows.Next() {
		var name, def string
		require.NoError(t, rows.Scan(&name, &def))
		defs[name] = def
	}
	require.NoError(t, rows.Err())

	apiKeyIndexes, triggerIndexes := 0, 0
	for _, def := range defs {
		if strings.Contains(def, "(api_key)") {
			apiKeyIndexes++
			assert.Contains(t, def, "UNIQUE", "the api_key index is the UNIQUE constraint's")
		}
		if strings.Contains(def, "trigger_at") {
			triggerIndexes++
		}
	}
	assert.Equal(t, 1, apiKeyIndexes, "exactly one index on api_key (the UNIQUE constraint): %v", defs)
	assert.Zero(t, triggerIndexes, "an index on trigger_at blocks HOT heartbeat updates: %v", defs)
	assert.Contains(t, defs, "monitors_pkey")
	assert.Contains(t, defs, "idx_monitors_user_id", "dashboard lists monitors by user")

	var options []string
	require.NoError(t, pool.QueryRow(ctx, `SELECT coalesce(reloptions, '{}') FROM pg_class WHERE relname = 'monitors'`).Scan(&options))
	assert.Contains(t, options, "fillfactor=90")
}
