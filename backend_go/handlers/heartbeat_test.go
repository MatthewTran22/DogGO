package handlers

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
	"unicode/utf8"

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
	tryClaimFn           func(ctx context.Context, monitorID uuid.UUID) (sqlc.TryClaimErrorMessageSlotRow, error)

	// mu guards the recorder slices below: concurrency tests fire many Pings at
	// one handler, and the injected *Fn hooks run outside it.
	mu             sync.Mutex
	insertedEvents []sqlc.InsertMonitorEventParams
	enqueuedAlerts []sqlc.EnqueueAlertParams
	claimCalls     []uuid.UUID
}

func (m *mockHeartbeatQuerier) RecordHeartbeat(ctx context.Context, apiKey uuid.UUID) (sqlc.RecordHeartbeatRow, error) {
	return m.recordHeartbeatFn(ctx, apiKey)
}

func (m *mockHeartbeatQuerier) EnqueueAlert(ctx context.Context, arg sqlc.EnqueueAlertParams) (sqlc.AlertQueue, error) {
	m.mu.Lock()
	m.enqueuedAlerts = append(m.enqueuedAlerts, arg)
	m.mu.Unlock()
	if m.enqueueAlertFn != nil {
		return m.enqueueAlertFn(ctx, arg)
	}
	return sqlc.AlertQueue{}, nil
}

func (m *mockHeartbeatQuerier) InsertMonitorEvent(ctx context.Context, arg sqlc.InsertMonitorEventParams) error {
	m.mu.Lock()
	m.insertedEvents = append(m.insertedEvents, arg)
	m.mu.Unlock()
	if m.insertMonitorEventFn != nil {
		return m.insertMonitorEventFn(ctx, arg)
	}
	return nil
}

// TryClaimErrorMessageSlot defaults to granting the window, so tests that
// aren't about rate limiting behave as if every report were the first in its
// 5-minute window. Rate-limit tests override tryClaimFn.
func (m *mockHeartbeatQuerier) TryClaimErrorMessageSlot(ctx context.Context, monitorID uuid.UUID) (sqlc.TryClaimErrorMessageSlotRow, error) {
	m.mu.Lock()
	m.claimCalls = append(m.claimCalls, monitorID)
	m.mu.Unlock()
	if m.tryClaimFn != nil {
		return m.tryClaimFn(ctx, monitorID)
	}
	return claimGranted, nil
}

// claimGranted / claimThrottled are the two normal (non-error) outcomes of
// TryClaimErrorMessageSlot: the window was free, or the report fell inside a
// cooldown that has now counted it.
var (
	claimGranted   = sqlc.TryClaimErrorMessageSlotRow{Claimed: pgtype.Bool{Bool: true, Valid: true}}
	claimThrottled = sqlc.TryClaimErrorMessageSlotRow{Claimed: pgtype.Bool{Bool: false, Valid: true}, SuppressedCount: 1}
)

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

// bearerReqBody is bearerReq with a request body, for the optional
// ServiceMonitorMSG payload. Passing "" still sends a real (empty) body rather
// than a nil one, which is the shape a client sending no JSON produces.
func bearerReqBody(method, target, apiKey, body string) *http.Request {
	req := httptest.NewRequest(method, target, strings.NewReader(body))
	if apiKey != "" {
		req.Header.Set("Authorization", "Bearer "+apiKey)
	}
	req.Header.Set("Content-Type", "application/json")
	return req
}

// eventsOfType returns the events the handler logged with the given event_type.
func eventsOfType(events []sqlc.InsertMonitorEventParams, eventType string) []sqlc.InsertMonitorEventParams {
	var out []sqlc.InsertMonitorEventParams
	for _, e := range events {
		if e.EventType == eventType {
			out = append(out, e)
		}
	}
	return out
}

// alertsOfType returns the alerts the handler enqueued with the given alert_type.
func alertsOfType(alerts []sqlc.EnqueueAlertParams, alertType string) []sqlc.EnqueueAlertParams {
	var out []sqlc.EnqueueAlertParams
	for _, a := range alerts {
		if a.AlertType == alertType {
			out = append(out, a)
		}
	}
	return out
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

// Guards against two regressions:
//  1. logMonitorEvent's WithTimeout is removed or extended — the handler would
//     hang past the 5s event-log budget instead of returning 200 promptly.
//  2. The event-log call is reordered to run *after* EnqueueAlert — the
//     recovery enqueue would run before logMonitorEvent had a chance to block,
//     so enqueueAt would be ~0s instead of ~5s after start.
//
// Both regressions are caught by timestamping when EnqueueAlert fires:
// correctly ordered, enqueueAt is ~5s after start (waited for the timeout);
// reordered, it's ~0s; timeout removed, the test deadlocks past the 8s cap.
func TestPing_EventLogBlocking_DoesNotDeadlockHeartbeat(t *testing.T) {
	apiKey := uuid.New()
	monitor := activeHeartbeatRow(apiKey, "down")

	var enqueueAt atomic.Int64 // unix nanos; 0 = never called
	mock := &mockHeartbeatQuerier{
		recordHeartbeatFn: func(_ context.Context, _ uuid.UUID) (sqlc.RecordHeartbeatRow, error) {
			return monitor, nil
		},
		insertMonitorEventFn: func(ctx context.Context, _ sqlc.InsertMonitorEventParams) error {
			// Block until ctx.Done() — simulates a hung DB. Returns the ctx
			// error so the handler logs and moves on.
			<-ctx.Done()
			return ctx.Err()
		},
		enqueueAlertFn: func(_ context.Context, arg sqlc.EnqueueAlertParams) (sqlc.AlertQueue, error) {
			enqueueAt.Store(time.Now().UnixNano())
			assert.Equal(t, "recovery", arg.AlertType)
			return sqlc.AlertQueue{}, nil
		},
	}
	hb := &HeartbeatHandler{Queries: mock}

	start := time.Now()
	w := httptest.NewRecorder()
	hb.Ping(w, bearerReq(http.MethodPost, "/api/heartbeat", apiKey.String()))
	elapsed := time.Since(start)

	assert.Equal(t, http.StatusOK, w.Code, "heartbeat must return 200 even when event-log insert hangs")
	require.NotZero(t, enqueueAt.Load(), "recovery enqueue must be attempted after event-log timeout")

	// Event-log WithTimeout is 5s. Enqueue must run after that — assert ≥4s to
	// allow scheduler slop while still catching reordering (which would put the
	// enqueue at near-zero elapsed).
	enqueueDelay := time.Unix(0, enqueueAt.Load()).Sub(start)
	assert.GreaterOrEqual(t, enqueueDelay, 4*time.Second,
		"EnqueueAlert ran %v after start — should be ~5s; if ~0s, the calls were reordered (enqueue before logMonitorEvent)", enqueueDelay)

	// Cap total latency well below an unbounded wait — catches a removed timeout.
	assert.Less(t, elapsed, 8*time.Second, "handler latency must be bounded by the event-log WithTimeout")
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

// --- ServiceMonitorMSG (optional service-reported message/status) tests ---

// TestPing_ServiceMessage_TriggerMatrix covers which bodies raise a custom
// event + alert. The feature is entirely opt-in: either field alone is enough,
// and a body that reports nothing must leave the heartbeat untouched.
func TestPing_ServiceMessage_TriggerMatrix(t *testing.T) {
	tests := []struct {
		name        string
		body        string
		wantTrigger bool
		wantMessage string
		wantStatus  string
	}{
		{
			name:        "message and status",
			body:        `{"message":"db pool exhausted","status":"error"}`,
			wantTrigger: true,
			wantMessage: "db pool exhausted",
			wantStatus:  "error",
		},
		{
			name:        "message only",
			body:        `{"message":"claude api quota nearly used"}`,
			wantTrigger: true,
			wantMessage: "claude api quota nearly used",
		},
		{
			name:        "status only",
			body:        `{"status":"warning"}`,
			wantTrigger: true,
			wantStatus:  "warning",
		},
		{
			name:        "status is free text, not a fixed enum",
			body:        `{"status":"db_timeout_degraded"}`,
			wantTrigger: true,
			wantStatus:  "db_timeout_degraded",
		},
		{
			name:        "whitespace-only message still counts as reported",
			body:        `{"message":"   "}`,
			wantTrigger: true,
			wantMessage: "   ",
		},
		{
			name:        "explicit empty strings report nothing",
			body:        `{"message":"","status":""}`,
			wantTrigger: false,
		},
		{
			name:        "empty JSON object",
			body:        `{}`,
			wantTrigger: false,
		},
		{
			name:        "empty body",
			body:        ``,
			wantTrigger: false,
		},
		{
			name:        "unrelated fields are ignored",
			body:        `{"cpu":93,"region":"us-east"}`,
			wantTrigger: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			apiKey := uuid.New()
			// active→active: isolates the custom path from transition events.
			monitor := activeHeartbeatRow(apiKey, "active")
			mock := &mockHeartbeatQuerier{
				recordHeartbeatFn: func(_ context.Context, _ uuid.UUID) (sqlc.RecordHeartbeatRow, error) {
					return monitor, nil
				},
			}
			hb := &HeartbeatHandler{Queries: mock}

			w := httptest.NewRecorder()
			hb.Ping(w, bearerReqBody(http.MethodPost, "/api/heartbeat", apiKey.String(), tt.body))

			require.Equal(t, http.StatusOK, w.Code)

			events := eventsOfType(mock.insertedEvents, sqlc.MonitorEventCustom)
			alerts := alertsOfType(mock.enqueuedAlerts, sqlc.AlertTypeCustom)

			if !tt.wantTrigger {
				assert.Empty(t, events, "no custom event expected")
				assert.Empty(t, alerts, "no custom alert expected")
				return
			}

			require.Len(t, events, 1, "exactly one custom event expected")
			require.Len(t, alerts, 1, "exactly one custom alert expected")

			assert.Equal(t, monitor.ID, events[0].MonitorID)
			assert.Equal(t, monitor.ID, alerts[0].MonitorID)

			// An unreported field is stored as NULL, not as an empty string, so
			// "not reported" stays distinguishable from "reported as empty".
			assert.Equal(t, tt.wantMessage, events[0].ServiceMessage.String)
			assert.Equal(t, tt.wantMessage != "", events[0].ServiceMessage.Valid)
			assert.Equal(t, tt.wantStatus, events[0].ServiceStatus.String)
			assert.Equal(t, tt.wantStatus != "", events[0].ServiceStatus.Valid)

			assert.Equal(t, tt.wantMessage, alerts[0].ServiceMessage.String)
			assert.Equal(t, tt.wantMessage != "", alerts[0].ServiceMessage.Valid)
			assert.Equal(t, tt.wantStatus, alerts[0].ServiceStatus.String)
			assert.Equal(t, tt.wantStatus != "", alerts[0].ServiceStatus.Valid)
		})
	}
}

// TestPing_ServiceMessage_NilBodyDoesNotTrigger guards the GET/no-body path,
// where r.Body is nil rather than an empty reader.
func TestPing_ServiceMessage_NilBodyDoesNotTrigger(t *testing.T) {
	apiKey := uuid.New()
	monitor := activeHeartbeatRow(apiKey, "active")
	mock := &mockHeartbeatQuerier{
		recordHeartbeatFn: func(_ context.Context, _ uuid.UUID) (sqlc.RecordHeartbeatRow, error) {
			return monitor, nil
		},
	}
	hb := &HeartbeatHandler{Queries: mock}

	w := httptest.NewRecorder()
	hb.Ping(w, bearerReq(http.MethodGet, "/api/heartbeat", apiKey.String()))

	assert.Equal(t, http.StatusOK, w.Code)
	assert.Empty(t, eventsOfType(mock.insertedEvents, sqlc.MonitorEventCustom))
	assert.Empty(t, alertsOfType(mock.enqueuedAlerts, sqlc.AlertTypeCustom))
}

// TestPing_ServiceMessage_MalformedJSON rejects only bodies that were actually
// sent and are unparseable. A heartbeat with no body is not an error.
func TestPing_ServiceMessage_MalformedJSON(t *testing.T) {
	tests := []struct {
		name string
		body string
	}{
		{"truncated object", `{"message":`},
		{"not an object", `"just a string"`},
		{"wrong type for message", `{"message":42}`},
		{"not JSON at all", `db pool exhausted`},
		{"array instead of object", `["message","error"]`},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			apiKey := uuid.New()
			recordCalled := false
			mock := &mockHeartbeatQuerier{
				recordHeartbeatFn: func(_ context.Context, _ uuid.UUID) (sqlc.RecordHeartbeatRow, error) {
					recordCalled = true
					return activeHeartbeatRow(apiKey, "active"), nil
				},
			}
			hb := &HeartbeatHandler{Queries: mock}

			w := httptest.NewRecorder()
			hb.Ping(w, bearerReqBody(http.MethodPost, "/api/heartbeat", apiKey.String(), tt.body))

			assert.Equal(t, http.StatusBadRequest, w.Code)
			assert.False(t, recordCalled, "heartbeat must not be recorded for a malformed body")
			assert.Empty(t, mock.insertedEvents)
			assert.Empty(t, mock.enqueuedAlerts)
		})
	}
}

// TestPing_ServiceMessage_TrailingDataAccepted pins deliberately lenient
// behaviour: json.Decoder stops at the end of the first JSON value, so trailing
// bytes are ignored rather than rejected. decodeAndValidate in servers.go does
// the same, and the heartbeat path should not be stricter than the
// authenticated endpoints.
func TestPing_ServiceMessage_TrailingDataAccepted(t *testing.T) {
	apiKey := uuid.New()
	monitor := activeHeartbeatRow(apiKey, "active")
	mock := &mockHeartbeatQuerier{
		recordHeartbeatFn: func(_ context.Context, _ uuid.UUID) (sqlc.RecordHeartbeatRow, error) {
			return monitor, nil
		},
	}
	hb := &HeartbeatHandler{Queries: mock}

	w := httptest.NewRecorder()
	hb.Ping(w, bearerReqBody(http.MethodPost, "/api/heartbeat", apiKey.String(), `{"message":"ok"}trailing`))

	assert.Equal(t, http.StatusOK, w.Code)
	events := eventsOfType(mock.insertedEvents, sqlc.MonitorEventCustom)
	require.Len(t, events, 1)
	assert.Equal(t, "ok", events[0].ServiceMessage.String)
}

// TestPing_ServiceMessage_Truncation caps each field at 2000 bytes without
// rejecting the heartbeat, and never splits a multi-byte character.
func TestPing_ServiceMessage_Truncation(t *testing.T) {
	const cap = 2000

	tests := []struct {
		name      string
		message   string
		wantBytes int
	}{
		{"one byte under cap", strings.Repeat("a", cap-1), cap - 1},
		{"exactly at cap", strings.Repeat("a", cap), cap},
		{"one byte over cap", strings.Repeat("a", cap+1), cap},
		{"far over cap", strings.Repeat("a", cap*10), cap},
		{"single byte", "x", 1},
		// "é" is 2 bytes: byte 2000 lands mid-rune, so the cut must back off
		// to 1999 rather than emit half a character.
		{"multi-byte rune straddling the cap", strings.Repeat("a", cap-1) + strings.Repeat("é", 10), cap - 1},
		// 4-byte runes: cap is not a multiple of 4, so the cut backs off further.
		{"four-byte runes straddling the cap", strings.Repeat("😀", cap), cap - (cap % 4)},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			apiKey := uuid.New()
			monitor := activeHeartbeatRow(apiKey, "active")
			mock := &mockHeartbeatQuerier{
				recordHeartbeatFn: func(_ context.Context, _ uuid.UUID) (sqlc.RecordHeartbeatRow, error) {
					return monitor, nil
				},
			}
			hb := &HeartbeatHandler{Queries: mock}

			body, err := json.Marshal(ServiceMonitorMSG{Message: tt.message})
			require.NoError(t, err)

			w := httptest.NewRecorder()
			hb.Ping(w, bearerReqBody(http.MethodPost, "/api/heartbeat", apiKey.String(), string(body)))

			require.Equal(t, http.StatusOK, w.Code, "over-long input truncates, never rejects")

			events := eventsOfType(mock.insertedEvents, sqlc.MonitorEventCustom)
			require.Len(t, events, 1)

			got := events[0].ServiceMessage.String
			assert.Equal(t, tt.wantBytes, len(got), "byte length after truncation")
			assert.LessOrEqual(t, len(got), cap)
			assert.True(t, utf8.ValidString(got), "truncation must not split a rune")
			assert.True(t, strings.HasPrefix(tt.message, got), "truncation must be a prefix of the input")
		})
	}
}

// TestPing_ServiceMessage_StatusTruncated confirms the cap applies to status
// too, not just message.
func TestPing_ServiceMessage_StatusTruncated(t *testing.T) {
	apiKey := uuid.New()
	monitor := activeHeartbeatRow(apiKey, "active")
	mock := &mockHeartbeatQuerier{
		recordHeartbeatFn: func(_ context.Context, _ uuid.UUID) (sqlc.RecordHeartbeatRow, error) {
			return monitor, nil
		},
	}
	hb := &HeartbeatHandler{Queries: mock}

	body, err := json.Marshal(ServiceMonitorMSG{Status: strings.Repeat("s", 5000)})
	require.NoError(t, err)

	w := httptest.NewRecorder()
	hb.Ping(w, bearerReqBody(http.MethodPost, "/api/heartbeat", apiKey.String(), string(body)))

	require.Equal(t, http.StatusOK, w.Code)
	events := eventsOfType(mock.insertedEvents, sqlc.MonitorEventCustom)
	require.Len(t, events, 1)
	assert.Equal(t, 2000, len(events[0].ServiceStatus.String))
}

// TestPing_ServiceMessage_TransitionInteraction proves the custom path is
// additive: a heartbeat that both changes state and carries a message produces
// the transition event/alert *and* the custom one, neither clobbering the other.
func TestPing_ServiceMessage_TransitionInteraction(t *testing.T) {
	tests := []struct {
		name              string
		previousStatus    string
		wantTransitionEvt string // "" = no transition event
		wantTransitionAlt string // "" = no transition alert
	}{
		{
			name:              "pending to active logs first_ping plus custom",
			previousStatus:    "pending",
			wantTransitionEvt: sqlc.MonitorEventFirstPing,
		},
		{
			name:              "down to active logs recovery plus custom, and both alerts",
			previousStatus:    "down",
			wantTransitionEvt: sqlc.MonitorEventRecovery,
			wantTransitionAlt: sqlc.AlertTypeRecovery,
		},
		{
			name:           "active to active logs only custom",
			previousStatus: "active",
		},
		{
			name:           "paused monitor still reports its message",
			previousStatus: "paused",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			apiKey := uuid.New()
			monitor := activeHeartbeatRow(apiKey, tt.previousStatus)
			mock := &mockHeartbeatQuerier{
				recordHeartbeatFn: func(_ context.Context, _ uuid.UUID) (sqlc.RecordHeartbeatRow, error) {
					return monitor, nil
				},
			}
			hb := &HeartbeatHandler{Queries: mock}

			w := httptest.NewRecorder()
			hb.Ping(w, bearerReqBody(http.MethodPost, "/api/heartbeat", apiKey.String(),
				`{"message":"disk 91% full","status":"warning"}`))

			require.Equal(t, http.StatusOK, w.Code)

			// The custom event/alert always fires, whatever the transition was.
			custom := eventsOfType(mock.insertedEvents, sqlc.MonitorEventCustom)
			require.Len(t, custom, 1)
			assert.Equal(t, "disk 91% full", custom[0].ServiceMessage.String)
			assert.Len(t, alertsOfType(mock.enqueuedAlerts, sqlc.AlertTypeCustom), 1)

			if tt.wantTransitionEvt != "" {
				transition := eventsOfType(mock.insertedEvents, tt.wantTransitionEvt)
				require.Len(t, transition, 1, "transition event should still be logged")
				// Transition rows never carry service text.
				assert.False(t, transition[0].ServiceMessage.Valid)
				assert.False(t, transition[0].ServiceStatus.Valid)
				assert.Len(t, mock.insertedEvents, 2)
			} else {
				assert.Len(t, mock.insertedEvents, 1, "only the custom event expected")
			}

			if tt.wantTransitionAlt != "" {
				recovery := alertsOfType(mock.enqueuedAlerts, tt.wantTransitionAlt)
				require.Len(t, recovery, 1, "transition alert should still be enqueued")
				assert.False(t, recovery[0].ServiceMessage.Valid)
				assert.False(t, recovery[0].ServiceStatus.Valid)
				assert.Len(t, mock.enqueuedAlerts, 2)
			} else {
				assert.Len(t, mock.enqueuedAlerts, 1, "only the custom alert expected")
			}
		})
	}
}

// TestPing_ServiceMessage_NotAttemptedOnHeartbeatFailure ensures a message is
// dropped when the heartbeat itself fails — there is no monitor to attach it to.
func TestPing_ServiceMessage_NotAttemptedOnHeartbeatFailure(t *testing.T) {
	tests := []struct {
		name     string
		err      error
		wantCode int
	}{
		{"monitor not found", pgx.ErrNoRows, http.StatusNotFound},
		{"database error", fmt.Errorf("connection refused"), http.StatusInternalServerError},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			apiKey := uuid.New()
			mock := &mockHeartbeatQuerier{
				recordHeartbeatFn: func(_ context.Context, _ uuid.UUID) (sqlc.RecordHeartbeatRow, error) {
					return sqlc.RecordHeartbeatRow{}, tt.err
				},
			}
			hb := &HeartbeatHandler{Queries: mock}

			w := httptest.NewRecorder()
			hb.Ping(w, bearerReqBody(http.MethodPost, "/api/heartbeat", apiKey.String(),
				`{"message":"db pool exhausted","status":"error"}`))

			assert.Equal(t, tt.wantCode, w.Code)
			assert.Empty(t, mock.insertedEvents)
			assert.Empty(t, mock.enqueuedAlerts)
		})
	}
}

// TestPing_ServiceMessage_PersistenceFailuresStillReturn200 keeps the custom
// path best-effort, matching how transition events and alerts already behave:
// losing the log row must never fail a heartbeat that actually arrived.
func TestPing_ServiceMessage_PersistenceFailuresStillReturn200(t *testing.T) {
	tests := []struct {
		name       string
		eventErr   error
		enqueueErr error
	}{
		{"event insert fails", fmt.Errorf("insert failed"), nil},
		{"alert enqueue fails", nil, fmt.Errorf("enqueue failed")},
		{"both fail", fmt.Errorf("insert failed"), fmt.Errorf("enqueue failed")},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			apiKey := uuid.New()
			monitor := activeHeartbeatRow(apiKey, "active")
			mock := &mockHeartbeatQuerier{
				recordHeartbeatFn: func(_ context.Context, _ uuid.UUID) (sqlc.RecordHeartbeatRow, error) {
					return monitor, nil
				},
				insertMonitorEventFn: func(_ context.Context, _ sqlc.InsertMonitorEventParams) error {
					return tt.eventErr
				},
				enqueueAlertFn: func(_ context.Context, _ sqlc.EnqueueAlertParams) (sqlc.AlertQueue, error) {
					return sqlc.AlertQueue{}, tt.enqueueErr
				},
			}
			hb := &HeartbeatHandler{Queries: mock}

			w := httptest.NewRecorder()
			hb.Ping(w, bearerReqBody(http.MethodPost, "/api/heartbeat", apiKey.String(),
				`{"message":"upstream slow","status":"warning"}`))

			require.Equal(t, http.StatusOK, w.Code)
			// Both were still attempted — a failure in one must not skip the other.
			assert.Len(t, eventsOfType(mock.insertedEvents, sqlc.MonitorEventCustom), 1)
			assert.Len(t, alertsOfType(mock.enqueuedAlerts, sqlc.AlertTypeCustom), 1)

			var body map[string]string
			require.NoError(t, json.NewDecoder(w.Body).Decode(&body))
			assert.Equal(t, "active", body["status"])
		})
	}
}

// TestPing_ServiceMessage_OversizedBodyRejected checks the 1 MB read guard.
// This is the one size case that rejects rather than truncates: the per-field
// cap can only be applied to a body that was decodable in the first place.
func TestPing_ServiceMessage_OversizedBodyRejected(t *testing.T) {
	apiKey := uuid.New()
	mock := &mockHeartbeatQuerier{
		recordHeartbeatFn: func(_ context.Context, _ uuid.UUID) (sqlc.RecordHeartbeatRow, error) {
			return activeHeartbeatRow(apiKey, "active"), nil
		},
	}
	hb := &HeartbeatHandler{Queries: mock}

	body, err := json.Marshal(ServiceMonitorMSG{Message: strings.Repeat("a", (1<<20)+1)})
	require.NoError(t, err)

	w := httptest.NewRecorder()
	hb.Ping(w, bearerReqBody(http.MethodPost, "/api/heartbeat", apiKey.String(), string(body)))

	assert.Equal(t, http.StatusBadRequest, w.Code)
	assert.Empty(t, mock.insertedEvents)
	assert.Empty(t, mock.enqueuedAlerts)
}

// --- Service-reported message rate limiting (5-minute cooldown) tests ---

// TestPing_ServiceMessage_RateLimitOutcomes covers the three outcomes of the
// cooldown claim. Only a granted window writes anything; a throttled window and
// a broken claim query both skip the report, and none of them may affect the
// heartbeat's own 200.
func TestPing_ServiceMessage_RateLimitOutcomes(t *testing.T) {
	tests := []struct {
		name      string
		claim     sqlc.TryClaimErrorMessageSlotRow
		claimErr  error
		wantWrite bool
	}{
		{
			name:      "window granted logs and alerts",
			claim:     claimGranted,
			wantWrite: true,
		},
		{
			name:      "inside cooldown skips both",
			claim:     claimThrottled,
			wantWrite: false,
		},
		{
			// Fail-closed: an unevaluable cooldown must not become an open door,
			// or a struggling DB turns every heartbeat into an alert.
			name:      "claim query error fails closed",
			claimErr:  fmt.Errorf("connection refused"),
			wantWrite: false,
		},
		{
			// Defensive: a NULL 'claimed' should read as "not granted" rather
			// than panic or silently pass.
			name:      "invalid claimed value fails closed",
			claim:     sqlc.TryClaimErrorMessageSlotRow{},
			wantWrite: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			apiKey := uuid.New()
			monitor := activeHeartbeatRow(apiKey, "active")
			mock := &mockHeartbeatQuerier{
				recordHeartbeatFn: func(_ context.Context, _ uuid.UUID) (sqlc.RecordHeartbeatRow, error) {
					return monitor, nil
				},
				tryClaimFn: func(_ context.Context, _ uuid.UUID) (sqlc.TryClaimErrorMessageSlotRow, error) {
					return tt.claim, tt.claimErr
				},
			}
			hb := &HeartbeatHandler{Queries: mock}

			w := httptest.NewRecorder()
			hb.Ping(w, bearerReqBody(http.MethodPost, "/api/heartbeat", apiKey.String(),
				`{"message":"db pool exhausted","status":"error"}`))

			require.Equal(t, http.StatusOK, w.Code, "heartbeat itself must succeed regardless")
			require.Equal(t, []uuid.UUID{monitor.ID}, mock.claimCalls, "claim runs once, for the pinging monitor")

			wantCount := 0
			if tt.wantWrite {
				wantCount = 1
			}
			assert.Len(t, eventsOfType(mock.insertedEvents, sqlc.MonitorEventCustom), wantCount)
			assert.Len(t, alertsOfType(mock.enqueuedAlerts, sqlc.AlertTypeCustom), wantCount)
		})
	}
}

// TestPing_ServiceMessage_RateLimitSkippedWithoutReport keeps ordinary
// heartbeats free of the extra query: the cooldown is only consulted when a
// heartbeat actually carries something to report.
func TestPing_ServiceMessage_RateLimitSkippedWithoutReport(t *testing.T) {
	tests := []struct {
		name string
		body string
	}{
		{"no body", ""},
		{"empty object", `{}`},
		{"explicitly empty fields", `{"message":"","status":""}`},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			apiKey := uuid.New()
			mock := &mockHeartbeatQuerier{
				recordHeartbeatFn: func(_ context.Context, _ uuid.UUID) (sqlc.RecordHeartbeatRow, error) {
					return activeHeartbeatRow(apiKey, "active"), nil
				},
			}
			hb := &HeartbeatHandler{Queries: mock}

			w := httptest.NewRecorder()
			hb.Ping(w, bearerReqBody(http.MethodPost, "/api/heartbeat", apiKey.String(), tt.body))

			require.Equal(t, http.StatusOK, w.Code)
			assert.Empty(t, mock.claimCalls, "cooldown must not be consulted when nothing was reported")
		})
	}
}

// TestPing_ServiceMessage_RateLimitDoesNotGateTransitions pins the boundary of
// the rate limit: it throttles service-reported reports only. A state change is
// a distinct, far rarer event and must still be logged and alerted while a
// monitor's custom reports are in cooldown.
func TestPing_ServiceMessage_RateLimitDoesNotGateTransitions(t *testing.T) {
	apiKey := uuid.New()
	monitor := activeHeartbeatRow(apiKey, sqlc.MonitorStatusDown)
	mock := &mockHeartbeatQuerier{
		recordHeartbeatFn: func(_ context.Context, _ uuid.UUID) (sqlc.RecordHeartbeatRow, error) {
			return monitor, nil
		},
		tryClaimFn: func(_ context.Context, _ uuid.UUID) (sqlc.TryClaimErrorMessageSlotRow, error) {
			return claimThrottled, nil
		},
	}
	hb := &HeartbeatHandler{Queries: mock}

	w := httptest.NewRecorder()
	hb.Ping(w, bearerReqBody(http.MethodPost, "/api/heartbeat", apiKey.String(),
		`{"message":"still degraded","status":"warning"}`))

	require.Equal(t, http.StatusOK, w.Code)
	assert.Len(t, eventsOfType(mock.insertedEvents, sqlc.MonitorEventRecovery), 1, "recovery event is not rate limited")
	assert.Len(t, alertsOfType(mock.enqueuedAlerts, sqlc.AlertTypeRecovery), 1, "recovery alert is not rate limited")
	assert.Empty(t, eventsOfType(mock.insertedEvents, sqlc.MonitorEventCustom))
	assert.Empty(t, alertsOfType(mock.enqueuedAlerts, sqlc.AlertTypeCustom))
}

// TestPing_ServiceMessage_RateLimitUnderConcurrency models the real contention
// case: a burst of reporting heartbeats for one monitor where the DB grants the
// window exactly once. Only that heartbeat may write, no matter the interleaving.
func TestPing_ServiceMessage_RateLimitUnderConcurrency(t *testing.T) {
	const heartbeats = 20

	apiKey := uuid.New()
	monitor := activeHeartbeatRow(apiKey, "active")
	var claims atomic.Int32
	mock := &mockHeartbeatQuerier{
		recordHeartbeatFn: func(_ context.Context, _ uuid.UUID) (sqlc.RecordHeartbeatRow, error) {
			return monitor, nil
		},
		// Stands in for the UPDATE ... FOR UPDATE window claim, which Postgres
		// serializes per monitor row: the first caller wins, the rest are counted.
		tryClaimFn: func(_ context.Context, _ uuid.UUID) (sqlc.TryClaimErrorMessageSlotRow, error) {
			if claims.Add(1) == 1 {
				return claimGranted, nil
			}
			return claimThrottled, nil
		},
	}
	hb := &HeartbeatHandler{Queries: mock}

	var wg sync.WaitGroup
	for range heartbeats {
		wg.Add(1)
		go func() {
			defer wg.Done()
			w := httptest.NewRecorder()
			hb.Ping(w, bearerReqBody(http.MethodPost, "/api/heartbeat", apiKey.String(),
				`{"message":"queue depth 4000","status":"error"}`))
			assert.Equal(t, http.StatusOK, w.Code)
		}()
	}
	wg.Wait()

	assert.Len(t, mock.claimCalls, heartbeats, "every reporting heartbeat consults the cooldown")
	assert.Len(t, eventsOfType(mock.insertedEvents, sqlc.MonitorEventCustom), 1)
	assert.Len(t, alertsOfType(mock.enqueuedAlerts, sqlc.AlertTypeCustom), 1)
}

// TestTruncateUTF8 exercises the helper directly at its boundaries, including
// inputs the handler-level tests cannot easily construct.
func TestTruncateUTF8(t *testing.T) {
	tests := []struct {
		name     string
		in       string
		maxBytes int
		want     string
	}{
		{"empty string", "", 10, ""},
		{"under limit", "abc", 10, "abc"},
		{"exactly at limit", "abcde", 5, "abcde"},
		{"one over limit", "abcdef", 5, "abcde"},
		{"zero limit", "abc", 0, ""},
		{"cuts before a two-byte rune", "abcé", 4, "abc"},
		{"keeps a whole two-byte rune", "abcé", 5, "abcé"},
		{"cuts before a four-byte rune", "ab😀", 4, "ab"},
		{"all multi-byte, cut mid-rune", "😀😀", 5, "😀"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := truncateUTF8(tt.in, tt.maxBytes)
			assert.Equal(t, tt.want, got)
			assert.True(t, utf8.ValidString(got))
			assert.LessOrEqual(t, len(got), tt.maxBytes)
		})
	}
}

// TestNullableText documents the empty-string-to-NULL mapping the service
// columns rely on.
func TestNullableText(t *testing.T) {
	assert.False(t, nullableText("").Valid, "empty string maps to NULL")
	assert.Equal(t, "", nullableText("").String)

	got := nullableText("reported")
	assert.True(t, got.Valid)
	assert.Equal(t, "reported", got.String)

	// Whitespace is content, not absence.
	assert.True(t, nullableText(" ").Valid)
}

// TestServiceMonitorMSG_Reported is the trigger predicate in isolation.
func TestServiceMonitorMSG_Reported(t *testing.T) {
	assert.False(t, ServiceMonitorMSG{}.reported())
	assert.False(t, ServiceMonitorMSG{Message: "", Status: ""}.reported())
	assert.True(t, ServiceMonitorMSG{Message: "m"}.reported())
	assert.True(t, ServiceMonitorMSG{Status: "s"}.reported())
	assert.True(t, ServiceMonitorMSG{Message: "m", Status: "s"}.reported())
	assert.True(t, ServiceMonitorMSG{Message: " "}.reported(), "whitespace is not trimmed")
}
