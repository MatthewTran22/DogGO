package sqlc_test

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"watchemgo/db/sqlc"
)

// These tests run two real transactions against Postgres with a forced
// interleaving: the first holds the user lock, the second is confirmed to be
// blocked on it (via pg_stat_activity, not a sleep), then the first commits.
// They pin down the LockUser protocol that fixes two races where a check and
// its action ran on a stale snapshot.

// waitUntilBlockedOnLock waits until some other session in this database is
// waiting for a lock.
func waitUntilBlockedOnLock(t *testing.T, pool *pgxpool.Pool) {
	t.Helper()
	require.Eventually(t, func() bool {
		var n int
		err := pool.QueryRow(context.Background(),
			`SELECT count(*) FROM pg_stat_activity
			 WHERE datname = current_database() AND wait_event_type = 'Lock'`).Scan(&n)
		return err == nil && n > 0
	}, 10*time.Second, 10*time.Millisecond, "second transaction never blocked on the user lock")
}

func TestLockUserPreventsUnlinkingTheLastTwoProvidersConcurrently(t *testing.T) {
	q, pool := testSetup(t)
	ctx := context.Background()
	user := createTestUser(t, q, "race-unlink@example.com")
	for _, p := range []string{"google", "github"} {
		require.NoError(t, q.LinkProvider(ctx, sqlc.LinkProviderParams{UserID: user.ID, Provider: p, ProviderID: uuid.NewString()}))
	}

	tx1, err := pool.Begin(ctx)
	require.NoError(t, err)
	defer func() { _ = tx1.Rollback(ctx) }()
	q1 := sqlc.New(tx1)
	require.NoError(t, q1.LockUser(ctx, user.ID))
	res1, err := q1.UnlinkProvider(ctx, sqlc.UnlinkProviderParams{UserID: user.ID, Provider: "google"})
	require.NoError(t, err)
	require.EqualValues(t, 1, res1.RowsAffected())

	// The second unlink starts while the first is uncommitted.
	done := make(chan int64, 1)
	errs := make(chan error, 1)
	go func() {
		tx2, err := pool.Begin(ctx)
		if err != nil {
			errs <- err
			return
		}
		defer func() { _ = tx2.Rollback(ctx) }()
		q2 := sqlc.New(tx2)
		if err := q2.LockUser(ctx, user.ID); err != nil {
			errs <- err
			return
		}
		res, err := q2.UnlinkProvider(ctx, sqlc.UnlinkProviderParams{UserID: user.ID, Provider: "github"})
		if err != nil {
			errs <- err
			return
		}
		if err := tx2.Commit(ctx); err != nil {
			errs <- err
			return
		}
		done <- res.RowsAffected()
	}()

	waitUntilBlockedOnLock(t, pool)
	require.NoError(t, tx1.Commit(ctx))

	select {
	case err := <-errs:
		t.Fatal(err)
	case rows := <-done:
		assert.EqualValues(t, 0, rows, "second unlink must see that github is now the last provider")
	case <-time.After(10 * time.Second):
		t.Fatal("second transaction did not finish")
	}

	var left int
	require.NoError(t, pool.QueryRow(ctx, "SELECT count(*) FROM user_providers WHERE user_id = $1", user.ID).Scan(&left))
	assert.Equal(t, 1, left, "the user must keep one provider to sign in with")
}

func TestLockUserMakesTheMonitorLimitHoldUnderConcurrentCreates(t *testing.T) {
	q, pool := testSetup(t)
	ctx := context.Background()
	user := createTestUser(t, q, "race-limit@example.com")
	_, err := pool.Exec(ctx, "UPDATE users SET monitor_limit = 1 WHERE id = $1", user.ID)
	require.NoError(t, err)

	tx1, err := pool.Begin(ctx)
	require.NoError(t, err)
	defer func() { _ = tx1.Rollback(ctx) }()
	q1 := sqlc.New(tx1)
	require.NoError(t, q1.LockUser(ctx, user.ID))
	limit1, err := q1.CheckMonitorLimit(ctx, user.ID)
	require.NoError(t, err)
	require.EqualValues(t, 0, limit1.MonitorCount)
	_, err = q1.CreateMonitor(ctx, sqlc.CreateMonitorParams{UserID: user.ID, Name: "first", IntervalSec: 60, GracePeriod: 3})
	require.NoError(t, err)

	counts := make(chan int32, 1)
	errs := make(chan error, 1)
	go func() {
		tx2, err := pool.Begin(ctx)
		if err != nil {
			errs <- err
			return
		}
		defer func() { _ = tx2.Rollback(ctx) }()
		q2 := sqlc.New(tx2)
		if err := q2.LockUser(ctx, user.ID); err != nil {
			errs <- err
			return
		}
		limit2, err := q2.CheckMonitorLimit(ctx, user.ID)
		if err != nil {
			errs <- err
			return
		}
		counts <- limit2.MonitorCount
	}()

	waitUntilBlockedOnLock(t, pool)
	require.NoError(t, tx1.Commit(ctx))

	select {
	case err := <-errs:
		t.Fatal(err)
	case count := <-counts:
		assert.EqualValues(t, 1, count, "the second create must count the monitor the first one committed, so the limit of 1 is hit")
	case <-time.After(10 * time.Second):
		t.Fatal("second transaction did not finish")
	}
}
