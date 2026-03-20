package handlers

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"watchemgo/auth"
	"watchemgo/db/sqlc"
)

// --- mock ---

type mockQuerier struct {
	checkMonitorLimitFn      func(ctx context.Context, userID uuid.UUID) (sqlc.CheckMonitorLimitRow, error)
	getMonitorUsageFn        func(ctx context.Context, userID uuid.UUID) (sqlc.GetMonitorUsageRow, error)
	createMonitorFn          func(ctx context.Context, arg sqlc.CreateMonitorParams) (sqlc.Monitor, error)
	listByCreatedFn          func(ctx context.Context, arg sqlc.ListMonitorsByUserIDByCreatedParams) ([]sqlc.ListMonitorsByUserIDByCreatedRow, error)
	listByNameFn             func(ctx context.Context, arg sqlc.ListMonitorsByUserIDByNameParams) ([]sqlc.ListMonitorsByUserIDByNameRow, error)
	listByStatusFn           func(ctx context.Context, arg sqlc.ListMonitorsByUserIDByStatusParams) ([]sqlc.ListMonitorsByUserIDByStatusRow, error)
	getMonitorFn             func(ctx context.Context, arg sqlc.GetMonitorParams) (sqlc.Monitor, error)
	updateMonitorFn          func(ctx context.Context, arg sqlc.UpdateMonitorParams) (sqlc.Monitor, error)
	deleteMonitorFn          func(ctx context.Context, arg sqlc.DeleteMonitorParams) (pgconn.CommandTag, error)
	rotateAPIKeyFn           func(ctx context.Context, arg sqlc.RotateAPIKeyParams) (uuid.UUID, error)
}

func (m *mockQuerier) CheckMonitorLimit(ctx context.Context, userID uuid.UUID) (sqlc.CheckMonitorLimitRow, error) {
	if m.checkMonitorLimitFn != nil {
		return m.checkMonitorLimitFn(ctx, userID)
	}
	return sqlc.CheckMonitorLimitRow{MonitorCount: 0}, nil
}

func (m *mockQuerier) GetMonitorUsage(ctx context.Context, userID uuid.UUID) (sqlc.GetMonitorUsageRow, error) {
	if m.getMonitorUsageFn != nil {
		return m.getMonitorUsageFn(ctx, userID)
	}
	return sqlc.GetMonitorUsageRow{MonitorCount: 1}, nil
}

func (m *mockQuerier) CreateMonitor(ctx context.Context, arg sqlc.CreateMonitorParams) (sqlc.Monitor, error) {
	return m.createMonitorFn(ctx, arg)
}

func (m *mockQuerier) ListMonitorsByUserIDByCreated(ctx context.Context, arg sqlc.ListMonitorsByUserIDByCreatedParams) ([]sqlc.ListMonitorsByUserIDByCreatedRow, error) {
	return m.listByCreatedFn(ctx, arg)
}

func (m *mockQuerier) ListMonitorsByUserIDByName(ctx context.Context, arg sqlc.ListMonitorsByUserIDByNameParams) ([]sqlc.ListMonitorsByUserIDByNameRow, error) {
	return m.listByNameFn(ctx, arg)
}

func (m *mockQuerier) ListMonitorsByUserIDByStatus(ctx context.Context, arg sqlc.ListMonitorsByUserIDByStatusParams) ([]sqlc.ListMonitorsByUserIDByStatusRow, error) {
	return m.listByStatusFn(ctx, arg)
}

func (m *mockQuerier) GetMonitor(ctx context.Context, arg sqlc.GetMonitorParams) (sqlc.Monitor, error) {
	return m.getMonitorFn(ctx, arg)
}

func (m *mockQuerier) UpdateMonitor(ctx context.Context, arg sqlc.UpdateMonitorParams) (sqlc.Monitor, error) {
	return m.updateMonitorFn(ctx, arg)
}

func (m *mockQuerier) DeleteMonitor(ctx context.Context, arg sqlc.DeleteMonitorParams) (pgconn.CommandTag, error) {
	return m.deleteMonitorFn(ctx, arg)
}

func (m *mockQuerier) RotateAPIKey(ctx context.Context, arg sqlc.RotateAPIKeyParams) (uuid.UUID, error) {
	return m.rotateAPIKeyFn(ctx, arg)
}

// --- helpers ---

var testUserID = uuid.New()

func sampleMonitor(uid uuid.UUID) sqlc.Monitor {
	return sqlc.Monitor{
		ID:          uuid.New(),
		ApiKey:      uuid.New(),
		UserID:      uid,
		Name:        "test-server",
		IntervalSec: 60,
		GracePeriod: 3,
		Status:      "pending",
		LastPingAt:  pgtype.Timestamptz{},
		CreatedAt:   time.Now().UTC(),
		NotifyEmail: true,
	}
}

func sampleCreatedRow(uid uuid.UUID, totalCount int64) sqlc.ListMonitorsByUserIDByCreatedRow {
	return sqlc.ListMonitorsByUserIDByCreatedRow{
		ID:          uuid.New(),
		ApiKey:      uuid.New(),
		UserID:      uid,
		Name:        "test-server",
		IntervalSec: 60,
		GracePeriod: 3,
		Status:      "pending",
		LastPingAt:  pgtype.Timestamptz{},
		CreatedAt:   time.Now().UTC(),
		NotifyEmail: true,
		TotalCount:  totalCount,
	}
}

// authReq creates an httptest request with a SessionUser in context.
func authReq(method, target string, body any) *http.Request {
	return authReqAs(method, target, body, testUserID)
}

func authReqAs(method, target string, body any, uid uuid.UUID) *http.Request {
	var buf bytes.Buffer
	if body != nil {
		_ = json.NewEncoder(&buf).Encode(body)
	}
	req := httptest.NewRequest(method, target, &buf)
	req.Header.Set("Content-Type", "application/json")
	ctx := auth.ContextWithUser(req.Context(), auth.SessionUser{
		UserID: uid.String(),
		Email:  "test@example.com",
		Name:   "Test User",
	})
	return req.WithContext(ctx)
}

// unauthReq creates a request with no user in context.
func unauthReq(method, target string) *http.Request {
	return httptest.NewRequest(method, target, nil)
}

func validBody() serverRequest {
	return serverRequest{
		Name:           "prod-api",
		IntervalSec:    60,
		GracePeriod:    3,
		NotifyChannels: []string{"email"},
	}
}

// unlimitedUser returns a CheckMonitorLimitFn that allows unlimited monitors (NULL limit).
func unlimitedUser(count int32) func(context.Context, uuid.UUID) (sqlc.CheckMonitorLimitRow, error) {
	return func(context.Context, uuid.UUID) (sqlc.CheckMonitorLimitRow, error) {
		return sqlc.CheckMonitorLimitRow{MonitorCount: count}, nil
	}
}

// limitedUser returns a CheckMonitorLimitFn with a specific limit and count.
func limitedUser(limit, count int32) func(context.Context, uuid.UUID) (sqlc.CheckMonitorLimitRow, error) {
	return func(context.Context, uuid.UUID) (sqlc.CheckMonitorLimitRow, error) {
		return sqlc.CheckMonitorLimitRow{
			MonitorLimit: pgtype.Int4{Int32: limit, Valid: true},
			MonitorCount: count,
		}, nil
	}
}

// --- Create tests ---

func TestCreate_Success(t *testing.T) {
	want := sampleMonitor(testUserID)
	mock := &mockQuerier{
		checkMonitorLimitFn: unlimitedUser(0),
		createMonitorFn: func(_ context.Context, arg sqlc.CreateMonitorParams) (sqlc.Monitor, error) {
			assert.Equal(t, testUserID, arg.UserID)
			assert.Equal(t, "prod-api", arg.Name)
			assert.Equal(t, int32(60), arg.IntervalSec)
			assert.Equal(t, int32(3), arg.GracePeriod)
			assert.True(t, arg.NotifyEmail, "notify_email should be true when email is in channels")
			return want, nil
		},
	}
	h := &ServerHandler{Queries: mock}

	req := authReq(http.MethodPost, "/api/servers", validBody())
	rec := httptest.NewRecorder()
	h.Create(rec, req)

	assert.Equal(t, http.StatusCreated, rec.Code)
	assert.Equal(t, "application/json", rec.Header().Get("Content-Type"))

	var got map[string]interface{}
	require.NoError(t, json.NewDecoder(rec.Body).Decode(&got))
	assert.Equal(t, want.Name, got["name"])
	assert.Equal(t, want.ApiKey.String(), got["api_key"], "Create should return api_key (one-time view)")
}

func TestCreate_InvalidJSON(t *testing.T) {
	h := &ServerHandler{Queries: &mockQuerier{
		checkMonitorLimitFn: unlimitedUser(0),
	}}

	req := authReq(http.MethodPost, "/api/servers", nil)
	req.Body = http.NoBody
	rec := httptest.NewRecorder()
	h.Create(rec, req)

	assert.Equal(t, http.StatusBadRequest, rec.Code)
}

func TestCreate_ValidationErrors(t *testing.T) {
	tests := []struct {
		name string
		body serverRequest
		want string
	}{
		{"empty name", serverRequest{Name: "", IntervalSec: 60, GracePeriod: 3}, "name is required"},
		{"whitespace only", serverRequest{Name: "   ", IntervalSec: 60, GracePeriod: 3}, "name is required"},
		{"long name", serverRequest{Name: strings.Repeat("a", 256), IntervalSec: 60, GracePeriod: 3}, "name must be 255 characters or fewer"},
		{"zero interval", serverRequest{Name: "x", IntervalSec: 0, GracePeriod: 3}, "interval_sec must be positive"},
		{"negative interval", serverRequest{Name: "x", IntervalSec: -1, GracePeriod: 3}, "interval_sec must be positive"},
		{"zero grace", serverRequest{Name: "x", IntervalSec: 60, GracePeriod: 0}, "grace_period must be positive"},
		{"negative grace", serverRequest{Name: "x", IntervalSec: 60, GracePeriod: -1}, "grace_period must be positive"},
		{"invalid discord channel id (letters)", serverRequest{Name: "x", IntervalSec: 60, GracePeriod: 3, DiscordChannelID: ptr("abc")}, "discord_channel_id must be a valid snowflake ID"},
		{"invalid discord channel id (too short)", serverRequest{Name: "x", IntervalSec: 60, GracePeriod: 3, DiscordChannelID: ptr("12345")}, "discord_channel_id must be a valid snowflake ID"},
		{"invalid discord channel id (path traversal)", serverRequest{Name: "x", IntervalSec: 60, GracePeriod: 3, DiscordChannelID: ptr("../users/@me")}, "discord_channel_id must be a valid snowflake ID"},
		{"invalid slack channel id (lowercase)", serverRequest{Name: "x", IntervalSec: 60, GracePeriod: 3, SlackChannelID: ptr("c01234abcde")}, "slack_channel_id must be a valid Slack channel ID"},
		{"invalid slack channel id (too short)", serverRequest{Name: "x", IntervalSec: 60, GracePeriod: 3, SlackChannelID: ptr("C0123")}, "slack_channel_id must be a valid Slack channel ID"},
		{"invalid slack workspace id (lowercase)", serverRequest{Name: "x", IntervalSec: 60, GracePeriod: 3, SlackWorkspaceID: ptr("t12345")}, "slack_workspace_id must be a valid Slack workspace ID"},
		{"invalid slack workspace id (too long)", serverRequest{Name: "x", IntervalSec: 60, GracePeriod: 3, SlackWorkspaceID: ptr("T123456789012345678901")}, "slack_workspace_id must be a valid Slack workspace ID"},
		{"slack enabled without workspace", serverRequest{Name: "x", IntervalSec: 60, GracePeriod: 3, NotifyChannels: []string{"slack"}, SlackChannelID: ptr("C012345ABCD")}, "slack_workspace_id is required when Slack notifications are enabled"},
		{"slack enabled without channel", serverRequest{Name: "x", IntervalSec: 60, GracePeriod: 3, NotifyChannels: []string{"slack"}, SlackWorkspaceID: ptr("T12345")}, "slack_channel_id is required when Slack notifications are enabled"},
	}

	h := &ServerHandler{Queries: &mockQuerier{checkMonitorLimitFn: unlimitedUser(0)}}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			req := authReq(http.MethodPost, "/api/servers", tt.body)
			rec := httptest.NewRecorder()
			h.Create(rec, req)

			assert.Equal(t, http.StatusBadRequest, rec.Code)
			assert.Contains(t, rec.Body.String(), tt.want)
		})
	}
}

func TestCreate_TrimsWhitespace(t *testing.T) {
	want := sampleMonitor(testUserID)
	mock := &mockQuerier{
		checkMonitorLimitFn: unlimitedUser(0),
		createMonitorFn: func(_ context.Context, arg sqlc.CreateMonitorParams) (sqlc.Monitor, error) {
			assert.Equal(t, "prod-api", arg.Name, "name should be trimmed before reaching DB")
			return want, nil
		},
	}
	h := &ServerHandler{Queries: mock}

	body := serverRequest{Name: "  prod-api  ", IntervalSec: 60, GracePeriod: 3}
	req := authReq(http.MethodPost, "/api/servers", body)
	rec := httptest.NewRecorder()
	h.Create(rec, req)

	assert.Equal(t, http.StatusCreated, rec.Code)
}

func TestCreate_DBError(t *testing.T) {
	mock := &mockQuerier{
		checkMonitorLimitFn: unlimitedUser(0),
		createMonitorFn: func(context.Context, sqlc.CreateMonitorParams) (sqlc.Monitor, error) {
			return sqlc.Monitor{}, fmt.Errorf("connection refused")
		},
	}
	h := &ServerHandler{Queries: mock}

	req := authReq(http.MethodPost, "/api/servers", validBody())
	rec := httptest.NewRecorder()
	h.Create(rec, req)

	assert.Equal(t, http.StatusInternalServerError, rec.Code)
}

func TestCreate_NoAuth(t *testing.T) {
	h := &ServerHandler{Queries: &mockQuerier{}}

	req := unauthReq(http.MethodPost, "/api/servers")
	rec := httptest.NewRecorder()
	h.Create(rec, req)

	assert.Equal(t, http.StatusUnauthorized, rec.Code)
}

// --- mockTxBeginner ---

// mockRow satisfies pgx.Row for test purposes.
type mockRow struct {
	scanFn func(dest ...any) error
}

func (r *mockRow) Scan(dest ...any) error { return r.scanFn(dest...) }

// limitCheckRow returns a mockRow that scans CheckMonitorLimit results.
func limitCheckRow(limit int32, limitValid bool, count int32) *mockRow {
	return &mockRow{scanFn: func(dest ...any) error {
		*dest[0].(*pgtype.Int4) = pgtype.Int4{Int32: limit, Valid: limitValid}
		*dest[1].(*int32) = count
		return nil
	}}
}

// createMonitorRow returns a mockRow that scans CreateMonitor results.
func createMonitorRow() *mockRow {
	return &mockRow{scanFn: func(dest ...any) error {
		*dest[0].(*uuid.UUID) = uuid.New()  // id
		*dest[1].(*uuid.UUID) = uuid.New()  // api_key
		*dest[2].(*uuid.UUID) = testUserID  // user_id
		*dest[3].(*string) = "prod-api"     // name
		*dest[4].(*int32) = 60              // interval_sec
		*dest[5].(*int32) = 3               // grace_period
		*dest[6].(*string) = "pending"      // status
		*dest[7].(*pgtype.Timestamptz) = pgtype.Timestamptz{} // last_ping_at
		*dest[8].(*time.Time) = time.Now()  // created_at
		*dest[9].(*bool) = true             // notify_email
		*dest[10].(*bool) = false           // notify_discord
		*dest[11].(*pgtype.Text) = pgtype.Text{} // discord_channel_id
		*dest[12].(*bool) = false           // notify_slack
		*dest[13].(*pgtype.Text) = pgtype.Text{} // slack_channel_id
		*dest[14].(*pgtype.Text) = pgtype.Text{} // slack_workspace_id
		return nil
	}}
}

// mockTx satisfies pgx.Tx for test purposes. Only Commit, Rollback, and
// QueryRow are implemented; other promoted methods panic if called (test bug).
type mockTx struct {
	pgx.Tx // embed to satisfy interface; unused methods panic
	calls      int
	queryRowFn func(call int) pgx.Row
	commitFn   func() error // nil = success
}

func (m *mockTx) Commit(_ context.Context) error {
	if m.commitFn != nil {
		return m.commitFn()
	}
	return nil
}
func (m *mockTx) Rollback(_ context.Context) error { return nil }
func (m *mockTx) QueryRow(_ context.Context, _ string, _ ...any) pgx.Row {
	m.calls++
	return m.queryRowFn(m.calls)
}

type mockTxBeginner struct {
	beginFn func(ctx context.Context) (pgx.Tx, error)
}

func (m *mockTxBeginner) Begin(ctx context.Context) (pgx.Tx, error) {
	return m.beginFn(ctx)
}

// --- Monitor limit tests ---

func TestCreate_UnderLimit(t *testing.T) {
	want := sampleMonitor(testUserID)
	mock := &mockQuerier{
		checkMonitorLimitFn: limitedUser(5, 3),
		createMonitorFn: func(_ context.Context, _ sqlc.CreateMonitorParams) (sqlc.Monitor, error) {
			return want, nil
		},
	}
	h := &ServerHandler{Queries: mock}

	req := authReq(http.MethodPost, "/api/servers", validBody())
	rec := httptest.NewRecorder()
	h.Create(rec, req)

	assert.Equal(t, http.StatusCreated, rec.Code)
}

func TestCreate_AtLimit(t *testing.T) {
	mock := &mockQuerier{
		checkMonitorLimitFn: limitedUser(5, 5),
	}
	h := &ServerHandler{Queries: mock}

	req := authReq(http.MethodPost, "/api/servers", validBody())
	rec := httptest.NewRecorder()
	h.Create(rec, req)

	assert.Equal(t, http.StatusForbidden, rec.Code)
	assert.Contains(t, rec.Body.String(), "monitor limit reached")
}

func TestCreate_OverLimit(t *testing.T) {
	mock := &mockQuerier{
		checkMonitorLimitFn: limitedUser(5, 7),
	}
	h := &ServerHandler{Queries: mock}

	req := authReq(http.MethodPost, "/api/servers", validBody())
	rec := httptest.NewRecorder()
	h.Create(rec, req)

	assert.Equal(t, http.StatusForbidden, rec.Code)
	assert.Contains(t, rec.Body.String(), "monitor limit reached")
}

func TestCreate_UnlimitedUser(t *testing.T) {
	want := sampleMonitor(testUserID)
	mock := &mockQuerier{
		checkMonitorLimitFn: unlimitedUser(10),
		createMonitorFn: func(_ context.Context, _ sqlc.CreateMonitorParams) (sqlc.Monitor, error) {
			return want, nil
		},
	}
	h := &ServerHandler{Queries: mock}

	req := authReq(http.MethodPost, "/api/servers", validBody())
	rec := httptest.NewRecorder()
	h.Create(rec, req)

	assert.Equal(t, http.StatusCreated, rec.Code)
}

func TestCreate_LimitCheckDBError(t *testing.T) {
	mock := &mockQuerier{
		checkMonitorLimitFn: func(context.Context, uuid.UUID) (sqlc.CheckMonitorLimitRow, error) {
			return sqlc.CheckMonitorLimitRow{}, fmt.Errorf("connection refused")
		},
	}
	h := &ServerHandler{Queries: mock}

	req := authReq(http.MethodPost, "/api/servers", validBody())
	rec := httptest.NewRecorder()
	h.Create(rec, req)

	assert.Equal(t, http.StatusInternalServerError, rec.Code)
	assert.Contains(t, rec.Body.String(), "failed to create monitor")
}

func TestCreate_ZeroLimit(t *testing.T) {
	mock := &mockQuerier{
		checkMonitorLimitFn: limitedUser(0, 0),
	}
	h := &ServerHandler{Queries: mock}

	req := authReq(http.MethodPost, "/api/servers", validBody())
	rec := httptest.NewRecorder()
	h.Create(rec, req)

	assert.Equal(t, http.StatusForbidden, rec.Code)
	assert.Contains(t, rec.Body.String(), "monitor limit reached")
}

// --- Transactional create tests ---

func TestCreate_TxPath_Success(t *testing.T) {
	tx := &mockTx{queryRowFn: func(call int) pgx.Row {
		switch call {
		case 1:
			return limitCheckRow(5, true, 2)
		case 2:
			return createMonitorRow()
		default:
			t.Fatalf("unexpected QueryRow call %d", call)
			return nil
		}
	}}
	pool := &mockTxBeginner{
		beginFn: func(_ context.Context) (pgx.Tx, error) { return tx, nil },
	}
	h := &ServerHandler{Pool: pool}

	req := authReq(http.MethodPost, "/api/servers", validBody())
	rec := httptest.NewRecorder()
	h.Create(rec, req)

	assert.Equal(t, http.StatusCreated, rec.Code)
}

func TestCreate_TxPath_LimitHit(t *testing.T) {
	tx := &mockTx{queryRowFn: func(call int) pgx.Row {
		return limitCheckRow(5, true, 5) // at limit
	}}
	pool := &mockTxBeginner{
		beginFn: func(_ context.Context) (pgx.Tx, error) { return tx, nil },
	}
	h := &ServerHandler{Pool: pool}

	req := authReq(http.MethodPost, "/api/servers", validBody())
	rec := httptest.NewRecorder()
	h.Create(rec, req)

	assert.Equal(t, http.StatusForbidden, rec.Code)
	assert.Contains(t, rec.Body.String(), "monitor limit reached")
}

func TestCreate_TxPath_BeginError(t *testing.T) {
	pool := &mockTxBeginner{
		beginFn: func(_ context.Context) (pgx.Tx, error) {
			return nil, fmt.Errorf("pool exhausted")
		},
	}
	h := &ServerHandler{Pool: pool}

	req := authReq(http.MethodPost, "/api/servers", validBody())
	rec := httptest.NewRecorder()
	h.Create(rec, req)

	assert.Equal(t, http.StatusInternalServerError, rec.Code)
	assert.Contains(t, rec.Body.String(), "failed to create monitor")
}

func TestCreate_TxPath_CommitError(t *testing.T) {
	tx := &mockTx{
		queryRowFn: func(call int) pgx.Row {
			switch call {
			case 1:
				return limitCheckRow(5, true, 2)
			case 2:
				return createMonitorRow()
			default:
				t.Fatalf("unexpected QueryRow call %d", call)
				return nil
			}
		},
		commitFn: func() error { return fmt.Errorf("serialization failure") },
	}
	pool := &mockTxBeginner{
		beginFn: func(_ context.Context) (pgx.Tx, error) { return tx, nil },
	}
	h := &ServerHandler{Pool: pool}

	req := authReq(http.MethodPost, "/api/servers", validBody())
	rec := httptest.NewRecorder()
	h.Create(rec, req)

	assert.Equal(t, http.StatusInternalServerError, rec.Code)
	assert.Contains(t, rec.Body.String(), "failed to create monitor")
}

func TestCreate_TxPath_CreateDBError(t *testing.T) {
	tx := &mockTx{queryRowFn: func(call int) pgx.Row {
		switch call {
		case 1:
			return limitCheckRow(5, true, 2) // under limit, proceed to create
		case 2:
			return &mockRow{scanFn: func(_ ...any) error {
				return fmt.Errorf("unique_violation")
			}}
		default:
			t.Fatalf("unexpected QueryRow call %d", call)
			return nil
		}
	}}
	pool := &mockTxBeginner{
		beginFn: func(_ context.Context) (pgx.Tx, error) { return tx, nil },
	}
	h := &ServerHandler{Pool: pool}

	req := authReq(http.MethodPost, "/api/servers", validBody())
	rec := httptest.NewRecorder()
	h.Create(rec, req)

	assert.Equal(t, http.StatusInternalServerError, rec.Code)
	assert.Contains(t, rec.Body.String(), "failed to create monitor")
}

// --- List tests ---

func TestList_Success(t *testing.T) {
	rows := []sqlc.ListMonitorsByUserIDByCreatedRow{sampleCreatedRow(testUserID, 2), sampleCreatedRow(testUserID, 2)}
	mock := &mockQuerier{
		listByCreatedFn: func(_ context.Context, arg sqlc.ListMonitorsByUserIDByCreatedParams) ([]sqlc.ListMonitorsByUserIDByCreatedRow, error) {
			assert.Equal(t, testUserID, arg.UserID)
			assert.Equal(t, int32(5), arg.Limit)
			assert.Equal(t, int32(0), arg.Offset)
			return rows, nil
		},
	}
	h := &ServerHandler{Queries: mock}

	req := authReq(http.MethodGet, "/api/servers", nil)
	rec := httptest.NewRecorder()
	h.List(rec, req)

	assert.Equal(t, http.StatusOK, rec.Code)

	var got listResponse
	require.NoError(t, json.NewDecoder(rec.Body).Decode(&got))
	assert.Len(t, got.Servers, 2)
	assert.Equal(t, int64(2), got.Total)
	assert.Equal(t, 1, got.Page)
	assert.Equal(t, 5, got.PerPage)
	for _, m := range got.Servers {
		assert.NotEqual(t, uuid.Nil, m.ID, "server should have an ID")
	}
}

func TestList_Pagination(t *testing.T) {
	mock := &mockQuerier{
		listByCreatedFn: func(_ context.Context, arg sqlc.ListMonitorsByUserIDByCreatedParams) ([]sqlc.ListMonitorsByUserIDByCreatedRow, error) {
			assert.Equal(t, int32(5), arg.Limit)
			assert.Equal(t, int32(10), arg.Offset, "page 3 should offset by 10")
			return []sqlc.ListMonitorsByUserIDByCreatedRow{sampleCreatedRow(testUserID, 25)}, nil
		},
	}
	h := &ServerHandler{Queries: mock}

	req := authReq(http.MethodGet, "/api/servers?page=3", nil)
	rec := httptest.NewRecorder()
	h.List(rec, req)

	assert.Equal(t, http.StatusOK, rec.Code)

	var got listResponse
	require.NoError(t, json.NewDecoder(rec.Body).Decode(&got))
	assert.Equal(t, 3, got.Page)
	assert.Equal(t, int64(25), got.Total)
	assert.Len(t, got.Servers, 1)
}

func TestList_InvalidPage(t *testing.T) {
	mock := &mockQuerier{
		listByCreatedFn: func(_ context.Context, arg sqlc.ListMonitorsByUserIDByCreatedParams) ([]sqlc.ListMonitorsByUserIDByCreatedRow, error) {
			assert.Equal(t, int32(0), arg.Offset, "invalid page should default to page 1")
			return []sqlc.ListMonitorsByUserIDByCreatedRow{}, nil
		},
	}
	h := &ServerHandler{Queries: mock}

	req := authReq(http.MethodGet, "/api/servers?page=abc", nil)
	rec := httptest.NewRecorder()
	h.List(rec, req)

	assert.Equal(t, http.StatusOK, rec.Code)

	var got listResponse
	require.NoError(t, json.NewDecoder(rec.Body).Decode(&got))
	assert.Equal(t, 1, got.Page)
}

func TestList_Empty(t *testing.T) {
	mock := &mockQuerier{
		listByCreatedFn: func(context.Context, sqlc.ListMonitorsByUserIDByCreatedParams) ([]sqlc.ListMonitorsByUserIDByCreatedRow, error) {
			return []sqlc.ListMonitorsByUserIDByCreatedRow{}, nil
		},
	}
	h := &ServerHandler{Queries: mock}

	req := authReq(http.MethodGet, "/api/servers", nil)
	rec := httptest.NewRecorder()
	h.List(rec, req)

	assert.Equal(t, http.StatusOK, rec.Code)

	var got listResponse
	require.NoError(t, json.NewDecoder(rec.Body).Decode(&got))
	assert.Empty(t, got.Servers)
	assert.Equal(t, int64(0), got.Total)
}

func TestList_DBError(t *testing.T) {
	mock := &mockQuerier{
		listByCreatedFn: func(context.Context, sqlc.ListMonitorsByUserIDByCreatedParams) ([]sqlc.ListMonitorsByUserIDByCreatedRow, error) {
			return nil, fmt.Errorf("db down")
		},
	}
	h := &ServerHandler{Queries: mock}

	req := authReq(http.MethodGet, "/api/servers", nil)
	rec := httptest.NewRecorder()
	h.List(rec, req)

	assert.Equal(t, http.StatusInternalServerError, rec.Code)
}

// --- Sort dispatch tests ---

func TestList_SortDispatch(t *testing.T) {
	tests := []struct {
		name     string
		sort     string
		wantSort string // which mock should be called
	}{
		{"default (empty)", "", "created"},
		{"explicit created", "created", "created"},
		{"name", "name", "name"},
		{"status", "status", "status"},
		{"invalid defaults to created", "bogus", "created"},
		{"unknown value defaults to created", "DROP_TABLE", "created"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			called := ""
			mock := &mockQuerier{
				listByCreatedFn: func(_ context.Context, _ sqlc.ListMonitorsByUserIDByCreatedParams) ([]sqlc.ListMonitorsByUserIDByCreatedRow, error) {
					called = "created"
					return []sqlc.ListMonitorsByUserIDByCreatedRow{}, nil
				},
				listByNameFn: func(_ context.Context, _ sqlc.ListMonitorsByUserIDByNameParams) ([]sqlc.ListMonitorsByUserIDByNameRow, error) {
					called = "name"
					return []sqlc.ListMonitorsByUserIDByNameRow{}, nil
				},
				listByStatusFn: func(_ context.Context, _ sqlc.ListMonitorsByUserIDByStatusParams) ([]sqlc.ListMonitorsByUserIDByStatusRow, error) {
					called = "status"
					return []sqlc.ListMonitorsByUserIDByStatusRow{}, nil
				},
			}
			h := &ServerHandler{Queries: mock}

			target := "/api/servers"
			if tt.sort != "" {
				target += "?sort=" + tt.sort
			}
			req := authReq(http.MethodGet, target, nil)
			rec := httptest.NewRecorder()
			h.List(rec, req)

			assert.Equal(t, http.StatusOK, rec.Code)
			assert.Equal(t, tt.wantSort, called, "expected %s query to be called", tt.wantSort)
		})
	}
}

func TestList_SortWithPagination(t *testing.T) {
	mock := &mockQuerier{
		listByNameFn: func(_ context.Context, arg sqlc.ListMonitorsByUserIDByNameParams) ([]sqlc.ListMonitorsByUserIDByNameRow, error) {
			assert.Equal(t, int32(5), arg.Limit)
			assert.Equal(t, int32(10), arg.Offset, "page 3 should offset by 10")
			return []sqlc.ListMonitorsByUserIDByNameRow{{
				ID: uuid.New(), UserID: testUserID, Name: "alpha",
				IntervalSec: 60, GracePeriod: 3, Status: "pending",
				CreatedAt: time.Now().UTC(), TotalCount: 15,
			}}, nil
		},
	}
	h := &ServerHandler{Queries: mock}

	req := authReq(http.MethodGet, "/api/servers?sort=name&page=3", nil)
	rec := httptest.NewRecorder()
	h.List(rec, req)

	assert.Equal(t, http.StatusOK, rec.Code)

	var got listResponse
	require.NoError(t, json.NewDecoder(rec.Body).Decode(&got))
	assert.Equal(t, 3, got.Page)
	assert.Equal(t, int64(15), got.Total)
	assert.Len(t, got.Servers, 1)
}

// --- List usage tests ---

func TestList_UsageLimited(t *testing.T) {
	mock := &mockQuerier{
		listByCreatedFn: func(context.Context, sqlc.ListMonitorsByUserIDByCreatedParams) ([]sqlc.ListMonitorsByUserIDByCreatedRow, error) {
			return []sqlc.ListMonitorsByUserIDByCreatedRow{sampleCreatedRow(testUserID, 1)}, nil
		},
		getMonitorUsageFn: func(_ context.Context, uid uuid.UUID) (sqlc.GetMonitorUsageRow, error) {
			assert.Equal(t, testUserID, uid)
			return sqlc.GetMonitorUsageRow{
				MonitorCount: 3,
				MonitorLimit: pgtype.Int4{Int32: 5, Valid: true},
			}, nil
		},
	}
	h := &ServerHandler{Queries: mock}

	req := authReq(http.MethodGet, "/api/servers", nil)
	rec := httptest.NewRecorder()
	h.List(rec, req)

	assert.Equal(t, http.StatusOK, rec.Code)

	var got listResponse
	require.NoError(t, json.NewDecoder(rec.Body).Decode(&got))
	assert.Equal(t, int32(3), got.MonitorCount)
	require.NotNil(t, got.MonitorLimit)
	assert.Equal(t, int32(5), *got.MonitorLimit)
}

func TestList_UsageUnlimited(t *testing.T) {
	mock := &mockQuerier{
		listByCreatedFn: func(context.Context, sqlc.ListMonitorsByUserIDByCreatedParams) ([]sqlc.ListMonitorsByUserIDByCreatedRow, error) {
			return []sqlc.ListMonitorsByUserIDByCreatedRow{sampleCreatedRow(testUserID, 1)}, nil
		},
		getMonitorUsageFn: func(_ context.Context, _ uuid.UUID) (sqlc.GetMonitorUsageRow, error) {
			return sqlc.GetMonitorUsageRow{MonitorCount: 7}, nil
		},
	}
	h := &ServerHandler{Queries: mock}

	req := authReq(http.MethodGet, "/api/servers", nil)
	rec := httptest.NewRecorder()
	h.List(rec, req)

	assert.Equal(t, http.StatusOK, rec.Code)

	var got listResponse
	require.NoError(t, json.NewDecoder(rec.Body).Decode(&got))
	assert.Equal(t, int32(7), got.MonitorCount)
	assert.Nil(t, got.MonitorLimit)
}

func TestList_UsageDBError(t *testing.T) {
	mock := &mockQuerier{
		listByCreatedFn: func(context.Context, sqlc.ListMonitorsByUserIDByCreatedParams) ([]sqlc.ListMonitorsByUserIDByCreatedRow, error) {
			return []sqlc.ListMonitorsByUserIDByCreatedRow{sampleCreatedRow(testUserID, 1)}, nil
		},
		getMonitorUsageFn: func(context.Context, uuid.UUID) (sqlc.GetMonitorUsageRow, error) {
			return sqlc.GetMonitorUsageRow{}, fmt.Errorf("connection refused")
		},
	}
	h := &ServerHandler{Queries: mock}

	req := authReq(http.MethodGet, "/api/servers", nil)
	rec := httptest.NewRecorder()
	h.List(rec, req)

	assert.Equal(t, http.StatusInternalServerError, rec.Code)
	assert.Contains(t, rec.Body.String(), "failed to list monitors")
}

// --- Get tests ---

func TestGet_Success(t *testing.T) {
	want := sampleMonitor(testUserID)
	mock := &mockQuerier{
		getMonitorFn: func(_ context.Context, arg sqlc.GetMonitorParams) (sqlc.Monitor, error) {
			assert.Equal(t, want.ID, arg.ID)
			assert.Equal(t, testUserID, arg.UserID)
			return want, nil
		},
	}
	h := &ServerHandler{Queries: mock}

	req := authReq(http.MethodGet, "/api/servers/"+want.ID.String(), nil)
	req.SetPathValue("id", want.ID.String())
	rec := httptest.NewRecorder()
	h.Get(rec, req)

	assert.Equal(t, http.StatusOK, rec.Code)

	var got map[string]interface{}
	require.NoError(t, json.NewDecoder(rec.Body).Decode(&got))
	assert.Equal(t, want.ID.String(), got["id"])
	assert.Nil(t, got["api_key"], "Get should not expose api_key")
}

func TestGet_NotFound(t *testing.T) {
	mock := &mockQuerier{
		getMonitorFn: func(context.Context, sqlc.GetMonitorParams) (sqlc.Monitor, error) {
			return sqlc.Monitor{}, pgx.ErrNoRows
		},
	}
	h := &ServerHandler{Queries: mock}

	mid := uuid.New()
	req := authReq(http.MethodGet, "/api/servers/"+mid.String(), nil)
	req.SetPathValue("id", mid.String())
	rec := httptest.NewRecorder()
	h.Get(rec, req)

	assert.Equal(t, http.StatusNotFound, rec.Code)
}

func TestGet_InvalidID(t *testing.T) {
	h := &ServerHandler{Queries: &mockQuerier{}}

	req := authReq(http.MethodGet, "/api/servers/not-a-uuid", nil)
	req.SetPathValue("id", "not-a-uuid")
	rec := httptest.NewRecorder()
	h.Get(rec, req)

	assert.Equal(t, http.StatusBadRequest, rec.Code)
}

func TestGet_DBError(t *testing.T) {
	mock := &mockQuerier{
		getMonitorFn: func(context.Context, sqlc.GetMonitorParams) (sqlc.Monitor, error) {
			return sqlc.Monitor{}, fmt.Errorf("timeout")
		},
	}
	h := &ServerHandler{Queries: mock}

	mid := uuid.New()
	req := authReq(http.MethodGet, "/api/servers/"+mid.String(), nil)
	req.SetPathValue("id", mid.String())
	rec := httptest.NewRecorder()
	h.Get(rec, req)

	assert.Equal(t, http.StatusInternalServerError, rec.Code)
}

// --- Update tests ---

func TestUpdate_Success(t *testing.T) {
	want := sampleMonitor(testUserID)
	want.Name = "updated-name"
	want.IntervalSec = 120
	want.GracePeriod = 5

	mock := &mockQuerier{
		updateMonitorFn: func(_ context.Context, arg sqlc.UpdateMonitorParams) (sqlc.Monitor, error) {
			assert.Equal(t, want.ID, arg.ID)
			assert.Equal(t, testUserID, arg.UserID)
			assert.Equal(t, "updated-name", arg.Name)
			assert.Equal(t, int32(120), arg.IntervalSec)
			assert.Equal(t, int32(5), arg.GracePeriod)
			return want, nil
		},
	}
	h := &ServerHandler{Queries: mock}

	body := serverRequest{Name: "updated-name", IntervalSec: 120, GracePeriod: 5}
	req := authReq(http.MethodPut, "/api/servers/"+want.ID.String(), body)
	req.SetPathValue("id", want.ID.String())
	rec := httptest.NewRecorder()
	h.Update(rec, req)

	assert.Equal(t, http.StatusOK, rec.Code)

	var got map[string]interface{}
	require.NoError(t, json.NewDecoder(rec.Body).Decode(&got))
	assert.Equal(t, "updated-name", got["name"])
	assert.Nil(t, got["api_key"], "Update should not expose api_key")
}

func TestUpdate_NotFound(t *testing.T) {
	mock := &mockQuerier{
		updateMonitorFn: func(context.Context, sqlc.UpdateMonitorParams) (sqlc.Monitor, error) {
			return sqlc.Monitor{}, pgx.ErrNoRows
		},
	}
	h := &ServerHandler{Queries: mock}

	mid := uuid.New()
	req := authReq(http.MethodPut, "/api/servers/"+mid.String(), validBody())
	req.SetPathValue("id", mid.String())
	rec := httptest.NewRecorder()
	h.Update(rec, req)

	assert.Equal(t, http.StatusNotFound, rec.Code)
}

func TestUpdate_ValidationErrors(t *testing.T) {
	h := &ServerHandler{Queries: &mockQuerier{}}
	mid := uuid.New()

	tests := []struct {
		name string
		body serverRequest
		want string
	}{
		{"empty name", serverRequest{Name: "", IntervalSec: 60, GracePeriod: 3}, "name is required"},
		{"whitespace only", serverRequest{Name: "\t \n", IntervalSec: 60, GracePeriod: 3}, "name is required"},
		{"zero interval", serverRequest{Name: "x", IntervalSec: 0, GracePeriod: 3}, "interval_sec must be positive"},
		{"zero grace", serverRequest{Name: "x", IntervalSec: 60, GracePeriod: 0}, "grace_period must be positive"},
		{"invalid discord channel id", serverRequest{Name: "x", IntervalSec: 60, GracePeriod: 3, DiscordChannelID: ptr("../users/@me")}, "discord_channel_id must be a valid snowflake ID"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			req := authReq(http.MethodPut, "/api/servers/"+mid.String(), tt.body)
			req.SetPathValue("id", mid.String())
			rec := httptest.NewRecorder()
			h.Update(rec, req)

			assert.Equal(t, http.StatusBadRequest, rec.Code)
			assert.Contains(t, rec.Body.String(), tt.want)
		})
	}
}

func TestUpdate_InvalidJSON(t *testing.T) {
	h := &ServerHandler{Queries: &mockQuerier{}}
	mid := uuid.New()

	req := authReq(http.MethodPut, "/api/servers/"+mid.String(), nil)
	req.SetPathValue("id", mid.String())
	req.Body = http.NoBody
	rec := httptest.NewRecorder()
	h.Update(rec, req)

	assert.Equal(t, http.StatusBadRequest, rec.Code)
}

func TestUpdate_InvalidID(t *testing.T) {
	h := &ServerHandler{Queries: &mockQuerier{}}

	req := authReq(http.MethodPut, "/api/servers/bad", validBody())
	req.SetPathValue("id", "bad")
	rec := httptest.NewRecorder()
	h.Update(rec, req)

	assert.Equal(t, http.StatusBadRequest, rec.Code)
}

// --- Delete tests ---

func TestDelete_Success(t *testing.T) {
	mock := &mockQuerier{
		deleteMonitorFn: func(_ context.Context, arg sqlc.DeleteMonitorParams) (pgconn.CommandTag, error) {
			assert.Equal(t, testUserID, arg.UserID)
			return pgconn.NewCommandTag("DELETE 1"), nil
		},
	}
	h := &ServerHandler{Queries: mock}

	mid := uuid.New()
	req := authReq(http.MethodDelete, "/api/servers/"+mid.String(), nil)
	req.SetPathValue("id", mid.String())
	rec := httptest.NewRecorder()
	h.Delete(rec, req)

	assert.Equal(t, http.StatusNoContent, rec.Code)
	assert.Empty(t, rec.Body.String())
}

func TestDelete_NotFound(t *testing.T) {
	mock := &mockQuerier{
		deleteMonitorFn: func(context.Context, sqlc.DeleteMonitorParams) (pgconn.CommandTag, error) {
			return pgconn.NewCommandTag("DELETE 0"), nil
		},
	}
	h := &ServerHandler{Queries: mock}

	mid := uuid.New()
	req := authReq(http.MethodDelete, "/api/servers/"+mid.String(), nil)
	req.SetPathValue("id", mid.String())
	rec := httptest.NewRecorder()
	h.Delete(rec, req)

	assert.Equal(t, http.StatusNotFound, rec.Code)
}

func TestDelete_DBError(t *testing.T) {
	mock := &mockQuerier{
		deleteMonitorFn: func(context.Context, sqlc.DeleteMonitorParams) (pgconn.CommandTag, error) {
			return pgconn.CommandTag{}, fmt.Errorf("db error")
		},
	}
	h := &ServerHandler{Queries: mock}

	mid := uuid.New()
	req := authReq(http.MethodDelete, "/api/servers/"+mid.String(), nil)
	req.SetPathValue("id", mid.String())
	rec := httptest.NewRecorder()
	h.Delete(rec, req)

	assert.Equal(t, http.StatusInternalServerError, rec.Code)
}

func TestDelete_InvalidID(t *testing.T) {
	h := &ServerHandler{Queries: &mockQuerier{}}

	req := authReq(http.MethodDelete, "/api/servers/bad", nil)
	req.SetPathValue("id", "bad")
	rec := httptest.NewRecorder()
	h.Delete(rec, req)

	assert.Equal(t, http.StatusBadRequest, rec.Code)
}

// --- RotateKey tests ---

func TestRotateKey_Success(t *testing.T) {
	newKey := uuid.New()
	mock := &mockQuerier{
		rotateAPIKeyFn: func(_ context.Context, arg sqlc.RotateAPIKeyParams) (uuid.UUID, error) {
			assert.Equal(t, testUserID, arg.UserID)
			return newKey, nil
		},
	}
	h := &ServerHandler{Queries: mock}

	mid := uuid.New()
	req := authReq(http.MethodPost, "/api/servers/"+mid.String()+"/rotate", nil)
	req.SetPathValue("id", mid.String())
	rec := httptest.NewRecorder()
	h.RotateKey(rec, req)

	assert.Equal(t, http.StatusOK, rec.Code)

	var got map[string]string
	require.NoError(t, json.NewDecoder(rec.Body).Decode(&got))
	assert.Equal(t, newKey.String(), got["api_key"])
}

func TestRotateKey_NotFound(t *testing.T) {
	mock := &mockQuerier{
		rotateAPIKeyFn: func(context.Context, sqlc.RotateAPIKeyParams) (uuid.UUID, error) {
			return uuid.Nil, pgx.ErrNoRows
		},
	}
	h := &ServerHandler{Queries: mock}

	mid := uuid.New()
	req := authReq(http.MethodPost, "/api/servers/"+mid.String()+"/rotate", nil)
	req.SetPathValue("id", mid.String())
	rec := httptest.NewRecorder()
	h.RotateKey(rec, req)

	assert.Equal(t, http.StatusNotFound, rec.Code)
}

func TestRotateKey_DBError(t *testing.T) {
	mock := &mockQuerier{
		rotateAPIKeyFn: func(context.Context, sqlc.RotateAPIKeyParams) (uuid.UUID, error) {
			return uuid.Nil, fmt.Errorf("db error")
		},
	}
	h := &ServerHandler{Queries: mock}

	mid := uuid.New()
	req := authReq(http.MethodPost, "/api/servers/"+mid.String()+"/rotate", nil)
	req.SetPathValue("id", mid.String())
	rec := httptest.NewRecorder()
	h.RotateKey(rec, req)

	assert.Equal(t, http.StatusInternalServerError, rec.Code)
}

func TestRotateKey_InvalidID(t *testing.T) {
	h := &ServerHandler{Queries: &mockQuerier{}}

	req := authReq(http.MethodPost, "/api/servers/bad/rotate", nil)
	req.SetPathValue("id", "bad")
	rec := httptest.NewRecorder()
	h.RotateKey(rec, req)

	assert.Equal(t, http.StatusBadRequest, rec.Code)
}

// --- Cross-cutting: body size / malformed input ---

func TestCreate_HugeBody_Rejected(t *testing.T) {
	h := &ServerHandler{Queries: &mockQuerier{checkMonitorLimitFn: unlimitedUser(0)}}

	// Body exceeds maxBodySize (1 MB) — should be rejected by MaxBytesReader.
	huge := `{"name":"` + strings.Repeat("x", 1<<20+1) + `","interval_sec":60,"grace_period":3}`
	req := authReq(http.MethodPost, "/api/servers", json.RawMessage(huge))
	rec := httptest.NewRecorder()
	h.Create(rec, req)

	assert.Equal(t, http.StatusBadRequest, rec.Code)
}

// --- Cross-cutting: NoAuth for all endpoints ---

func TestList_NoAuth(t *testing.T) {
	h := &ServerHandler{Queries: &mockQuerier{}}

	req := unauthReq(http.MethodGet, "/api/servers")
	rec := httptest.NewRecorder()
	h.List(rec, req)

	assert.Equal(t, http.StatusUnauthorized, rec.Code)
}

func TestUpdate_NoAuth(t *testing.T) {
	h := &ServerHandler{Queries: &mockQuerier{}}

	req := unauthReq(http.MethodPut, "/api/servers/"+uuid.New().String())
	rec := httptest.NewRecorder()
	h.Update(rec, req)

	assert.Equal(t, http.StatusUnauthorized, rec.Code)
}

func TestDelete_NoAuth(t *testing.T) {
	h := &ServerHandler{Queries: &mockQuerier{}}

	req := unauthReq(http.MethodDelete, "/api/servers/"+uuid.New().String())
	rec := httptest.NewRecorder()
	h.Delete(rec, req)

	assert.Equal(t, http.StatusUnauthorized, rec.Code)
}

func TestRotateKey_NoAuth(t *testing.T) {
	h := &ServerHandler{Queries: &mockQuerier{}}

	req := unauthReq(http.MethodPost, "/api/servers/"+uuid.New().String()+"/rotate")
	rec := httptest.NewRecorder()
	h.RotateKey(rec, req)

	assert.Equal(t, http.StatusUnauthorized, rec.Code)
}

func TestGet_NoAuth(t *testing.T) {
	h := &ServerHandler{Queries: &mockQuerier{}}

	req := unauthReq(http.MethodGet, "/api/servers/"+uuid.New().String())
	rec := httptest.NewRecorder()
	h.Get(rec, req)

	assert.Equal(t, http.StatusUnauthorized, rec.Code)
}

// --- Update DB error ---

func TestUpdate_DBError(t *testing.T) {
	mock := &mockQuerier{
		updateMonitorFn: func(context.Context, sqlc.UpdateMonitorParams) (sqlc.Monitor, error) {
			return sqlc.Monitor{}, fmt.Errorf("connection reset")
		},
	}
	h := &ServerHandler{Queries: mock}

	mid := uuid.New()
	req := authReq(http.MethodPut, "/api/servers/"+mid.String(), validBody())
	req.SetPathValue("id", mid.String())
	rec := httptest.NewRecorder()
	h.Update(rec, req)

	assert.Equal(t, http.StatusInternalServerError, rec.Code)
}

// --- List nil from DB ---

func TestList_NilFromDB(t *testing.T) {
	mock := &mockQuerier{
		listByCreatedFn: func(context.Context, sqlc.ListMonitorsByUserIDByCreatedParams) ([]sqlc.ListMonitorsByUserIDByCreatedRow, error) {
			return nil, nil
		},
	}
	h := &ServerHandler{Queries: mock}

	req := authReq(http.MethodGet, "/api/servers", nil)
	rec := httptest.NewRecorder()
	h.List(rec, req)

	assert.Equal(t, http.StatusOK, rec.Code)

	var got listResponse
	require.NoError(t, json.NewDecoder(rec.Body).Decode(&got))
	assert.Empty(t, got.Servers)
	assert.NotNil(t, got.Servers, "servers should be [] not null")
}

// --- Invalid session user ID ---

func TestCreate_InvalidSessionUserID(t *testing.T) {
	h := &ServerHandler{Queries: &mockQuerier{}}

	req := httptest.NewRequest(http.MethodPost, "/api/servers", nil)
	req.Header.Set("Content-Type", "application/json")
	ctx := auth.ContextWithUser(req.Context(), auth.SessionUser{
		UserID: "not-a-uuid",
		Email:  "test@example.com",
	})
	req = req.WithContext(ctx)

	rec := httptest.NewRecorder()
	h.Create(rec, req)

	assert.Equal(t, http.StatusUnauthorized, rec.Code)
	assert.Contains(t, rec.Body.String(), "invalid session")
}

// --- Update huge body ---

func TestUpdate_HugeBody_Rejected(t *testing.T) {
	h := &ServerHandler{Queries: &mockQuerier{}}

	mid := uuid.New()
	huge := `{"name":"` + strings.Repeat("x", 1<<20+1) + `","interval_sec":60,"grace_period":3}`
	req := authReq(http.MethodPut, "/api/servers/"+mid.String(), json.RawMessage(huge))
	req.SetPathValue("id", mid.String())
	rec := httptest.NewRecorder()
	h.Update(rec, req)

	assert.Equal(t, http.StatusBadRequest, rec.Code)
}

// --- Cross-user ownership tests ---
// These verify that query-level ownership scoping (AND user_id = $N) causes
// the handler to return 404 (not 403) when a different user tries to access
// another user's monitor. We don't reveal resource existence to non-owners.

func TestGet_CrossUser(t *testing.T) {
	ownerID := uuid.New()
	attackerID := uuid.New()
	mid := uuid.New()

	mock := &mockQuerier{
		getMonitorFn: func(_ context.Context, arg sqlc.GetMonitorParams) (sqlc.Monitor, error) {
			if arg.UserID != ownerID {
				return sqlc.Monitor{}, pgx.ErrNoRows
			}
			return sampleMonitor(ownerID), nil
		},
	}
	h := &ServerHandler{Queries: mock}

	req := authReqAs(http.MethodGet, "/api/servers/"+mid.String(), nil, attackerID)
	req.SetPathValue("id", mid.String())
	rec := httptest.NewRecorder()
	h.Get(rec, req)

	assert.Equal(t, http.StatusNotFound, rec.Code)
}

func TestUpdate_CrossUser(t *testing.T) {
	ownerID := uuid.New()
	attackerID := uuid.New()
	mid := uuid.New()

	mock := &mockQuerier{
		updateMonitorFn: func(_ context.Context, arg sqlc.UpdateMonitorParams) (sqlc.Monitor, error) {
			if arg.UserID != ownerID {
				return sqlc.Monitor{}, pgx.ErrNoRows
			}
			return sampleMonitor(ownerID), nil
		},
	}
	h := &ServerHandler{Queries: mock}

	req := authReqAs(http.MethodPut, "/api/servers/"+mid.String(), validBody(), attackerID)
	req.SetPathValue("id", mid.String())
	rec := httptest.NewRecorder()
	h.Update(rec, req)

	assert.Equal(t, http.StatusNotFound, rec.Code)
}

func TestDelete_CrossUser(t *testing.T) {
	ownerID := uuid.New()
	attackerID := uuid.New()
	mid := uuid.New()

	mock := &mockQuerier{
		deleteMonitorFn: func(_ context.Context, arg sqlc.DeleteMonitorParams) (pgconn.CommandTag, error) {
			if arg.UserID != ownerID {
				return pgconn.NewCommandTag("DELETE 0"), nil
			}
			return pgconn.NewCommandTag("DELETE 1"), nil
		},
	}
	h := &ServerHandler{Queries: mock}

	req := authReqAs(http.MethodDelete, "/api/servers/"+mid.String(), nil, attackerID)
	req.SetPathValue("id", mid.String())
	rec := httptest.NewRecorder()
	h.Delete(rec, req)

	assert.Equal(t, http.StatusNotFound, rec.Code)
}

// --- Timer integration tests ---

func TestDelete_CancelsTimer(t *testing.T) {
	mid := uuid.New()
	timerMgr := newTestMgr(&mockTimerQuerier{
		updateMonitorStatusFn: func(_ context.Context, _ sqlc.UpdateMonitorStatusParams) error {
			return nil
		},
	})
	defer timerMgr.StopAll()

	// Pre-schedule a timer for this monitor.
	timerMgr.ScheduleOrReset(mid, 10*time.Minute, pgtype.Timestamptz{Time: time.Now(), Valid: true})
	assert.Equal(t, 1, timerMgr.Len())

	mock := &mockQuerier{
		deleteMonitorFn: func(_ context.Context, arg sqlc.DeleteMonitorParams) (pgconn.CommandTag, error) {
			assert.Equal(t, mid, arg.ID)
			return pgconn.NewCommandTag("DELETE 1"), nil
		},
	}
	h := &ServerHandler{Queries: mock, Timers: timerMgr}

	req := authReq(http.MethodDelete, "/api/servers/"+mid.String(), nil)
	req.SetPathValue("id", mid.String())
	rec := httptest.NewRecorder()
	h.Delete(rec, req)

	assert.Equal(t, http.StatusNoContent, rec.Code)
	assert.Equal(t, 0, timerMgr.Len(), "timer should be cancelled after delete")
}

func TestUpdate_ReschedulesTimer(t *testing.T) {
	mid := uuid.New()
	updated := sampleMonitor(testUserID)
	updated.ID = mid
	updated.Status = "active"
	updated.IntervalSec = 120
	updated.GracePeriod = 5
	updated.LastPingAt = pgtype.Timestamptz{Time: time.Now().UTC(), Valid: true}

	timerMgr := newTestMgr(&mockTimerQuerier{
		updateMonitorStatusFn: func(_ context.Context, _ sqlc.UpdateMonitorStatusParams) error {
			return nil
		},
	})
	defer timerMgr.StopAll()

	mock := &mockQuerier{
		updateMonitorFn: func(_ context.Context, arg sqlc.UpdateMonitorParams) (sqlc.Monitor, error) {
			return updated, nil
		},
	}
	h := &ServerHandler{Queries: mock, Timers: timerMgr}

	body := serverRequest{Name: "updated-name", IntervalSec: 120, GracePeriod: 5}
	req := authReq(http.MethodPut, "/api/servers/"+mid.String(), body)
	req.SetPathValue("id", mid.String())
	rec := httptest.NewRecorder()
	h.Update(rec, req)

	assert.Equal(t, http.StatusOK, rec.Code)
	assert.Equal(t, 1, timerMgr.Len(), "timer should be rescheduled after update")
}

func TestUpdate_NilTimers_Safe(t *testing.T) {
	want := sampleMonitor(testUserID)
	want.Name = "updated-name"
	want.Status = "active"
	want.LastPingAt = pgtype.Timestamptz{Time: time.Now().UTC(), Valid: true}

	mock := &mockQuerier{
		updateMonitorFn: func(_ context.Context, _ sqlc.UpdateMonitorParams) (sqlc.Monitor, error) {
			return want, nil
		},
	}
	h := &ServerHandler{Queries: mock, Timers: nil}

	body := serverRequest{Name: "updated-name", IntervalSec: 60, GracePeriod: 3}
	req := authReq(http.MethodPut, "/api/servers/"+want.ID.String(), body)
	req.SetPathValue("id", want.ID.String())
	rec := httptest.NewRecorder()
	h.Update(rec, req)

	assert.Equal(t, http.StatusOK, rec.Code)
}

func TestUpdate_PendingMonitor_NoTimer(t *testing.T) {
	mid := uuid.New()
	pending := sampleMonitor(testUserID)
	pending.ID = mid
	pending.Status = "pending"
	pending.LastPingAt = pgtype.Timestamptz{} // null — never pinged

	timerMgr := newTestMgr(&mockTimerQuerier{
		updateMonitorStatusFn: func(_ context.Context, _ sqlc.UpdateMonitorStatusParams) error {
			return nil
		},
	})
	defer timerMgr.StopAll()

	mock := &mockQuerier{
		updateMonitorFn: func(_ context.Context, _ sqlc.UpdateMonitorParams) (sqlc.Monitor, error) {
			return pending, nil
		},
	}
	h := &ServerHandler{Queries: mock, Timers: timerMgr}

	body := serverRequest{Name: "updated", IntervalSec: 120, GracePeriod: 5}
	req := authReq(http.MethodPut, "/api/servers/"+mid.String(), body)
	req.SetPathValue("id", mid.String())
	rec := httptest.NewRecorder()
	h.Update(rec, req)

	assert.Equal(t, http.StatusOK, rec.Code)
	assert.Equal(t, 0, timerMgr.Len(), "pending monitor should not get a timer")
}

func TestUpdate_DownMonitor_NoTimer(t *testing.T) {
	mid := uuid.New()
	down := sampleMonitor(testUserID)
	down.ID = mid
	down.Status = "down"
	down.LastPingAt = pgtype.Timestamptz{Time: time.Now().Add(-10 * time.Minute).UTC(), Valid: true}

	timerMgr := newTestMgr(&mockTimerQuerier{
		updateMonitorStatusFn: func(_ context.Context, _ sqlc.UpdateMonitorStatusParams) error {
			t.Fatal("should not schedule timer for down monitor")
			return nil
		},
	})
	defer timerMgr.StopAll()

	mock := &mockQuerier{
		updateMonitorFn: func(_ context.Context, _ sqlc.UpdateMonitorParams) (sqlc.Monitor, error) {
			return down, nil
		},
	}
	h := &ServerHandler{Queries: mock, Timers: timerMgr}

	body := serverRequest{Name: "reconfigured", IntervalSec: 120, GracePeriod: 5}
	req := authReq(http.MethodPut, "/api/servers/"+mid.String(), body)
	req.SetPathValue("id", mid.String())
	rec := httptest.NewRecorder()
	h.Update(rec, req)

	assert.Equal(t, http.StatusOK, rec.Code)
	assert.Equal(t, 0, timerMgr.Len(), "down monitor should not get a timer")
}

func TestDelete_NilTimers_Safe(t *testing.T) {
	mock := &mockQuerier{
		deleteMonitorFn: func(_ context.Context, _ sqlc.DeleteMonitorParams) (pgconn.CommandTag, error) {
			return pgconn.NewCommandTag("DELETE 1"), nil
		},
	}
	h := &ServerHandler{Queries: mock, Timers: nil}

	mid := uuid.New()
	req := authReq(http.MethodDelete, "/api/servers/"+mid.String(), nil)
	req.SetPathValue("id", mid.String())
	rec := httptest.NewRecorder()
	h.Delete(rec, req)

	assert.Equal(t, http.StatusNoContent, rec.Code)
}

func TestRotateKey_CrossUser(t *testing.T) {
	ownerID := uuid.New()
	attackerID := uuid.New()
	mid := uuid.New()

	mock := &mockQuerier{
		rotateAPIKeyFn: func(_ context.Context, arg sqlc.RotateAPIKeyParams) (uuid.UUID, error) {
			if arg.UserID != ownerID {
				return uuid.Nil, pgx.ErrNoRows
			}
			return uuid.New(), nil
		},
	}
	h := &ServerHandler{Queries: mock}

	req := authReqAs(http.MethodPost, "/api/servers/"+mid.String()+"/rotate", nil, attackerID)
	req.SetPathValue("id", mid.String())
	rec := httptest.NewRecorder()
	h.RotateKey(rec, req)

	assert.Equal(t, http.StatusNotFound, rec.Code)
}

// --- Notify email tests ---

func TestCreate_NotifyEmail_FromChannels(t *testing.T) {
	tests := []struct {
		name      string
		channels  []string
		wantEmail bool
		wantSlack bool
	}{
		{"email in channels", []string{"email"}, true, false},
		{"email and discord", []string{"email", "discord"}, true, false},
		{"discord only", []string{"discord"}, false, false},
		{"empty channels", []string{}, false, false},
		{"nil channels", nil, false, false},
		{"slack only", []string{"slack"}, false, true},
		{"email and slack", []string{"email", "slack"}, true, true},
		{"all three", []string{"email", "discord", "slack"}, true, true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			want := sampleMonitor(testUserID)
			want.NotifyEmail = tt.wantEmail
			want.NotifySlack = tt.wantSlack

			mock := &mockQuerier{
				checkMonitorLimitFn: unlimitedUser(0),
				createMonitorFn: func(_ context.Context, arg sqlc.CreateMonitorParams) (sqlc.Monitor, error) {
					assert.Equal(t, tt.wantEmail, arg.NotifyEmail)
					assert.Equal(t, tt.wantSlack, arg.NotifySlack)
					return want, nil
				},
			}
			h := &ServerHandler{Queries: mock}

			body := serverRequest{
				Name:           "test",
				IntervalSec:    60,
				GracePeriod:    3,
				NotifyChannels: tt.channels,
			}
			// Slack validation requires workspace + channel when enabled.
			if tt.wantSlack {
				body.SlackWorkspaceID = ptr("T12345")
				body.SlackChannelID = ptr("C012345ABCD")
			}
			req := authReq(http.MethodPost, "/api/servers", body)
			rec := httptest.NewRecorder()
			h.Create(rec, req)

			assert.Equal(t, http.StatusCreated, rec.Code)
		})
	}
}

func TestUpdate_NotifyEmail_FromChannels(t *testing.T) {
	want := sampleMonitor(testUserID)
	want.NotifyEmail = false

	mock := &mockQuerier{
		updateMonitorFn: func(_ context.Context, arg sqlc.UpdateMonitorParams) (sqlc.Monitor, error) {
			assert.False(t, arg.NotifyEmail, "notify_email should be false when email is not in channels")
			return want, nil
		},
	}
	h := &ServerHandler{Queries: mock}

	body := serverRequest{
		Name:           "updated",
		IntervalSec:    60,
		GracePeriod:    3,
		NotifyChannels: []string{"discord"},
	}
	req := authReq(http.MethodPut, "/api/servers/"+want.ID.String(), body)
	req.SetPathValue("id", want.ID.String())
	rec := httptest.NewRecorder()
	h.Update(rec, req)

	assert.Equal(t, http.StatusOK, rec.Code)

	var got monitorResponse
	require.NoError(t, json.NewDecoder(rec.Body).Decode(&got))
	assert.False(t, got.NotifyEmail)
}

func TestGet_ReturnsNotifyEmail(t *testing.T) {
	want := sampleMonitor(testUserID)
	want.NotifyEmail = true

	mock := &mockQuerier{
		getMonitorFn: func(_ context.Context, _ sqlc.GetMonitorParams) (sqlc.Monitor, error) {
			return want, nil
		},
	}
	h := &ServerHandler{Queries: mock}

	req := authReq(http.MethodGet, "/api/servers/"+want.ID.String(), nil)
	req.SetPathValue("id", want.ID.String())
	rec := httptest.NewRecorder()
	h.Get(rec, req)

	assert.Equal(t, http.StatusOK, rec.Code)

	var got monitorResponse
	require.NoError(t, json.NewDecoder(rec.Body).Decode(&got))
	assert.True(t, got.NotifyEmail)
}

// --- Search tests ---

func TestList_SearchParam(t *testing.T) {
	mock := &mockQuerier{
		listByCreatedFn: func(_ context.Context, arg sqlc.ListMonitorsByUserIDByCreatedParams) ([]sqlc.ListMonitorsByUserIDByCreatedRow, error) {
			assert.Equal(t, "prod", arg.Search, "search param should be passed to query")
			return []sqlc.ListMonitorsByUserIDByCreatedRow{}, nil
		},
	}
	h := &ServerHandler{Queries: mock}

	req := authReq(http.MethodGet, "/api/servers?search=prod", nil)
	rec := httptest.NewRecorder()
	h.List(rec, req)

	assert.Equal(t, http.StatusOK, rec.Code)
}

func TestList_SearchWithSortAndPagination(t *testing.T) {
	mock := &mockQuerier{
		listByNameFn: func(_ context.Context, arg sqlc.ListMonitorsByUserIDByNameParams) ([]sqlc.ListMonitorsByUserIDByNameRow, error) {
			assert.Equal(t, "api", arg.Search, "search param should be passed to name query")
			assert.Equal(t, int32(5), arg.Limit)
			assert.Equal(t, int32(5), arg.Offset, "page 2 should offset by 5")
			return []sqlc.ListMonitorsByUserIDByNameRow{}, nil
		},
	}
	h := &ServerHandler{Queries: mock}

	req := authReq(http.MethodGet, "/api/servers?search=api&sort=name&page=2", nil)
	rec := httptest.NewRecorder()
	h.List(rec, req)

	assert.Equal(t, http.StatusOK, rec.Code)
}

func TestList_SearchTrimmed(t *testing.T) {
	mock := &mockQuerier{
		listByCreatedFn: func(_ context.Context, arg sqlc.ListMonitorsByUserIDByCreatedParams) ([]sqlc.ListMonitorsByUserIDByCreatedRow, error) {
			assert.Equal(t, "prod", arg.Search, "search param should be trimmed")
			return []sqlc.ListMonitorsByUserIDByCreatedRow{}, nil
		},
	}
	h := &ServerHandler{Queries: mock}

	req := authReq(http.MethodGet, "/api/servers?search=%20prod%20", nil)
	rec := httptest.NewRecorder()
	h.List(rec, req)

	assert.Equal(t, http.StatusOK, rec.Code)
}

func TestList_EmptySearchReturnsAll(t *testing.T) {
	rows := []sqlc.ListMonitorsByUserIDByCreatedRow{sampleCreatedRow(testUserID, 2), sampleCreatedRow(testUserID, 2)}
	mock := &mockQuerier{
		listByCreatedFn: func(_ context.Context, arg sqlc.ListMonitorsByUserIDByCreatedParams) ([]sqlc.ListMonitorsByUserIDByCreatedRow, error) {
			assert.Equal(t, "", arg.Search, "empty search should pass empty string")
			return rows, nil
		},
	}
	h := &ServerHandler{Queries: mock}

	req := authReq(http.MethodGet, "/api/servers", nil)
	rec := httptest.NewRecorder()
	h.List(rec, req)

	assert.Equal(t, http.StatusOK, rec.Code)

	var got listResponse
	require.NoError(t, json.NewDecoder(rec.Body).Decode(&got))
	assert.Len(t, got.Servers, 2)
}

func TestList_ReturnsNotifyEmail(t *testing.T) {
	row := sampleCreatedRow(testUserID, 1)
	row.NotifyEmail = true

	mock := &mockQuerier{
		listByCreatedFn: func(_ context.Context, _ sqlc.ListMonitorsByUserIDByCreatedParams) ([]sqlc.ListMonitorsByUserIDByCreatedRow, error) {
			return []sqlc.ListMonitorsByUserIDByCreatedRow{row}, nil
		},
	}
	h := &ServerHandler{Queries: mock}

	req := authReq(http.MethodGet, "/api/servers", nil)
	rec := httptest.NewRecorder()
	h.List(rec, req)

	assert.Equal(t, http.StatusOK, rec.Code)

	var got listResponse
	require.NoError(t, json.NewDecoder(rec.Body).Decode(&got))
	require.Len(t, got.Servers, 1)
	assert.True(t, got.Servers[0].NotifyEmail)
}

// --- Workspace name in list response ---

func TestList_ReturnsSlackWorkspaceName(t *testing.T) {
	row := sampleCreatedRow(testUserID, 1)
	row.NotifySlack = true
	row.SlackChannelID = pgtype.Text{String: "C0123456789", Valid: true}
	row.SlackWorkspaceID = pgtype.Text{String: "T12345", Valid: true}
	row.SlackWorkspaceName = pgtype.Text{String: "My Workspace", Valid: true}

	mock := &mockQuerier{
		listByCreatedFn: func(_ context.Context, _ sqlc.ListMonitorsByUserIDByCreatedParams) ([]sqlc.ListMonitorsByUserIDByCreatedRow, error) {
			return []sqlc.ListMonitorsByUserIDByCreatedRow{row}, nil
		},
	}
	h := &ServerHandler{Queries: mock}

	req := authReq(http.MethodGet, "/api/servers", nil)
	rec := httptest.NewRecorder()
	h.List(rec, req)

	assert.Equal(t, http.StatusOK, rec.Code)

	var got listResponse
	require.NoError(t, json.NewDecoder(rec.Body).Decode(&got))
	require.Len(t, got.Servers, 1)
	require.NotNil(t, got.Servers[0].SlackWorkspaceName)
	assert.Equal(t, "My Workspace", *got.Servers[0].SlackWorkspaceName)
	require.NotNil(t, got.Servers[0].SlackWorkspaceID)
	assert.Equal(t, "T12345", *got.Servers[0].SlackWorkspaceID)
}

func TestList_OmitsEmptyWorkspaceName(t *testing.T) {
	row := sampleCreatedRow(testUserID, 1)
	// No workspace set — SlackWorkspaceName should be nil/omitted.

	mock := &mockQuerier{
		listByCreatedFn: func(_ context.Context, _ sqlc.ListMonitorsByUserIDByCreatedParams) ([]sqlc.ListMonitorsByUserIDByCreatedRow, error) {
			return []sqlc.ListMonitorsByUserIDByCreatedRow{row}, nil
		},
	}
	h := &ServerHandler{Queries: mock}

	req := authReq(http.MethodGet, "/api/servers", nil)
	rec := httptest.NewRecorder()
	h.List(rec, req)

	assert.Equal(t, http.StatusOK, rec.Code)

	var got listResponse
	require.NoError(t, json.NewDecoder(rec.Body).Decode(&got))
	require.Len(t, got.Servers, 1)
	assert.Nil(t, got.Servers[0].SlackWorkspaceName)
}

// --- ILIKE escaping tests ---

func TestList_SearchEscapesILIKEChars(t *testing.T) {
	tests := []struct {
		name       string
		search     string
		wantSearch string
	}{
		{"percent escaped", "100%", `100\%`},
		{"underscore escaped", "prod_db", `prod\_db`},
		{"backslash escaped", `foo\bar`, `foo\\bar`},
		{"all three", `50%_\x`, `50\%\_\\x`},
		{"normal input unchanged", "prod-api", "prod-api"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			mock := &mockQuerier{
				listByCreatedFn: func(_ context.Context, arg sqlc.ListMonitorsByUserIDByCreatedParams) ([]sqlc.ListMonitorsByUserIDByCreatedRow, error) {
					assert.Equal(t, tt.wantSearch, arg.Search, "ILIKE metacharacters should be escaped")
					return []sqlc.ListMonitorsByUserIDByCreatedRow{}, nil
				},
			}
			h := &ServerHandler{Queries: mock}

			target := "/api/servers?search=" + url.QueryEscape(tt.search)
			req := authReq(http.MethodGet, target, nil)
			rec := httptest.NewRecorder()
			h.List(rec, req)

			assert.Equal(t, http.StatusOK, rec.Code)
		})
	}
}
