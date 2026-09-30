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
	getMonitorStatusByAPIKeyFn func(ctx context.Context, apiKey uuid.UUID) (string, error)
	recordHeartbeatFn          func(ctx context.Context, apiKey uuid.UUID) (sqlc.RecordHeartbeatRow, error)
	insertMonitorEventFn       func(ctx context.Context, arg sqlc.InsertMonitorEventParams) error
	recordedHeartbeats         []sqlc.RecordHeartbeatParams
	insertedEvents             []sqlc.InsertMonitorEventParams
}

func (m *mockHeartbeatQuerier) GetMonitorStatusByAPIKey(ctx context.Context, apiKey uuid.UUID) (string, error) {
	if m.getMonitorStatusByAPIKeyFn != nil {
		return m.getMonitorStatusByAPIKeyFn(ctx, apiKey)
	}
	return "", pgx.ErrNoRows
}

func (m *mockHeartbeatQuerier) RecordHeartbeat(ctx context.Context, arg sqlc.RecordHeartbeatParams) (sqlc.RecordHeartbeatRow, error) {
	m.recordedHeartbeats = append(m.recordedHeartbeats, arg)
	return m.recordHeartbeatFn(ctx, arg.ApiKey)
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
	attempts := 0
	hb := &HeartbeatHandler{Queries: &mockHeartbeatQuerier{
		recordHeartbeatFn: func(_ context.Context, _ uuid.UUID) (sqlc.RecordHeartbeatRow, error) {
			attempts++
			return sqlc.RecordHeartbeatRow{}, pgx.ErrNoRows
		},
	}}

	w := httptest.NewRecorder()
	hb.Ping(w, bearerReq(http.MethodGet, "/api/heartbeat", uuid.New().String()))

	assert.Equal(t, http.StatusNotFound, w.Code)
	assert.Contains(t, w.Body.String(), "monitor not found")
	assert.Equal(t, 1, attempts, "missing monitors must not be retried")
}

func TestPing_DBError_NonRecoveryDoesNotRetry(t *testing.T) {
	attempts := 0
	statusChecks := 0
	hb := &HeartbeatHandler{Queries: &mockHeartbeatQuerier{
		recordHeartbeatFn: func(_ context.Context, _ uuid.UUID) (sqlc.RecordHeartbeatRow, error) {
			attempts++
			return sqlc.RecordHeartbeatRow{}, fmt.Errorf("connection refused")
		},
		getMonitorStatusByAPIKeyFn: func(_ context.Context, _ uuid.UUID) (string, error) {
			statusChecks++
			return sqlc.MonitorStatusActive, nil
		},
	}}

	w := httptest.NewRecorder()
	hb.Ping(w, bearerReq(http.MethodGet, "/api/heartbeat", uuid.New().String()))

	assert.Equal(t, http.StatusInternalServerError, w.Code)
	assert.Contains(t, w.Body.String(), "internal error")
	assert.Equal(t, 1, attempts, "ordinary heartbeat failures must not be retried")
	assert.Equal(t, 1, statusChecks)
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

// Event logging must remain bounded after the heartbeat commits.
func TestPing_EventLogBlocking_DoesNotDeadlockHeartbeat(t *testing.T) {
	apiKey := uuid.New()
	monitor := activeHeartbeatRow(apiKey, "down")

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
	}
	hb := &HeartbeatHandler{Queries: mock}

	start := time.Now()
	w := httptest.NewRecorder()
	hb.Ping(w, bearerReq(http.MethodPost, "/api/heartbeat", apiKey.String()))
	elapsed := time.Since(start)

	assert.Equal(t, http.StatusOK, w.Code, "heartbeat must return 200 even when event-log insert hangs")
	assert.GreaterOrEqual(t, elapsed, 4*time.Second, "event insert should wait for the configured timeout")
	assert.Less(t, elapsed, 8*time.Second, "handler latency must be bounded by the event-log WithTimeout")
}

func TestPing_AtomicRecoveryFailure_SucceedsOnFifthRetry(t *testing.T) {
	apiKey := uuid.New()
	monitor := activeHeartbeatRow(apiKey, "down")
	attempts := 0

	mock := &mockHeartbeatQuerier{
		getMonitorStatusByAPIKeyFn: func(_ context.Context, _ uuid.UUID) (string, error) {
			return sqlc.MonitorStatusDown, nil
		},
		recordHeartbeatFn: func(_ context.Context, _ uuid.UUID) (sqlc.RecordHeartbeatRow, error) {
			attempts++
			if attempts <= recoveryHeartbeatRetryLimit {
				return sqlc.RecordHeartbeatRow{}, fmt.Errorf("simulated atomic recovery failure")
			}
			return monitor, nil
		},
	}
	hb := &HeartbeatHandler{Queries: mock}

	w := httptest.NewRecorder()
	hb.Ping(w, bearerReq(http.MethodPost, "/api/heartbeat", apiKey.String()))

	assert.Equal(t, http.StatusOK, w.Code)
	assert.Equal(t, recoveryHeartbeatRetryLimit+1, attempts, "the fifth retry should be attempted")
	require.Len(t, mock.recordedHeartbeats, recoveryHeartbeatRetryLimit+1)
	for _, attempt := range mock.recordedHeartbeats[1:] {
		assert.Equal(t, mock.recordedHeartbeats[0].HeartbeatAt, attempt.HeartbeatAt,
			"every retry must preserve the original heartbeat receive time")
	}
	require.Len(t, mock.insertedEvents, 1)
	assert.Equal(t, sqlc.MonitorEventRecovery, mock.insertedEvents[0].EventType)
}

func TestPing_AtomicRecoveryFailure_Returns500AfterFiveRetries(t *testing.T) {
	attempts := 0
	statusChecks := 0

	mock := &mockHeartbeatQuerier{
		getMonitorStatusByAPIKeyFn: func(_ context.Context, _ uuid.UUID) (string, error) {
			statusChecks++
			return sqlc.MonitorStatusDown, nil
		},
		recordHeartbeatFn: func(_ context.Context, _ uuid.UUID) (sqlc.RecordHeartbeatRow, error) {
			attempts++
			return sqlc.RecordHeartbeatRow{}, fmt.Errorf("simulated atomic recovery failure")
		},
	}
	hb := &HeartbeatHandler{Queries: mock}

	w := httptest.NewRecorder()
	hb.Ping(w, bearerReq(http.MethodPost, "/api/heartbeat", uuid.New().String()))

	assert.Equal(t, http.StatusInternalServerError, w.Code)
	assert.Contains(t, w.Body.String(), "internal error")
	assert.Equal(t, recoveryHeartbeatRetryLimit+1, attempts, "initial attempt plus five recovery retries")
	assert.Equal(t, 1, statusChecks, "status only needs to be classified after the initial rollback")
	assert.Empty(t, mock.insertedEvents)
}
