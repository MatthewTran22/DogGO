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
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"watchemgo/auth"
	"watchemgo/db/sqlc"
)

type mockEventsQuerier struct {
	listFn         func(ctx context.Context, arg sqlc.ListMonitorEventsParams) ([]sqlc.ListMonitorEventsRow, error)
	capturedParams sqlc.ListMonitorEventsParams
	callCount      int
}

func (m *mockEventsQuerier) ListMonitorEvents(ctx context.Context, arg sqlc.ListMonitorEventsParams) ([]sqlc.ListMonitorEventsRow, error) {
	m.callCount++
	m.capturedParams = arg
	if m.listFn == nil {
		return []sqlc.ListMonitorEventsRow{}, nil
	}
	return m.listFn(ctx, arg)
}

// authedEventsRequest builds a request with a SessionUser injected into the context
// and the {id} path param set to monitorID. mirrors the way the live router
// would dispatch into the handler.
func authedEventsRequest(t *testing.T, userID, monitorID uuid.UUID, query string) *http.Request {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, "/api/monitors/"+monitorID.String()+"/events"+query, nil)
	req.SetPathValue("id", monitorID.String())
	ctx := auth.ContextWithUser(req.Context(), auth.SessionUser{UserID: userID.String()})
	return req.WithContext(ctx)
}

func decodeListEvents(t *testing.T, body []byte) listEventsResponse {
	t.Helper()
	var resp listEventsResponse
	require.NoError(t, json.Unmarshal(body, &resp))
	return resp
}

func TestEvents_List_Success(t *testing.T) {
	uid := uuid.New()
	mid := uuid.New()
	now := time.Now().UTC()
	rows := []sqlc.ListMonitorEventsRow{
		{ID: uuid.New(), EventType: "recovery", OccurredAt: now},
		{ID: uuid.New(), EventType: "down", OccurredAt: now.Add(-time.Hour)},
		{ID: uuid.New(), EventType: "first_ping", OccurredAt: now.Add(-2 * time.Hour)},
	}
	q := &mockEventsQuerier{
		listFn: func(_ context.Context, _ sqlc.ListMonitorEventsParams) ([]sqlc.ListMonitorEventsRow, error) {
			return rows, nil
		},
	}
	h := &EventsHandler{Queries: q}

	w := httptest.NewRecorder()
	h.List(w, authedEventsRequest(t, uid, mid, ""))

	assert.Equal(t, http.StatusOK, w.Code)
	resp := decodeListEvents(t, w.Body.Bytes())
	require.Len(t, resp.Events, 3)
	assert.Equal(t, "recovery", resp.Events[0].EventType)
	assert.Equal(t, "down", resp.Events[1].EventType)
	assert.Equal(t, "first_ping", resp.Events[2].EventType)
	// Fewer rows than the default limit — no next cursor.
	assert.Nil(t, resp.NextBefore)
	// Verify the handler scoped the query to the session user and path monitor.
	assert.Equal(t, mid, q.capturedParams.MonitorID)
	assert.Equal(t, uid, q.capturedParams.UserID)
	assert.Equal(t, int32(eventsDefaultLimit), q.capturedParams.Limit)
	assert.False(t, q.capturedParams.Before.Valid, "no before cursor when query param omitted")
	assert.False(t, q.capturedParams.BeforeID.Valid, "no before_id cursor when query param omitted")
}

func TestEvents_List_EmptyResult(t *testing.T) {
	uid := uuid.New()
	mid := uuid.New()
	q := &mockEventsQuerier{} // listFn nil → returns empty slice
	h := &EventsHandler{Queries: q}

	w := httptest.NewRecorder()
	h.List(w, authedEventsRequest(t, uid, mid, ""))

	assert.Equal(t, http.StatusOK, w.Code)
	resp := decodeListEvents(t, w.Body.Bytes())
	assert.NotNil(t, resp.Events, "events should be a non-nil empty slice for clean JSON")
	assert.Empty(t, resp.Events)
	assert.Nil(t, resp.NextBefore)
	assert.Nil(t, resp.NextBeforeID)
}

func TestEvents_List_PaginationCursorPresent(t *testing.T) {
	uid := uuid.New()
	mid := uuid.New()
	// Return exactly `limit` rows so the handler emits next_before.
	limit := int32(2)
	now := time.Now().UTC()
	rows := []sqlc.ListMonitorEventsRow{
		{ID: uuid.New(), EventType: "down", OccurredAt: now},
		{ID: uuid.New(), EventType: "recovery", OccurredAt: now.Add(-time.Hour)},
	}
	q := &mockEventsQuerier{
		listFn: func(_ context.Context, _ sqlc.ListMonitorEventsParams) ([]sqlc.ListMonitorEventsRow, error) {
			return rows, nil
		},
	}
	h := &EventsHandler{Queries: q}

	w := httptest.NewRecorder()
	h.List(w, authedEventsRequest(t, uid, mid, "?limit=2"))

	assert.Equal(t, http.StatusOK, w.Code)
	resp := decodeListEvents(t, w.Body.Bytes())
	require.Len(t, resp.Events, 2)
	require.NotNil(t, resp.NextBefore)
	require.NotNil(t, resp.NextBeforeID)
	assert.Equal(t, rows[1].OccurredAt, *resp.NextBefore, "cursor should be the oldest row's timestamp")
	assert.Equal(t, rows[1].ID, *resp.NextBeforeID, "cursor should include the oldest row's id")
	assert.Equal(t, limit, q.capturedParams.Limit)
}

func TestEvents_List_BeforeCursorPassedToQuery(t *testing.T) {
	uid := uuid.New()
	mid := uuid.New()
	cursorTime := time.Date(2026, 4, 25, 9, 11, 0, 0, time.UTC)
	cursorID := uuid.New()
	q := &mockEventsQuerier{}
	h := &EventsHandler{Queries: q}

	w := httptest.NewRecorder()
	h.List(w, authedEventsRequest(t, uid, mid, "?before="+cursorTime.Format(time.RFC3339Nano)+"&before_id="+cursorID.String()))

	assert.Equal(t, http.StatusOK, w.Code)
	require.True(t, q.capturedParams.Before.Valid)
	assert.True(t, q.capturedParams.Before.Time.Equal(cursorTime))
	require.True(t, q.capturedParams.BeforeID.Valid)
	assert.Equal(t, cursorID, uuid.UUID(q.capturedParams.BeforeID.Bytes))
}

func TestEvents_List_InvalidBefore(t *testing.T) {
	uid := uuid.New()
	mid := uuid.New()
	q := &mockEventsQuerier{}
	h := &EventsHandler{Queries: q}

	w := httptest.NewRecorder()
	h.List(w, authedEventsRequest(t, uid, mid, "?before=not-a-timestamp&before_id="+uuid.New().String()))

	assert.Equal(t, http.StatusBadRequest, w.Code)
	assert.Contains(t, w.Body.String(), "invalid before cursor")
	assert.Equal(t, 0, q.callCount, "query should not run when cursor is invalid")
}

func TestEvents_List_InvalidBeforeID(t *testing.T) {
	uid := uuid.New()
	mid := uuid.New()
	q := &mockEventsQuerier{}
	h := &EventsHandler{Queries: q}
	cursor := time.Date(2026, 4, 25, 9, 11, 0, 0, time.UTC)

	w := httptest.NewRecorder()
	h.List(w, authedEventsRequest(t, uid, mid, "?before="+cursor.Format(time.RFC3339Nano)+"&before_id=not-a-uuid"))

	assert.Equal(t, http.StatusBadRequest, w.Code)
	assert.Contains(t, w.Body.String(), "invalid before_id cursor")
	assert.Equal(t, 0, q.callCount)
}

func TestEvents_List_PartialCursorRejected(t *testing.T) {
	cases := []struct {
		name, query string
	}{
		{"before without before_id", "?before=" + time.Now().UTC().Format(time.RFC3339Nano)},
		{"before_id without before", "?before_id=" + uuid.New().String()},
	}
	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			q := &mockEventsQuerier{}
			h := &EventsHandler{Queries: q}

			w := httptest.NewRecorder()
			h.List(w, authedEventsRequest(t, uuid.New(), uuid.New(), tt.query))

			assert.Equal(t, http.StatusBadRequest, w.Code)
			assert.Contains(t, w.Body.String(), "before and before_id must be provided together")
			assert.Equal(t, 0, q.callCount)
		})
	}
}

func TestEvents_List_LimitValidation(t *testing.T) {
	tests := []struct {
		name      string
		query     string
		wantLimit int32
		wantOK    bool
	}{
		{"no limit → default", "", eventsDefaultLimit, true},
		{"empty value → default", "?limit=", eventsDefaultLimit, true},
		{"valid limit", "?limit=10", 10, true},
		{"max limit boundary", "?limit=200", eventsMaxLimit, true},
		{"min limit boundary", "?limit=1", 1, true},
		{"too large → 400", "?limit=10000", 0, false},
		{"zero → 400", "?limit=0", 0, false},
		{"negative → 400", "?limit=-3", 0, false},
		{"non-numeric → 400", "?limit=abc", 0, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			q := &mockEventsQuerier{}
			h := &EventsHandler{Queries: q}

			w := httptest.NewRecorder()
			h.List(w, authedEventsRequest(t, uuid.New(), uuid.New(), tt.query))

			if !tt.wantOK {
				assert.Equal(t, http.StatusBadRequest, w.Code)
				assert.Equal(t, 0, q.callCount)
				return
			}
			assert.Equal(t, http.StatusOK, w.Code)
			assert.Equal(t, tt.wantLimit, q.capturedParams.Limit)
		})
	}
}

func TestEvents_List_InvalidMonitorID(t *testing.T) {
	q := &mockEventsQuerier{}
	h := &EventsHandler{Queries: q}

	req := httptest.NewRequest(http.MethodGet, "/api/monitors/not-a-uuid/events", nil)
	req.SetPathValue("id", "not-a-uuid")
	req = req.WithContext(auth.ContextWithUser(req.Context(), auth.SessionUser{UserID: uuid.New().String()}))

	w := httptest.NewRecorder()
	h.List(w, req)

	assert.Equal(t, http.StatusBadRequest, w.Code)
	assert.Contains(t, w.Body.String(), "invalid monitor ID")
	assert.Equal(t, 0, q.callCount)
}

func TestEvents_List_NotAuthenticated(t *testing.T) {
	q := &mockEventsQuerier{}
	h := &EventsHandler{Queries: q}

	mid := uuid.New()
	req := httptest.NewRequest(http.MethodGet, "/api/monitors/"+mid.String()+"/events", nil)
	req.SetPathValue("id", mid.String())
	// No SessionUser in context — userID should reject.

	w := httptest.NewRecorder()
	h.List(w, req)

	assert.Equal(t, http.StatusUnauthorized, w.Code)
	assert.Equal(t, 0, q.callCount)
}

func TestEvents_List_QueryErrorReturns500(t *testing.T) {
	q := &mockEventsQuerier{
		listFn: func(_ context.Context, _ sqlc.ListMonitorEventsParams) ([]sqlc.ListMonitorEventsRow, error) {
			return nil, errors.New("connection refused")
		},
	}
	h := &EventsHandler{Queries: q}

	w := httptest.NewRecorder()
	h.List(w, authedEventsRequest(t, uuid.New(), uuid.New(), ""))

	assert.Equal(t, http.StatusInternalServerError, w.Code)
}
