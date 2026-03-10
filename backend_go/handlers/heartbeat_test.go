package handlers

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"watchemgo/db/sqlc"
)

// --- mock ---

type mockHeartbeatQuerier struct {
	recordHeartbeatFn         func(ctx context.Context, apiKey uuid.UUID) (sqlc.RecordHeartbeatRow, error)
	getUserNotificationInfoFn func(ctx context.Context, id uuid.UUID) (sqlc.GetUserNotificationInfoRow, error)
}

func (m *mockHeartbeatQuerier) RecordHeartbeat(ctx context.Context, apiKey uuid.UUID) (sqlc.RecordHeartbeatRow, error) {
	return m.recordHeartbeatFn(ctx, apiKey)
}

func (m *mockHeartbeatQuerier) GetUserNotificationInfo(ctx context.Context, id uuid.UUID) (sqlc.GetUserNotificationInfoRow, error) {
	if m.getUserNotificationInfoFn != nil {
		return m.getUserNotificationInfoFn(ctx, id)
	}
	return sqlc.GetUserNotificationInfoRow{}, nil
}

// --- helpers ---

func bearerReq(method, target, apiKey string) *http.Request {
	req := httptest.NewRequest(method, target, nil)
	if apiKey != "" {
		req.Header.Set("Authorization", "Bearer "+apiKey)
	}
	return req
}

func activeHeartbeatRow(apiKey uuid.UUID, previousStatus string) sqlc.RecordHeartbeatRow {
	return sqlc.RecordHeartbeatRow{
		ID:             uuid.New(),
		ApiKey:         apiKey,
		UserID:         uuid.New(),
		Name:           "prod-api",
		IntervalSec:    60,
		GracePeriod:    3,
		Status:         "active",
		LastPingAt:     pgtype.Timestamptz{Time: time.Now().UTC(), Valid: true},
		CreatedAt:      time.Now().UTC(),
		NotifyEmail:    true,
		PreviousStatus: previousStatus,
	}
}

// limiterCount returns the number of entries in the handler's limiter map.
func limiterCount(h *HeartbeatHandler) int {
	n := 0
	h.limiters.Range(func(_, _ any) bool {
		n++
		return true
	})
	return n
}

// --- Ping handler tests ---

func TestPing_Success_GET(t *testing.T) {
	apiKey := uuid.New()
	monitor := activeHeartbeatRow(apiKey, "active")

	var capturedKey uuid.UUID
	hb := &HeartbeatHandler{Queries: &mockHeartbeatQuerier{
		recordHeartbeatFn: func(_ context.Context, key uuid.UUID) (sqlc.RecordHeartbeatRow, error) {
			capturedKey = key
			return monitor, nil
		},
	}}

	w := httptest.NewRecorder()
	hb.Ping(w, bearerReq(http.MethodGet, "/api/heartbeat", apiKey.String()))

	assert.Equal(t, http.StatusOK, w.Code)
	assert.Equal(t, apiKey, capturedKey)

	var body map[string]string
	require.NoError(t, json.NewDecoder(w.Body).Decode(&body))
	assert.Equal(t, "active", body["status"])
	assert.Equal(t, monitor.ID.String(), body["monitor_id"])
}

func TestPing_Success_POST(t *testing.T) {
	apiKey := uuid.New()
	monitor := activeHeartbeatRow(apiKey, "active")

	hb := &HeartbeatHandler{Queries: &mockHeartbeatQuerier{
		recordHeartbeatFn: func(_ context.Context, _ uuid.UUID) (sqlc.RecordHeartbeatRow, error) {
			return monitor, nil
		},
	}}

	w := httptest.NewRecorder()
	hb.Ping(w, bearerReq(http.MethodPost, "/api/heartbeat", apiKey.String()))

	assert.Equal(t, http.StatusOK, w.Code)
}

func TestPing_MissingAuthHeader(t *testing.T) {
	hb := &HeartbeatHandler{Queries: &mockHeartbeatQuerier{}}

	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/heartbeat", nil)
	hb.Ping(w, req)

	assert.Equal(t, http.StatusUnauthorized, w.Code)
	assert.Contains(t, w.Body.String(), "missing Authorization header")
}

func TestPing_InvalidAuthFormat_NoBearer(t *testing.T) {
	hb := &HeartbeatHandler{Queries: &mockHeartbeatQuerier{}}

	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/heartbeat", nil)
	req.Header.Set("Authorization", "Basic abc123")
	hb.Ping(w, req)

	assert.Equal(t, http.StatusBadRequest, w.Code)
	assert.Contains(t, w.Body.String(), "invalid Authorization header format")
}

func TestPing_InvalidAuthFormat_NotUUID(t *testing.T) {
	hb := &HeartbeatHandler{Queries: &mockHeartbeatQuerier{}}

	w := httptest.NewRecorder()
	hb.Ping(w, bearerReq(http.MethodGet, "/api/heartbeat", "not-a-uuid"))

	assert.Equal(t, http.StatusBadRequest, w.Code)
	assert.Contains(t, w.Body.String(), "invalid api_key")
}

func TestPing_MonitorNotFound(t *testing.T) {
	hb := &HeartbeatHandler{Queries: &mockHeartbeatQuerier{
		recordHeartbeatFn: func(_ context.Context, _ uuid.UUID) (sqlc.RecordHeartbeatRow, error) {
			return sqlc.RecordHeartbeatRow{}, pgx.ErrNoRows
		},
	}}

	w := httptest.NewRecorder()
	hb.Ping(w, bearerReq(http.MethodGet, "/api/heartbeat", uuid.New().String()))

	assert.Equal(t, http.StatusNotFound, w.Code)
	assert.Contains(t, w.Body.String(), "monitor not found")
}

func TestPing_DBError(t *testing.T) {
	hb := &HeartbeatHandler{Queries: &mockHeartbeatQuerier{
		recordHeartbeatFn: func(_ context.Context, _ uuid.UUID) (sqlc.RecordHeartbeatRow, error) {
			return sqlc.RecordHeartbeatRow{}, fmt.Errorf("connection refused")
		},
	}}

	w := httptest.NewRecorder()
	hb.Ping(w, bearerReq(http.MethodGet, "/api/heartbeat", uuid.New().String()))

	assert.Equal(t, http.StatusInternalServerError, w.Code)
	assert.Contains(t, w.Body.String(), "internal error")
}

func TestPing_EmptyBearerToken(t *testing.T) {
	hb := &HeartbeatHandler{Queries: &mockHeartbeatQuerier{}}

	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/heartbeat", nil)
	req.Header.Set("Authorization", "Bearer ")
	hb.Ping(w, req)

	assert.Equal(t, http.StatusBadRequest, w.Code)
	assert.Contains(t, w.Body.String(), "invalid api_key")
}

// --- Ping + timer integration ---

func TestPing_ResetsTimer(t *testing.T) {
	apiKey := uuid.New()
	monitor := activeHeartbeatRow(apiKey, "active")

	timerMgr := newTestMgr(&mockTimerQuerier{
		updateMonitorStatusFn: func(_ context.Context, _ sqlc.UpdateMonitorStatusParams) error {
			return nil
		},
	})
	defer timerMgr.StopAll()

	hb := &HeartbeatHandler{
		Queries: &mockHeartbeatQuerier{
			recordHeartbeatFn: func(_ context.Context, _ uuid.UUID) (sqlc.RecordHeartbeatRow, error) {
				return monitor, nil
			},
		},
		Timers: timerMgr,
	}

	w := httptest.NewRecorder()
	hb.Ping(w, bearerReq(http.MethodPost, "/api/heartbeat", apiKey.String()))

	assert.Equal(t, http.StatusOK, w.Code)
	assert.Equal(t, 1, timerMgr.Len(), "timer should be scheduled after ping")
}

func TestPing_ReactivatesDownMonitor(t *testing.T) {
	apiKey := uuid.New()
	// RecordHeartbeat SQL transitions down→active and sets last_ping_at.
	// The handler receives the post-transition monitor with previous_status="down".
	monitor := activeHeartbeatRow(apiKey, "down")

	timerMgr := newTestMgr(&mockTimerQuerier{
		updateMonitorStatusFn: func(_ context.Context, _ sqlc.UpdateMonitorStatusParams) error {
			return nil
		},
	})
	defer timerMgr.StopAll()

	hb := &HeartbeatHandler{
		Queries: &mockHeartbeatQuerier{
			recordHeartbeatFn: func(_ context.Context, _ uuid.UUID) (sqlc.RecordHeartbeatRow, error) {
				return monitor, nil
			},
		},
		Timers: timerMgr,
	}

	w := httptest.NewRecorder()
	hb.Ping(w, bearerReq(http.MethodPost, "/api/heartbeat", apiKey.String()))

	assert.Equal(t, http.StatusOK, w.Code)

	var body map[string]string
	require.NoError(t, json.NewDecoder(w.Body).Decode(&body))
	assert.Equal(t, "active", body["status"])
	assert.Equal(t, 1, timerMgr.Len(), "timer should be scheduled after reactivation")
}

func TestPing_JitterAddsDelay(t *testing.T) {
	apiKey := uuid.New()
	monitor := activeHeartbeatRow(apiKey, "active")

	hb := &HeartbeatHandler{
		Queries: &mockHeartbeatQuerier{
			recordHeartbeatFn: func(_ context.Context, _ uuid.UUID) (sqlc.RecordHeartbeatRow, error) {
				return monitor, nil
			},
		},
		MaxJitter: 200 * time.Millisecond,
	}

	start := time.Now()
	w := httptest.NewRecorder()
	hb.Ping(w, bearerReq(http.MethodGet, "/api/heartbeat", apiKey.String()))

	assert.Equal(t, http.StatusOK, w.Code)
	// With 200ms max jitter the request should complete within a reasonable bound.
	// We can't assert a minimum because rand may return 0, but it must not exceed
	// MaxJitter + DB call time.
	assert.Less(t, time.Since(start), 500*time.Millisecond)
}

func TestPing_RateLimitExceeded(t *testing.T) {
	apiKey := uuid.New()
	monitor := activeHeartbeatRow(apiKey, "active")

	hb := &HeartbeatHandler{
		Queries: &mockHeartbeatQuerier{
			recordHeartbeatFn: func(_ context.Context, _ uuid.UUID) (sqlc.RecordHeartbeatRow, error) {
				return monitor, nil
			},
		},
	}

	// The first request has no limiter yet (created after DB validation),
	// so heartbeatBurst + 1 total requests succeed before the limit kicks in.
	for i := range heartbeatBurst + 1 {
		w := httptest.NewRecorder()
		hb.Ping(w, bearerReq(http.MethodPost, "/api/heartbeat", apiKey.String()))
		assert.Equal(t, http.StatusOK, w.Code, "request %d should succeed", i+1)
	}

	w := httptest.NewRecorder()
	hb.Ping(w, bearerReq(http.MethodPost, "/api/heartbeat", apiKey.String()))
	assert.Equal(t, http.StatusTooManyRequests, w.Code)
	assert.Contains(t, w.Body.String(), "rate limit exceeded")
}

func TestPing_JitterRespectsContextCancellation(t *testing.T) {
	called := false
	hb := &HeartbeatHandler{
		Queries: &mockHeartbeatQuerier{
			recordHeartbeatFn: func(_ context.Context, _ uuid.UUID) (sqlc.RecordHeartbeatRow, error) {
				called = true
				return sqlc.RecordHeartbeatRow{}, nil
			},
		},
		MaxJitter: 10 * time.Second,
	}

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	req := bearerReq(http.MethodPost, "/api/heartbeat", uuid.New().String())
	req = req.WithContext(ctx)

	w := httptest.NewRecorder()
	hb.Ping(w, req)

	assert.False(t, called, "RecordHeartbeat should not be called when context is cancelled during jitter")
}

func TestPing_ZeroJitterSkipsDelay(t *testing.T) {
	apiKey := uuid.New()
	monitor := activeHeartbeatRow(apiKey, "active")

	hb := &HeartbeatHandler{
		Queries: &mockHeartbeatQuerier{
			recordHeartbeatFn: func(_ context.Context, _ uuid.UUID) (sqlc.RecordHeartbeatRow, error) {
				return monitor, nil
			},
		},
		MaxJitter: 0, // zero = no jitter
	}

	start := time.Now()
	w := httptest.NewRecorder()
	hb.Ping(w, bearerReq(http.MethodGet, "/api/heartbeat", apiKey.String()))

	assert.Equal(t, http.StatusOK, w.Code)
	assert.Less(t, time.Since(start), 50*time.Millisecond, "zero jitter should add no delay")
}

func TestPing_RateLimitPerAPIKey(t *testing.T) {
	keyA := uuid.New()
	keyB := uuid.New()
	monA := activeHeartbeatRow(keyA, "active")
	monB := activeHeartbeatRow(keyB, "active")

	hb := &HeartbeatHandler{Queries: &mockHeartbeatQuerier{
		recordHeartbeatFn: func(_ context.Context, key uuid.UUID) (sqlc.RecordHeartbeatRow, error) {
			if key == keyA {
				return monA, nil
			}
			return monB, nil
		},
	}}

	// heartbeatBurst + 1: first request creates the limiter, then burst tokens are consumed.
	for range heartbeatBurst + 1 {
		w := httptest.NewRecorder()
		hb.Ping(w, bearerReq(http.MethodPost, "/api/heartbeat", keyA.String()))
		assert.Equal(t, http.StatusOK, w.Code)
	}

	w := httptest.NewRecorder()
	hb.Ping(w, bearerReq(http.MethodPost, "/api/heartbeat", keyA.String()))
	assert.Equal(t, http.StatusTooManyRequests, w.Code)

	// keyB has never been seen — its first request should succeed (no limiter yet).
	w = httptest.NewRecorder()
	hb.Ping(w, bearerReq(http.MethodPost, "/api/heartbeat", keyB.String()))
	assert.Equal(t, http.StatusOK, w.Code)
}

func TestPing_NilTimers_Safe(t *testing.T) {
	apiKey := uuid.New()
	monitor := activeHeartbeatRow(apiKey, "active")

	hb := &HeartbeatHandler{
		Queries: &mockHeartbeatQuerier{
			recordHeartbeatFn: func(_ context.Context, _ uuid.UUID) (sqlc.RecordHeartbeatRow, error) {
				return monitor, nil
			},
		},
		Timers: nil, // nil-safe
	}

	w := httptest.NewRecorder()
	hb.Ping(w, bearerReq(http.MethodPost, "/api/heartbeat", apiKey.String()))

	assert.Equal(t, http.StatusOK, w.Code)
}

// --- Recovery alert tests ---

func TestPing_SendsRecoveryAlert_WhenDownToActive(t *testing.T) {
	apiKey := uuid.New()
	monitor := activeHeartbeatRow(apiKey, "down")

	alertCalled := make(chan struct {
		name  string
		email string
	}, 1)

	hb := &HeartbeatHandler{
		Queries: &mockHeartbeatQuerier{
			recordHeartbeatFn: func(_ context.Context, _ uuid.UUID) (sqlc.RecordHeartbeatRow, error) {
				return monitor, nil
			},
			getUserNotificationInfoFn: func(_ context.Context, _ uuid.UUID) (sqlc.GetUserNotificationInfoRow, error) {
				return sqlc.GetUserNotificationInfoRow{
					Email:       "user@example.com",
					NotifyEmail: true,
				}, nil
			},
		},
		Notifier: newTestNotifier(&mockAlerter{
			sendRecoveryAlertFn: func(_ context.Context, monitorName, toEmail string) error {
				alertCalled <- struct {
					name  string
					email string
				}{monitorName, toEmail}
				return nil
			},
		}),
	}

	w := httptest.NewRecorder()
	hb.Ping(w, bearerReq(http.MethodPost, "/api/heartbeat", apiKey.String()))

	assert.Equal(t, http.StatusOK, w.Code)

	select {
	case got := <-alertCalled:
		assert.Equal(t, "prod-api", got.name)
		assert.Equal(t, "user@example.com", got.email)
	case <-time.After(1 * time.Second):
		t.Fatal("expected recovery alert to be sent")
	}
}

func TestPing_NoRecoveryAlert_WhenActiveToActive(t *testing.T) {
	apiKey := uuid.New()
	monitor := activeHeartbeatRow(apiKey, "active")

	hb := &HeartbeatHandler{
		Queries: &mockHeartbeatQuerier{
			recordHeartbeatFn: func(_ context.Context, _ uuid.UUID) (sqlc.RecordHeartbeatRow, error) {
				return monitor, nil
			},
		},
		Notifier: newTestNotifier(&mockAlerter{
			sendRecoveryAlertFn: func(_ context.Context, _, _ string) error {
				t.Fatal("recovery alert should not be sent for active→active")
				return nil
			},
		}),
	}

	w := httptest.NewRecorder()
	hb.Ping(w, bearerReq(http.MethodPost, "/api/heartbeat", apiKey.String()))

	assert.Equal(t, http.StatusOK, w.Code)
}

func TestPing_NoRecoveryAlert_WhenNoChannelsEnabled(t *testing.T) {
	apiKey := uuid.New()
	monitor := activeHeartbeatRow(apiKey, "down")
	monitor.NotifyEmail = false

	hb := &HeartbeatHandler{
		Queries: &mockHeartbeatQuerier{
			recordHeartbeatFn: func(_ context.Context, _ uuid.UUID) (sqlc.RecordHeartbeatRow, error) {
				return monitor, nil
			},
			getUserNotificationInfoFn: func(_ context.Context, _ uuid.UUID) (sqlc.GetUserNotificationInfoRow, error) {
				return sqlc.GetUserNotificationInfoRow{
					Email:       "user@example.com",
					NotifyEmail: false,
				}, nil
			},
		},
		Notifier: newTestNotifier(&mockAlerter{
			sendRecoveryAlertFn: func(_ context.Context, _, _ string) error {
				t.Fatal("recovery alert should not be sent when no channels are enabled")
				return nil
			},
		}),
	}

	w := httptest.NewRecorder()
	hb.Ping(w, bearerReq(http.MethodPost, "/api/heartbeat", apiKey.String()))

	assert.Equal(t, http.StatusOK, w.Code)
}

func TestPing_RecoveryAlert_NotificationInfoError_StillReturnsOK(t *testing.T) {
	apiKey := uuid.New()
	monitor := activeHeartbeatRow(apiKey, "down")

	hb := &HeartbeatHandler{
		Queries: &mockHeartbeatQuerier{
			recordHeartbeatFn: func(_ context.Context, _ uuid.UUID) (sqlc.RecordHeartbeatRow, error) {
				return monitor, nil
			},
			getUserNotificationInfoFn: func(_ context.Context, _ uuid.UUID) (sqlc.GetUserNotificationInfoRow, error) {
				return sqlc.GetUserNotificationInfoRow{}, fmt.Errorf("user not found")
			},
		},
		Notifier: newTestNotifier(&mockAlerter{
			sendRecoveryAlertFn: func(_ context.Context, _, _ string) error {
				t.Fatal("recovery alert should not be sent when notification info lookup fails")
				return nil
			},
		}),
	}

	w := httptest.NewRecorder()
	hb.Ping(w, bearerReq(http.MethodPost, "/api/heartbeat", apiKey.String()))

	assert.Equal(t, http.StatusOK, w.Code)
}

func TestPing_RecoveryAlert_SMTPError_StillReturnsOK(t *testing.T) {
	apiKey := uuid.New()
	monitor := activeHeartbeatRow(apiKey, "down")

	alertCalled := make(chan struct{}, 1)

	hb := &HeartbeatHandler{
		Queries: &mockHeartbeatQuerier{
			recordHeartbeatFn: func(_ context.Context, _ uuid.UUID) (sqlc.RecordHeartbeatRow, error) {
				return monitor, nil
			},
			getUserNotificationInfoFn: func(_ context.Context, _ uuid.UUID) (sqlc.GetUserNotificationInfoRow, error) {
				return sqlc.GetUserNotificationInfoRow{
					Email:       "user@example.com",
					NotifyEmail: true,
				}, nil
			},
		},
		Notifier: newTestNotifier(&mockAlerter{
			sendRecoveryAlertFn: func(_ context.Context, _, _ string) error {
				alertCalled <- struct{}{}
				return fmt.Errorf("SMTP connection refused")
			},
		}),
	}

	w := httptest.NewRecorder()
	hb.Ping(w, bearerReq(http.MethodPost, "/api/heartbeat", apiKey.String()))

	assert.Equal(t, http.StatusOK, w.Code)

	select {
	case <-alertCalled:
		// SMTP error was handled gracefully — response still 200.
	case <-time.After(2 * time.Second):
		t.Fatal("expected recovery alert to be attempted")
	}
}

func TestPing_NoRecoveryAlert_WhenPendingToActive(t *testing.T) {
	apiKey := uuid.New()
	monitor := activeHeartbeatRow(apiKey, "pending")

	hb := &HeartbeatHandler{
		Queries: &mockHeartbeatQuerier{
			recordHeartbeatFn: func(_ context.Context, _ uuid.UUID) (sqlc.RecordHeartbeatRow, error) {
				return monitor, nil
			},
		},
		Notifier: newTestNotifier(&mockAlerter{
			sendRecoveryAlertFn: func(_ context.Context, _, _ string) error {
				t.Fatal("recovery alert should not be sent for pending→active")
				return nil
			},
		}),
	}

	w := httptest.NewRecorder()
	hb.Ping(w, bearerReq(http.MethodPost, "/api/heartbeat", apiKey.String()))

	assert.Equal(t, http.StatusOK, w.Code)
}

func TestPing_RecoveryAlert_NilNotifier_NoPanic(t *testing.T) {
	apiKey := uuid.New()
	monitor := activeHeartbeatRow(apiKey, "down")

	hb := &HeartbeatHandler{
		Queries: &mockHeartbeatQuerier{
			recordHeartbeatFn: func(_ context.Context, _ uuid.UUID) (sqlc.RecordHeartbeatRow, error) {
				return monitor, nil
			},
		},
		Notifier: nil,
	}

	w := httptest.NewRecorder()
	hb.Ping(w, bearerReq(http.MethodPost, "/api/heartbeat", apiKey.String()))

	assert.Equal(t, http.StatusOK, w.Code)
}

// --- Limiter sweep tests ---

func TestSweepLimiters_EvictsStaleEntries(t *testing.T) {
	hb := &HeartbeatHandler{
		Queries: &mockHeartbeatQuerier{
			recordHeartbeatFn: func(_ context.Context, _ uuid.UUID) (sqlc.RecordHeartbeatRow, error) {
				return activeHeartbeatRow(uuid.New(), "active"), nil
			},
		},
	}

	// Create a limiter and backdate its lastSeen past the TTL.
	staleKey := uuid.New()
	hb.touchLimiter(staleKey)
	entry, _ := hb.limiters.Load(staleKey)
	entry.(*limiterEntry).lastSeen.Store(time.Now().Add(-limiterTTL - time.Minute).UnixNano())

	// Create a fresh limiter that should survive.
	freshKey := uuid.New()
	hb.touchLimiter(freshKey)

	assert.Equal(t, 2, limiterCount(hb), "should have 2 limiters before sweep")

	hb.sweepLimiters()

	assert.Equal(t, 1, limiterCount(hb), "stale entry should be evicted")
	_, freshExists := hb.limiters.Load(freshKey)
	_, staleExists := hb.limiters.Load(staleKey)
	assert.True(t, freshExists, "fresh limiter should survive sweep")
	assert.False(t, staleExists, "stale limiter should be evicted")
}

func TestSweepLimiters_PreservesActiveEntries(t *testing.T) {
	hb := &HeartbeatHandler{
		Queries: &mockHeartbeatQuerier{},
	}

	keyA := uuid.New()
	keyB := uuid.New()
	hb.touchLimiter(keyA)
	hb.touchLimiter(keyB)

	hb.sweepLimiters()

	assert.Equal(t, 2, limiterCount(hb), "recently-created entries should not be evicted")
}

func TestSweepLimiters_RequestRefreshesLastSeen(t *testing.T) {
	apiKey := uuid.New()
	monitor := activeHeartbeatRow(apiKey, "active")

	hb := &HeartbeatHandler{
		Queries: &mockHeartbeatQuerier{
			recordHeartbeatFn: func(_ context.Context, _ uuid.UUID) (sqlc.RecordHeartbeatRow, error) {
				return monitor, nil
			},
		},
	}

	// Create limiter and backdate it past TTL.
	hb.touchLimiter(apiKey)
	entry, _ := hb.limiters.Load(apiKey)
	entry.(*limiterEntry).lastSeen.Store(time.Now().Add(-limiterTTL - time.Minute).UnixNano())

	// A Ping request should refresh lastSeen via touchLimiter.
	w := httptest.NewRecorder()
	hb.Ping(w, bearerReq(http.MethodGet, "/api/heartbeat", apiKey.String()))
	assert.Equal(t, http.StatusOK, w.Code)

	// Sweep should now preserve the entry.
	hb.sweepLimiters()

	assert.Equal(t, 1, limiterCount(hb), "recently-used limiter should survive sweep")
}

func TestSweepLimiters_EmptyMap_NoPanic(t *testing.T) {
	hb := &HeartbeatHandler{
		Queries: &mockHeartbeatQuerier{},
	}

	// Should not panic on an empty map.
	hb.sweepLimiters()

	assert.Equal(t, 0, limiterCount(hb))
}

func TestStartLimiterSweep_StopsOnContextCancel(t *testing.T) {
	hb := &HeartbeatHandler{
		Queries: &mockHeartbeatQuerier{},
	}

	ctx, cancel := context.WithCancel(context.Background())
	done := hb.StartLimiterSweep(ctx)

	cancel()

	select {
	case <-done:
		// Goroutine exited after cancellation — success.
	case <-time.After(2 * time.Second):
		t.Fatal("sweep goroutine did not exit after context cancellation")
	}
}
