package dbtests

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
)

// monitors_live expands m.* when it is created, so a column later added to
// monitors is silently missing from every read, create and update until the
// view is rebuilt (see gotchas.md). The view must start with exactly the
// table's columns, in order.
func TestMonitorsLiveHasEveryMonitorColumn(t *testing.T) {
	_, pool := testSetup(t)
	columns := func(table string) []string {
		t.Helper()
		rows, err := pool.Query(context.Background(),
			`SELECT column_name FROM information_schema.columns WHERE table_name = $1 ORDER BY ordinal_position`, table)
		require.NoError(t, err)
		var names []string
		for rows.Next() {
			var name string
			require.NoError(t, rows.Scan(&name))
			names = append(names, name)
		}
		require.NoError(t, rows.Err())
		return names
	}
	table, view := columns("monitors"), columns("monitors_live")
	require.NotEmpty(t, table)
	require.GreaterOrEqual(t, len(view), len(table), "rebuild monitors_live after adding a column to monitors")
	require.Equal(t, table, view[:len(table)], "rebuild monitors_live after adding a column to monitors")
}
