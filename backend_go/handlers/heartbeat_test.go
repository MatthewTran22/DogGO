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

// Transition events belong to the RecordHeartbeat transaction; a second write
// here could duplicate an event or lose it after the heartbeat has committed.
func TestPing_DoesNotWriteEventsOutsideHeartbeatTransaction(t *testing.T) {
	for _, previous := range []string{"pending", "down", "active", "paused"} {
		t.Run(previous, func(t *testing.T) {
			apiKey := uuid.New()
			monitor := activeHeartbeatRow(apiKey, previous)
			if previous == "paused" {
				monitor.Status = "paused"
			}
			mock := &mockHeartbeatQuerier{
				recordHeartbeatFn: func(context.Context, uuid.UUID) (sqlc.RecordHeartbeatRow, error) {
					return monitor, nil
				},
			}
			w := httptest.NewRecorder()
			(&HeartbeatHandler{Queries: mock}).Ping(w, bearerReq(http.MethodPost, "/api/heartbeat", apiKey.String()))
			require.Equal(t, http.StatusOK, w.Code)
			require.Len(t, mock.recordedHeartbeats, 1)
			require.Empty(t, mock.insertedEvents, "event insertion must be atomic inside RecordHeartbeat")
		})
	}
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
	require.Empty(t, mock.insertedEvents, "RecordHeartbeat commits the event atomically")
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
