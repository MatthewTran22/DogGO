package handlers

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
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
	recordHeartbeatFn    func(ctx context.Context, apiKey uuid.UUID) (sqlc.RecordHeartbeatRow, error)
	enqueueAlertFn       func(ctx context.Context, arg sqlc.EnqueueAlertParams) (sqlc.AlertQueue, error)
	insertMonitorEventFn func(ctx context.Context, arg sqlc.InsertMonitorEventParams) error
	insertedEvents       []sqlc.InsertMonitorEventParams
}

func (m *mockHeartbeatQuerier) RecordHeartbeat(ctx context.Context, apiKey uuid.UUID) (sqlc.RecordHeartbeatRow, error) {
	return m.recordHeartbeatFn(ctx, apiKey)
}

func (m *mockHeartbeatQuerier) EnqueueAlert(ctx context.Context, arg sqlc.EnqueueAlertParams) (sqlc.AlertQueue, error) {
	if m.enqueueAlertFn != nil {
		return m.enqueueAlertFn(ctx, arg)
	}
	return sqlc.AlertQueue{}, nil
}

func (m *mockHeartbeatQuerier) InsertMonitorEvent(ctx context.Context, arg sqlc.InsertMonitorEventParams) error {
	m.insertedEvents = append(m.insertedEvents, arg)
	if m.insertMonitorEventFn != nil {
		return m.insertMonitorEventFn(ctx, arg)
	}
	return nil
}

// Compile-time check that *sqlc.Queries satisfies HeartbeatQuerier.
var _ HeartbeatQuerier = (*sqlc.Queries)(nil)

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

// --- Alert enqueue tests ---

func TestPing_EnqueuesRecoveryAlert_WhenDownToActive(t *testing.T) {
	apiKey := uuid.New()
	monitor := activeHeartbeatRow(apiKey, "down")

	var enqueuedParams sqlc.EnqueueAlertParams
	hb := &HeartbeatHandler{
		Queries: &mockHeartbeatQuerier{
			recordHeartbeatFn: func(_ context.Context, _ uuid.UUID) (sqlc.RecordHeartbeatRow, error) {
				return monitor, nil
			},
			enqueueAlertFn: func(_ context.Context, arg sqlc.EnqueueAlertParams) (sqlc.AlertQueue, error) {
				enqueuedParams = arg
				return sqlc.AlertQueue{}, nil
			},
		},
	}

	w := httptest.NewRecorder()
	hb.Ping(w, bearerReq(http.MethodPost, "/api/heartbeat", apiKey.String()))

	assert.Equal(t, http.StatusOK, w.Code)
	assert.Equal(t, monitor.ID, enqueuedParams.MonitorID)
	assert.Equal(t, "recovery", enqueuedParams.AlertType)
}

func TestPing_NoEnqueue_WhenActiveToActive(t *testing.T) {
	apiKey := uuid.New()
	monitor := activeHeartbeatRow(apiKey, "active")

	enqueueCalled := false
	hb := &HeartbeatHandler{
		Queries: &mockHeartbeatQuerier{
			recordHeartbeatFn: func(_ context.Context, _ uuid.UUID) (sqlc.RecordHeartbeatRow, error) {
				return monitor, nil
			},
			enqueueAlertFn: func(_ context.Context, _ sqlc.EnqueueAlertParams) (sqlc.AlertQueue, error) {
				enqueueCalled = true
				return sqlc.AlertQueue{}, nil
			},
		},
	}

	w := httptest.NewRecorder()
	hb.Ping(w, bearerReq(http.MethodPost, "/api/heartbeat", apiKey.String()))

	assert.Equal(t, http.StatusOK, w.Code)
	assert.False(t, enqueueCalled, "should not enqueue alert for active→active")
}

func TestPing_NoEnqueue_WhenPendingToActive(t *testing.T) {
	apiKey := uuid.New()
	monitor := activeHeartbeatRow(apiKey, "pending")

	enqueueCalled := false
	hb := &HeartbeatHandler{
		Queries: &mockHeartbeatQuerier{
			recordHeartbeatFn: func(_ context.Context, _ uuid.UUID) (sqlc.RecordHeartbeatRow, error) {
				return monitor, nil
			},
			enqueueAlertFn: func(_ context.Context, _ sqlc.EnqueueAlertParams) (sqlc.AlertQueue, error) {
				enqueueCalled = true
				return sqlc.AlertQueue{}, nil
			},
		},
	}

	w := httptest.NewRecorder()
	hb.Ping(w, bearerReq(http.MethodPost, "/api/heartbeat", apiKey.String()))

	assert.Equal(t, http.StatusOK, w.Code)
	assert.False(t, enqueueCalled, "should not enqueue alert for pending→active")
}

func TestPing_EnqueueError_StillReturnsOK(t *testing.T) {
	apiKey := uuid.New()
	monitor := activeHeartbeatRow(apiKey, "down")

	hb := &HeartbeatHandler{
		Queries: &mockHeartbeatQuerier{
			recordHeartbeatFn: func(_ context.Context, _ uuid.UUID) (sqlc.RecordHeartbeatRow, error) {
				return monitor, nil
			},
			enqueueAlertFn: func(_ context.Context, _ sqlc.EnqueueAlertParams) (sqlc.AlertQueue, error) {
				return sqlc.AlertQueue{}, fmt.Errorf("queue insert failed")
			},
		},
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

// --- Concurrent heartbeat & recovery enqueue tests ---

func TestPing_ConcurrentHeartbeats_SafeRecoveryEnqueue(t *testing.T) {
	apiKey := uuid.New()
	monitorID := uuid.New()

	// Track whether the first RecordHeartbeat has been served. The first call
	// returns previous_status="down" (simulating the DB's FOR UPDATE atomicity),
	// and all subsequent calls return "active".
	var firstServed atomic.Bool
	var enqueueCount atomic.Int32

	mock := &mockHeartbeatQuerier{
		recordHeartbeatFn: func(_ context.Context, _ uuid.UUID) (sqlc.RecordHeartbeatRow, error) {
			prevStatus := "active"
			if firstServed.CompareAndSwap(false, true) {
				prevStatus = "down"
			}
			return sqlc.RecordHeartbeatRow{
				ID:             monitorID,
				ApiKey:         apiKey,
				UserID:         uuid.New(),
				Name:           "concurrent-test",
				IntervalSec:    60,
				GracePeriod:    3,
				Status:         "active",
				LastPingAt:     pgtype.Timestamptz{Time: time.Now().UTC(), Valid: true},
				CreatedAt:      time.Now().UTC(),
				NotifyEmail:    true,
				PreviousStatus: prevStatus,
			}, nil
		},
		enqueueAlertFn: func(_ context.Context, arg sqlc.EnqueueAlertParams) (sqlc.AlertQueue, error) {
			enqueueCount.Add(1)
			assert.Equal(t, monitorID, arg.MonitorID)
			assert.Equal(t, "recovery", arg.AlertType)
			return sqlc.AlertQueue{}, nil
		},
	}

	hb := &HeartbeatHandler{Queries: mock}

	const numRequests = 10
	var wg sync.WaitGroup
	wg.Add(numRequests)
	codes := make([]int, numRequests)

	for i := range numRequests {
		go func(idx int) {
			defer wg.Done()
			w := httptest.NewRecorder()
			hb.Ping(w, bearerReq(http.MethodPost, "/api/heartbeat", apiKey.String()))
			codes[idx] = w.Code
		}(i)
	}
	wg.Wait()

	for i, code := range codes {
		assert.Equal(t, http.StatusOK, code, "request %d should return 200", i)
	}
	assert.Equal(t, int32(1), enqueueCount.Load(),
		"exactly one recovery alert should be enqueued across all concurrent requests")
}

func TestPing_ConcurrentHeartbeats_NoEnqueueWhenActive(t *testing.T) {
	apiKey := uuid.New()

	var enqueueCount atomic.Int32

	mock := &mockHeartbeatQuerier{
		recordHeartbeatFn: func(_ context.Context, _ uuid.UUID) (sqlc.RecordHeartbeatRow, error) {
			return activeHeartbeatRow(apiKey, "active"), nil
		},
		enqueueAlertFn: func(_ context.Context, _ sqlc.EnqueueAlertParams) (sqlc.AlertQueue, error) {
			enqueueCount.Add(1)
			return sqlc.AlertQueue{}, nil
		},
	}

	hb := &HeartbeatHandler{Queries: mock}

	const numRequests = 10
	var wg sync.WaitGroup
	wg.Add(numRequests)
	codes := make([]int, numRequests)

	for i := range numRequests {
		go func(idx int) {
			defer wg.Done()
			w := httptest.NewRecorder()
			hb.Ping(w, bearerReq(http.MethodPost, "/api/heartbeat", apiKey.String()))
			codes[idx] = w.Code
		}(i)
	}
	wg.Wait()

	for i, code := range codes {
		assert.Equal(t, http.StatusOK, code, "request %d should return 200", i)
	}
	assert.Equal(t, int32(0), enqueueCount.Load(),
		"no recovery alerts should be enqueued when all transitions are active→active")
}

func TestPing_RecoveryEnqueue_OnlyOnDownToActive(t *testing.T) {
	tests := []struct {
		name           string
		previousStatus string
		wantEnqueue    bool
	}{
		{"down→active triggers enqueue", "down", true},
		{"active→active no enqueue", "active", false},
		{"pending→active no enqueue", "pending", false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			apiKey := uuid.New()
			monitor := activeHeartbeatRow(apiKey, tt.previousStatus)

			var enqueueCalled atomic.Bool
			hb := &HeartbeatHandler{
				Queries: &mockHeartbeatQuerier{
					recordHeartbeatFn: func(_ context.Context, _ uuid.UUID) (sqlc.RecordHeartbeatRow, error) {
						return monitor, nil
					},
					enqueueAlertFn: func(_ context.Context, arg sqlc.EnqueueAlertParams) (sqlc.AlertQueue, error) {
						enqueueCalled.Store(true)
						assert.Equal(t, monitor.ID, arg.MonitorID)
						assert.Equal(t, "recovery", arg.AlertType)
						return sqlc.AlertQueue{}, nil
					},
				},
			}

			w := httptest.NewRecorder()
			hb.Ping(w, bearerReq(http.MethodPost, "/api/heartbeat", apiKey.String()))

			assert.Equal(t, http.StatusOK, w.Code)
			assert.Equal(t, tt.wantEnqueue, enqueueCalled.Load(),
				"enqueue called mismatch for previous_status=%q", tt.previousStatus)
		})
	}
}

// --- Monitor event log tests ---

func TestPing_LogsFirstPingEvent_OnPendingToActive(t *testing.T) {
	apiKey := uuid.New()
	monitor := activeHeartbeatRow(apiKey, "pending")

	mock := &mockHeartbeatQuerier{
		recordHeartbeatFn: func(_ context.Context, _ uuid.UUID) (sqlc.RecordHeartbeatRow, error) {
			return monitor, nil
		},
	}
	hb := &HeartbeatHandler{Queries: mock}

	w := httptest.NewRecorder()
	hb.Ping(w, bearerReq(http.MethodPost, "/api/heartbeat", apiKey.String()))

	assert.Equal(t, http.StatusOK, w.Code)
	require.Len(t, mock.insertedEvents, 1, "exactly one event should be logged for pending→active")
	assert.Equal(t, monitor.ID, mock.insertedEvents[0].MonitorID)
	assert.Equal(t, "first_ping", mock.insertedEvents[0].EventType)
}

func TestPing_LogsRecoveryEvent_OnDownToActive(t *testing.T) {
	apiKey := uuid.New()
	monitor := activeHeartbeatRow(apiKey, "down")

	mock := &mockHeartbeatQuerier{
		recordHeartbeatFn: func(_ context.Context, _ uuid.UUID) (sqlc.RecordHeartbeatRow, error) {
			return monitor, nil
		},
	}
	hb := &HeartbeatHandler{Queries: mock}

	w := httptest.NewRecorder()
	hb.Ping(w, bearerReq(http.MethodPost, "/api/heartbeat", apiKey.String()))

	assert.Equal(t, http.StatusOK, w.Code)
	require.Len(t, mock.insertedEvents, 1, "exactly one event should be logged for down→active")
	assert.Equal(t, monitor.ID, mock.insertedEvents[0].MonitorID)
	assert.Equal(t, "recovery", mock.insertedEvents[0].EventType)
}

func TestPing_NoEvent_OnActiveToActive(t *testing.T) {
	apiKey := uuid.New()
	monitor := activeHeartbeatRow(apiKey, "active")

	mock := &mockHeartbeatQuerier{
		recordHeartbeatFn: func(_ context.Context, _ uuid.UUID) (sqlc.RecordHeartbeatRow, error) {
			return monitor, nil
		},
	}
	hb := &HeartbeatHandler{Queries: mock}

	w := httptest.NewRecorder()
	hb.Ping(w, bearerReq(http.MethodPost, "/api/heartbeat", apiKey.String()))

	assert.Equal(t, http.StatusOK, w.Code)
	assert.Empty(t, mock.insertedEvents, "no event log row for active→active")
}

func TestPing_EventLogFailure_StillReturns200(t *testing.T) {
	apiKey := uuid.New()
	monitor := activeHeartbeatRow(apiKey, "pending")

	mock := &mockHeartbeatQuerier{
		recordHeartbeatFn: func(_ context.Context, _ uuid.UUID) (sqlc.RecordHeartbeatRow, error) {
			return monitor, nil
		},
		insertMonitorEventFn: func(_ context.Context, _ sqlc.InsertMonitorEventParams) error {
			return fmt.Errorf("simulated event-log failure")
		},
	}
	hb := &HeartbeatHandler{Queries: mock}

	w := httptest.NewRecorder()
	hb.Ping(w, bearerReq(http.MethodPost, "/api/heartbeat", apiKey.String()))

	assert.Equal(t, http.StatusOK, w.Code, "heartbeat must succeed even when event-log insert fails")
	assert.Len(t, mock.insertedEvents, 1, "insert was attempted")
}

func TestPing_EnqueueFailure_StillReturns200(t *testing.T) {
	apiKey := uuid.New()
	monitor := activeHeartbeatRow(apiKey, "down")

	var enqueueCalled atomic.Bool
	hb := &HeartbeatHandler{
		Queries: &mockHeartbeatQuerier{
			recordHeartbeatFn: func(_ context.Context, _ uuid.UUID) (sqlc.RecordHeartbeatRow, error) {
				return monitor, nil
			},
			enqueueAlertFn: func(_ context.Context, _ sqlc.EnqueueAlertParams) (sqlc.AlertQueue, error) {
				enqueueCalled.Store(true)
				return sqlc.AlertQueue{}, fmt.Errorf("simulated queue failure")
			},
		},
	}

	w := httptest.NewRecorder()
	hb.Ping(w, bearerReq(http.MethodPost, "/api/heartbeat", apiKey.String()))

	assert.Equal(t, http.StatusOK, w.Code, "heartbeat should succeed even when enqueue fails")
	assert.True(t, enqueueCalled.Load(), "enqueue should have been attempted for down→active")

	var body map[string]string
	require.NoError(t, json.NewDecoder(w.Body).Decode(&body))
	assert.Equal(t, "active", body["status"])
	assert.Equal(t, monitor.ID.String(), body["monitor_id"])
}
