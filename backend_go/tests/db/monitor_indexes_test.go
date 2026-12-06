package dbtests

import (
	"context"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Migration 000018: only the indexes queries use, none on trigger_at (#153).
func TestMonitorsKeepOnlyTheIndexesHeartbeatsNeed(t *testing.T) {
	_, pool := testSetup(t)
	ctx := context.Background()

	defs := indexDefs(t, pool, "monitors")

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

// indexDefs returns the table's indexes, name -> definition.
func indexDefs(t *testing.T, pool *pgxpool.Pool, table string) map[string]string {
	t.Helper()
	rows, err := pool.Query(context.Background(), `SELECT indexname, indexdef FROM pg_indexes WHERE tablename = $1`, table)
	require.NoError(t, err)
	defs := map[string]string{}
	for rows.Next() {
		var name, def string
		require.NoError(t, rows.Scan(&name, &def))
		defs[name] = def
	}
	require.NoError(t, rows.Err())
	return defs
}
