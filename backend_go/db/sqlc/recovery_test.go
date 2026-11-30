package sqlc_test

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"watchemgo/db/sqlc"
	"watchemgo/recovery"
)

// A heartbeat keeps its runtime gate lock until commit. Healthy renewal must
// still finish, even while that heartbeat's transaction remains open.
func TestHealthyCheckpointDoesNotWaitForHeartbeat(t *testing.T) {
	q, pool := testDB(t)
	ctx := context.Background()
	manager, err := recovery.Start(ctx, pool)
	require.NoError(t, err)
	t.Cleanup(manager.Close)
	user := createTestUser(t, q, "renewal@example.com")
	monitor := createTestMonitor(t, q, user.ID, "renewal")
	var before time.Time
	require.NoError(t, pool.QueryRow(ctx, "SELECT last_seen_at FROM monitoring_runtime").Scan(&before))

	tx, err := pool.Begin(ctx)
	require.NoError(t, err)
	defer func() { _ = tx.Rollback(context.Background()) }()
	_, err = q.WithTx(tx).RecordHeartbeat(ctx, sqlc.RecordHeartbeatParams{ApiKey: monitor.ApiKey, HeartbeatAt: time.Now()})
	require.NoError(t, err)

	checkpointCtx, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	require.NoError(t, manager.Checkpoint(checkpointCtx), "healthy renewal must not wait for an uncommitted heartbeat")
	var after time.Time
	require.NoError(t, pool.QueryRow(ctx, "SELECT last_seen_at FROM monitoring_runtime").Scan(&after))
	require.True(t, after.After(before), "checkpoint must advance while the heartbeat is still open")
	var gaps int
	require.NoError(t, pool.QueryRow(ctx, "SELECT count(*) FROM monitoring_gaps").Scan(&gaps))
	require.Zero(t, gaps, "healthy renewal must not manufacture a coverage gap")
	require.NoError(t, tx.Commit(ctx))
}

// Heartbeats take no readiness gate: an open heartbeat holds only its own monitor
// row, never the runtime row every other request shares.
func TestHeartbeatTakesNoRuntimeRowLock(t *testing.T) {
	q, pool := testDB(t)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	manager, err := recovery.Start(ctx, pool)
	require.NoError(t, err)
	t.Cleanup(manager.Close)
	user := createTestUser(t, q, "no-gate@example.com")
	monitor := createTestMonitor(t, q, user.ID, "no gate")

	heartbeat, err := pool.Begin(ctx)
	require.NoError(t, err)
	defer func() { _ = heartbeat.Rollback(context.Background()) }()
	_, err = q.WithTx(heartbeat).RecordHeartbeat(ctx, sqlc.RecordHeartbeatParams{ApiKey: monitor.ApiKey, HeartbeatAt: time.Now()})
	require.NoError(t, err)

	other, err := pool.Begin(ctx)
	require.NoError(t, err)
	defer func() { _ = other.Rollback(context.Background()) }()
	_, err = other.Exec(ctx, "SELECT singleton FROM monitoring_runtime FOR UPDATE NOWAIT")
	require.NoError(t, err, "an open heartbeat must not lock the runtime row")
	require.NoError(t, other.Rollback(ctx))
	require.NoError(t, heartbeat.Commit(ctx))
}

// An unchanged row can remain locked until its lease expires. Testing only
// freshness before waiting would silently renew across an unobserved gap.
func TestCheckpointRechecksLeaseAfterLockWait(t *testing.T) {
	_, pool := testDB(t)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	manager, err := recovery.Start(ctx, pool)
	require.NoError(t, err)
	t.Cleanup(manager.Close)
	var gapStart time.Time
	var ownerPID int32
	require.NoError(t, pool.QueryRow(ctx, `UPDATE monitoring_runtime
        SET last_seen_at=clock_timestamp()-interval '14 seconds'
        RETURNING last_seen_at, owner_pid`).Scan(&gapStart, &ownerPID))
	holder, err := pool.Begin(ctx)
	require.NoError(t, err)
	defer func() { _ = holder.Rollback(context.Background()) }()
	_, err = holder.Exec(ctx, "SELECT singleton FROM monitoring_runtime FOR NO KEY UPDATE")
	require.NoError(t, err)
	done := make(chan error, 1)
	go func() {
		defer close(done)
		done <- manager.Checkpoint(ctx)
	}()
	t.Cleanup(func() {
		cancel()
		for range done {
		}
	})
	require.Eventually(t, func() bool {
		var blocked bool
		return pool.QueryRow(ctx, "SELECT $1::int = ANY(pg_blocking_pids($2))", holder.Conn().PgConn().PID(), ownerPID).Scan(&blocked) == nil && blocked
	}, time.Second, 10*time.Millisecond)
	// Age the fixture beforehand, then wait only for the final second of its
	// actual lease. The lock holder does not update the row when releasing it.
	require.Eventually(t, func() bool {
		var expired bool
		return pool.QueryRow(ctx, "SELECT last_seen_at < clock_timestamp()-interval '15 seconds' FROM monitoring_runtime").Scan(&expired) == nil && expired
	}, 2*time.Second, 10*time.Millisecond)
	require.NoError(t, holder.Commit(ctx))
	require.NoError(t, <-done)
	var recordedStart time.Time
	require.NoError(t, pool.QueryRow(ctx, "SELECT started_at FROM monitoring_gaps").Scan(&recordedStart), "a lease expired while waiting must take the recovery path")
	require.Equal(t, gapStart, recordedStart)
}

func TestCheckpointReconcilesInvalidRuntime(t *testing.T) {
	for _, condition := range []string{"ready=false", "owner_pid=-1"} {
		t.Run(condition, func(t *testing.T) {
			q, pool := testDB(t)
			ctx := context.Background()
			manager, err := recovery.Start(ctx, pool)
			require.NoError(t, err)
			t.Cleanup(manager.Close)
			user := createTestUser(t, q, "invalid-runtime@example.com")
			monitor := createTestMonitor(t, q, user.ID, "invalid runtime")
			at := time.Now().UTC().Truncate(time.Microsecond)
			_, err = q.RecordHeartbeat(ctx, sqlc.RecordHeartbeatParams{ApiKey: monitor.ApiKey, HeartbeatAt: at})
			require.NoError(t, err)
			_, err = pool.Exec(ctx, "UPDATE monitoring_runtime SET "+condition)
			require.NoError(t, err)
			require.NoError(t, manager.Checkpoint(ctx))
			got, err := q.GetMonitorByID(ctx, monitor.ID)
			require.NoError(t, err)
			require.True(t, got.MonitoringGapEndedAt.Valid, "invalid runtime must reconcile, not just renew")
			require.Equal(t, at, got.LastPingAt.Time.UTC())
			var ready bool
			require.NoError(t, pool.QueryRow(ctx, "SELECT monitoring_is_ready()").Scan(&ready))
			require.True(t, ready)
		})
	}
}

// Recovery locks every monitor row before choosing the gap end, so a heartbeat on
// any monitor, active or not, waits for reconciliation instead of slipping into it.
// Recovery locks rows in id order; blocking it on the highest id means every other
// monitor is already locked when the heartbeat arrives.
func TestExpiredCheckpointStillExcludesHeartbeats(t *testing.T) {
	for _, status := range []string{"active", "down"} {
		t.Run(status, func(t *testing.T) {
			q, pool := testDB(t)
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			manager, err := recovery.Start(ctx, pool)
			require.NoError(t, err)
			t.Cleanup(manager.Close)
			user := createTestUser(t, q, "recovery-barrier@example.com")
			a := createTestMonitor(t, q, user.ID, "a")
			b := createTestMonitor(t, q, user.ID, "b")
			held, pinged := a, b
			if a.ID.String() < b.ID.String() {
				held, pinged = b, a
			}
			// Use the database clock and place evidence clearly before the gap; the
			// Go host and the Docker VM need not have identical subsecond clocks.
			var at time.Time
			require.NoError(t, pool.QueryRow(ctx, "SELECT clock_timestamp()-interval '1 minute'").Scan(&at))
			at = at.UTC()
			for _, monitor := range []sqlc.Monitor{held, pinged} {
				_, err = q.RecordHeartbeat(ctx, sqlc.RecordHeartbeatParams{ApiKey: monitor.ApiKey, HeartbeatAt: at})
				require.NoError(t, err)
			}
			_, err = pool.Exec(ctx, "UPDATE monitors SET status=$2 WHERE id=$1", pinged.ID, status)
			require.NoError(t, err)
			_, err = pool.Exec(ctx, "UPDATE monitoring_runtime SET last_seen_at=clock_timestamp()-interval '30 seconds'")
			require.NoError(t, err)
			var ownerPID int32
			require.NoError(t, pool.QueryRow(ctx, "SELECT owner_pid FROM monitoring_runtime").Scan(&ownerPID))

			holder, err := pool.Begin(ctx)
			require.NoError(t, err)
			defer func() { _ = holder.Rollback(context.Background()) }()
			_, err = holder.Exec(ctx, "SELECT id FROM monitors WHERE id=$1 FOR UPDATE", held.ID)
			require.NoError(t, err)
			holderPID := holder.Conn().PgConn().PID()
			checkpointDone := make(chan error, 1)
			go func() {
				defer close(checkpointDone)
				checkpointDone <- manager.Checkpoint(ctx)
			}()
			t.Cleanup(func() {
				cancel()
				for range checkpointDone {
				}
			})
			require.Eventually(t, func() bool {
				var blocked bool
				return pool.QueryRow(ctx, "SELECT $1::int = ANY(pg_blocking_pids($2))", holderPID, ownerPID).Scan(&blocked) == nil && blocked
			}, time.Second, 10*time.Millisecond, "recovery must reach the last monitor row")

			pingConn, err := pool.Acquire(ctx)
			require.NoError(t, err)
			pingPID := pingConn.Conn().PgConn().PID()
			pingDone := make(chan error, 1)
			go func() {
				defer close(pingDone)
				defer pingConn.Release()
				_, err := sqlc.New(pingConn).RecordHeartbeat(ctx, sqlc.RecordHeartbeatParams{ApiKey: pinged.ApiKey, HeartbeatAt: at})
				pingDone <- err
			}()
			t.Cleanup(func() {
				cancel()
				for range pingDone {
				}
			})
			require.Eventually(t, func() bool {
				var blocked bool
				return pool.QueryRow(ctx, "SELECT $1::int = ANY(pg_blocking_pids($2))", ownerPID, pingPID).Scan(&blocked) == nil && blocked
			}, time.Second, 10*time.Millisecond, "a %s monitor's heartbeat must wait for recovery", status)

			require.NoError(t, holder.Commit(ctx))
			require.NoError(t, <-checkpointDone)
			require.NoError(t, <-pingDone)
			got, err := q.GetMonitorByID(ctx, held.ID)
			require.NoError(t, err)
			require.Equal(t, at, got.LastPingAt.Time.UTC(), "recovery must preserve real evidence")
			require.True(t, got.MonitoringGapEndedAt.Valid, "an active monitor must carry the gap")
			got, err = q.GetMonitorByID(ctx, pinged.ID)
			require.NoError(t, err)
			require.Equal(t, at, got.LastPingAt.Time.UTC(), "recovery must preserve real evidence")
			// An active monitor's pre-recovery ping must not clear the gap. A down
			// monitor was outside the gap, so it carries none either way.
			require.Equal(t, status == "active", got.MonitoringGapEndedAt.Valid)
			stale, err := q.FindMarkStaleAndEnqueueAlerts(ctx, 100)
			require.NoError(t, err)
			require.Empty(t, stale, "recovery must preserve the observation window")
		})
	}
}

func TestMonitorPageOutageNoticeSurvivesFreshPingsAndExpires(t *testing.T) {
	q, pool := testSetup(t)
	ctx := context.Background()
	user := createTestUser(t, q, "outage-notice@example.com")
	m := createTestMonitor(t, q, user.ID, "public monitor")
	_, err := q.SetPublicAccess(ctx, sqlc.SetPublicAccessParams{ID: m.ID, UserID: user.ID, IsPublic: true})
	require.NoError(t, err)
	read := func() sqlc.GetMonitorPageRow {
		t.Helper()
		page, err := q.GetMonitorPage(ctx, sqlc.GetMonitorPageParams{ID: m.ID})
		require.NoError(t, err)
		return page
	}
	require.False(t, read().OutageEndedAt.Valid, "no outage must still return the monitor")
	end := time.Now().UTC().Truncate(time.Microsecond).Add(-time.Minute)
	start := end.Add(-30 * time.Minute)
	_, err = pool.Exec(ctx, "INSERT INTO monitoring_gaps (started_at, ended_at) VALUES ($1, $2), ($3, $4)", start.Add(-time.Hour), end.Add(-time.Hour), start, end)
	require.NoError(t, err)
	for _, status := range []string{"active", "down", "paused", "pending"} {
		_, err = pool.Exec(ctx, "UPDATE monitors SET status=$2 WHERE id=$1", m.ID, status)
		require.NoError(t, err)
		page := read()
		require.Equal(t, status, page.Status)
		require.False(t, page.MonitoringGapStartedAt.Valid)
		require.True(t, page.OutageStartedAt.Valid)
		require.Equal(t, start, page.OutageStartedAt.Time.UTC())
		require.Equal(t, end, page.OutageEndedAt.Time.UTC())
	}
	_, err = pool.Exec(ctx, "UPDATE monitors SET monitoring_gap_started_at=$2, monitoring_gap_ended_at=$3 WHERE id=$1", m.ID, start, end)
	require.NoError(t, err)
	_, err = q.RecordHeartbeat(ctx, sqlc.RecordHeartbeatParams{ApiKey: m.ApiKey, HeartbeatAt: time.Now()})
	require.NoError(t, err)
	page := read()
	require.Equal(t, "active", page.Status)
	require.False(t, page.MonitoringGapEndedAt.Valid, "fresh ping clears monitor recovery state")
	require.True(t, page.OutageEndedAt.Valid, "fresh ping must not clear the platform PSA")
	_, err = pool.Exec(ctx, "UPDATE monitoring_gaps SET started_at=now()-interval '25 hours', ended_at=now()-interval '24 hours'")
	require.NoError(t, err)
	page = read()
	require.Equal(t, m.ID, page.ID)
	require.False(t, page.OutageStartedAt.Valid)
	require.False(t, page.OutageEndedAt.Valid)
}

// Removing the startup barrier would turn a missed heartbeat into a false down.
func TestRecoveryGateBlocksBeforeAPI(t *testing.T) {
	q, pool := testSetup(t)
	ctx := context.Background()
	user := createTestUser(t, q, "gap@example.com")
	m := createTestMonitor(t, q, user.ID, "missed during outage")
	_, err := q.RecordHeartbeat(ctx, sqlc.RecordHeartbeatParams{ApiKey: m.ApiKey, HeartbeatAt: time.Now().Add(-time.Hour)})
	require.NoError(t, err)
	_, err = pool.Exec(ctx, "UPDATE monitoring_runtime SET ready = false")
	require.NoError(t, err)
	stale, err := q.FindMarkStaleAndEnqueueAlerts(ctx, 100)
	require.NoError(t, err)
	require.Empty(t, stale, "workers must wait for API recovery")
	_, err = q.EnqueueAlert(ctx, sqlc.EnqueueAlertParams{MonitorID: m.ID, AlertType: "down"})
	require.NoError(t, err)
	alerts, err := q.DequeueAlerts(ctx, 100)
	require.NoError(t, err)
	require.Empty(t, alerts, "queued notifications must wait too")
}

// A delayed concurrent request must never rewind a newer heartbeat deadline.
func TestHeartbeatNeverRewinds(t *testing.T) {
	q, _ := testSetup(t)
	ctx := context.Background()
	user := createTestUser(t, q, "ordering@example.com")
	m := createTestMonitor(t, q, user.ID, "ordered")
	newest := time.Now().UTC().Truncate(time.Microsecond)
	_, err := q.RecordHeartbeat(ctx, sqlc.RecordHeartbeatParams{ApiKey: m.ApiKey, HeartbeatAt: newest})
	require.NoError(t, err)
	_, err = q.RecordHeartbeat(ctx, sqlc.RecordHeartbeatParams{ApiKey: m.ApiKey, HeartbeatAt: newest.Add(-time.Minute)})
	require.NoError(t, err)
	got, err := q.GetMonitorByID(ctx, m.ID)
	require.NoError(t, err)
	require.True(t, newest.Equal(got.LastPingAt.Time), "old ping rewound last_ping_at")
	require.True(t, newest.Add(240*time.Second).Equal(got.TriggerAt.Time), "old ping rewound deadline")
}

// Recovery changes coverage, not the monitor's last confirmed evidence.
func TestRecoveryPreservesEvidenceAndResumesOnFreshPing(t *testing.T) {
	q, pool := testDB(t)
	ctx := context.Background()
	first, err := recovery.Start(ctx, pool)
	require.NoError(t, err)
	t.Cleanup(first.Close)
	user := createTestUser(t, q, "matrix@example.com")
	now := time.Now().UTC().Truncate(time.Microsecond)
	gapStart := now.Add(-30 * time.Minute)
	cases := []struct {
		name, status string
		deadline     time.Time
		gap          bool
	}{
		{"expired in gap", "active", now.Add(-10 * time.Minute), true},
		{"six hours", "active", now.Add(3 * time.Hour), true},
		{"confirmed down", "down", now.Add(-time.Hour), false},
		{"overdue before gap", "active", now.Add(-time.Hour), false},
		{"paused", "paused", now.Add(-time.Hour), false},
		{"never pinged", "pending", time.Time{}, false},
	}
	ids := make([]sqlc.Monitor, len(cases))
	for i, tc := range cases {
		ids[i] = createTestMonitor(t, q, user.ID, tc.name)
		if tc.status != "pending" {
			_, err = pool.Exec(ctx, `UPDATE monitors SET status=$2,last_ping_at=$3,trigger_at=$4 WHERE id=$1`, ids[i].ID, tc.status, now.Add(-3*time.Hour), tc.deadline)
			require.NoError(t, err)
		}
	}
	_, err = pool.Exec(ctx, "UPDATE monitoring_runtime SET last_seen_at=$1", gapStart)
	require.NoError(t, err)
	first.Close()
	stale, err := q.FindMarkStaleAndEnqueueAlerts(ctx, 100)
	require.NoError(t, err)
	require.Empty(t, stale)
	second, err := recovery.Start(ctx, pool)
	require.NoError(t, err)
	t.Cleanup(second.Close)
	defer second.Close()
	for i, tc := range cases {
		got, err := q.GetMonitorByID(ctx, ids[i].ID)
		require.NoError(t, err)
		require.Equal(t, tc.status, got.Status, tc.name)
		require.Equal(t, tc.gap, got.MonitoringGapStartedAt.Valid, tc.name)
		if tc.status != "pending" {
			require.True(t, now.Add(-3*time.Hour).Equal(got.LastPingAt.Time), tc.name)
			require.True(t, tc.deadline.Equal(got.TriggerAt.Time), tc.name)
		}
	}
	stale, err = q.FindMarkStaleAndEnqueueAlerts(ctx, 100)
	require.NoError(t, err)
	require.Len(t, stale, 1)
	require.Equal(t, ids[3].ID, stale[0].ID)
	for range 3 {
		require.NoError(t, second.Checkpoint(ctx))
	}
	var count int
	require.NoError(t, pool.QueryRow(ctx, "SELECT count(*) FROM monitoring_gaps").Scan(&count))
	require.Equal(t, 1, count)
	require.NoError(t, pool.QueryRow(ctx, "SELECT count(*) FROM alert_queue WHERE alert_type='monitoring_gap'").Scan(&count))
	require.Equal(t, 2, count)
	// A delayed in-flight request from before the gap end cannot clear it.
	_, err = q.RecordHeartbeat(ctx, sqlc.RecordHeartbeatParams{ApiKey: ids[0].ApiKey, HeartbeatAt: gapStart})
	require.NoError(t, err)
	got, err := q.GetMonitorByID(ctx, ids[0].ID)
	require.NoError(t, err)
	require.True(t, got.MonitoringGapStartedAt.Valid)
	fresh := time.Now().UTC().Truncate(time.Microsecond)
	_, err = q.RecordHeartbeat(ctx, sqlc.RecordHeartbeatParams{ApiKey: ids[0].ApiKey, HeartbeatAt: fresh})
	require.NoError(t, err)
	got, err = q.GetMonitorByID(ctx, ids[0].ID)
	require.NoError(t, err)
	require.False(t, got.MonitoringGapStartedAt.Valid)
	require.Equal(t, "active", got.Status)
	require.NoError(t, pool.QueryRow(ctx, "SELECT count(*) FROM alert_queue WHERE alert_type='recovery'").Scan(&count))
	require.Zero(t, count)
	require.NoError(t, pool.QueryRow(ctx, "SELECT count(*) FROM monitor_events WHERE monitor_id=$1 AND event_type='monitoring_resumed'", got.ID).Scan(&count))
	require.Equal(t, 1, count)
}

func TestRecoveryConcurrentElection(t *testing.T) {
	_, pool := testDB(t)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	type result struct {
		manager *recovery.Manager
		err     error
	}
	results := make(chan result, 2)
	start := make(chan struct{})
	for range 2 {
		go func() {
			<-start
			manager, err := recovery.Start(ctx, pool)
			results <- result{manager, err}
		}()
	}
	close(start)
	for range 2 {
		r := <-results
		if r.manager != nil {
			t.Cleanup(r.manager.Close)
		}
		require.NoError(t, r.err)
	}
	var owners, gaps int
	require.NoError(t, pool.QueryRow(ctx, "SELECT count(*) FROM pg_locks WHERE locktype='advisory' AND classid=0 AND objid=87023145 AND objsubid=1 AND granted").Scan(&owners))
	require.Equal(t, 1, owners)
	require.NoError(t, pool.QueryRow(ctx, "SELECT count(*) FROM monitoring_gaps").Scan(&gaps))
	require.Zero(t, gaps, "concurrent initial startup establishes one baseline")
}

func TestRecoveryFollowerTakeoverAndReconnect(t *testing.T) {
	q, pool := testDB(t)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	leader, err := recovery.Start(ctx, pool)
	require.NoError(t, err)
	t.Cleanup(leader.Close)
	follower, err := recovery.Start(ctx, pool)
	require.NoError(t, err)
	t.Cleanup(follower.Close)
	var originalPID, nextPID int32
	require.NoError(t, pool.QueryRow(ctx, "SELECT owner_pid FROM monitoring_runtime").Scan(&originalPID))
	require.NoError(t, follower.Checkpoint(ctx))
	require.NoError(t, pool.QueryRow(ctx, "SELECT owner_pid FROM monitoring_runtime").Scan(&nextPID))
	require.Equal(t, originalPID, nextPID, "follower must not replace a live leader")
	user := createTestUser(t, q, "follower@example.com")
	monitor := createTestMonitor(t, q, user.ID, "shared readiness")
	_, err = q.RecordHeartbeat(ctx, sqlc.RecordHeartbeatParams{ApiKey: monitor.ApiKey, HeartbeatAt: time.Now()})
	require.NoError(t, err, "shared gate permits heartbeat while follower exists")
	leader.Close()
	require.Eventually(t, func() bool {
		if follower.Checkpoint(ctx) != nil {
			return false
		}
		return pool.QueryRow(ctx, "SELECT owner_pid FROM monitoring_runtime").Scan(&nextPID) == nil && nextPID != originalPID
	}, 3*time.Second, 20*time.Millisecond)
	var gaps int
	require.NoError(t, pool.QueryRow(ctx, "SELECT count(*) FROM monitoring_gaps").Scan(&gaps))
	require.Equal(t, 1, gaps)
	var terminated bool
	require.NoError(t, pool.QueryRow(ctx, "SELECT pg_terminate_backend($1)", nextPID).Scan(&terminated))
	require.True(t, terminated)
	require.Error(t, follower.Checkpoint(ctx), "lost session must be discarded")
	require.Eventually(t, func() bool {
		if follower.Checkpoint(ctx) != nil {
			return false
		}
		var ready bool
		return pool.QueryRow(ctx, "SELECT monitoring_is_ready()").Scan(&ready) == nil && ready
	}, 3*time.Second, 20*time.Millisecond)
	require.NoError(t, pool.QueryRow(ctx, "SELECT count(*) FROM monitoring_gaps").Scan(&gaps))
	require.Equal(t, 2, gaps, "reconnection reconciles exactly once")
	returning, err := recovery.Start(ctx, pool)
	require.NoError(t, err)
	t.Cleanup(returning.Close)
	require.NoError(t, returning.Checkpoint(ctx))
	require.NoError(t, follower.Checkpoint(ctx))
	require.NoError(t, pool.QueryRow(ctx, "SELECT count(*) FROM monitoring_gaps").Scan(&gaps))
	require.Equal(t, 2, gaps, "joining follower must not manufacture a gap")
	var owners int
	require.NoError(t, pool.QueryRow(ctx, "SELECT count(*) FROM pg_locks WHERE locktype='advisory' AND classid=0 AND objid=87023145 AND objsubid=1 AND granted").Scan(&owners))
	require.Equal(t, 1, owners)
}

func TestRecoveryBootIdentityAndOwnership(t *testing.T) {
	q, pool := testDB(t)
	ctx := context.Background()
	m, err := recovery.Start(ctx, pool)
	require.NoError(t, err)
	defer m.Close()
	other, err := recovery.Start(ctx, pool)
	require.NoError(t, err)
	t.Cleanup(other.Close)
	require.NoError(t, other.Checkpoint(ctx), "follower must coexist with leader")
	_, err = pool.Exec(ctx, "UPDATE monitoring_runtime SET database_started_at=database_started_at-interval '1 second'")
	require.NoError(t, err)
	var ready bool
	require.NoError(t, pool.QueryRow(ctx, "SELECT monitoring_is_ready()").Scan(&ready))
	require.False(t, ready)
	jobs, err := q.DequeueAlerts(ctx, 100)
	require.NoError(t, err)
	require.Empty(t, jobs)
	require.NoError(t, m.Checkpoint(ctx))
	require.NoError(t, pool.QueryRow(ctx, "SELECT monitoring_is_ready()").Scan(&ready))
	require.True(t, ready)
	m.Close()
	// PostgreSQL releases the session lock asynchronously after the client closes.
	require.Eventually(t, func() bool {
		var ready bool
		return pool.QueryRow(ctx, "SELECT monitoring_is_ready()").Scan(&ready) == nil && !ready
	}, time.Second, 10*time.Millisecond, "closing the owner must invalidate readiness before its 15-second lease expires")
}

// A second outage widens the unresolved uncertainty span, but each actual
// conservative outage interval remains a separate durable record.
func TestRepeatedRestartsPreserveSeparateGaps(t *testing.T) {
	q, pool := testDB(t)
	ctx := context.Background()
	first, err := recovery.Start(ctx, pool)
	require.NoError(t, err)
	t.Cleanup(first.Close)
	user := createTestUser(t, q, "repeated@example.com")
	monitor := createTestMonitor(t, q, user.ID, "six-hour")
	_, err = pool.Exec(ctx, "UPDATE monitors SET status='active',last_ping_at=now()-interval '3 hours',trigger_at=now()+interval '3 hours',interval_sec=21600,grace_period=0 WHERE id=$1", monitor.ID)
	require.NoError(t, err)
	_, err = pool.Exec(ctx, "UPDATE monitoring_runtime SET last_seen_at=now()-interval '30 minutes'")
	require.NoError(t, err)
	first.Close()
	second, err := recovery.Start(ctx, pool)
	require.NoError(t, err)
	t.Cleanup(second.Close)
	before, err := q.GetMonitorByID(ctx, monitor.ID)
	require.NoError(t, err)
	_, err = pool.Exec(ctx, "UPDATE monitors SET monitoring_gap_started_at=now()-interval '8 hours', monitoring_gap_ended_at=now()-interval '7 hours' WHERE id=$1", monitor.ID)
	require.NoError(t, err)
	second.Close()
	third, err := recovery.Start(ctx, pool)
	require.NoError(t, err)
	defer third.Close()
	after, err := q.GetMonitorByID(ctx, monitor.ID)
	require.NoError(t, err)
	require.True(t, after.MonitoringGapStartedAt.Time.Before(before.MonitoringGapStartedAt.Time))
	require.True(t, after.MonitoringGapEndedAt.Time.After(before.MonitoringGapEndedAt.Time))
	require.Equal(t, before.LastPingAt, after.LastPingAt)
	require.Equal(t, before.TriggerAt, after.TriggerAt)
	stale, err := q.FindMarkStaleAndEnqueueAlerts(ctx, 100)
	require.NoError(t, err)
	require.Empty(t, stale, "another deployment must restart the full observation window")
	var separate bool
	require.NoError(t, pool.QueryRow(ctx, "SELECT (SELECT count(*) FROM monitoring_gaps)=2 AND (SELECT started_at FROM monitoring_gaps ORDER BY id DESC LIMIT 1) > (SELECT ended_at FROM monitoring_gaps ORDER BY id LIMIT 1)").Scan(&separate))
	require.True(t, separate)
}

// Unknown expires after 24 minutes regardless of interval or grace.
// The clock starts at recovery or the original deadline, whichever is later.
func TestRecoveryWindowExpiresIntoOneDownAlert(t *testing.T) {
	for _, tc := range []struct {
		name                string
		interval, grace     int
		deadlineAge, gapAge time.Duration
	}{
		{"short interval", 60, 3, 12 * time.Hour, 24*time.Minute - 10*time.Second},
		{"six-hour interval", 21600, 3, 12 * time.Hour, 24*time.Minute - 10*time.Second},
		{"deadline after recovery", 21600, 0, 24*time.Minute - 10*time.Second, time.Hour},
	} {
		t.Run(tc.name, func(t *testing.T) {
			q, pool := testSetup(t)
			ctx := context.Background()
			user := createTestUser(t, q, "bounded-gap@example.com")
			m := createTestMonitor(t, q, user.ID, tc.name)
			now := time.Now().UTC().Truncate(time.Microsecond)
			lastPing := now.Add(-24 * time.Hour)
			_, err := pool.Exec(ctx, `UPDATE monitors SET status='active', interval_sec=$2, grace_period=$3,
      last_ping_at=$4, trigger_at=$5,
      monitoring_gap_started_at=now()-interval '13 hours',
      monitoring_gap_ended_at=$6 WHERE id=$1`, m.ID, tc.interval, tc.grace, lastPing, now.Add(-tc.deadlineAge), now.Add(-tc.gapAge))
			require.NoError(t, err)
			stale, err := q.FindMarkStaleAndEnqueueAlerts(ctx, 100)
			require.NoError(t, err)
			require.Empty(t, stale, "unknown must get the full 24 minutes")
			_, err = pool.Exec(ctx, `UPDATE monitors SET trigger_at=trigger_at-interval '11 seconds',
      monitoring_gap_ended_at=monitoring_gap_ended_at-interval '11 seconds' WHERE id=$1`, m.ID)
			require.NoError(t, err)
			stale, err = q.FindMarkStaleAndEnqueueAlerts(ctx, 100)
			require.NoError(t, err)
			require.Len(t, stale, 1, "24 minutes unknown without a fresh ping must become down")
			got, err := q.GetMonitorByID(ctx, m.ID)
			require.NoError(t, err)
			require.Equal(t, "down", got.Status)
			require.True(t, lastPing.Equal(got.LastPingAt.Time), "recovery timeout must not manufacture a ping")
			stale, err = q.FindMarkStaleAndEnqueueAlerts(ctx, 100)
			require.NoError(t, err)
			require.Empty(t, stale)
			var alerts int
			require.NoError(t, pool.QueryRow(ctx, "SELECT count(*) FROM alert_queue WHERE monitor_id=$1 AND alert_type='down'", m.ID).Scan(&alerts))
			require.Equal(t, 1, alerts)
			// An old request received before recovery cannot undo the new down state.
			_, err = q.RecordHeartbeat(ctx, sqlc.RecordHeartbeatParams{ApiKey: m.ApiKey, HeartbeatAt: got.MonitoringGapEndedAt.Time.Add(-time.Second)})
			require.NoError(t, err)
			got, err = q.GetMonitorByID(ctx, m.ID)
			require.NoError(t, err)
			require.Equal(t, "down", got.Status)
			var recoveryEvents int
			require.NoError(t, pool.QueryRow(ctx, "SELECT count(*) FROM monitor_events WHERE monitor_id=$1 AND event_type='recovery'", m.ID).Scan(&recoveryEvents))
			require.Zero(t, recoveryEvents, "an ignored pre-gap ping must not record a recovery")
			// A real new ping resolves both the uncertainty and confirmed down state.
			_, err = q.RecordHeartbeat(ctx, sqlc.RecordHeartbeatParams{ApiKey: m.ApiKey, HeartbeatAt: time.Now()})
			require.NoError(t, err)
			got, err = q.GetMonitorByID(ctx, m.ID)
			require.NoError(t, err)
			require.Equal(t, "active", got.Status)
			require.False(t, got.MonitoringGapStartedAt.Valid)
			require.NoError(t, pool.QueryRow(ctx, "SELECT count(*) FROM alert_queue WHERE monitor_id=$1 AND alert_type='recovery'", m.ID).Scan(&alerts))
			require.Equal(t, 1, alerts)
		})
	}
}

// An event insertion failure must roll back both heartbeat evidence and alerts.
func TestHeartbeatTransitionEventIsAtomic(t *testing.T) {
	for _, previous := range []string{"pending", "down"} {
		t.Run(previous, func(t *testing.T) {
			q, pool := testSetup(t)
			ctx := context.Background()
			user := createTestUser(t, q, "atomic-event@example.com")
			monitor := createTestMonitor(t, q, user.ID, "atomic-event")
			_, err := pool.Exec(ctx, "UPDATE monitors SET status=$2 WHERE id=$1", monitor.ID, previous)
			require.NoError(t, err)
			before, err := q.GetMonitorByID(ctx, monitor.ID)
			require.NoError(t, err)
			_, err = pool.Exec(ctx, `CREATE FUNCTION reject_transition_event_for_test() RETURNS trigger AS $$
			BEGIN
				IF NEW.event_type IN ('first_ping', 'recovery') THEN
					RAISE EXCEPTION 'simulated event insert failure';
				END IF;
				RETURN NEW;
			END;
			$$ LANGUAGE plpgsql;
			CREATE TRIGGER reject_transition_event_for_test BEFORE INSERT ON monitor_events
			FOR EACH ROW EXECUTE FUNCTION reject_transition_event_for_test();`)
			require.NoError(t, err)
			t.Cleanup(func() {
				_, _ = pool.Exec(context.Background(), "DROP TRIGGER IF EXISTS reject_transition_event_for_test ON monitor_events; DROP FUNCTION IF EXISTS reject_transition_event_for_test()")
			})
			at := time.Now().UTC().Truncate(time.Microsecond)
			params := sqlc.RecordHeartbeatParams{ApiKey: monitor.ApiKey, HeartbeatAt: at}
			_, err = q.RecordHeartbeat(ctx, params)
			require.ErrorContains(t, err, "simulated event insert failure")
			after, err := q.GetMonitorByID(ctx, monitor.ID)
			require.NoError(t, err)
			require.Equal(t, before, after, "failed event insert must preserve all monitor evidence")
			var count int
			require.NoError(t, pool.QueryRow(ctx, "SELECT count(*) FROM alert_queue WHERE monitor_id=$1", monitor.ID).Scan(&count))
			require.Zero(t, count)
			require.NoError(t, pool.QueryRow(ctx, "SELECT count(*) FROM monitor_events WHERE monitor_id=$1", monitor.ID).Scan(&count))
			require.Zero(t, count)
			_, err = pool.Exec(ctx, "DROP TRIGGER reject_transition_event_for_test ON monitor_events")
			require.NoError(t, err)
			_, err = q.RecordHeartbeat(ctx, params)
			require.NoError(t, err)
			_, err = q.RecordHeartbeat(ctx, params)
			require.NoError(t, err, "retrying a committed heartbeat must not duplicate its transition")
			var event string
			var occurredAt time.Time
			require.NoError(t, pool.QueryRow(ctx, "SELECT event_type, occurred_at FROM monitor_events WHERE monitor_id=$1", monitor.ID).Scan(&event, &occurredAt))
			if previous == "pending" {
				require.Equal(t, "first_ping", event)
			} else {
				require.Equal(t, "recovery", event)
			}
			require.True(t, at.Equal(occurredAt))
			require.NoError(t, pool.QueryRow(ctx, "SELECT count(*) FROM monitor_events WHERE monitor_id=$1", monitor.ID).Scan(&count))
			require.Equal(t, 1, count)
		})
	}
}
