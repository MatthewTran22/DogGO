package handlers

import (
	"context"
	"log"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"

	"watchemgo/db/sqlc"
	"watchemgo/metrics"
	"watchemgo/notify"
)

// TimerQuerier defines the database methods used by StaleTimerManager.
type TimerQuerier interface {
	UpdateMonitorStatus(ctx context.Context, arg sqlc.UpdateMonitorStatusParams) error
	GetActiveMonitorsWithPing(ctx context.Context) ([]sqlc.Monitor, error)
	GetMonitorByID(ctx context.Context, id uuid.UUID) (sqlc.Monitor, error)
	GetUserNotificationInfo(ctx context.Context, id uuid.UUID) (sqlc.GetUserNotificationInfoRow, error)
}

// maxRetries is the number of times onExpired will retry a failed
// UpdateMonitorStatus call before falling back to periodic re-checks.
const maxRetries = 3

// retryDelay is the backoff duration between retry attempts.
const retryDelay = 30 * time.Second

// recheckDelay is the interval between periodic re-checks after all
// retries are exhausted. The re-check repeats indefinitely until the
// DB call succeeds or a heartbeat arrives and cancels the timer.
const recheckDelay = 5 * time.Minute

// StaleTimerManager maintains per-monitor timers that fire when a monitor's
// heartbeat window expires (interval_sec * (grace_period + 1) after last_ping_at).
type StaleTimerManager struct {
	mu       sync.Mutex
	wg       sync.WaitGroup
	timers   map[uuid.UUID]*time.Timer
	queries  TimerQuerier
	notifier *notify.NotificationService // nil-safe: if nil, no alerts are sent.
	stopped  bool
}

// monitorDeadline returns the total heartbeat window duration for a monitor:
// interval_sec * (grace_period + 1). The first interval is the normal heartbeat
// window; grace_period is the number of additional missed heartbeats tolerated.
func monitorDeadline(intervalSec, gracePeriod int32) time.Duration {
	return time.Duration(intervalSec) * time.Duration(gracePeriod+1) * time.Second
}

// NewStaleTimerManager creates a new manager. Call LoadExisting to hydrate
// timers from the database on startup, then wire into handlers.
// The notifier is optional — if nil, no alerts are sent on monitor down.
func NewStaleTimerManager(q TimerQuerier, notifier *notify.NotificationService) *StaleTimerManager {
	return &StaleTimerManager{
		timers:   make(map[uuid.UUID]*time.Timer),
		queries:  q,
		notifier: notifier,
	}
}

// ScheduleOrReset stops any existing timer for monitorID and creates a new
// one that fires after duration. The closure captures lastPingAt for the
// TOCTOU guard in UpdateMonitorStatus. No-ops if the manager has been stopped.
func (m *StaleTimerManager) ScheduleOrReset(monitorID uuid.UUID, duration time.Duration, lastPingAt pgtype.Timestamptz) {
	m.mu.Lock()
	defer m.mu.Unlock()

	if m.stopped {
		return
	}

	if t, ok := m.timers[monitorID]; ok {
		if t.Stop() {
			m.wg.Done()
		}
	}

	if duration < 0 {
		duration = 0
	}

	m.wg.Add(1)
	m.timers[monitorID] = time.AfterFunc(duration, func() {
		defer m.wg.Done()
		m.onExpired(monitorID, lastPingAt)
	})
	metrics.ActiveTimers.Set(float64(len(m.timers)))
}

// onExpired is the timer callback. It removes the timer from the map and marks
// the monitor as "down" using a detached context with a 10s timeout.
// On transient DB failure it retries up to maxRetries times with retryDelay.
func (m *StaleTimerManager) onExpired(monitorID uuid.UUID, lastPingAt pgtype.Timestamptz) {
	m.onExpiredWithRetry(monitorID, lastPingAt, 0)
}

func (m *StaleTimerManager) onExpiredWithRetry(monitorID uuid.UUID, lastPingAt pgtype.Timestamptz, attempt int) {
	m.mu.Lock()
	delete(m.timers, monitorID)
	metrics.ActiveTimers.Set(float64(len(m.timers)))
	if m.stopped {
		m.mu.Unlock()
		return
	}
	m.mu.Unlock()

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	if err := m.queries.UpdateMonitorStatus(ctx, sqlc.UpdateMonitorStatusParams{
		ID:         monitorID,
		Status:     "down",
		LastPingAt: lastPingAt,
	}); err != nil {
		log.Printf("timer: failed to mark monitor %s as down (attempt %d/%d): %v", monitorID, attempt+1, maxRetries, err)
		metrics.TimerRetries.Inc()
		if attempt+1 < maxRetries {
			m.scheduleRetry(monitorID, lastPingAt, attempt+1, retryDelay)
		} else {
			log.Printf("timer: monitor %s exhausted retries, scheduling re-check in %s", monitorID, recheckDelay)
			m.scheduleRetry(monitorID, lastPingAt, 0, recheckDelay)
		}
	} else {
		log.Printf("timer: monitor %s marked as down", monitorID)
		metrics.TimersFired.Inc()
		m.sendAlert(monitorID)
	}
}

// sendAlert looks up the monitor and its owner's notification info, then
// dispatches a down alert to all enabled channels. Uses its own detached
// context so the DB lookups and alert sends are not constrained by the
// UpdateMonitorStatus timeout budget.
// Errors are logged but not retried — delivery is best-effort.
func (m *StaleTimerManager) sendAlert(monitorID uuid.UUID) {
	if m.notifier == nil {
		return
	}

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	mon, err := m.queries.GetMonitorByID(ctx, monitorID)
	if err != nil {
		log.Printf("timer: alert: failed to get monitor %s: %v", monitorID, err)
		return
	}

	info, err := m.queries.GetUserNotificationInfo(ctx, monitorID)
	if err != nil {
		log.Printf("timer: alert: failed to get notification info for monitor %s: %v", monitorID, err)
		return
	}

	m.notifier.SendDownAlert(ctx, notify.NewAlertContext(mon.Name, info))
}

// scheduleRetry re-inserts a timer that fires after delay for a failed
// onExpired call. Used both for fast retries (retryDelay) and long-interval
// re-checks (recheckDelay) after retries are exhausted. If the manager is
// stopped or a new timer has been set for this monitor (heartbeat arrived),
// the retry is silently dropped.
func (m *StaleTimerManager) scheduleRetry(monitorID uuid.UUID, lastPingAt pgtype.Timestamptz, attempt int, delay time.Duration) {
	m.mu.Lock()
	defer m.mu.Unlock()

	if m.stopped {
		return
	}

	// A heartbeat arrived and scheduled a fresh timer — don't overwrite it.
	if _, exists := m.timers[monitorID]; exists {
		return
	}

	m.wg.Add(1)
	m.timers[monitorID] = time.AfterFunc(delay, func() {
		defer m.wg.Done()
		m.onExpiredWithRetry(monitorID, lastPingAt, attempt)
	})
}

// ScheduleFromMonitor calculates the remaining deadline for a monitor and
// schedules (or resets) its stale timer. This is the standard entry point
// for heartbeat, update, and startup hydration — it centralises the
// deadline arithmetic so callers don't repeat it.
func (m *StaleTimerManager) ScheduleFromMonitor(mon sqlc.Monitor) {
	if !mon.LastPingAt.Valid {
		return
	}
	remaining := time.Until(mon.LastPingAt.Time.Add(monitorDeadline(mon.IntervalSec, mon.GracePeriod)))
	m.ScheduleOrReset(mon.ID, remaining, mon.LastPingAt)
}

// Cancel stops and removes the timer for monitorID (e.g., on monitor delete).
func (m *StaleTimerManager) Cancel(monitorID uuid.UUID) {
	m.mu.Lock()
	defer m.mu.Unlock()

	if t, ok := m.timers[monitorID]; ok {
		if t.Stop() {
			m.wg.Done()
		}
		delete(m.timers, monitorID)
		metrics.ActiveTimers.Set(float64(len(m.timers)))
	}
}

// StopAll cancels all timers, prevents new ones from being scheduled, and
// blocks until all in-flight callbacks complete. Call this during graceful
// shutdown to ensure no goroutines are still running DB calls when the
// connection pool is closed.
func (m *StaleTimerManager) StopAll() {
	m.mu.Lock()
	m.stopped = true
	for id, t := range m.timers {
		if t.Stop() {
			m.wg.Done()
		}
		delete(m.timers, id)
	}
	metrics.ActiveTimers.Set(0)
	m.mu.Unlock()

	m.wg.Wait()
}

// LoadExisting queries all active monitors with a last_ping_at and schedules
// timers for each. Already-stale monitors fire immediately (duration <= 0).
// Errors are logged but non-fatal — timers will be set on the next heartbeat.
func (m *StaleTimerManager) LoadExisting(ctx context.Context) {
	monitors, err := m.queries.GetActiveMonitorsWithPing(ctx)
	if err != nil {
		log.Printf("timer: failed to load existing monitors: %v", err)
		return
	}

	for _, mon := range monitors {
		m.ScheduleFromMonitor(mon)
	}

	log.Printf("timer: loaded %d active monitor timer(s)", len(monitors))
}

// Len returns the number of active timers. Exported for testing.
func (m *StaleTimerManager) Len() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return len(m.timers)
}
