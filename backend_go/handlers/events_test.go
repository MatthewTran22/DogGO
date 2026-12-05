package handlers

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"sort"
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

type mockEventsQuerier struct {
	getPageFn      func(ctx context.Context, arg sqlc.GetMonitorPageParams) (sqlc.GetMonitorPageRow, error)
	listFn         func(ctx context.Context, arg sqlc.ListMonitorEventsParams) ([]sqlc.ListMonitorEventsRow, error)
	capturedParams sqlc.ListMonitorEventsParams
	callCount      int
}

func (m *mockEventsQuerier) GetMonitorPage(ctx context.Context, arg sqlc.GetMonitorPageParams) (sqlc.GetMonitorPageRow, error) {
	if m.getPageFn == nil {
		return sqlc.GetMonitorPageRow{ID: arg.ID}, nil
	}
	return m.getPageFn(ctx, arg)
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

func decodeListEvents(t *testing.T, body []byte) eventsPage[sqlc.ListMonitorEventsRow] {
	t.Helper()
	var resp eventsPage[sqlc.ListMonitorEventsRow]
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
	require.True(t, q.capturedParams.ViewerUserID.Valid)
	assert.Equal(t, uid, uuid.UUID(q.capturedParams.ViewerUserID.Bytes))
	assert.Equal(t, int32(eventsDefaultLimit), q.capturedParams.LimitCount)
	assert.Equal(t, "no-store", w.Header().Get("Cache-Control"))
	assert.Equal(t, "noindex, nofollow", w.Header().Get("X-Robots-Tag"))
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
	assert.Equal(t, limit, q.capturedParams.LimitCount)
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
			assert.Equal(t, tt.wantLimit, q.capturedParams.LimitCount)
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

	assert.Equal(t, http.StatusNotFound, w.Code)
	assert.Contains(t, w.Body.String(), monitorNotFoundMessage)
	assert.Equal(t, 0, q.callCount)
}

func TestEvents_List_AnonymousPublicMonitor(t *testing.T) {
	q := &mockEventsQuerier{}
	h := &EventsHandler{Queries: q}

	mid := uuid.New()
	req := httptest.NewRequest(http.MethodGet, "/api/monitors/"+mid.String()+"/events", nil)
	req.SetPathValue("id", mid.String())

	w := httptest.NewRecorder()
	h.List(w, req)

	assert.Equal(t, http.StatusOK, w.Code)
	assert.Equal(t, 1, q.callCount)
	assert.False(t, q.capturedParams.ViewerUserID.Valid)
	assert.Equal(t, "no-store", w.Header().Get("Cache-Control"))
	assert.Equal(t, "noindex, nofollow", w.Header().Get("X-Robots-Tag"))
}

// Walks the handler through three pages by feeding each response's cursor back
// in as the next request's input. The mock simulates the SQL: orders by
// (occurred_at DESC, id DESC) and filters (occurred_at, id) < (before, before_id).
// Catches handler-side cursor regressions that per-layer tests can miss —
// e.g. picking the wrong row as the cursor, or losing ID precision through JSON.
func TestEvents_List_RoundTripCursor_PagesThroughAllRows(t *testing.T) {
	uid := uuid.New()
	mid := uuid.New()
	now := time.Now().UTC().Truncate(time.Microsecond)
	backing := []sqlc.ListMonitorEventsRow{
		{ID: uuid.New(), EventType: "first_ping", OccurredAt: now.Add(-5 * time.Hour)},
		{ID: uuid.New(), EventType: "down", OccurredAt: now.Add(-4 * time.Hour)},
		{ID: uuid.New(), EventType: "recovery", OccurredAt: now.Add(-3 * time.Hour)},
		{ID: uuid.New(), EventType: "down", OccurredAt: now.Add(-2 * time.Hour)},
		{ID: uuid.New(), EventType: "recovery", OccurredAt: now.Add(-1 * time.Hour)},
	}

	q := &mockEventsQuerier{
		listFn: func(_ context.Context, arg sqlc.ListMonitorEventsParams) ([]sqlc.ListMonitorEventsRow, error) {
			sorted := make([]sqlc.ListMonitorEventsRow, len(backing))
			copy(sorted, backing)
			sort.Slice(sorted, func(i, j int) bool {
				if !sorted[i].OccurredAt.Equal(sorted[j].OccurredAt) {
					return sorted[i].OccurredAt.After(sorted[j].OccurredAt)
				}
				return sorted[i].ID.String() > sorted[j].ID.String()
			})
			out := make([]sqlc.ListMonitorEventsRow, 0, len(sorted))
			for _, r := range sorted {
				if !arg.Before.Valid {
					out = append(out, r)
					continue
				}
				cursorID := uuid.UUID(arg.BeforeID.Bytes)
				switch {
				case r.OccurredAt.Before(arg.Before.Time):
					out = append(out, r)
				case r.OccurredAt.Equal(arg.Before.Time) && r.ID.String() < cursorID.String():
					out = append(out, r)
				}
			}
			if int32(len(out)) > arg.LimitCount {
				out = out[:arg.LimitCount]
			}
			return out, nil
		},
	}
	h := &EventsHandler{Queries: q}

	var seen []sqlc.ListMonitorEventsRow
	var nextBefore *time.Time
	var nextBeforeID *uuid.UUID
	const safetyCap = 5 // 5 rows / 2-per-page = 3 pages; cap above to detect infinite loops.
	for i := 0; i < safetyCap; i++ {
		query := "?limit=2"
		if nextBefore != nil && nextBeforeID != nil {
			query += "&before=" + nextBefore.Format(time.RFC3339Nano) + "&before_id=" + nextBeforeID.String()
		}
		w := httptest.NewRecorder()
		h.List(w, authedEventsRequest(t, uid, mid, query))
		require.Equal(t, http.StatusOK, w.Code, "page %d", i)
		resp := decodeListEvents(t, w.Body.Bytes())
		seen = append(seen, resp.Events...)
		if resp.NextBefore == nil {
			break
		}
		nextBefore = resp.NextBefore
		nextBeforeID = resp.NextBeforeID
	}

	require.Len(t, seen, len(backing), "every backing row must surface across pages")
	ids := map[uuid.UUID]struct{}{}
	for _, r := range seen {
		ids[r.ID] = struct{}{}
	}
	require.Len(t, ids, len(backing), "no duplicates across pages")
	for i := 1; i < len(seen); i++ {
		assert.False(t, seen[i-1].OccurredAt.Before(seen[i].OccurredAt),
			"rows must arrive newest-first across page boundaries (idx %d vs %d)", i-1, i)
	}
}

func TestEvents_List_PrivateExternalViewersAndMissingUseGeneric404(t *testing.T) {
	mid := uuid.New()
	nonOwnerID := uuid.New()
	tests := []struct {
		name     string
		viewerID *uuid.UUID
	}{
		{name: "anonymous"},
		{name: "signed-in non-owner", viewerID: &nonOwnerID},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			q := &mockEventsQuerier{
				getPageFn: func(_ context.Context, arg sqlc.GetMonitorPageParams) (sqlc.GetMonitorPageRow, error) {
					assert.Equal(t, mid, arg.ID)
					assert.Equal(t, tt.viewerID != nil, arg.ViewerUserID.Valid)
					if tt.viewerID != nil {
						assert.Equal(t, *tt.viewerID, uuid.UUID(arg.ViewerUserID.Bytes))
					}
					return sqlc.GetMonitorPageRow{}, pgx.ErrNoRows
				},
			}
			h := &EventsHandler{Queries: q}

			req := httptest.NewRequest(http.MethodGet, "/api/monitors/"+mid.String()+"/events", nil)
			req.SetPathValue("id", mid.String())
			if tt.viewerID != nil {
				req = req.WithContext(auth.ContextWithUser(req.Context(), auth.SessionUser{UserID: tt.viewerID.String()}))
			}

			w := httptest.NewRecorder()
			h.List(w, req)

			assert.Equal(t, http.StatusNotFound, w.Code)
			assert.Equal(t, monitorNotFoundMessage+"\n", w.Body.String())
			assert.Equal(t, 0, q.callCount, "event query must not run after access is denied")
		})
	}
}

func TestEvents_List_AccessQueryErrorReturns500(t *testing.T) {
	q := &mockEventsQuerier{getPageFn: func(context.Context, sqlc.GetMonitorPageParams) (sqlc.GetMonitorPageRow, error) {
		return sqlc.GetMonitorPageRow{}, errors.New("connection refused")
	}}
	w := httptest.NewRecorder()
	(&EventsHandler{Queries: q}).List(w, authedEventsRequest(t, uuid.New(), uuid.New(), ""))
	assert.Equal(t, http.StatusInternalServerError, w.Code)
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

// ownerPage is a GetMonitorPage result for a viewer who owns the monitor.
func ownerPage(_ context.Context, arg sqlc.GetMonitorPageParams) (sqlc.GetMonitorPageRow, error) {
	return sqlc.GetMonitorPageRow{ID: arg.ID, IsOwner: pgtype.Bool{Bool: true, Valid: true}}, nil
}

func reportedRows(now time.Time) []sqlc.ListMonitorEventsRow {
	return []sqlc.ListMonitorEventsRow{
		{
			ID: uuid.New(), EventType: "custom", OccurredAt: now,
			ServiceMessage: pgtype.Text{String: "db pool exhausted", Valid: true},
			ServiceStatus:  pgtype.Text{String: "degraded", Valid: true},
		},
		{ID: uuid.New(), EventType: "recovery", OccurredAt: now.Add(-time.Hour)},
	}
}

func TestEvents_List_OwnerSeesServiceFields(t *testing.T) {
	uid, mid := uuid.New(), uuid.New()
	rows := reportedRows(time.Now().UTC())
	q := &mockEventsQuerier{
		getPageFn: ownerPage,
		listFn: func(context.Context, sqlc.ListMonitorEventsParams) ([]sqlc.ListMonitorEventsRow, error) {
			return rows, nil
		},
	}

	w := httptest.NewRecorder()
	(&EventsHandler{Queries: q}).List(w, authedEventsRequest(t, uid, mid, ""))

	require.Equal(t, http.StatusOK, w.Code)
	var raw struct {
		Events []map[string]any `json:"events"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &raw))
	require.Len(t, raw.Events, 2)
	assert.Equal(t, "db pool exhausted", raw.Events[0]["service_message"])
	assert.Equal(t, "degraded", raw.Events[0]["service_status"])
	// Non-custom rows still carry the keys, as null, for the owner.
	assert.Contains(t, raw.Events[1], "service_message")
	assert.Nil(t, raw.Events[1]["service_message"])
}

// Even if the query layer handed back text (it must not), the public
// projection has no field to carry it: the keys are absent, not null.
func TestEvents_List_NonOwnerResponseOmitsServiceKeys(t *testing.T) {
	mid := uuid.New()
	nonOwner := uuid.New()
	tests := []struct {
		name     string
		viewerID *uuid.UUID
	}{
		{name: "anonymous"},
		{name: "signed-in non-owner", viewerID: &nonOwner},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rows := reportedRows(time.Now().UTC())
			q := &mockEventsQuerier{
				listFn: func(context.Context, sqlc.ListMonitorEventsParams) ([]sqlc.ListMonitorEventsRow, error) {
					return rows, nil
				},
			}
			req := httptest.NewRequest(http.MethodGet, "/api/monitors/"+mid.String()+"/events", nil)
			req.SetPathValue("id", mid.String())
			if tt.viewerID != nil {
				req = req.WithContext(auth.ContextWithUser(req.Context(), auth.SessionUser{UserID: tt.viewerID.String()}))
			}

			w := httptest.NewRecorder()
			(&EventsHandler{Queries: q}).List(w, req)

			require.Equal(t, http.StatusOK, w.Code)
			body := w.Body.String()
			assert.NotContains(t, body, "service_message")
			assert.NotContains(t, body, "service_status")
			assert.NotContains(t, body, "db pool exhausted")
			assert.NotContains(t, body, "degraded")

			var raw struct {
				Events []map[string]any `json:"events"`
			}
			require.NoError(t, json.Unmarshal(w.Body.Bytes(), &raw))
			require.Len(t, raw.Events, 2)
			for _, e := range raw.Events {
				assert.ElementsMatch(t, []string{"id", "event_type", "occurred_at"}, keysOf(e))
			}
		})
	}
}

func TestEvents_List_NonOwnerStillGetsPaginationCursor(t *testing.T) {
	now := time.Now().UTC()
	rows := []sqlc.ListMonitorEventsRow{
		{ID: uuid.New(), EventType: "down", OccurredAt: now},
		{ID: uuid.New(), EventType: "recovery", OccurredAt: now.Add(-time.Hour)},
	}
	q := &mockEventsQuerier{
		listFn: func(context.Context, sqlc.ListMonitorEventsParams) ([]sqlc.ListMonitorEventsRow, error) {
			return rows, nil
		},
	}
	mid := uuid.New()
	req := httptest.NewRequest(http.MethodGet, "/api/monitors/"+mid.String()+"/events?limit=2", nil)
	req.SetPathValue("id", mid.String())

	w := httptest.NewRecorder()
	(&EventsHandler{Queries: q}).List(w, req)

	require.Equal(t, http.StatusOK, w.Code)
	var resp eventsPage[publicEvent]
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
	require.Len(t, resp.Events, 2)
	require.NotNil(t, resp.NextBefore)
	require.NotNil(t, resp.NextBeforeID)
	assert.Equal(t, rows[1].ID, *resp.NextBeforeID)
}

func TestEvents_List_NonOwnerEmptyResultIsEmptyArray(t *testing.T) {
	mid := uuid.New()
	req := httptest.NewRequest(http.MethodGet, "/api/monitors/"+mid.String()+"/events", nil)
	req.SetPathValue("id", mid.String())

	w := httptest.NewRecorder()
	(&EventsHandler{Queries: &mockEventsQuerier{}}).List(w, req)

	require.Equal(t, http.StatusOK, w.Code)
	assert.Contains(t, w.Body.String(), `"events":[]`, "public events must be [] not null")
}

func keysOf(m map[string]any) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	return keys
}
