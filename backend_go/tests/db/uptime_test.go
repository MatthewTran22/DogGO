package dbtests

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"watchemgo/db/sqlc"
)

func insertEventAt(t *testing.T, pool *pgxpool.Pool, monitorID uuid.UUID, eventType string, at time.Time) {
	t.Helper()
	_, err := pool.Exec(context.Background(),
		"INSERT INTO monitor_events (monitor_id, event_type, occurred_at) VALUES ($1, $2, $3)",
		monitorID, eventType, at)
	require.NoError(t, err)
}

func uptimeTotals(t *testing.T, rows []sqlc.GetMonitorUptimeDaysRow) (monitored, down int64) {
	t.Helper()
	for _, r := range rows {
		assert.LessOrEqual(t, r.DownSeconds, r.MonitoredSeconds, "a day cannot be down longer than it was monitored")
		monitored += r.MonitoredSeconds
		down += r.DownSeconds
	}
	return monitored, down
}

func TestMonitorUptimeDays(t *testing.T) {
	q, pool := testSetup(t)
	ctx := context.Background()
	owner := createTestUser(t, q, "uptime-owner@example.com")
	stranger := createTestUser(t, q, "uptime-stranger@example.com")
	now := time.Now()

	uptime := func(m sqlc.MonitorsLive, viewer pgtype.UUID, tz string) []sqlc.GetMonitorUptimeDaysRow {
		t.Helper()
		rows, err := q.GetMonitorUptimeDays(ctx, sqlc.GetMonitorUptimeDaysParams{
			ID: m.ID, ViewerUserID: viewer, Tz: tz, Days: 30,
		})
		require.NoError(t, err)
		return rows
	}

	t.Run("one 30-minute outage over three days of data", func(t *testing.T) {
		m := createTestMonitor(t, q, owner.ID, "uptime-outage")
		start := now.Add(-72 * time.Hour)
		insertEventAt(t, pool, m.ID, "first_ping", start)
		insertEventAt(t, pool, m.ID, "down", now.Add(-48*time.Hour))
		insertEventAt(t, pool, m.ID, "recovery", now.Add(-48*time.Hour+30*time.Minute))

		rows := uptime(m, viewerID(owner.ID), "UTC")
		require.Len(t, rows, 30)
		assert.Equal(t, now.UTC().Format(time.DateOnly), rows[29].Day.Time.Format(time.DateOnly), "last day is today")
		monitored, down := uptimeTotals(t, rows)
		assert.Equal(t, int64(1800), down)
		assert.InDelta(t, 72*3600, monitored, 5, "monitored from the first event until now")
		assert.Zero(t, rows[0].MonitoredSeconds, "no data before the first event")
	})

	t.Run("a monitor that is still down counts until now", func(t *testing.T) {
		m := createTestMonitor(t, q, owner.ID, "uptime-still-down")
		insertEventAt(t, pool, m.ID, "first_ping", now.Add(-10*time.Hour))
		insertEventAt(t, pool, m.ID, "down", now.Add(-2*time.Hour))

		_, down := uptimeTotals(t, uptime(m, viewerID(owner.ID), "UTC"))
		assert.InDelta(t, 7200, down, 5)
	})

	t.Run("an outage that began before the window is clipped to it", func(t *testing.T) {
		m := createTestMonitor(t, q, owner.ID, "uptime-long-outage")
		insertEventAt(t, pool, m.ID, "first_ping", now.Add(-50*24*time.Hour))
		insertEventAt(t, pool, m.ID, "down", now.Add(-40*24*time.Hour))

		rows := uptime(m, viewerID(owner.ID), "UTC")
		monitored, down := uptimeTotals(t, rows)
		assert.Positive(t, monitored)
		assert.Equal(t, monitored, down, "down for the whole window")
	})

	t.Run("an outage that ended before the window counts for nothing", func(t *testing.T) {
		m := createTestMonitor(t, q, owner.ID, "uptime-old-outage")
		insertEventAt(t, pool, m.ID, "first_ping", now.Add(-50*24*time.Hour))
		insertEventAt(t, pool, m.ID, "down", now.Add(-40*24*time.Hour))
		insertEventAt(t, pool, m.ID, "recovery", now.Add(-35*24*time.Hour))

		_, down := uptimeTotals(t, uptime(m, viewerID(owner.ID), "UTC"))
		assert.Zero(t, down)
	})

	t.Run("no events means no data, not full uptime", func(t *testing.T) {
		m := createTestMonitor(t, q, owner.ID, "uptime-new")
		rows := uptime(m, viewerID(owner.ID), "UTC")
		require.Len(t, rows, 30)
		monitored, down := uptimeTotals(t, rows)
		assert.Zero(t, monitored)
		assert.Zero(t, down)
	})

	t.Run("days follow the viewer's time zone", func(t *testing.T) {
		m := createTestMonitor(t, q, owner.ID, "uptime-tz")
		insertEventAt(t, pool, m.ID, "first_ping", now.Add(-time.Hour))
		for _, tz := range []string{"Pacific/Kiritimati", "Pacific/Pago_Pago"} {
			loc, err := time.LoadLocation(tz)
			require.NoError(t, err)
			rows := uptime(m, viewerID(owner.ID), tz)
			assert.Equal(t, now.In(loc).Format(time.DateOnly), rows[29].Day.Time.Format(time.DateOnly), tz)
			monitored, _ := uptimeTotals(t, rows)
			assert.InDelta(t, 3600, monitored, 5, tz)
		}
	})

	t.Run("private monitors return nothing to other viewers", func(t *testing.T) {
		m := createTestMonitor(t, q, owner.ID, "uptime-private")
		insertEventAt(t, pool, m.ID, "first_ping", now.Add(-time.Hour))
		assert.Empty(t, uptime(m, viewerID(stranger.ID), "UTC"))
		assert.Empty(t, uptime(m, pgtype.UUID{}, "UTC"))

		_, err := q.SetPublicAccess(ctx, sqlc.SetPublicAccessParams{ID: m.ID, UserID: owner.ID, IsPublic: true})
		require.NoError(t, err)
		assert.Len(t, uptime(m, viewerID(stranger.ID), "UTC"), 30, "public monitors are readable by anyone")
	})

	t.Run("an unknown time zone is a PostgreSQL error the handler maps to 400", func(t *testing.T) {
		m := createTestMonitor(t, q, owner.ID, "uptime-bad-tz")
		_, err := q.GetMonitorUptimeDays(ctx, sqlc.GetMonitorUptimeDaysParams{ID: m.ID, ViewerUserID: viewerID(owner.ID), Tz: "Mars/Olympus", Days: 30})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "22023")
	})
}
