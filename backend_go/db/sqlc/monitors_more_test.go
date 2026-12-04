package sqlc_test

import (
	"context"
	"testing"
	"time"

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
	list, err := q.ListMonitorsByUserIDByCreated(ctx, sqlc.ListMonitorsByUserIDByCreatedParams{UserID: alice.ID, Limit: 10})
	require.NoError(t, err)
	_, err = q.DeleteMonitor(ctx, sqlc.DeleteMonitorParams{ID: list[0].ID, UserID: alice.ID})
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

// waitForLockWaiter blocks until some backend in this database is waiting on
// a heavyweight lock while running a statement containing marker.
func waitForLockWaiter(t *testing.T, pool *pgxpool.Pool, marker string) {
	t.Helper()
	require.Eventually(t, func() bool {
		var n int
		err := pool.QueryRow(context.Background(), `
			SELECT count(*) FROM pg_stat_activity
			WHERE datname = current_database()
			  AND wait_event_type = 'Lock'
			  AND query LIKE '%' || $1 || '%'`, marker).Scan(&n)
		return err == nil && n > 0
	}, 10*time.Second, 10*time.Millisecond)
}

func TestCheckMonitorLimit_ForUpdateBlocksConcurrentCheck(t *testing.T) {
	q, pool := testSetup(t)
	ctx := context.Background()
	user := createTestUser(t, q, "limit-lock@example.com")

	tx1, err := pool.Begin(ctx)
	require.NoError(t, err)
	defer func() { _ = tx1.Rollback(ctx) }()
	_, err = sqlc.New(tx1).CheckMonitorLimit(ctx, user.ID)
	require.NoError(t, err)

	type result struct {
		row sqlc.CheckMonitorLimitRow
		err error
	}
	done := make(chan result, 1)
	go func() {
		tx2, err := pool.Begin(ctx)
		if err != nil {
			done <- result{err: err}
			return
		}
		defer func() { _ = tx2.Rollback(ctx) }()
		row, err := sqlc.New(tx2).CheckMonitorLimit(ctx, user.ID)
		done <- result{row: row, err: err}
	}()

	// The second check must wait on tx1's row lock.
	waitForLockWaiter(t, pool, "CheckMonitorLimit")
	select {
	case r := <-done:
		t.Fatalf("second CheckMonitorLimit returned while first tx held the lock: %+v", r)
	default:
	}

	require.NoError(t, tx1.Rollback(ctx))
	r := <-done
	require.NoError(t, r.err)
	assert.Equal(t, int32(0), r.row.MonitorCount)
}

func TestGetUserNotificationInfo_JoinsAllChannels(t *testing.T) {
	q, _ := testSetup(t)
	ctx := context.Background()
	alice := createTestUser(t, q, "notify-alice@example.com")
	linkProvider(t, q, sqlc.LinkProviderParams{UserID: alice.ID, Provider: "google", ProviderID: "g-alice"})
	linkProvider(t, q, sqlc.LinkProviderParams{UserID: alice.ID, Provider: "discord", ProviderID: "123456789"})
	upsertSlack(t, q, sqlc.UpsertSlackInstallationParams{UserID: alice.ID, TeamID: "T0001", TeamName: "WS", BotToken: "enc-bot"})
	upsertSlack(t, q, sqlc.UpsertSlackInstallationParams{UserID: alice.ID, TeamID: "T0002", TeamName: "Other", BotToken: "other-bot"})

	m, err := q.CreateMonitor(ctx, sqlc.CreateMonitorParams{
		UserID: alice.ID, Name: "full", IntervalSec: 60, GracePeriod: 1,
		NotifyEmail: true, NotifyDiscord: true, DiscordChannelID: text("123456789012345678"),
		NotifySlack: true, SlackChannelID: text("C01234567"), SlackWorkspaceID: text("T0001"),
	})
	require.NoError(t, err)

	info, err := q.GetUserNotificationInfo(ctx, m.ID)
	require.NoError(t, err)
	// Exercise the notify.NotificationInfoLike accessors.
	assert.Equal(t, "full", info.GetMonitorName())
	assert.Equal(t, "notify-alice@example.com", info.GetEmail())
	assert.True(t, info.GetNotifyEmail())
	assert.True(t, info.GetNotifyDiscord())
	assert.Equal(t, "123456789012345678", info.GetDiscordChannelID())
	assert.Equal(t, "123456789", info.GetDiscordUserID())
	assert.True(t, info.GetNotifySlack())
	assert.Equal(t, "C01234567", info.GetSlackChannelID())
	assert.Equal(t, "enc-bot", info.GetSlackBotToken(), "token of the monitor's workspace, not another one")
}

func TestGetUserNotificationInfo_MissingOptionalJoins(t *testing.T) {
	q, _ := testSetup(t)
	ctx := context.Background()
	user := createTestUser(t, q, "notify-min@example.com")
	m := createTestMonitor(t, q, user.ID, "minimal")

	info, err := q.GetUserNotificationInfo(ctx, m.ID)
	require.NoError(t, err)
	assert.Equal(t, "minimal", info.GetMonitorName())
	assert.False(t, info.DiscordUserID.Valid)
	assert.False(t, info.SlackBotToken.Valid)
	assert.False(t, info.DiscordChannelID.Valid)
	assert.Equal(t, "", info.GetDiscordUserID())
	assert.Equal(t, "", info.GetSlackBotToken())
	assert.Equal(t, "", info.GetSlackChannelID())
	assert.Equal(t, "", info.GetDiscordChannelID())

	_, err = q.GetUserNotificationInfo(ctx, uuid.New())
	assert.ErrorIs(t, err, pgx.ErrNoRows)
}

func TestSlackWorkspaceJoin_DoesNotLeakAcrossUsers(t *testing.T) {
	q, _ := testSetup(t)
	ctx := context.Background()
	alice := createTestUser(t, q, "leak-alice@example.com")
	bob := createTestUser(t, q, "leak-bob@example.com")

	// Bob installed TSHARED; Alice's monitor references TSHARED without
	// Alice having her own installation of it.
	upsertSlack(t, q, sqlc.UpsertSlackInstallationParams{UserID: bob.ID, TeamID: "TSHARED", TeamName: "Bob WS", BotToken: "bob-bot"})
	m, err := q.CreateMonitor(ctx, sqlc.CreateMonitorParams{
		UserID: alice.ID, Name: "alice-slack", IntervalSec: 60, GracePeriod: 1,
		NotifySlack: true, SlackChannelID: text("C01234567"), SlackWorkspaceID: text("TSHARED"),
	})
	require.NoError(t, err)

	info, err := q.GetUserNotificationInfo(ctx, m.ID)
	require.NoError(t, err)
	assert.False(t, info.SlackBotToken.Valid, "must not use another user's bot token")

	created, err := q.ListMonitorsByUserIDByCreated(ctx, sqlc.ListMonitorsByUserIDByCreatedParams{UserID: alice.ID, Limit: 10})
	require.NoError(t, err)
	require.Len(t, created, 1)
	assert.False(t, created[0].SlackWorkspaceName.Valid)

	// Once Alice installs it herself, her own name/token are used.
	upsertSlack(t, q, sqlc.UpsertSlackInstallationParams{UserID: alice.ID, TeamID: "TSHARED", TeamName: "Alice WS", BotToken: "alice-bot"})
	info, err = q.GetUserNotificationInfo(ctx, m.ID)
	require.NoError(t, err)
	assert.Equal(t, "alice-bot", info.GetSlackBotToken())

	byName, err := q.ListMonitorsByUserIDByName(ctx, sqlc.ListMonitorsByUserIDByNameParams{UserID: alice.ID, Limit: 10})
	require.NoError(t, err)
	require.Len(t, byName, 1)
	assert.Equal(t, "Alice WS", byName[0].SlackWorkspaceName.String)

	byStatus, err := q.ListMonitorsByUserIDByStatus(ctx, sqlc.ListMonitorsByUserIDByStatusParams{UserID: alice.ID, Limit: 10})
	require.NoError(t, err)
	require.Len(t, byStatus, 1)
	assert.Equal(t, "Alice WS", byStatus[0].SlackWorkspaceName.String)

	// Bob's list is unaffected and doesn't include Alice's monitor.
	bobList, err := q.ListMonitorsByUserIDByCreated(ctx, sqlc.ListMonitorsByUserIDByCreatedParams{UserID: bob.ID, Limit: 10})
	require.NoError(t, err)
	assert.Empty(t, bobList)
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

	page2, err := q.ListMonitorsByUserIDByName(ctx, sqlc.ListMonitorsByUserIDByNameParams{UserID: alice.ID, Limit: 2, Offset: 2})
	require.NoError(t, err)
	require.Len(t, page2, 2)
	assert.Equal(t, "c", page2[0].Name)
	assert.Equal(t, "d", page2[1].Name)
	assert.Equal(t, int64(5), page2[0].TotalCount, "total excludes other users' monitors")

	beyond, err := q.ListMonitorsByUserIDByStatus(ctx, sqlc.ListMonitorsByUserIDByStatusParams{UserID: alice.ID, Limit: 2, Offset: 10})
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
	_, checks["ListMonitorsByUserIDByCreated"] = q.ListMonitorsByUserIDByCreated(ctx, sqlc.ListMonitorsByUserIDByCreatedParams{UserID: id, Limit: 1})
	_, checks["ListMonitorsByUserIDByName"] = q.ListMonitorsByUserIDByName(ctx, sqlc.ListMonitorsByUserIDByNameParams{UserID: id, Limit: 1})
	_, checks["ListMonitorsByUserIDByStatus"] = q.ListMonitorsByUserIDByStatus(ctx, sqlc.ListMonitorsByUserIDByStatusParams{UserID: id, Limit: 1})
	_, checks["ListMonitorEvents"] = q.ListMonitorEvents(ctx, sqlc.ListMonitorEventsParams{MonitorID: id, LimitCount: 1})
	_, checks["GetProvidersByUserID"] = q.GetProvidersByUserID(ctx, id)
	_, checks["ListSlackInstallations"] = q.ListSlackInstallations(ctx, id)
	for name, err := range checks {
		assert.Error(t, err, name)
	}
}
