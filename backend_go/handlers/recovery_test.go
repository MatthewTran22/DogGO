package handlers

import (
	"context"
	"encoding/json"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/stretchr/testify/require"
	"net/http"
	"testing"
	"time"
	"watchemgo/db/sqlc"
)

// The unknown rule is tested in SQL (TestLivenessFunctions).
func TestMonitorResponsePassesThroughSQLLiveness(t *testing.T) {
	now := time.Now().UTC()
	m := sqlc.MonitorsLive{
		Status:          "active",
		EffectiveStatus: "unknown",
		LastPingAt:      pgtype.Timestamptz{Time: now.Add(-time.Hour), Valid: true},
		DueAt:           pgtype.Timestamptz{Time: now.Add(-50 * time.Minute), Valid: true},
		DeadlineAt:      pgtype.Timestamptz{Time: now.Add(24 * time.Minute), Valid: true},
	}
	got := toMonitorResponse(m)
	require.Equal(t, "unknown", got.Status, "the effective status, not the stored one")
	require.Equal(t, m.LastPingAt.Time, *got.LastPingAt)
	require.Equal(t, m.DueAt.Time, *got.DueAt)
	require.Equal(t, m.DeadlineAt.Time, *got.DeadlineAt)

	pending := toMonitorResponse(sqlc.MonitorsLive{Status: "pending", EffectiveStatus: "pending"})
	require.Nil(t, pending.DueAt, "no heartbeat yet: no due time")
	require.Nil(t, pending.DeadlineAt)
}

// An ignored delayed request must not fabricate a recovery in the event log.
func TestPingIgnoredOlderHeartbeatDoesNotLogRecovery(t *testing.T) {
	key := uuid.New()
	row := activeHeartbeatRow(key, "down")
	row.Status = "down"
	q := &mockHeartbeatQuerier{recordHeartbeatFn: func(context.Context, uuid.UUID) (sqlc.RecordHeartbeatRow, error) { return row, nil }}
	h := HeartbeatHandler{Queries: q}
	w := serve(h.Ping, bearerReq(http.MethodPost, "/api/heartbeat", key.String()))
	require.Equal(t, http.StatusOK, w.Code)
	require.Contains(t, w.Body.String(), `"status":"down"`)
	require.Empty(t, q.insertedEvents, "an unchanged down state is not a recovery")
}

func TestMonitorPageShowsCoverageForOwnerAndPublicViewers(t *testing.T) {
	for _, isOwner := range []bool{false, true} {
		now := time.Now().UTC()
		q := &mockMonitorPageQuerier{getPageFn: func(context.Context, sqlc.GetMonitorPageParams) (sqlc.GetMonitorPageRow, error) {
			return sqlc.GetMonitorPageRow{ID: monitorPageTestID, Name: "outage", EffectiveStatus: "unknown", DeadlineAt: pgtype.Timestamptz{Time: now.Add(24 * time.Minute), Valid: true}, MonitoringGapStartedAt: pgtype.Timestamptz{Time: now.Add(-30 * time.Minute), Valid: true}, MonitoringGapEndedAt: pgtype.Timestamptz{Time: now, Valid: true}, IsOwner: pgtype.Bool{Bool: isOwner, Valid: true}, ObservedAt: now}, nil
		}}
		w := serve((&MonitorPageHandler{Queries: q}).Show, monitorPageRequest(http.MethodGet, "", isOwner, ""))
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
