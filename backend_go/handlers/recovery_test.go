package handlers

import (
	"context"
	"encoding/json"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/stretchr/testify/require"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
	"watchemgo/db/sqlc"
)

func TestMonitorResponseDistinguishesUnknownFromDown(t *testing.T) {
	now := time.Now()
	m := sqlc.Monitor{Status: "active", LastPingAt: pgtype.Timestamptz{Time: now.Add(-time.Hour), Valid: true}, TriggerAt: pgtype.Timestamptz{Time: now.Add(-time.Minute), Valid: true}, MonitoringGapStartedAt: pgtype.Timestamptz{Time: now.Add(-30 * time.Minute), Valid: true}, MonitoringGapEndedAt: pgtype.Timestamptz{Time: now, Valid: true}}
	got := toMonitorResponse(m)
	require.Equal(t, "unknown", got.Status)
	require.Equal(t, m.LastPingAt.Time, *got.LastPingAt)
	m.Status = "down"
	require.Equal(t, "down", toMonitorResponse(m).Status)
	m.Status = "active"
	m.TriggerAt.Time = now.Add(3 * time.Hour)
	require.Equal(t, "active", toMonitorResponse(m).Status)
}

// An ignored delayed request must not fabricate a recovery in the event log.
func TestPingIgnoredOlderHeartbeatDoesNotLogRecovery(t *testing.T) {
	key := uuid.New()
	row := activeHeartbeatRow(key, "down")
	row.Status = "down"
	q := &mockHeartbeatQuerier{recordHeartbeatFn: func(context.Context, uuid.UUID) (sqlc.RecordHeartbeatRow, error) { return row, nil }}
	h := HeartbeatHandler{Queries: q}
	w := httptest.NewRecorder()
	h.Ping(w, bearerReq(http.MethodPost, "/api/heartbeat", key.String()))
	require.Equal(t, http.StatusOK, w.Code)
	require.Contains(t, w.Body.String(), `"status":"down"`)
	require.Empty(t, q.insertedEvents, "an unchanged down state is not a recovery")
}

func TestPingCoverageUnavailableReturnsRetryableResponse(t *testing.T) {
	key := uuid.New()
	q := &mockHeartbeatQuerier{recordHeartbeatFn: func(context.Context, uuid.UUID) (sqlc.RecordHeartbeatRow, error) {
		return sqlc.RecordHeartbeatRow{}, &pgconn.PgError{Code: "55000"}
	}}
	h := HeartbeatHandler{Queries: q}
	w := httptest.NewRecorder()
	h.Ping(w, bearerReq(http.MethodPost, "/api/heartbeat", key.String()))
	require.Equal(t, http.StatusServiceUnavailable, w.Code)
	require.Empty(t, q.insertedEvents)
}

func TestMonitorPageShowsCoverageForOwnerAndPublicViewers(t *testing.T) {
	for _, isOwner := range []bool{false, true} {
		now := time.Now().UTC()
		q := &mockMonitorPageQuerier{getPageFn: func(context.Context, sqlc.GetMonitorPageParams) (sqlc.GetMonitorPageRow, error) {
			return sqlc.GetMonitorPageRow{ID: monitorPageTestID, Name: "outage", Status: "active", TriggerAt: pgtype.Timestamptz{Time: now.Add(-time.Minute), Valid: true}, MonitoringGapStartedAt: pgtype.Timestamptz{Time: now.Add(-30 * time.Minute), Valid: true}, MonitoringGapEndedAt: pgtype.Timestamptz{Time: now, Valid: true}, IsOwner: pgtype.Bool{Bool: isOwner, Valid: true}, ObservedAt: now}, nil
		}}
		w := httptest.NewRecorder()
		(&MonitorPageHandler{Queries: q}).Show(w, monitorPageRequest(http.MethodGet, "", isOwner, ""))
		require.Equal(t, http.StatusOK, w.Code)
		var body map[string]any
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &body))
		require.Equal(t, "unknown", body["status"])
		require.NotNil(t, body["monitoring_gap_started_at"])
		require.NotNil(t, body["monitoring_gap_ended_at"])
		require.NotContains(t, body, "api_key")
		require.NotContains(t, body, "user_id")
		require.NotContains(t, body, "notify_email")
	}
}
