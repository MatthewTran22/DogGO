package handlers

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"watchemgo/db/sqlc"
)

type mockUptimeQuerier struct {
	pageErr  error
	rows     []sqlc.GetMonitorUptimeDaysRow
	daysErr  error
	gotDays  *sqlc.GetMonitorUptimeDaysParams
	daysCall int
}

func (m *mockUptimeQuerier) GetMonitorPage(context.Context, sqlc.GetMonitorPageParams) (sqlc.GetMonitorPageRow, error) {
	return sqlc.GetMonitorPageRow{ID: monitorPageTestID}, m.pageErr
}

func (m *mockUptimeQuerier) GetMonitorUptimeDays(_ context.Context, arg sqlc.GetMonitorUptimeDaysParams) ([]sqlc.GetMonitorUptimeDaysRow, error) {
	m.daysCall++
	m.gotDays = &arg
	return m.rows, m.daysErr
}

func uptimeRequest(authenticated bool, query string) *http.Request {
	r := monitorPageRequest(http.MethodGet, "/uptime", authenticated, "")
	r.URL.RawQuery = query
	return r
}

func day(s string) pgtype.Date {
	t, _ := time.Parse(time.DateOnly, s)
	return pgtype.Date{Time: t, Valid: true}
}

func TestUptimeShow_ComputesPercentFromDays(t *testing.T) {
	q := &mockUptimeQuerier{rows: []sqlc.GetMonitorUptimeDaysRow{
		{Day: day("2026-12-03"), MonitoredSeconds: 0, DownSeconds: 0},
		{Day: day("2026-12-04"), MonitoredSeconds: 86400, DownSeconds: 864},
		{Day: day("2026-12-05"), MonitoredSeconds: 43200, DownSeconds: 0},
	}}
	w := httptest.NewRecorder()
	(&UptimeHandler{Queries: q}).Show(w, uptimeRequest(true, "tz=America/Los_Angeles"))

	require.Equal(t, http.StatusOK, w.Code)
	assert.Equal(t, "no-store", w.Header().Get("Cache-Control"))
	assert.Equal(t, "noindex, nofollow", w.Header().Get("X-Robots-Tag"))
	var got uptimeResponse
	require.NoError(t, json.NewDecoder(w.Body).Decode(&got))
	assert.Equal(t, "America/Los_Angeles", got.TimeZone)
	require.Len(t, got.Days, 3)
	assert.Equal(t, uptimeDay{Date: "2026-12-04", MonitoredSeconds: 86400, DownSeconds: 864}, got.Days[1])
	require.NotNil(t, got.UptimePercent)
	assert.InDelta(t, 100*(129600.0-864)/129600, *got.UptimePercent, 1e-9)

	require.NotNil(t, q.gotDays)
	assert.Equal(t, int32(30), q.gotDays.Days)
	assert.Equal(t, "America/Los_Angeles", q.gotDays.Tz)
	assert.Equal(t, monitorPageTestID, q.gotDays.ID)
	assert.Equal(t, testUserID, uuid.UUID(q.gotDays.ViewerUserID.Bytes))
}

func TestUptimeShow_NoDataIsNullNotHundred(t *testing.T) {
	q := &mockUptimeQuerier{rows: []sqlc.GetMonitorUptimeDaysRow{{Day: day("2026-12-05")}}}
	w := httptest.NewRecorder()
	(&UptimeHandler{Queries: q}).Show(w, uptimeRequest(false, ""))

	require.Equal(t, http.StatusOK, w.Code)
	var got map[string]any
	require.NoError(t, json.NewDecoder(w.Body).Decode(&got))
	assert.Nil(t, got["uptime_percent"])
	assert.Equal(t, "UTC", got["time_zone"], "tz defaults to UTC")
	assert.False(t, q.gotDays.ViewerUserID.Valid, "anonymous viewers pass no viewer ID")
}

func TestUptimeShow_RejectsBadTimeZones(t *testing.T) {
	for _, tz := range []string{"Mars/Olympus", "Local", "../../etc/passwd", string(make([]byte, 65))} {
		t.Run(tz, func(t *testing.T) {
			q := &mockUptimeQuerier{}
			w := httptest.NewRecorder()
			(&UptimeHandler{Queries: q}).Show(w, uptimeRequest(true, "tz="+tz))
			assert.Equal(t, http.StatusBadRequest, w.Code)
			assert.Zero(t, q.daysCall)
		})
	}
}

func TestUptimeShow_TimeZonePostgresDoesNotKnowIsBadRequest(t *testing.T) {
	q := &mockUptimeQuerier{daysErr: &pgconn.PgError{Code: "22023", Message: `time zone "X" not recognized`}}
	w := httptest.NewRecorder()
	(&UptimeHandler{Queries: q}).Show(w, uptimeRequest(true, "tz=UTC"))
	assert.Equal(t, http.StatusBadRequest, w.Code)
}

func TestUptimeShow_Errors(t *testing.T) {
	tests := []struct {
		name     string
		querier  *mockUptimeQuerier
		path     string
		wantCode int
	}{
		{"private or missing monitor", &mockUptimeQuerier{pageErr: pgx.ErrNoRows}, "", http.StatusNotFound},
		{"access lookup fails", &mockUptimeQuerier{pageErr: errors.New("db down")}, "", http.StatusInternalServerError},
		{"uptime query fails", &mockUptimeQuerier{daysErr: errors.New("db down")}, "", http.StatusInternalServerError},
		{"malformed monitor ID", &mockUptimeQuerier{}, "not-a-uuid", http.StatusNotFound},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := uptimeRequest(true, "")
			if tt.path != "" {
				r.SetPathValue("id", tt.path)
			}
			w := httptest.NewRecorder()
			(&UptimeHandler{Queries: tt.querier}).Show(w, r)
			assert.Equal(t, tt.wantCode, w.Code)
			if tt.wantCode == http.StatusNotFound {
				assert.Zero(t, tt.querier.daysCall, "no uptime query for an inaccessible monitor")
			}
		})
	}
}
