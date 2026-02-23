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
	recordHeartbeatFn func(ctx context.Context, apiKey uuid.UUID) (sqlc.Monitor, error)
}

func (m *mockHeartbeatQuerier) RecordHeartbeat(ctx context.Context, apiKey uuid.UUID) (sqlc.Monitor, error) {
	return m.recordHeartbeatFn(ctx, apiKey)
}

// --- helpers ---

func bearerReq(method, target, apiKey string) *http.Request {
	req := httptest.NewRequest(method, target, nil)
	if apiKey != "" {
		req.Header.Set("Authorization", "Bearer "+apiKey)
	}
	return req
}

func activeMonitor(apiKey uuid.UUID) sqlc.Monitor {
	return sqlc.Monitor{
		ID:          uuid.New(),
		ApiKey:      apiKey,
		UserID:      uuid.New(),
		Name:        "prod-api",
		IntervalSec: 60,
		GracePeriod: 3,
		Status:      "active",
		LastPingAt:  pgtype.Timestamptz{Time: time.Now().UTC(), Valid: true},
		CreatedAt:   time.Now().UTC(),
	}
}

// --- Ping handler tests ---

func TestPing_Success_GET(t *testing.T) {
	apiKey := uuid.New()
	monitor := activeMonitor(apiKey)

	var capturedKey uuid.UUID
	hb := &HeartbeatHandler{Queries: &mockHeartbeatQuerier{
		recordHeartbeatFn: func(_ context.Context, key uuid.UUID) (sqlc.Monitor, error) {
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
	monitor := activeMonitor(apiKey)

	hb := &HeartbeatHandler{Queries: &mockHeartbeatQuerier{
		recordHeartbeatFn: func(_ context.Context, _ uuid.UUID) (sqlc.Monitor, error) {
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
		recordHeartbeatFn: func(_ context.Context, _ uuid.UUID) (sqlc.Monitor, error) {
			return sqlc.Monitor{}, pgx.ErrNoRows
		},
	}}

	w := httptest.NewRecorder()
	hb.Ping(w, bearerReq(http.MethodGet, "/api/heartbeat", uuid.New().String()))

	assert.Equal(t, http.StatusNotFound, w.Code)
	assert.Contains(t, w.Body.String(), "monitor not found")
}

func TestPing_DBError(t *testing.T) {
	hb := &HeartbeatHandler{Queries: &mockHeartbeatQuerier{
		recordHeartbeatFn: func(_ context.Context, _ uuid.UUID) (sqlc.Monitor, error) {
			return sqlc.Monitor{}, fmt.Errorf("connection refused")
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
	monitor := activeMonitor(apiKey)

	timerMgr := NewStaleTimerManager(&mockTimerQuerier{
		updateMonitorStatusFn: func(_ context.Context, _ sqlc.UpdateMonitorStatusParams) error {
			return nil
		},
	})
	defer timerMgr.StopAll()

	hb := &HeartbeatHandler{
		Queries: &mockHeartbeatQuerier{
			recordHeartbeatFn: func(_ context.Context, _ uuid.UUID) (sqlc.Monitor, error) {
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
	// The handler receives the post-transition monitor.
	monitor := activeMonitor(apiKey) // status=active, LastPingAt=now (post-RecordHeartbeat)

	timerMgr := NewStaleTimerManager(&mockTimerQuerier{
		updateMonitorStatusFn: func(_ context.Context, _ sqlc.UpdateMonitorStatusParams) error {
			return nil
		},
	})
	defer timerMgr.StopAll()

	hb := &HeartbeatHandler{
		Queries: &mockHeartbeatQuerier{
			recordHeartbeatFn: func(_ context.Context, _ uuid.UUID) (sqlc.Monitor, error) {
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
	monitor := activeMonitor(apiKey)

	hb := &HeartbeatHandler{
		Queries: &mockHeartbeatQuerier{
			recordHeartbeatFn: func(_ context.Context, _ uuid.UUID) (sqlc.Monitor, error) {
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
			recordHeartbeatFn: func(_ context.Context, _ uuid.UUID) (sqlc.Monitor, error) {
				called = true
				return sqlc.Monitor{}, nil
			},
		},
		MaxJitter: 10 * time.Second, // large jitter so context cancels first
	}

	ctx, cancel := context.WithCancel(context.Background())
	req := httptest.NewRequest(http.MethodGet, "/api/heartbeat", nil).WithContext(ctx)
	req.Header.Set("Authorization", "Bearer "+uuid.New().String())

	// Cancel immediately so jitter select picks up context.Done().
	cancel()

	w := httptest.NewRecorder()
	hb.Ping(w, req)

	assert.False(t, called, "RecordHeartbeat should not be called when context is cancelled during jitter")
}

func TestPing_ZeroJitterSkipsDelay(t *testing.T) {
	apiKey := uuid.New()
	monitor := activeMonitor(apiKey)

	hb := &HeartbeatHandler{
		Queries: &mockHeartbeatQuerier{
			recordHeartbeatFn: func(_ context.Context, _ uuid.UUID) (sqlc.Monitor, error) {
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

func TestPing_NilTimers_Safe(t *testing.T) {
	apiKey := uuid.New()
	monitor := activeMonitor(apiKey)

	hb := &HeartbeatHandler{
		Queries: &mockHeartbeatQuerier{
			recordHeartbeatFn: func(_ context.Context, _ uuid.UUID) (sqlc.Monitor, error) {
				return monitor, nil
			},
		},
		Timers: nil, // nil-safe
	}

	w := httptest.NewRecorder()
	hb.Ping(w, bearerReq(http.MethodPost, "/api/heartbeat", apiKey.String()))

	assert.Equal(t, http.StatusOK, w.Code)
}
