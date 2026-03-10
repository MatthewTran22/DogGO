package handlers

import (
	"context"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"watchemgo/db/sqlc"
)

// --- helpers ---

func ts(t time.Time) pgtype.Timestamptz {
	return pgtype.Timestamptz{Time: t, Valid: true}
}

func monitorWithPing(id uuid.UUID, intervalSec, gracePeriod int32, lastPing time.Time) sqlc.Monitor {
	return sqlc.Monitor{
		ID:          id,
		ApiKey:      uuid.New(),
		UserID:      uuid.New(),
		Name:        "test-" + id.String()[:8],
		IntervalSec: intervalSec,
		GracePeriod: gracePeriod,
		Status:      "active",
		LastPingAt:  ts(lastPing),
		CreatedAt:   time.Now().UTC(),
	}
}

// --- Timer fires and calls UpdateMonitorStatus ---

func TestTimer_FiresAndMarksDown(t *testing.T) {
	monID := uuid.New()
	pingTime := time.Now().UTC()

	fired := make(chan sqlc.UpdateMonitorStatusParams, 1)
	mgr := newTestMgr(&mockTimerQuerier{
		updateMonitorStatusFn: func(_ context.Context, arg sqlc.UpdateMonitorStatusParams) error {
			fired <- arg
			return nil
		},
	})
	defer mgr.StopAll()

	mgr.ScheduleOrReset(monID, 10*time.Millisecond, ts(pingTime))

	select {
	case arg := <-fired:
		assert.Equal(t, monID, arg.ID)
		assert.Equal(t, "down", arg.Status)
		assert.Equal(t, pingTime, arg.LastPingAt.Time)
		assert.True(t, arg.LastPingAt.Valid)
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for timer to fire")
	}

	// Timer should be removed from the map after firing.
	assert.Equal(t, 0, mgr.Len())
}

// --- ScheduleOrReset prevents old timer from firing ---

func TestScheduleOrReset_ResetsTimer(t *testing.T) {
	monID := uuid.New()
	oldPing := time.Now().Add(-1 * time.Minute).UTC()
	newPing := time.Now().UTC()

	var mu sync.Mutex
	var params []sqlc.UpdateMonitorStatusParams
	fired := make(chan struct{}, 2)
	mgr := newTestMgr(&mockTimerQuerier{
		updateMonitorStatusFn: func(_ context.Context, arg sqlc.UpdateMonitorStatusParams) error {
			mu.Lock()
			params = append(params, arg)
			mu.Unlock()
			fired <- struct{}{}
			return nil
		},
	})
	defer mgr.StopAll()

	// Schedule with short duration, then immediately reset with longer duration.
	mgr.ScheduleOrReset(monID, 5*time.Millisecond, ts(oldPing))
	mgr.ScheduleOrReset(monID, 50*time.Millisecond, ts(newPing))

	// Wait for the new timer to fire.
	select {
	case <-fired:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for timer to fire")
	}

	// Only the new timer's ping time should be used.
	mu.Lock()
	defer mu.Unlock()
	require.Len(t, params, 1)
	assert.Equal(t, newPing, params[0].LastPingAt.Time)
}

// --- Cancel stops timer ---

func TestCancel_StopsTimer(t *testing.T) {
	monID := uuid.New()

	mgr := newTestMgr(&mockTimerQuerier{
		updateMonitorStatusFn: func(_ context.Context, _ sqlc.UpdateMonitorStatusParams) error {
			t.Fatal("should not fire after cancel")
			return nil
		},
	})
	defer mgr.StopAll()

	mgr.ScheduleOrReset(monID, 50*time.Millisecond, ts(time.Now()))
	assert.Equal(t, 1, mgr.Len())

	mgr.Cancel(monID)
	assert.Equal(t, 0, mgr.Len())
	// Cancel stops the timer synchronously; if the callback somehow still
	// fires, the t.Fatal in the mock will catch it. defer StopAll provides
	// extra safety.
}

// --- StopAll cancels all timers and prevents new ones ---

func TestStopAll_CancelsAndPreventsNew(t *testing.T) {
	mgr := newTestMgr(&mockTimerQuerier{
		updateMonitorStatusFn: func(_ context.Context, _ sqlc.UpdateMonitorStatusParams) error {
			t.Fatal("should not fire after StopAll")
			return nil
		},
	})

	mgr.ScheduleOrReset(uuid.New(), 50*time.Millisecond, ts(time.Now()))
	mgr.ScheduleOrReset(uuid.New(), 50*time.Millisecond, ts(time.Now()))
	assert.Equal(t, 2, mgr.Len())

	mgr.StopAll()
	assert.Equal(t, 0, mgr.Len())

	// New timers should be ignored after StopAll.
	mgr.ScheduleOrReset(uuid.New(), 1*time.Millisecond, ts(time.Now()))
	assert.Equal(t, 0, mgr.Len())
	// StopAll sets stopped=true synchronously; any callback that fires
	// checks the flag and returns without calling the mock's t.Fatal.
}

// --- LoadExisting hydrates timers, fires immediately for already-stale ---

func TestLoadExisting_HydratesTimers(t *testing.T) {
	now := time.Now().UTC()

	freshMon := monitorWithPing(uuid.New(), 60, 3, now.Add(-10*time.Second))  // 60*(3+1)=240s window, deadline in ~230s
	staleMon := monitorWithPing(uuid.New(), 10, 2, now.Add(-60*time.Second))  // 10*(2+1)=30s window, deadline was 30s ago

	firedIDs := make(chan uuid.UUID, 2)
	mgr := newTestMgr(&mockTimerQuerier{
		getActiveMonitorsWithPingFn: func(_ context.Context) ([]sqlc.Monitor, error) {
			return []sqlc.Monitor{freshMon, staleMon}, nil
		},
		updateMonitorStatusFn: func(_ context.Context, arg sqlc.UpdateMonitorStatusParams) error {
			firedIDs <- arg.ID
			return nil
		},
	})
	defer mgr.StopAll()

	mgr.LoadExisting(context.Background())

	// The stale monitor should fire immediately (or very quickly).
	select {
	case id := <-firedIDs:
		assert.Equal(t, staleMon.ID, id)
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for stale monitor to fire")
	}

	// Fresh monitor should still have a timer after the stale one fired.
	// onExpiredWithRetry deletes the timer from the map BEFORE calling
	// UpdateMonitorStatus, so by the time firedIDs receives the ID the
	// stale timer is already gone.
	assert.Equal(t, 1, mgr.Len())
}

// --- LoadExisting with DB error is non-fatal ---

func TestLoadExisting_DBError_NonFatal(t *testing.T) {
	mgr := newTestMgr(&mockTimerQuerier{
		getActiveMonitorsWithPingFn: func(_ context.Context) ([]sqlc.Monitor, error) {
			return nil, fmt.Errorf("connection refused")
		},
	})
	defer mgr.StopAll()

	// Should not panic.
	mgr.LoadExisting(context.Background())
	assert.Equal(t, 0, mgr.Len())
}

// --- LoadExisting skips monitors with null LastPingAt (shouldn't be returned by query, but defensive) ---

func TestLoadExisting_SkipsNullPing(t *testing.T) {
	noPingMon := sqlc.Monitor{
		ID:          uuid.New(),
		ApiKey:      uuid.New(),
		UserID:      uuid.New(),
		Name:        "no-ping",
		IntervalSec: 60,
		GracePeriod: 3,
		Status:      "active",
		LastPingAt:  pgtype.Timestamptz{}, // null
		CreatedAt:   time.Now().UTC(),
	}

	mgr := newTestMgr(&mockTimerQuerier{
		getActiveMonitorsWithPingFn: func(_ context.Context) ([]sqlc.Monitor, error) {
			return []sqlc.Monitor{noPingMon}, nil
		},
		updateMonitorStatusFn: func(_ context.Context, _ sqlc.UpdateMonitorStatusParams) error {
			return nil
		},
	})
	defer mgr.StopAll()

	mgr.LoadExisting(context.Background())

	// The monitor with null LastPingAt is skipped by the continue guard,
	// so no timer should be created.
	assert.Equal(t, 0, mgr.Len(), "null-ping monitor should not get a timer")
}

// --- Timer callback handles DB error gracefully with retries ---

func TestTimer_DBError_RetriesUpToMax(t *testing.T) {
	monID := uuid.New()

	var attempts int
	mgr := newTestMgr(&mockTimerQuerier{
		updateMonitorStatusFn: func(_ context.Context, _ sqlc.UpdateMonitorStatusParams) error {
			attempts++
			return fmt.Errorf("db down")
		},
	})
	defer mgr.StopAll()

	// Call synchronously — the mock returns immediately so no goroutine needed.
	mgr.mu.Lock()
	mgr.timers[monID] = time.NewTimer(0) // placeholder so onExpiredWithRetry can delete it
	mgr.mu.Unlock()
	mgr.onExpiredWithRetry(monID, ts(time.Now()), 0)

	// After the first attempt, a retry timer should be scheduled.
	assert.Equal(t, 1, attempts, "expected exactly 1 attempt so far")
	assert.Equal(t, 1, mgr.Len(), "retry timer should be scheduled")
}

func TestTimer_DBError_SucceedsOnRetry(t *testing.T) {
	monID := uuid.New()

	var mu sync.Mutex
	var attempts int
	success := make(chan struct{}, 1)
	mgr := newTestMgr(&mockTimerQuerier{
		updateMonitorStatusFn: func(_ context.Context, arg sqlc.UpdateMonitorStatusParams) error {
			mu.Lock()
			attempts++
			a := attempts
			mu.Unlock()
			if a < 2 {
				return fmt.Errorf("db down")
			}
			success <- struct{}{}
			return nil
		},
	})
	defer mgr.StopAll()

	// Simulate: first attempt fails, scheduleRetry creates a retry timer.
	// Call onExpiredWithRetry directly so we don't wait for retryDelay.
	mgr.mu.Lock()
	mgr.timers[monID] = time.NewTimer(0)
	mgr.mu.Unlock()
	mgr.onExpiredWithRetry(monID, ts(time.Now()), 0)

	// A retry timer should be in the map. Fire it immediately.
	mgr.mu.Lock()
	retryTimer, exists := mgr.timers[monID]
	mgr.mu.Unlock()
	require.True(t, exists, "retry timer should be scheduled")
	retryTimer.Reset(0) // fire immediately

	select {
	case <-success:
		// Second attempt succeeded.
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for retry to succeed")
	}

	mu.Lock()
	assert.Equal(t, 2, attempts)
	mu.Unlock()
}

func TestTimer_Retry_SkippedWhenHeartbeatArrives(t *testing.T) {
	monID := uuid.New()

	var mu sync.Mutex
	var attempts int
	mgr := newTestMgr(&mockTimerQuerier{
		updateMonitorStatusFn: func(_ context.Context, _ sqlc.UpdateMonitorStatusParams) error {
			mu.Lock()
			attempts++
			mu.Unlock()
			return fmt.Errorf("db down")
		},
	})
	defer mgr.StopAll()

	// First attempt fails, wants to schedule retry.
	mgr.mu.Lock()
	mgr.timers[monID] = time.NewTimer(0)
	mgr.mu.Unlock()
	mgr.onExpiredWithRetry(monID, ts(time.Now()), 0)

	// A retry timer is now in the map. Simulate a heartbeat arriving by
	// scheduling a new timer for the same monitor before the retry fires.
	mgr.ScheduleOrReset(monID, 10*time.Minute, ts(time.Now()))

	// The retry should not overwrite the heartbeat's timer.
	// scheduleRetry checks for existing timer and skips.
	assert.Equal(t, 1, mgr.Len())

	// onExpiredWithRetry was called synchronously and ScheduleOrReset
	// replaced the retry timer — only 1 attempt should have been made.
	mu.Lock()
	assert.Equal(t, 1, attempts, "retry should not fire after heartbeat scheduled a new timer")
	mu.Unlock()
}

func TestTimer_DBError_SchedulesRecheckAfterMaxRetries(t *testing.T) {
	monID := uuid.New()

	var mu sync.Mutex
	var attempts int
	mgr := newTestMgr(&mockTimerQuerier{
		updateMonitorStatusFn: func(_ context.Context, _ sqlc.UpdateMonitorStatusParams) error {
			mu.Lock()
			attempts++
			mu.Unlock()
			return fmt.Errorf("db down")
		},
	})
	defer mgr.StopAll()

	// Exhaust all retries synchronously by calling onExpiredWithRetry for
	// each attempt. After maxRetries failures, a re-check timer should be
	// scheduled instead of giving up.
	for attempt := 0; attempt < maxRetries; attempt++ {
		mgr.Cancel(monID) // properly stop any retry timer from the previous iteration
		mgr.mu.Lock()
		mgr.timers[monID] = time.NewTimer(0)
		mgr.mu.Unlock()
		mgr.onExpiredWithRetry(monID, ts(time.Now()), attempt)
	}

	mu.Lock()
	assert.Equal(t, maxRetries, attempts)
	mu.Unlock()
	assert.Equal(t, 1, mgr.Len(), "re-check timer should be scheduled after exhausting retries")
}

func TestTimer_Recheck_SucceedsAfterExhaustion(t *testing.T) {
	monID := uuid.New()

	var mu sync.Mutex
	var attempts int
	success := make(chan struct{}, 1)
	mgr := newTestMgr(&mockTimerQuerier{
		updateMonitorStatusFn: func(_ context.Context, _ sqlc.UpdateMonitorStatusParams) error {
			mu.Lock()
			attempts++
			a := attempts
			mu.Unlock()
			// Fail for the first maxRetries attempts, succeed on re-check.
			if a <= maxRetries {
				return fmt.Errorf("db down")
			}
			success <- struct{}{}
			return nil
		},
	})
	defer mgr.StopAll()

	// Exhaust retries.
	for attempt := 0; attempt < maxRetries; attempt++ {
		mgr.Cancel(monID) // properly stop any retry timer from the previous iteration
		mgr.mu.Lock()
		mgr.timers[monID] = time.NewTimer(0)
		mgr.mu.Unlock()
		mgr.onExpiredWithRetry(monID, ts(time.Now()), attempt)
	}

	// Fire the re-check timer immediately.
	mgr.mu.Lock()
	recheckTimer, exists := mgr.timers[monID]
	mgr.mu.Unlock()
	require.True(t, exists, "re-check timer should exist")
	recheckTimer.Reset(0)

	select {
	case <-success:
		// Re-check succeeded.
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for re-check to succeed")
	}

	mu.Lock()
	assert.Equal(t, maxRetries+1, attempts)
	mu.Unlock()
}

func TestTimer_Recheck_CancelledByHeartbeat(t *testing.T) {
	monID := uuid.New()

	mgr := newTestMgr(&mockTimerQuerier{
		updateMonitorStatusFn: func(_ context.Context, _ sqlc.UpdateMonitorStatusParams) error {
			return fmt.Errorf("db down")
		},
	})
	defer mgr.StopAll()

	// Exhaust retries so a re-check timer is scheduled.
	for attempt := 0; attempt < maxRetries; attempt++ {
		mgr.Cancel(monID) // properly stop any retry timer from the previous iteration
		mgr.mu.Lock()
		mgr.timers[monID] = time.NewTimer(0)
		mgr.mu.Unlock()
		mgr.onExpiredWithRetry(monID, ts(time.Now()), attempt)
	}
	assert.Equal(t, 1, mgr.Len(), "re-check timer should be scheduled")

	// Simulate a heartbeat arriving — ScheduleOrReset replaces the re-check timer.
	mgr.ScheduleOrReset(monID, 10*time.Minute, ts(time.Now()))
	assert.Equal(t, 1, mgr.Len(), "heartbeat timer should replace re-check timer")
}

func TestTimer_DBError_DoesNotPanic(t *testing.T) {
	monID := uuid.New()
	fired := make(chan struct{}, 1)

	mgr := newTestMgr(&mockTimerQuerier{
		updateMonitorStatusFn: func(_ context.Context, _ sqlc.UpdateMonitorStatusParams) error {
			fired <- struct{}{}
			return fmt.Errorf("db down")
		},
	})
	defer mgr.StopAll()

	mgr.ScheduleOrReset(monID, 1*time.Millisecond, ts(time.Now()))

	select {
	case <-fired:
		// Good — error was handled without panic.
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for timer to fire")
	}
}

// --- Concurrent access safety ---

func TestConcurrentAccess(t *testing.T) {
	mgr := newTestMgr(&mockTimerQuerier{
		updateMonitorStatusFn: func(_ context.Context, _ sqlc.UpdateMonitorStatusParams) error {
			return nil
		},
	})
	defer mgr.StopAll()

	var wg sync.WaitGroup
	ids := make([]uuid.UUID, 50)
	for i := range ids {
		ids[i] = uuid.New()
	}

	// Concurrent schedule, cancel, and len operations.
	for i := 0; i < 50; i++ {
		wg.Add(3)
		id := ids[i]
		go func() {
			defer wg.Done()
			mgr.ScheduleOrReset(id, 100*time.Millisecond, ts(time.Now()))
		}()
		go func() {
			defer wg.Done()
			mgr.Cancel(id)
		}()
		go func() {
			defer wg.Done()
			_ = mgr.Len()
		}()
	}

	wg.Wait()
	// No race conditions or panics — that's the assertion (run with -race).
}

// --- onExpired respects stopped flag ---

func TestOnExpired_SkipsDBCallAfterStopAll(t *testing.T) {
	mgr := newTestMgr(&mockTimerQuerier{
		updateMonitorStatusFn: func(_ context.Context, _ sqlc.UpdateMonitorStatusParams) error {
			t.Fatal("should not call UpdateMonitorStatus after StopAll")
			return nil
		},
	})

	// Schedule a timer that fires very quickly.
	mgr.ScheduleOrReset(uuid.New(), 5*time.Millisecond, ts(time.Now()))

	// StopAll before the timer callback can acquire the lock.
	// StopAll calls timer.Stop() and sets stopped=true. Even if the callback
	// goroutine fires, it checks the stopped flag and skips the DB call.
	// The t.Fatal in the mock will catch any violation.
	mgr.StopAll()
}

// --- StopAll blocks until in-flight callbacks complete ---

func TestStopAll_BlocksUntilCallbacksComplete(t *testing.T) {
	unblock := make(chan struct{})
	callbackStarted := make(chan struct{})

	mgr := NewStaleTimerManager(&mockTimerQuerier{
		updateMonitorStatusFn: func(_ context.Context, _ sqlc.UpdateMonitorStatusParams) error {
			callbackStarted <- struct{}{}
			<-unblock // block until test releases
			return nil
		},
	}, nil)

	mgr.ScheduleOrReset(uuid.New(), 0, ts(time.Now()))

	// Wait for the callback to start executing.
	select {
	case <-callbackStarted:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for callback to start")
	}

	// StopAll should block because the callback is still running.
	stopDone := make(chan struct{})
	go func() {
		mgr.StopAll()
		close(stopDone)
	}()

	// Verify StopAll has NOT returned yet.
	select {
	case <-stopDone:
		t.Fatal("StopAll returned before in-flight callback completed")
	case <-time.After(50 * time.Millisecond):
		// Good — StopAll is still blocking.
	}

	// Release the callback.
	close(unblock)

	// Now StopAll should return.
	select {
	case <-stopDone:
		// Good — StopAll returned after callback completed.
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for StopAll to return")
	}
}

// --- Negative duration fires immediately ---

func TestScheduleOrReset_NegativeDuration_FiresImmediately(t *testing.T) {
	monID := uuid.New()
	fired := make(chan struct{}, 1)

	mgr := newTestMgr(&mockTimerQuerier{
		updateMonitorStatusFn: func(_ context.Context, _ sqlc.UpdateMonitorStatusParams) error {
			fired <- struct{}{}
			return nil
		},
	})
	defer mgr.StopAll()

	mgr.ScheduleOrReset(monID, -5*time.Second, ts(time.Now()))

	select {
	case <-fired:
		// Fired immediately as expected.
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for negative-duration timer to fire")
	}
}

// --- Email alert tests ---

func TestTimer_SendsEmailAlert_WhenNotifyEmailTrue(t *testing.T) {
	monID := uuid.New()
	pingTime := time.Now().UTC()
	userEmail := "user@example.com"

	fired := make(chan struct{}, 1)
	alertCalled := make(chan struct {
		name  string
		email string
	}, 1)

	q := &mockTimerQuerier{
		updateMonitorStatusFn: func(_ context.Context, _ sqlc.UpdateMonitorStatusParams) error {
			fired <- struct{}{}
			return nil
		},
		getMonitorByIDFn: func(_ context.Context, id uuid.UUID) (sqlc.Monitor, error) {
			return sqlc.Monitor{
				ID:          id,
				Name:        "prod-server",
				NotifyEmail: true,
			}, nil
		},
		getUserNotificationInfoFn: func(_ context.Context, _ uuid.UUID) (sqlc.GetUserNotificationInfoRow, error) {
			return sqlc.GetUserNotificationInfoRow{
				Email:       userEmail,
				NotifyEmail: true,
			}, nil
		},
	}
	n := newTestNotifier(&mockAlerter{
		sendDownAlertFn: func(_ context.Context, monitorName, toEmail string) error {
			alertCalled <- struct {
				name  string
				email string
			}{monitorName, toEmail}
			return nil
		},
	})
	mgr := NewStaleTimerManager(q, n)
	defer mgr.StopAll()

	mgr.ScheduleOrReset(monID, 10*time.Millisecond, ts(pingTime))

	select {
	case <-fired:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for timer to fire")
	}

	select {
	case got := <-alertCalled:
		assert.Equal(t, "prod-server", got.name)
		assert.Equal(t, userEmail, got.email)
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for alert to be sent")
	}
}

func TestTimer_SkipsAlert_WhenNoChannelsEnabled(t *testing.T) {
	monID := uuid.New()
	pingTime := time.Now().UTC()

	fired := make(chan struct{}, 1)

	q := &mockTimerQuerier{
		updateMonitorStatusFn: func(_ context.Context, _ sqlc.UpdateMonitorStatusParams) error {
			fired <- struct{}{}
			return nil
		},
		getMonitorByIDFn: func(_ context.Context, id uuid.UUID) (sqlc.Monitor, error) {
			return sqlc.Monitor{
				ID:          id,
				Name:        "prod-server",
				NotifyEmail: false,
			}, nil
		},
		getUserNotificationInfoFn: func(_ context.Context, _ uuid.UUID) (sqlc.GetUserNotificationInfoRow, error) {
			return sqlc.GetUserNotificationInfoRow{
				Email:       "user@example.com",
				NotifyEmail: false,
			}, nil
		},
	}
	n := newTestNotifier(&mockAlerter{
		sendDownAlertFn: func(_ context.Context, _, _ string) error {
			t.Fatal("alert should not be called when no channels are enabled")
			return nil
		},
	})
	mgr := NewStaleTimerManager(q, n)
	defer mgr.StopAll()

	mgr.ScheduleOrReset(monID, 10*time.Millisecond, ts(pingTime))

	select {
	case <-fired:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for timer to fire")
	}
}

func TestTimer_AlertError_DoesNotAffectStatusUpdate(t *testing.T) {
	monID := uuid.New()
	pingTime := time.Now().UTC()

	statusUpdated := make(chan struct{}, 1)

	q := &mockTimerQuerier{
		updateMonitorStatusFn: func(_ context.Context, _ sqlc.UpdateMonitorStatusParams) error {
			statusUpdated <- struct{}{}
			return nil
		},
		getMonitorByIDFn: func(_ context.Context, id uuid.UUID) (sqlc.Monitor, error) {
			return sqlc.Monitor{
				ID:          id,
				Name:        "prod-server",
				NotifyEmail: true,
			}, nil
		},
		getUserNotificationInfoFn: func(_ context.Context, _ uuid.UUID) (sqlc.GetUserNotificationInfoRow, error) {
			return sqlc.GetUserNotificationInfoRow{
				Email:       "user@example.com",
				NotifyEmail: true,
			}, nil
		},
	}
	n := newTestNotifier(&mockAlerter{
		sendDownAlertFn: func(_ context.Context, _, _ string) error {
			return fmt.Errorf("SMTP connection refused")
		},
	})
	mgr := NewStaleTimerManager(q, n)
	defer mgr.StopAll()

	mgr.ScheduleOrReset(monID, 10*time.Millisecond, ts(pingTime))

	select {
	case <-statusUpdated:
		// Status update succeeded despite alert failure.
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for status update")
	}
}

func TestTimer_GetMonitorByIDError_DoesNotAffectStatusUpdate(t *testing.T) {
	monID := uuid.New()
	pingTime := time.Now().UTC()

	statusUpdated := make(chan struct{}, 1)

	q := &mockTimerQuerier{
		updateMonitorStatusFn: func(_ context.Context, _ sqlc.UpdateMonitorStatusParams) error {
			statusUpdated <- struct{}{}
			return nil
		},
		getMonitorByIDFn: func(_ context.Context, _ uuid.UUID) (sqlc.Monitor, error) {
			return sqlc.Monitor{}, fmt.Errorf("monitor not found")
		},
	}
	n := newTestNotifier(&mockAlerter{
		sendDownAlertFn: func(_ context.Context, _, _ string) error {
			t.Fatal("alert should not be called when GetMonitorByID fails")
			return nil
		},
	})
	mgr := NewStaleTimerManager(q, n)
	defer mgr.StopAll()

	mgr.ScheduleOrReset(monID, 10*time.Millisecond, ts(pingTime))

	select {
	case <-statusUpdated:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for status update")
	}
}

func TestTimer_NilAlerter_NoPanic(t *testing.T) {
	monID := uuid.New()
	pingTime := time.Now().UTC()

	fired := make(chan struct{}, 1)

	q := &mockTimerQuerier{
		updateMonitorStatusFn: func(_ context.Context, _ sqlc.UpdateMonitorStatusParams) error {
			fired <- struct{}{}
			return nil
		},
	}
	mgr := NewStaleTimerManager(q, nil)
	defer mgr.StopAll()

	mgr.ScheduleOrReset(monID, 10*time.Millisecond, ts(pingTime))

	select {
	case <-fired:
		// Good — nil alerter didn't cause a panic.
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for timer to fire")
	}
}
