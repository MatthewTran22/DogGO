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
	recordHeartbeatFn       func(ctx context.Context, apiKey uuid.UUID) (sqlc.Monitor, error)
	getStaleActiveMonitorFn func(ctx context.Context) ([]sqlc.Monitor, error)
	updateMonitorStatusFn   func(ctx context.Context, arg sqlc.UpdateMonitorStatusParams) error
}

func (m *mockHeartbeatQuerier) RecordHeartbeat(ctx context.Context, apiKey uuid.UUID) (sqlc.Monitor, error) {
	return m.recordHeartbeatFn(ctx, apiKey)
}

func (m *mockHeartbeatQuerier) GetStaleActiveMonitors(ctx context.Context) ([]sqlc.Monitor, error) {
	return m.getStaleActiveMonitorFn(ctx)
}

func (m *mockHeartbeatQuerier) UpdateMonitorStatus(ctx context.Context, arg sqlc.UpdateMonitorStatusParams) error {
	return m.updateMonitorStatusFn(ctx, arg)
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

// --- RunStaleMonitorLoop tests ---

func TestRunStaleMonitorLoop_MarksStaleAsDown(t *testing.T) {
	staleMonitor := sampleMonitor(uuid.New())
	staleMonitor.Status = "active"
	staleMonitor.LastPingAt = pgtype.Timestamptz{Time: time.Now().Add(-10 * time.Minute), Valid: true}

	var updatedIDs []uuid.UUID
	updated := make(chan struct{}, 1)
	hb := &HeartbeatHandler{Queries: &mockHeartbeatQuerier{
		getStaleActiveMonitorFn: func(_ context.Context) ([]sqlc.Monitor, error) {
			return []sqlc.Monitor{staleMonitor}, nil
		},
		updateMonitorStatusFn: func(_ context.Context, arg sqlc.UpdateMonitorStatusParams) error {
			updatedIDs = append(updatedIDs, arg.ID)
			assert.Equal(t, "down", arg.Status)
			assert.Equal(t, staleMonitor.LastPingAt.Time, arg.LastPingAt.Time)
			assert.True(t, arg.LastPingAt.Valid)
			select {
			case updated <- struct{}{}:
			default:
			}
			return nil
		},
	}}

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		hb.RunStaleMonitorLoop(ctx, 10*time.Millisecond)
		close(done)
	}()

	select {
	case <-updated:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for UpdateMonitorStatus to be called")
	}
	cancel()
	<-done

	require.NotEmpty(t, updatedIDs)
	assert.Equal(t, staleMonitor.ID, updatedIDs[0])
}

func TestRunStaleMonitorLoop_NoStaleMonitors(t *testing.T) {
	updateCalled := false
	queried := make(chan struct{}, 1)
	hb := &HeartbeatHandler{Queries: &mockHeartbeatQuerier{
		getStaleActiveMonitorFn: func(_ context.Context) ([]sqlc.Monitor, error) {
			select {
			case queried <- struct{}{}:
			default:
			}
			return []sqlc.Monitor{}, nil
		},
		updateMonitorStatusFn: func(_ context.Context, _ sqlc.UpdateMonitorStatusParams) error {
			updateCalled = true
			return nil
		},
	}}

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		hb.RunStaleMonitorLoop(ctx, 10*time.Millisecond)
		close(done)
	}()

	select {
	case <-queried:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for GetStaleActiveMonitors to be called")
	}
	cancel()
	<-done

	assert.False(t, updateCalled)
}

func TestRunStaleMonitorLoop_GetStaleError_Continues(t *testing.T) {
	calls := 0
	retriedTwice := make(chan struct{}, 1)
	hb := &HeartbeatHandler{Queries: &mockHeartbeatQuerier{
		getStaleActiveMonitorFn: func(_ context.Context) ([]sqlc.Monitor, error) {
			calls++
			if calls >= 2 {
				select {
				case retriedTwice <- struct{}{}:
				default:
				}
			}
			return nil, fmt.Errorf("db down")
		},
		updateMonitorStatusFn: func(_ context.Context, _ sqlc.UpdateMonitorStatusParams) error {
			t.Fatal("should not be called on query error")
			return nil
		},
	}}

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		hb.RunStaleMonitorLoop(ctx, 10*time.Millisecond)
		close(done)
	}()

	select {
	case <-retriedTwice:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for GetStaleActiveMonitors to be called twice")
	}
	cancel()
	<-done

	// Should have retried multiple times despite errors.
	assert.GreaterOrEqual(t, calls, 2)
}

func TestRunStaleMonitorLoop_UpdateError_ContinuesOthers(t *testing.T) {
	m1 := sampleMonitor(uuid.New())
	m1.Status = "active"
	m1.LastPingAt = pgtype.Timestamptz{Time: time.Now().Add(-10 * time.Minute), Valid: true}
	m2 := sampleMonitor(uuid.New())
	m2.Status = "active"
	m2.LastPingAt = pgtype.Timestamptz{Time: time.Now().Add(-10 * time.Minute), Valid: true}

	var attempted []uuid.UUID
	bothAttempted := make(chan struct{}, 1)
	hb := &HeartbeatHandler{Queries: &mockHeartbeatQuerier{
		getStaleActiveMonitorFn: func(_ context.Context) ([]sqlc.Monitor, error) {
			return []sqlc.Monitor{m1, m2}, nil
		},
		updateMonitorStatusFn: func(_ context.Context, arg sqlc.UpdateMonitorStatusParams) error {
			attempted = append(attempted, arg.ID)
			if len(attempted) >= 2 {
				select {
				case bothAttempted <- struct{}{}:
				default:
				}
			}
			if arg.ID == m1.ID {
				return fmt.Errorf("db error")
			}
			return nil
		},
	}}

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		hb.RunStaleMonitorLoop(ctx, 10*time.Millisecond)
		close(done)
	}()

	select {
	case <-bothAttempted:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for both monitors to be attempted")
	}
	cancel()
	<-done

	// Both monitors should have been attempted despite m1 failing.
	assert.Contains(t, attempted, m1.ID)
	assert.Contains(t, attempted, m2.ID)
}

func TestRunStaleMonitorLoop_RespectsContextCancel(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel() // Cancel immediately.

	hb := &HeartbeatHandler{Queries: &mockHeartbeatQuerier{
		getStaleActiveMonitorFn: func(_ context.Context) ([]sqlc.Monitor, error) {
			t.Fatal("should not be called after cancel")
			return nil, nil
		},
	}}

	done := make(chan struct{})
	go func() {
		hb.RunStaleMonitorLoop(ctx, 10*time.Millisecond)
		close(done)
	}()

	select {
	case <-done:
		// Good — exited promptly.
	case <-time.After(1 * time.Second):
		t.Fatal("RunStaleMonitorLoop did not exit after context cancel")
	}
}

func TestRunStaleMonitorLoop_PassesLastPingAt_TOCTOU(t *testing.T) {
	pingTime := time.Now().Add(-5 * time.Minute).UTC()
	stale := sampleMonitor(uuid.New())
	stale.Status = "active"
	stale.LastPingAt = pgtype.Timestamptz{Time: pingTime, Valid: true}

	updated := make(chan struct{}, 1)
	hb := &HeartbeatHandler{Queries: &mockHeartbeatQuerier{
		getStaleActiveMonitorFn: func(_ context.Context) ([]sqlc.Monitor, error) {
			return []sqlc.Monitor{stale}, nil
		},
		updateMonitorStatusFn: func(_ context.Context, arg sqlc.UpdateMonitorStatusParams) error {
			// Verify the TOCTOU guard: LastPingAt must match what GetStaleActiveMonitors returned.
			assert.Equal(t, pingTime, arg.LastPingAt.Time)
			assert.True(t, arg.LastPingAt.Valid)
			select {
			case updated <- struct{}{}:
			default:
			}
			return nil
		},
	}}

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		hb.RunStaleMonitorLoop(ctx, 10*time.Millisecond)
		close(done)
	}()

	select {
	case <-updated:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for UpdateMonitorStatus to be called")
	}
	cancel()
	<-done
}
