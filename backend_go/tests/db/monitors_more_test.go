package dbtests

import (
	"context"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"watchemgo/db/sqlc"
)

func TestGetMonitor_OwnershipScoped(t *testing.T) {
	q, _ := testSetup(t)
	ctx := context.Background()
	alice := createTestUser(t, q, "getmon-alice@example.com")
	bob := createTestUser(t, q, "getmon-bob@example.com")
	m := createTestMonitor(t, q, alice.ID, "alice-mon")

	got, err := q.GetMonitor(ctx, sqlc.GetMonitorParams{ID: m.ID, UserID: alice.ID})
	require.NoError(t, err)
	assert.Equal(t, m.ID, got.ID)
	assert.Equal(t, m.ApiKey, got.ApiKey)
	assert.Equal(t, "alice-mon", got.Name)
	assert.Equal(t, alice.ID, got.UserID)
	assert.Equal(t, "pending", got.EffectiveStatus)
	assert.False(t, got.DueAt.Valid, "no heartbeat yet")
	assert.False(t, got.DeadlineAt.Valid)

	_, err = q.GetMonitor(ctx, sqlc.GetMonitorParams{ID: m.ID, UserID: bob.ID})
	assert.ErrorIs(t, err, pgx.ErrNoRows, "non-owner must not read the monitor")

	_, err = q.GetMonitor(ctx, sqlc.GetMonitorParams{ID: uuid.New(), UserID: alice.ID})
	assert.ErrorIs(t, err, pgx.ErrNoRows)
}

func setMonitorLimit(t *testing.T, pool *pgxpool.Pool, userID uuid.UUID, limit *int32) {
	t.Helper()
	_, err := pool.Exec(context.Background(), "UPDATE users SET monitor_limit = $2 WHERE id = $1", userID, limit)
	require.NoError(t, err)
}

func TestCheckMonitorLimitAndUsage(t *testing.T) {
	q, pool := testSetup(t)
	ctx := context.Background()
	alice := createTestUser(t, q, "limit-alice@example.com")
	bob := createTestUser(t, q, "limit-bob@example.com")

	// Default limit is 5, count 0.
	row, err := q.CheckMonitorLimit(ctx, alice.ID)
	require.NoError(t, err)
	assert.True(t, row.MonitorLimit.Valid)
	assert.Equal(t, int32(5), row.MonitorLimit.Int32)
	assert.Equal(t, int32(0), row.MonitorCount)

	createTestMonitor(t, q, alice.ID, "a1")
	createTestMonitor(t, q, alice.ID, "a2")
	createTestMonitor(t, q, bob.ID, "b1")

	// Count is per-user: Bob's monitor does not count against Alice.
	row, err = q.CheckMonitorLimit(ctx, alice.ID)
	require.NoError(t, err)
	assert.Equal(t, int32(2), row.MonitorCount)
	usage, err := q.GetMonitorUsage(ctx, alice.ID)
	require.NoError(t, err)
	assert.Equal(t, row.MonitorLimit, usage.MonitorLimit)
	assert.Equal(t, row.MonitorCount, usage.MonitorCount)

	usage, err = q.GetMonitorUsage(ctx, bob.ID)
	require.NoError(t, err)
	assert.Equal(t, int32(1), usage.MonitorCount)

	// NULL limit = unlimited (grandfathered).
	setMonitorLimit(t, pool, alice.ID, nil)
	row, err = q.CheckMonitorLimit(ctx, alice.ID)
	require.NoError(t, err)
	assert.False(t, row.MonitorLimit.Valid)
	assert.Equal(t, int32(2), row.MonitorCount)
	usage, err = q.GetMonitorUsage(ctx, alice.ID)
	require.NoError(t, err)
	assert.False(t, usage.MonitorLimit.Valid)

	// Custom limit is returned verbatim.
	lim := int32(1)
	setMonitorLimit(t, pool, bob.ID, &lim)
	row, err = q.CheckMonitorLimit(ctx, bob.ID)
	require.NoError(t, err)
	assert.Equal(t, int32(1), row.MonitorLimit.Int32)
	assert.Equal(t, int32(1), row.MonitorCount)

	// Deleting a monitor lowers the count.
	list, err := q.ListMonitorsByUserID(ctx, sqlc.ListMonitorsByUserIDParams{Sort: "created", UserID: alice.ID, PageLimit: 10})
	require.NoError(t, err)
	_, err = q.DeleteMonitor(ctx, sqlc.DeleteMonitorParams{ID: list[0].MonitorsLive.ID, UserID: alice.ID})
	require.NoError(t, err)
	usage, err = q.GetMonitorUsage(ctx, alice.ID)
	require.NoError(t, err)
	assert.Equal(t, int32(1), usage.MonitorCount)

	// Unknown user.
	_, err = q.CheckMonitorLimit(ctx, uuid.New())
	assert.ErrorIs(t, err, pgx.ErrNoRows)
	_, err = q.GetMonitorUsage(ctx, uuid.New())
	assert.ErrorIs(t, err, pgx.ErrNoRows)
}

func TestGetUserNotificationInfo_JoinsAllChannels(t *testing.T) {
	q, _ := testSetup(t)
	ctx := context.Background()
	alice := createTestUser(t, q, "notify-alice@example.com")
	linkProvider(t, q, sqlc.LinkProviderParams{UserID: alice.ID, Provider: "google", ProviderID: "g-alice"})
	linkProvider(t, q, sqlc.LinkProviderParams{UserID: alice.ID, Provider: "discord", ProviderID: "123456789"})

	m, err := q.CreateMonitor(ctx, sqlc.CreateMonitorParams{
		UserID: alice.ID, Name: "full", IntervalSec: 60, GracePeriod: 1,
		NotifyEmail: true, NotifyDiscord: true, DiscordChannelID: text("123456789012345678"),
	})
	require.NoError(t, err)

	info, err := q.GetUserNotificationInfo(ctx, m.ID)
	require.NoError(t, err)
	assert.Equal(t, "full", info.MonitorName)
	assert.Equal(t, "notify-alice@example.com", info.Email)
	assert.True(t, info.NotifyEmail)
	assert.True(t, info.NotifyDiscord)
	assert.Equal(t, "123456789012345678", info.DiscordChannelID.String)
	assert.Equal(t, "123456789", info.DiscordUserID.String)
}

func TestGetUserNotificationInfo_MissingOptionalJoins(t *testing.T) {
	q, _ := testSetup(t)
	ctx := context.Background()
	user := createTestUser(t, q, "notify-min@example.com")
	m := createTestMonitor(t, q, user.ID, "minimal")

	info, err := q.GetUserNotificationInfo(ctx, m.ID)
	require.NoError(t, err)
	assert.Equal(t, "minimal", info.MonitorName)
	assert.False(t, info.DiscordUserID.Valid)
	assert.False(t, info.DiscordChannelID.Valid)
	assert.Equal(t, "", info.DiscordUserID.String)
	assert.Equal(t, "", info.DiscordChannelID.String)

	_, err = q.GetUserNotificationInfo(ctx, uuid.New())
	assert.ErrorIs(t, err, pgx.ErrNoRows)
}

func TestListMonitors_PaginationTotalCount(t *testing.T) {
	q, _ := testSetup(t)
	ctx := context.Background()
	alice := createTestUser(t, q, "page-alice@example.com")
	bob := createTestUser(t, q, "page-bob@example.com")
	for _, n := range []string{"e", "d", "c", "b", "a"} {
		createTestMonitor(t, q, alice.ID, n)
	}
	createTestMonitor(t, q, bob.ID, "bob")

	page2, err := q.ListMonitorsByUserID(ctx, sqlc.ListMonitorsByUserIDParams{Sort: "name", UserID: alice.ID, PageLimit: 2, PageOffset: 2})
	require.NoError(t, err)
	require.Len(t, page2, 2)
	assert.Equal(t, "c", page2[0].MonitorsLive.Name)
	assert.Equal(t, "d", page2[1].MonitorsLive.Name)
	assert.Equal(t, int64(5), page2[0].TotalCount, "total excludes other users' monitors")

	beyond, err := q.ListMonitorsByUserID(ctx, sqlc.ListMonitorsByUserIDParams{Sort: "status", UserID: alice.ID, PageLimit: 2, PageOffset: 10})
	require.NoError(t, err)
	assert.Empty(t, beyond)
}

// Every generated query propagates driver errors; a closed pool forces that
// branch deterministically.
func TestQueriesPropagateConnectionErrors(t *testing.T) {
	_, pool := testDB(t)
	ctx := context.Background()
	closed, err := pgxpool.New(ctx, pool.Config().ConnString())
	require.NoError(t, err)
	closed.Close()
	q := sqlc.New(closed)
	id := uuid.New()

	checks := map[string]error{}
	_, checks["DequeueAlerts"] = q.DequeueAlerts(ctx, 1)
	_, checks["CompleteAlert"] = q.CompleteAlert(ctx, id)
	_, checks["FailAlertFinal"] = q.FailAlertFinal(ctx, sqlc.FailAlertFinalParams{ID: id})
	_, checks["ArchiveStaleProcessingFailed"] = q.ArchiveStaleProcessingFailed(ctx)
	_, checks["ResetStaleProcessingToRetry"] = q.ResetStaleProcessingToRetry(ctx)
	_, checks["FindMarkStaleAndEnqueueAlerts"] = q.FindMarkStaleAndEnqueueAlerts(ctx, 1)
	_, checks["ListMonitorsByUserID"] = q.ListMonitorsByUserID(ctx, sqlc.ListMonitorsByUserIDParams{UserID: id, Sort: "created", PageLimit: 1})
	_, checks["ListMonitorEvents"] = q.ListMonitorEvents(ctx, sqlc.ListMonitorEventsParams{MonitorID: id, LimitCount: 1})
	_, checks["GetProvidersByUserID"] = q.GetProvidersByUserID(ctx, id)
	for name, err := range checks {
		assert.Error(t, err, name)
	}
}
