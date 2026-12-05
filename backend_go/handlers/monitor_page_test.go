package handlers

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"watchemgo/auth"
	"watchemgo/db/sqlc"
)

type mockMonitorPageQuerier struct {
	getPageFn     func(context.Context, sqlc.GetMonitorPageParams) (sqlc.GetMonitorPageRow, error)
	getSettingsFn func(context.Context, sqlc.GetPublicAccessSettingsParams) (bool, error)
	setAccessFn   func(context.Context, sqlc.SetPublicAccessParams) (bool, error)
}

func (m *mockMonitorPageQuerier) GetMonitorPage(ctx context.Context, arg sqlc.GetMonitorPageParams) (sqlc.GetMonitorPageRow, error) {
	return m.getPageFn(ctx, arg)
}

func (m *mockMonitorPageQuerier) GetPublicAccessSettings(ctx context.Context, arg sqlc.GetPublicAccessSettingsParams) (bool, error) {
	return m.getSettingsFn(ctx, arg)
}

func (m *mockMonitorPageQuerier) SetPublicAccess(ctx context.Context, arg sqlc.SetPublicAccessParams) (bool, error) {
	return m.setAccessFn(ctx, arg)
}

var monitorPageTestID = uuid.New()

func monitorPageRequest(method, suffix string, authenticated bool, body string) *http.Request {
	path := "/api/monitors/" + monitorPageTestID.String() + suffix
	var req *http.Request
	if authenticated {
		req = httptest.NewRequest(method, path, strings.NewReader(body))
		req = req.WithContext(auth.ContextWithUser(req.Context(), auth.SessionUser{UserID: testUserID.String()}))
	} else {
		req = unauthReq(method, path)
	}
	req.SetPathValue("id", monitorPageTestID.String())
	return req
}

func TestMonitorPageShow_OwnerAndAnonymousViewerIDs(t *testing.T) {
	tests := []struct {
		name          string
		authenticated bool
		wantViewer    bool
		isOwner       bool
	}{
		{name: "owner", authenticated: true, wantViewer: true, isOwner: true},
		{name: "anonymous public viewer", authenticated: false, isOwner: false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			lastHeartbeat := time.Date(2026, time.October, 1, 12, 0, 0, 0, time.UTC)
			observedAt := lastHeartbeat.Add(time.Minute)
			mock := &mockMonitorPageQuerier{
				getPageFn: func(_ context.Context, arg sqlc.GetMonitorPageParams) (sqlc.GetMonitorPageRow, error) {
					assert.Equal(t, monitorPageTestID, arg.ID)
					assert.Equal(t, tt.wantViewer, arg.ViewerUserID.Valid)
					if tt.wantViewer {
						assert.Equal(t, testUserID, uuid.UUID(arg.ViewerUserID.Bytes))
					}
					return sqlc.GetMonitorPageRow{
						ID:          monitorPageTestID,
						Name:        "Production API",
						Status:      sqlc.MonitorStatusActive,
						LastPingAt:  pgtype.Timestamptz{Time: lastHeartbeat, Valid: true},
						IntervalSec: 300,
						GracePeriod: 2,
						ObservedAt:  observedAt,
						IsOwner:     pgtype.Bool{Bool: tt.isOwner, Valid: true},
					}, nil
				},
			}
			recorder := httptest.NewRecorder()
			(&MonitorPageHandler{Queries: mock}).Show(recorder, monitorPageRequest(http.MethodGet, "", tt.authenticated, ""))

			require.Equal(t, http.StatusOK, recorder.Code)
			assert.Equal(t, "no-store", recorder.Header().Get("Cache-Control"))
			assert.Equal(t, "noindex, nofollow", recorder.Header().Get("X-Robots-Tag"))
			var got monitorPageResponse
			require.NoError(t, json.NewDecoder(recorder.Body).Decode(&got))
			assert.Equal(t, monitorPageTestID, got.ID)
			assert.Equal(t, "Production API", got.Name)
			assert.Equal(t, sqlc.MonitorStatusActive, got.Status)
			assert.Equal(t, tt.isOwner, got.IsOwner)
			require.NotNil(t, got.LastHeartbeatAt)
			assert.Equal(t, lastHeartbeat, *got.LastHeartbeatAt)
			assert.Equal(t, observedAt, got.ObservedAt)
			// The schedule is shown to public viewers too, for the countdown.
			assert.Equal(t, int32(300), got.IntervalSec)
			assert.Equal(t, int32(2), got.GracePeriod)
			assert.NotContains(t, recorder.Body.String(), "api_key")
			assert.NotContains(t, recorder.Body.String(), "user_id")
			assert.NotContains(t, recorder.Body.String(), "notify_")
			assert.NotContains(t, recorder.Body.String(), "is_public")
		})
	}
}

func TestMonitorPageShow_NullHeartbeat(t *testing.T) {
	mock := &mockMonitorPageQuerier{getPageFn: func(context.Context, sqlc.GetMonitorPageParams) (sqlc.GetMonitorPageRow, error) {
		return sqlc.GetMonitorPageRow{ID: monitorPageTestID, Name: "New", Status: sqlc.MonitorStatusPending, ObservedAt: time.Now()}, nil
	}}
	recorder := httptest.NewRecorder()
	(&MonitorPageHandler{Queries: mock}).Show(recorder, monitorPageRequest(http.MethodGet, "", false, ""))
	require.Equal(t, http.StatusOK, recorder.Code)
	var got map[string]any
	require.NoError(t, json.NewDecoder(recorder.Body).Decode(&got))
	assert.Nil(t, got["last_heartbeat_at"])
}

func TestMonitorPageShow_PlatformOutageWithoutMonitorGap(t *testing.T) {
	end := time.Now().UTC().Truncate(time.Microsecond)
	start := end.Add(-30 * time.Minute)
	mock := &mockMonitorPageQuerier{getPageFn: func(context.Context, sqlc.GetMonitorPageParams) (sqlc.GetMonitorPageRow, error) {
		return sqlc.GetMonitorPageRow{
			ID: monitorPageTestID, Name: "Recovered", Status: sqlc.MonitorStatusActive,
			ObservedAt: end, LastPingAt: pgtype.Timestamptz{Time: end, Valid: true},
			OutageStartedAt: pgtype.Timestamptz{Time: start, Valid: true},
			OutageEndedAt:   pgtype.Timestamptz{Time: end, Valid: true},
		}, nil
	}}
	recorder := httptest.NewRecorder()
	(&MonitorPageHandler{Queries: mock}).Show(recorder, monitorPageRequest(http.MethodGet, "", false, ""))
	require.Equal(t, http.StatusOK, recorder.Code)
	var got monitorPageResponse
	require.NoError(t, json.NewDecoder(recorder.Body).Decode(&got))
	require.Equal(t, "active", got.Status)
	require.Nil(t, got.MonitoringGapEndedAt)
	require.Equal(t, &start, got.OutageStartedAt)
	require.Equal(t, &end, got.OutageEndedAt)
}

func TestMonitorPageShow_PrivateMissingAndMalformedUseSame404(t *testing.T) {
	mock := &mockMonitorPageQuerier{getPageFn: func(context.Context, sqlc.GetMonitorPageParams) (sqlc.GetMonitorPageRow, error) {
		return sqlc.GetMonitorPageRow{}, pgx.ErrNoRows
	}}
	handler := &MonitorPageHandler{Queries: mock}

	missing := httptest.NewRecorder()
	handler.Show(missing, monitorPageRequest(http.MethodGet, "", false, ""))

	malformedReq := unauthReq(http.MethodGet, "/api/monitors/not-a-uuid")
	malformedReq.SetPathValue("id", "not-a-uuid")
	malformed := httptest.NewRecorder()
	handler.Show(malformed, malformedReq)

	assert.Equal(t, http.StatusNotFound, missing.Code)
	assert.Equal(t, http.StatusNotFound, malformed.Code)
	assert.Equal(t, monitorNotFoundMessage+"\n", missing.Body.String())
	assert.Equal(t, missing.Body.String(), malformed.Body.String())
}

func TestMonitorPageShow_PrivateExternalViewersAreDenied(t *testing.T) {
	nonOwnerID := uuid.New()
	tests := []struct {
		name       string
		viewerID   *uuid.UUID
		wantViewer bool
	}{
		{name: "anonymous"},
		{name: "signed-in non-owner", viewerID: &nonOwnerID, wantViewer: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			mock := &mockMonitorPageQuerier{getPageFn: func(_ context.Context, arg sqlc.GetMonitorPageParams) (sqlc.GetMonitorPageRow, error) {
				assert.Equal(t, monitorPageTestID, arg.ID)
				assert.Equal(t, tt.wantViewer, arg.ViewerUserID.Valid)
				if tt.viewerID != nil {
					assert.Equal(t, *tt.viewerID, uuid.UUID(arg.ViewerUserID.Bytes))
				}
				return sqlc.GetMonitorPageRow{}, pgx.ErrNoRows
			}}

			req := unauthReq(http.MethodGet, "/api/monitors/"+monitorPageTestID.String())
			req.SetPathValue("id", monitorPageTestID.String())
			if tt.viewerID != nil {
				req = req.WithContext(auth.ContextWithUser(req.Context(), auth.SessionUser{UserID: tt.viewerID.String()}))
			}

			recorder := httptest.NewRecorder()
			(&MonitorPageHandler{Queries: mock}).Show(recorder, req)

			assert.Equal(t, http.StatusNotFound, recorder.Code)
			assert.Equal(t, monitorNotFoundMessage+"\n", recorder.Body.String())
		})
	}
}

func TestMonitorPageShow_DatabaseError(t *testing.T) {
	mock := &mockMonitorPageQuerier{getPageFn: func(context.Context, sqlc.GetMonitorPageParams) (sqlc.GetMonitorPageRow, error) {
		return sqlc.GetMonitorPageRow{}, errors.New("database unavailable")
	}}
	recorder := httptest.NewRecorder()
	(&MonitorPageHandler{Queries: mock}).Show(recorder, monitorPageRequest(http.MethodGet, "", false, ""))
	assert.Equal(t, http.StatusInternalServerError, recorder.Code)
}

func TestPublicAccessGet_OwnerOnlyAndResponse(t *testing.T) {
	for _, enabled := range []bool{false, true} {
		t.Run(map[bool]string{false: "disabled", true: "enabled"}[enabled], func(t *testing.T) {
			mock := &mockMonitorPageQuerier{getSettingsFn: func(_ context.Context, arg sqlc.GetPublicAccessSettingsParams) (bool, error) {
				assert.Equal(t, monitorPageTestID, arg.ID)
				assert.Equal(t, testUserID, arg.UserID)
				return enabled, nil
			}}
			recorder := httptest.NewRecorder()
			(&MonitorPageHandler{Queries: mock}).GetPublicAccess(recorder, monitorPageRequest(http.MethodGet, "/public-access", true, ""))
			require.Equal(t, http.StatusOK, recorder.Code)
			assert.Equal(t, "no-store", recorder.Header().Get("Cache-Control"))
			var got publicAccessResponse
			require.NoError(t, json.NewDecoder(recorder.Body).Decode(&got))
			assert.Equal(t, enabled, got.Enabled)
			if enabled {
				require.NotNil(t, got.PublicURL)
				assert.Equal(t, "/monitor/"+monitorPageTestID.String(), *got.PublicURL)
			} else {
				assert.Nil(t, got.PublicURL)
			}
		})
	}
}

func TestPublicAccessGet_NonOwnerUsesGeneric404(t *testing.T) {
	mock := &mockMonitorPageQuerier{getSettingsFn: func(context.Context, sqlc.GetPublicAccessSettingsParams) (bool, error) {
		return false, pgx.ErrNoRows
	}}
	recorder := httptest.NewRecorder()
	(&MonitorPageHandler{Queries: mock}).GetPublicAccess(recorder, monitorPageRequest(http.MethodGet, "/public-access", true, ""))
	assert.Equal(t, http.StatusNotFound, recorder.Code)
	assert.Equal(t, monitorNotFoundMessage+"\n", recorder.Body.String())
}

func TestPublicAccessGet_DatabaseError(t *testing.T) {
	mock := &mockMonitorPageQuerier{getSettingsFn: func(context.Context, sqlc.GetPublicAccessSettingsParams) (bool, error) {
		return false, errors.New("database unavailable")
	}}
	recorder := httptest.NewRecorder()
	(&MonitorPageHandler{Queries: mock}).GetPublicAccess(recorder, monitorPageRequest(http.MethodGet, "/public-access", true, ""))
	assert.Equal(t, http.StatusInternalServerError, recorder.Code)
}

func TestPublicAccessSet_EnableDisableAndOwnershipScope(t *testing.T) {
	for _, enabled := range []bool{true, false} {
		t.Run(map[bool]string{false: "disable", true: "enable"}[enabled], func(t *testing.T) {
			mock := &mockMonitorPageQuerier{setAccessFn: func(_ context.Context, arg sqlc.SetPublicAccessParams) (bool, error) {
				assert.Equal(t, monitorPageTestID, arg.ID)
				assert.Equal(t, testUserID, arg.UserID)
				assert.Equal(t, enabled, arg.IsPublic)
				return enabled, nil
			}}
			recorder := httptest.NewRecorder()
			body := `{"enabled":` + map[bool]string{false: "false", true: "true"}[enabled] + `}`
			(&MonitorPageHandler{Queries: mock}).SetPublicAccess(recorder, monitorPageRequest(http.MethodPut, "/public-access", true, body))
			require.Equal(t, http.StatusOK, recorder.Code)
			assert.Equal(t, "no-store", recorder.Header().Get("Cache-Control"))
			var got publicAccessResponse
			require.NoError(t, json.NewDecoder(recorder.Body).Decode(&got))
			assert.Equal(t, enabled, got.Enabled)
		})
	}
}

func TestPublicAccessSet_RejectsInvalidBodies(t *testing.T) {
	tests := []struct{ name, body, message string }{
		{name: "missing enabled", body: `{}`, message: "enabled is required"},
		{name: "wrong type", body: `{"enabled":"true"}`, message: "invalid request body"},
		{name: "unknown field", body: `{"enabled":true,"rotate":true}`, message: "invalid request body"},
		{name: "two objects", body: `{"enabled":true}{"enabled":false}`, message: "request body must contain one JSON object"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			called := false
			mock := &mockMonitorPageQuerier{setAccessFn: func(context.Context, sqlc.SetPublicAccessParams) (bool, error) {
				called = true
				return false, nil
			}}
			recorder := httptest.NewRecorder()
			(&MonitorPageHandler{Queries: mock}).SetPublicAccess(recorder, monitorPageRequest(http.MethodPut, "/public-access", true, tt.body))
			assert.Equal(t, http.StatusBadRequest, recorder.Code)
			assert.Contains(t, recorder.Body.String(), tt.message)
			assert.False(t, called)
		})
	}
}

func TestPublicAccessSet_NonOwnerAndDatabaseError(t *testing.T) {
	tests := []struct {
		name     string
		err      error
		wantCode int
	}{
		{name: "non-owner", err: pgx.ErrNoRows, wantCode: http.StatusNotFound},
		{name: "database error", err: errors.New("database unavailable"), wantCode: http.StatusInternalServerError},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			mock := &mockMonitorPageQuerier{setAccessFn: func(context.Context, sqlc.SetPublicAccessParams) (bool, error) {
				return false, tt.err
			}}
			recorder := httptest.NewRecorder()
			(&MonitorPageHandler{Queries: mock}).SetPublicAccess(recorder, monitorPageRequest(http.MethodPut, "/public-access", true, `{"enabled":true}`))
			assert.Equal(t, tt.wantCode, recorder.Code)
		})
	}
}

func TestPublicAccessHandlers_RequireAuthenticationContext(t *testing.T) {
	handler := &MonitorPageHandler{Queries: &mockMonitorPageQuerier{}}
	for _, tt := range []struct {
		name   string
		method string
		call   func(http.ResponseWriter, *http.Request)
	}{
		{name: "get", method: http.MethodGet, call: handler.GetPublicAccess},
		{name: "set", method: http.MethodPut, call: handler.SetPublicAccess},
	} {
		t.Run(tt.name, func(t *testing.T) {
			recorder := httptest.NewRecorder()
			tt.call(recorder, monitorPageRequest(tt.method, "/public-access", false, `{"enabled":true}`))
			assert.Equal(t, http.StatusUnauthorized, recorder.Code)
		})
	}
}
