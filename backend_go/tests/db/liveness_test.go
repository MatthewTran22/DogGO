package dbtests

import (
	"context"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The monitor_* liveness functions (migration 000019, docs/adr/0001) are pure:
// the moment is an argument, so each case pins it instead of waiting.
func TestLivenessFunctions(t *testing.T) {
	_, pool := testSetup(t)
	ctx := context.Background()
	ping := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	ts := ping.Add

	t.Run("due is the last heartbeat plus the interval", func(t *testing.T) {
		var due pgtype.Timestamptz
		require.NoError(t, pool.QueryRow(ctx, `SELECT monitor_due_at($1, 300)`, ping).Scan(&due))
		assert.Equal(t, ts(5*time.Minute), due.Time.UTC())
	})

	t.Run("no heartbeat yet means no due time or deadline", func(t *testing.T) {
		var due, deadline pgtype.Timestamptz
		require.NoError(t, pool.QueryRow(ctx, `SELECT monitor_due_at(NULL, 300), monitor_deadline(NULL, NULL)`).Scan(&due, &deadline))
		assert.False(t, due.Valid)
		assert.False(t, deadline.Valid)
	})

	for _, tc := range []struct {
		name               string
		intervalSec, grace int64
		wantAfterLastPing  time.Duration
	}{
		{"grace is interval times grace periods", 300, 3, 5*time.Minute + 15*time.Minute},
		{"grace is capped at one hour", 86400, 3, 24*time.Hour + time.Hour},
		{"no overflow before the cap (30-day interval, grace 100)", 2_592_000, 100, 30*24*time.Hour + time.Hour},
	} {
		t.Run("grace end: "+tc.name, func(t *testing.T) {
			var end time.Time
			require.NoError(t, pool.QueryRow(ctx, `SELECT monitor_grace_end($1, $2, $3)`, ping, tc.intervalSec, tc.grace).Scan(&end))
			assert.Equal(t, ping.Add(tc.wantAfterLastPing), end.UTC())
		})
	}

	graceEnd := ts(20 * time.Minute)
	for _, tc := range []struct {
		name     string
		gapEnded *time.Time
		want     time.Time
	}{
		{"without a monitoring gap the deadline is the grace end", nil, graceEnd},
		{"a gap ending before the grace end gives 24 minutes from the grace end", ptr(ts(10 * time.Minute)), graceEnd.Add(24 * time.Minute)},
		{"a gap ending after the grace end gives 24 minutes from the gap end", ptr(ts(2 * time.Hour)), ts(2*time.Hour + 24*time.Minute)},
	} {
		t.Run("deadline: "+tc.name, func(t *testing.T) {
			var deadline pgtype.Timestamptz
			require.NoError(t, pool.QueryRow(ctx, `SELECT monitor_deadline($1, $2)`, graceEnd, tc.gapEnded).Scan(&deadline))
			require.True(t, deadline.Valid)
			assert.Equal(t, tc.want, deadline.Time.UTC())
		})
	}

	gapStarted := ts(time.Minute)
	for _, tc := range []struct {
		name       string
		status     string
		graceEnd   *time.Time
		gapStarted *time.Time
		at         time.Time
		want       string
	}{
		{"active and on time", "active", &graceEnd, nil, ts(time.Minute), "active"},
		{"active past grace without a gap stays active (the stalechecker marks Down)", "active", &graceEnd, nil, ts(time.Hour), "active"},
		{"active, gap open, grace not yet over", "active", &graceEnd, &gapStarted, ts(10 * time.Minute), "active"},
		{"active, gap open, grace over: unknown", "active", &graceEnd, &gapStarted, ts(20 * time.Minute), "unknown"},
		{"down stays down during a gap", "down", &graceEnd, &gapStarted, ts(time.Hour), "down"},
		{"pending has no grace end", "pending", nil, &gapStarted, ts(time.Hour), "pending"},
	} {
		t.Run("effective status: "+tc.name, func(t *testing.T) {
			var got string
			require.NoError(t, pool.QueryRow(ctx, `SELECT monitor_effective_status($1, $2, $3, $4)`,
				tc.status, tc.graceEnd, tc.gapStarted, tc.at).Scan(&got))
			assert.Equal(t, tc.want, got)
		})
	}
}

func ptr[T any](v T) *T { return &v }
