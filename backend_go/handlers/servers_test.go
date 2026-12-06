package handlers

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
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
	"watchemgo/notify"
)

// --- mock ---

type mockQuerier struct {
	checkMonitorLimitFn func(ctx context.Context, userID uuid.UUID) (sqlc.CheckMonitorLimitRow, error)
	getMonitorUsageFn   func(ctx context.Context, userID uuid.UUID) (sqlc.GetMonitorUsageRow, error)
	createMonitorFn     func(ctx context.Context, arg sqlc.CreateMonitorParams) (sqlc.MonitorsLive, error)
	listFn              func(ctx context.Context, arg sqlc.ListMonitorsByUserIDParams) ([]sqlc.ListMonitorsByUserIDRow, error)
	getMonitorFn        func(ctx context.Context, arg sqlc.GetMonitorParams) (sqlc.MonitorsLive, error)
	updateMonitorFn     func(ctx context.Context, arg sqlc.UpdateMonitorParams) (sqlc.MonitorsLive, error)
	deleteMonitorFn     func(ctx context.Context, arg sqlc.DeleteMonitorParams) (pgconn.CommandTag, error)
	rotateAPIKeyFn      func(ctx context.Context, arg sqlc.RotateAPIKeyParams) (uuid.UUID, error)
	lockUserFn          func(ctx context.Context, id uuid.UUID) error
}

func (m *mockQuerier) LockUser(ctx context.Context, id uuid.UUID) error {
	if m.lockUserFn != nil {
		return m.lockUserFn(ctx, id)
	}
	return nil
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

func (m *mockQuerier) CreateMonitor(ctx context.Context, arg sqlc.CreateMonitorParams) (sqlc.MonitorsLive, error) {
	return m.createMonitorFn(ctx, arg)
}

func (m *mockQuerier) ListMonitorsByUserID(ctx context.Context, arg sqlc.ListMonitorsByUserIDParams) ([]sqlc.ListMonitorsByUserIDRow, error) {
	return m.listFn(ctx, arg)
}

func (m *mockQuerier) GetMonitor(ctx context.Context, arg sqlc.GetMonitorParams) (sqlc.MonitorsLive, error) {
	return m.getMonitorFn(ctx, arg)
}

func (m *mockQuerier) UpdateMonitor(ctx context.Context, arg sqlc.UpdateMonitorParams) (sqlc.MonitorsLive, error) {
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

func sampleMonitor(uid uuid.UUID) sqlc.MonitorsLive {
	return sqlc.MonitorsLive{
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

func sampleListRow(uid uuid.UUID, totalCount int64) sqlc.ListMonitorsByUserIDRow {
	return sqlc.ListMonitorsByUserIDRow{
		MonitorsLive: sqlc.MonitorsLive{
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
		},
		TotalCount: totalCount,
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
		createMonitorFn: func(_ context.Context, arg sqlc.CreateMonitorParams) (sqlc.MonitorsLive, error) {
			assert.Equal(t, testUserID, arg.UserID)
			assert.Equal(t, "prod-api", arg.Name)
			assert.Equal(t, int32(60), arg.IntervalSec)
			assert.Equal(t, int32(3), arg.GracePeriod)
			assert.True(t, arg.NotifyEmail, "notify_email should be true when email is in channels")
			return want, nil
		},
	}
	h := &ServerHandler{Features: allOn, Queries: mock}

	req := authReq(http.MethodPost, "/api/servers", validBody())
	rec := serve(h.Create, req)

	assert.Equal(t, http.StatusCreated, rec.Code)
	assert.Equal(t, "application/json", rec.Header().Get("Content-Type"))

	var got map[string]interface{}
	require.NoError(t, json.NewDecoder(rec.Body).Decode(&got))
	assert.Equal(t, want.Name, got["name"])
	assert.Equal(t, want.ApiKey.String(), got["api_key"], "Create should return api_key (one-time view)")
	assert.Nil(t, got["is_public"], "Create should not expose database-only public access fields")
}

func TestCreate_InvalidJSON(t *testing.T) {
	h := &ServerHandler{Features: allOn, Queries: &mockQuerier{
		checkMonitorLimitFn: unlimitedUser(0),
	}}

	req := authReq(http.MethodPost, "/api/servers", nil)
	req.Body = http.NoBody
	rec := serve(h.Create, req)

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
		{"zero interval", serverRequest{Name: "x", IntervalSec: 0, GracePeriod: 3}, "interval_sec must be at least 10 seconds"},
		{"negative interval", serverRequest{Name: "x", IntervalSec: -1, GracePeriod: 3}, "interval_sec must be at least 10 seconds"},
		{"interval just under the minimum", serverRequest{Name: "x", IntervalSec: 9, GracePeriod: 3}, "interval_sec must be at least 10 seconds"},
		{"interval just over 24 hours", serverRequest{Name: "x", IntervalSec: 24*60*60 + 1, GracePeriod: 3}, "interval_sec must be at most 86400 seconds (24 hours)"},
		{"interval that overflowed the deadline math", serverRequest{Name: "x", IntervalSec: 100_000_000, GracePeriod: 30}, "interval_sec must be at most"},
		{"zero grace", serverRequest{Name: "x", IntervalSec: 60, GracePeriod: 0}, "grace_period must be between 1 and 100"},
		{"negative grace", serverRequest{Name: "x", IntervalSec: 60, GracePeriod: -1}, "grace_period must be between 1 and 100"},
		{"grace just over the maximum", serverRequest{Name: "x", IntervalSec: 60, GracePeriod: 101}, "grace_period must be between 1 and 100"},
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

	h := &ServerHandler{Features: allOn, Queries: &mockQuerier{checkMonitorLimitFn: unlimitedUser(0)}}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			req := authReq(http.MethodPost, "/api/servers", tt.body)
			rec := serve(h.Create, req)

			assert.Equal(t, http.StatusBadRequest, rec.Code)
			assert.Contains(t, rec.Body.String(), tt.want)
		})
	}
}

func TestCreate_TrimsWhitespace(t *testing.T) {
	want := sampleMonitor(testUserID)
	mock := &mockQuerier{
		checkMonitorLimitFn: unlimitedUser(0),
		createMonitorFn: func(_ context.Context, arg sqlc.CreateMonitorParams) (sqlc.MonitorsLive, error) {
			assert.Equal(t, "prod-api", arg.Name, "name should be trimmed before reaching DB")
			return want, nil
		},
	}
	h := &ServerHandler{Features: allOn, Queries: mock}

	body := serverRequest{Name: "  prod-api  ", IntervalSec: 60, GracePeriod: 3}
	req := authReq(http.MethodPost, "/api/servers", body)
	rec := serve(h.Create, req)

	assert.Equal(t, http.StatusCreated, rec.Code)
}

func TestCreate_DBError(t *testing.T) {
	mock := &mockQuerier{
		checkMonitorLimitFn: unlimitedUser(0),
		createMonitorFn: func(context.Context, sqlc.CreateMonitorParams) (sqlc.MonitorsLive, error) {
			return sqlc.MonitorsLive{}, fmt.Errorf("connection refused")
		},
	}
	h := &ServerHandler{Features: allOn, Queries: mock}

	req := authReq(http.MethodPost, "/api/servers", validBody())
	rec := serve(h.Create, req)

	assert.Equal(t, http.StatusInternalServerError, rec.Code)
}

// --- Transaction row fakes ---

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
		*dest[0].(*uuid.UUID) = uuid.New()                    // id
		*dest[1].(*uuid.UUID) = uuid.New()                    // api_key
		*dest[2].(*uuid.UUID) = testUserID                    // user_id
		*dest[3].(*string) = "prod-api"                       // name
		*dest[4].(*int32) = 60                                // interval_sec
		*dest[5].(*int32) = 3                                 // grace_period
		*dest[6].(*string) = "pending"                        // status
		*dest[7].(*pgtype.Timestamptz) = pgtype.Timestamptz{} // last_ping_at
		*dest[8].(*time.Time) = time.Now()                    // created_at
		*dest[9].(*bool) = true                               // notify_email
		*dest[10].(*bool) = false                             // notify_discord
		*dest[11].(*pgtype.Text) = pgtype.Text{}              // discord_channel_id
		*dest[12].(*bool) = false                             // notify_slack
		*dest[13].(*pgtype.Text) = pgtype.Text{}              // slack_channel_id
		*dest[14].(*pgtype.Text) = pgtype.Text{}              // slack_workspace_id
		return nil
	}}
}

// --- Monitor limit tests ---

func TestCreate_UnderLimit(t *testing.T) {
	want := sampleMonitor(testUserID)
	mock := &mockQuerier{
		checkMonitorLimitFn: limitedUser(5, 3),
		createMonitorFn: func(_ context.Context, _ sqlc.CreateMonitorParams) (sqlc.MonitorsLive, error) {
			return want, nil
		},
	}
	h := &ServerHandler{Features: allOn, Queries: mock}

	req := authReq(http.MethodPost, "/api/servers", validBody())
	rec := serve(h.Create, req)

	assert.Equal(t, http.StatusCreated, rec.Code)
}

func TestCreate_AtLimit(t *testing.T) {
	mock := &mockQuerier{
		checkMonitorLimitFn: limitedUser(5, 5),
	}
	h := &ServerHandler{Features: allOn, Queries: mock}

	req := authReq(http.MethodPost, "/api/servers", validBody())
	rec := serve(h.Create, req)

	assert.Equal(t, http.StatusForbidden, rec.Code)
	assert.Contains(t, rec.Body.String(), "monitor limit reached")
}

func TestCreate_OverLimit(t *testing.T) {
	mock := &mockQuerier{
		checkMonitorLimitFn: limitedUser(5, 7),
	}
	h := &ServerHandler{Features: allOn, Queries: mock}

	req := authReq(http.MethodPost, "/api/servers", validBody())
	rec := serve(h.Create, req)

	assert.Equal(t, http.StatusForbidden, rec.Code)
	assert.Contains(t, rec.Body.String(), "monitor limit reached")
}

func TestCreate_UnlimitedUser(t *testing.T) {
	want := sampleMonitor(testUserID)
	mock := &mockQuerier{
		checkMonitorLimitFn: unlimitedUser(10),
		createMonitorFn: func(_ context.Context, _ sqlc.CreateMonitorParams) (sqlc.MonitorsLive, error) {
			return want, nil
		},
	}
	h := &ServerHandler{Features: allOn, Queries: mock}

	req := authReq(http.MethodPost, "/api/servers", validBody())
	rec := serve(h.Create, req)

	assert.Equal(t, http.StatusCreated, rec.Code)
}

func TestCreate_LimitCheckDBError(t *testing.T) {
	mock := &mockQuerier{
		checkMonitorLimitFn: func(context.Context, uuid.UUID) (sqlc.CheckMonitorLimitRow, error) {
			return sqlc.CheckMonitorLimitRow{}, fmt.Errorf("connection refused")
		},
	}
	h := &ServerHandler{Features: allOn, Queries: mock}

	req := authReq(http.MethodPost, "/api/servers", validBody())
	rec := serve(h.Create, req)

	assert.Equal(t, http.StatusInternalServerError, rec.Code)
	assert.Contains(t, rec.Body.String(), "failed to create monitor")
}

func TestCreate_ZeroLimit(t *testing.T) {
	mock := &mockQuerier{
		checkMonitorLimitFn: limitedUser(0, 0),
	}
	h := &ServerHandler{Features: allOn, Queries: mock}

	req := authReq(http.MethodPost, "/api/servers", validBody())
	rec := serve(h.Create, req)

	assert.Equal(t, http.StatusForbidden, rec.Code)
	assert.Contains(t, rec.Body.String(), "monitor limit reached")
}

// --- Transactional create tests ---

func TestCreate_TxPath_Success(t *testing.T) {
	tx := &fakeTx{queryRowFn: func(call int) pgx.Row {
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
	h := &ServerHandler{Features: allOn, Pool: pool}

	req := authReq(http.MethodPost, "/api/servers", validBody())
	rec := serve(h.Create, req)

	assert.Equal(t, http.StatusCreated, rec.Code)
	// LockUser (exec) must run as its own statement before the limit check,
	// so the check sees monitors a concurrent create committed meanwhile.
	assert.Equal(t, []string{"exec", "queryRow", "queryRow"}, tx.order)
}

func TestCreate_TxPath_LockFails(t *testing.T) {
	tx := &fakeTx{
		execFn: func(string) error { return errors.New("lock timeout") },
		queryRowFn: func(call int) pgx.Row {
			t.Fatalf("no query may run after the lock fails (call %d)", call)
			return nil
		},
	}
	pool := &mockTxBeginner{beginFn: func(_ context.Context) (pgx.Tx, error) { return tx, nil }}
	h := &ServerHandler{Features: allOn, Pool: pool}

	rec := serve(h.Create, authReq(http.MethodPost, "/api/servers", validBody()))

	assert.Equal(t, http.StatusInternalServerError, rec.Code)
}

func TestCreate_TxPath_LimitHit(t *testing.T) {
	tx := &fakeTx{queryRowFn: func(call int) pgx.Row {
		return limitCheckRow(5, true, 5) // at limit
	}}
	pool := &mockTxBeginner{
		beginFn: func(_ context.Context) (pgx.Tx, error) { return tx, nil },
	}
	h := &ServerHandler{Features: allOn, Pool: pool}

	req := authReq(http.MethodPost, "/api/servers", validBody())
	rec := serve(h.Create, req)

	assert.Equal(t, http.StatusForbidden, rec.Code)
	assert.Contains(t, rec.Body.String(), "monitor limit reached")
	assert.False(t, tx.committed, "a limit hit must roll back, not commit")
	assert.True(t, tx.rolledBack)
}

func TestCreate_TxPath_BeginError(t *testing.T) {
	pool := &mockTxBeginner{
		beginFn: func(_ context.Context) (pgx.Tx, error) {
			return nil, fmt.Errorf("pool exhausted")
		},
	}
	h := &ServerHandler{Features: allOn, Pool: pool}

	req := authReq(http.MethodPost, "/api/servers", validBody())
	rec := serve(h.Create, req)

	assert.Equal(t, http.StatusInternalServerError, rec.Code)
	assert.Contains(t, rec.Body.String(), "failed to create monitor")
}

func TestCreate_TxPath_CommitError(t *testing.T) {
	tx := &fakeTx{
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
		commitErr: fmt.Errorf("serialization failure"),
	}
	pool := &mockTxBeginner{
		beginFn: func(_ context.Context) (pgx.Tx, error) { return tx, nil },
	}
	h := &ServerHandler{Features: allOn, Pool: pool}

	req := authReq(http.MethodPost, "/api/servers", validBody())
	rec := serve(h.Create, req)

	assert.Equal(t, http.StatusInternalServerError, rec.Code)
	assert.Contains(t, rec.Body.String(), "failed to create monitor")
}

func TestCreate_TxPath_CreateDBError(t *testing.T) {
	tx := &fakeTx{queryRowFn: func(call int) pgx.Row {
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
	h := &ServerHandler{Features: allOn, Pool: pool}

	req := authReq(http.MethodPost, "/api/servers", validBody())
	rec := serve(h.Create, req)

	assert.Equal(t, http.StatusInternalServerError, rec.Code)
	assert.Contains(t, rec.Body.String(), "failed to create monitor")
}

// --- List tests ---

func TestList_Success(t *testing.T) {
	rows := []sqlc.ListMonitorsByUserIDRow{sampleListRow(testUserID, 2), sampleListRow(testUserID, 2)}
	mock := &mockQuerier{
		listFn: func(_ context.Context, arg sqlc.ListMonitorsByUserIDParams) ([]sqlc.ListMonitorsByUserIDRow, error) {
			assert.Equal(t, testUserID, arg.UserID)
			assert.Equal(t, int32(5), arg.PageLimit)
			assert.Equal(t, int32(0), arg.PageOffset)
			return rows, nil
		},
	}
	h := &ServerHandler{Features: allOn, Queries: mock}

	req := authReq(http.MethodGet, "/api/servers", nil)
	rec := serve(h.List, req)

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
		listFn: func(_ context.Context, arg sqlc.ListMonitorsByUserIDParams) ([]sqlc.ListMonitorsByUserIDRow, error) {
			assert.Equal(t, int32(5), arg.PageLimit)
			assert.Equal(t, int32(10), arg.PageOffset, "page 3 should offset by 10")
			return []sqlc.ListMonitorsByUserIDRow{sampleListRow(testUserID, 25)}, nil
		},
	}
	h := &ServerHandler{Features: allOn, Queries: mock}

	req := authReq(http.MethodGet, "/api/servers?page=3", nil)
	rec := serve(h.List, req)

	assert.Equal(t, http.StatusOK, rec.Code)

	var got listResponse
	require.NoError(t, json.NewDecoder(rec.Body).Decode(&got))
	assert.Equal(t, 3, got.Page)
	assert.Equal(t, int64(25), got.Total)
	assert.Len(t, got.Servers, 1)
}

func TestList_InvalidPage(t *testing.T) {
	mock := &mockQuerier{
		listFn: func(_ context.Context, arg sqlc.ListMonitorsByUserIDParams) ([]sqlc.ListMonitorsByUserIDRow, error) {
			assert.Equal(t, int32(0), arg.PageOffset, "invalid page should default to page 1")
			return []sqlc.ListMonitorsByUserIDRow{}, nil
		},
	}
	h := &ServerHandler{Features: allOn, Queries: mock}

	req := authReq(http.MethodGet, "/api/servers?page=abc", nil)
	rec := serve(h.List, req)

	assert.Equal(t, http.StatusOK, rec.Code)

	var got listResponse
	require.NoError(t, json.NewDecoder(rec.Body).Decode(&got))
	assert.Equal(t, 1, got.Page)
}

func TestList_Empty(t *testing.T) {
	mock := &mockQuerier{
		listFn: func(context.Context, sqlc.ListMonitorsByUserIDParams) ([]sqlc.ListMonitorsByUserIDRow, error) {
			return []sqlc.ListMonitorsByUserIDRow{}, nil
		},
	}
	h := &ServerHandler{Features: allOn, Queries: mock}

	req := authReq(http.MethodGet, "/api/servers", nil)
	rec := serve(h.List, req)

	assert.Equal(t, http.StatusOK, rec.Code)

	var got listResponse
	require.NoError(t, json.NewDecoder(rec.Body).Decode(&got))
	assert.Empty(t, got.Servers)
	assert.Equal(t, int64(0), got.Total)
}

func TestList_DBError(t *testing.T) {
	mock := &mockQuerier{
		listFn: func(context.Context, sqlc.ListMonitorsByUserIDParams) ([]sqlc.ListMonitorsByUserIDRow, error) {
			return nil, fmt.Errorf("db down")
		},
	}
	h := &ServerHandler{Features: allOn, Queries: mock}

	req := authReq(http.MethodGet, "/api/servers", nil)
	rec := serve(h.List, req)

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
				listFn: func(_ context.Context, arg sqlc.ListMonitorsByUserIDParams) ([]sqlc.ListMonitorsByUserIDRow, error) {
					called = arg.Sort
					return []sqlc.ListMonitorsByUserIDRow{}, nil
				},
			}
			h := &ServerHandler{Features: allOn, Queries: mock}

			target := "/api/servers"
			if tt.sort != "" {
				target += "?sort=" + tt.sort
			}
			req := authReq(http.MethodGet, target, nil)
			rec := serve(h.List, req)

			assert.Equal(t, http.StatusOK, rec.Code)
			assert.Equal(t, tt.wantSort, called, "expected sort %q to be passed to the query", tt.wantSort)
		})
	}
}

func TestList_SortWithPagination(t *testing.T) {
	mock := &mockQuerier{
		listFn: func(_ context.Context, arg sqlc.ListMonitorsByUserIDParams) ([]sqlc.ListMonitorsByUserIDRow, error) {
			assert.Equal(t, "name", arg.Sort)
			assert.Equal(t, int32(5), arg.PageLimit)
			assert.Equal(t, int32(10), arg.PageOffset, "page 3 should offset by 10")
			return []sqlc.ListMonitorsByUserIDRow{{
				MonitorsLive: sqlc.MonitorsLive{
					ID: uuid.New(), UserID: testUserID, Name: "alpha",
					IntervalSec: 60, GracePeriod: 3, Status: "pending",
					CreatedAt: time.Now().UTC(),
				},
				TotalCount: 15,
			}}, nil
		},
	}
	h := &ServerHandler{Features: allOn, Queries: mock}

	req := authReq(http.MethodGet, "/api/servers?sort=name&page=3", nil)
	rec := serve(h.List, req)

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
		listFn: func(context.Context, sqlc.ListMonitorsByUserIDParams) ([]sqlc.ListMonitorsByUserIDRow, error) {
			return []sqlc.ListMonitorsByUserIDRow{sampleListRow(testUserID, 1)}, nil
		},
		getMonitorUsageFn: func(_ context.Context, uid uuid.UUID) (sqlc.GetMonitorUsageRow, error) {
			assert.Equal(t, testUserID, uid)
			return sqlc.GetMonitorUsageRow{
				MonitorCount: 3,
				MonitorLimit: pgtype.Int4{Int32: 5, Valid: true},
			}, nil
		},
	}
	h := &ServerHandler{Features: allOn, Queries: mock}

	req := authReq(http.MethodGet, "/api/servers", nil)
	rec := serve(h.List, req)

	assert.Equal(t, http.StatusOK, rec.Code)

	var got listResponse
	require.NoError(t, json.NewDecoder(rec.Body).Decode(&got))
	assert.Equal(t, int32(3), got.MonitorCount)
	require.NotNil(t, got.MonitorLimit)
	assert.Equal(t, int32(5), *got.MonitorLimit)
}

func TestList_UsageUnlimited(t *testing.T) {
	mock := &mockQuerier{
		listFn: func(context.Context, sqlc.ListMonitorsByUserIDParams) ([]sqlc.ListMonitorsByUserIDRow, error) {
			return []sqlc.ListMonitorsByUserIDRow{sampleListRow(testUserID, 1)}, nil
		},
		getMonitorUsageFn: func(_ context.Context, _ uuid.UUID) (sqlc.GetMonitorUsageRow, error) {
			return sqlc.GetMonitorUsageRow{MonitorCount: 7}, nil
		},
	}
	h := &ServerHandler{Features: allOn, Queries: mock}

	req := authReq(http.MethodGet, "/api/servers", nil)
	rec := serve(h.List, req)

	assert.Equal(t, http.StatusOK, rec.Code)

	var got listResponse
	require.NoError(t, json.NewDecoder(rec.Body).Decode(&got))
	assert.Equal(t, int32(7), got.MonitorCount)
	assert.Nil(t, got.MonitorLimit)
}

func TestList_UsageDBError(t *testing.T) {
	mock := &mockQuerier{
		listFn: func(context.Context, sqlc.ListMonitorsByUserIDParams) ([]sqlc.ListMonitorsByUserIDRow, error) {
			return []sqlc.ListMonitorsByUserIDRow{sampleListRow(testUserID, 1)}, nil
		},
		getMonitorUsageFn: func(context.Context, uuid.UUID) (sqlc.GetMonitorUsageRow, error) {
			return sqlc.GetMonitorUsageRow{}, fmt.Errorf("connection refused")
		},
	}
	h := &ServerHandler{Features: allOn, Queries: mock}

	req := authReq(http.MethodGet, "/api/servers", nil)
	rec := serve(h.List, req)

	assert.Equal(t, http.StatusInternalServerError, rec.Code)
	assert.Contains(t, rec.Body.String(), "failed to list monitors")
}

// --- Get tests ---

func TestGet_Success(t *testing.T) {
	want := sampleMonitor(testUserID)
	mock := &mockQuerier{
		getMonitorFn: func(_ context.Context, arg sqlc.GetMonitorParams) (sqlc.MonitorsLive, error) {
			assert.Equal(t, want.ID, arg.ID)
			assert.Equal(t, testUserID, arg.UserID)
			return want, nil
		},
	}
	h := &ServerHandler{Features: allOn, Queries: mock}

	req := authReq(http.MethodGet, "/api/servers/"+want.ID.String(), nil)
	req.SetPathValue("id", want.ID.String())
	rec := serve(h.Get, req)

	assert.Equal(t, http.StatusOK, rec.Code)

	var got map[string]interface{}
	require.NoError(t, json.NewDecoder(rec.Body).Decode(&got))
	assert.Equal(t, want.ID.String(), got["id"])
	assert.Nil(t, got["api_key"], "Get should not expose api_key")
}

// --- Update tests ---

func TestUpdate_Success(t *testing.T) {
	want := sampleMonitor(testUserID)
	want.Name = "updated-name"
	want.IntervalSec = 120
	want.GracePeriod = 5

	mock := &mockQuerier{
		updateMonitorFn: func(_ context.Context, arg sqlc.UpdateMonitorParams) (sqlc.MonitorsLive, error) {
			assert.Equal(t, want.ID, arg.ID)
			assert.Equal(t, testUserID, arg.UserID)
			assert.Equal(t, "updated-name", arg.Name)
			assert.Equal(t, int32(120), arg.IntervalSec)
			assert.Equal(t, int32(5), arg.GracePeriod)
			// UPDATE ... RETURNING through monitors_live: one statement, liveness included.
			row := want
			row.DueAt = pgtype.Timestamptz{Time: testNow, Valid: true}
			row.DeadlineAt = pgtype.Timestamptz{Time: testNow.Add(time.Hour), Valid: true}
			return row, nil
		},
	}
	h := &ServerHandler{Features: allOn, Queries: mock}

	body := serverRequest{Name: "updated-name", IntervalSec: 120, GracePeriod: 5}
	req := authReq(http.MethodPut, "/api/servers/"+want.ID.String(), body)
	req.SetPathValue("id", want.ID.String())
	rec := serve(h.Update, req)

	assert.Equal(t, http.StatusOK, rec.Code)

	var got map[string]interface{}
	require.NoError(t, json.NewDecoder(rec.Body).Decode(&got))
	assert.Equal(t, "updated-name", got["name"])
	assert.Nil(t, got["api_key"], "Update should not expose api_key")
	assert.Equal(t, testNow.Format(time.RFC3339Nano), got["due_at"])
	assert.Equal(t, testNow.Add(time.Hour).Format(time.RFC3339Nano), got["deadline_at"])
}

func TestUpdate_ValidationErrors(t *testing.T) {
	h := &ServerHandler{Features: allOn, Queries: &mockQuerier{}}
	mid := uuid.New()

	tests := []struct {
		name string
		body serverRequest
		want string
	}{
		{"empty name", serverRequest{Name: "", IntervalSec: 60, GracePeriod: 3}, "name is required"},
		{"whitespace only", serverRequest{Name: "\t \n", IntervalSec: 60, GracePeriod: 3}, "name is required"},
		{"interval just under the minimum", serverRequest{Name: "x", IntervalSec: 9, GracePeriod: 3}, "interval_sec must be at least 10 seconds"},
		{"interval just over 24 hours", serverRequest{Name: "x", IntervalSec: 24*60*60 + 1, GracePeriod: 3}, "interval_sec must be at most"},
		{"zero grace", serverRequest{Name: "x", IntervalSec: 60, GracePeriod: 0}, "grace_period must be between 1 and 100"},
		{"grace just over the maximum", serverRequest{Name: "x", IntervalSec: 60, GracePeriod: 101}, "grace_period must be between 1 and 100"},
		{"invalid discord channel id", serverRequest{Name: "x", IntervalSec: 60, GracePeriod: 3, DiscordChannelID: ptr("../users/@me")}, "discord_channel_id must be a valid snowflake ID"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			req := authReq(http.MethodPut, "/api/servers/"+mid.String(), tt.body)
			req.SetPathValue("id", mid.String())
			rec := serve(h.Update, req)

			assert.Equal(t, http.StatusBadRequest, rec.Code)
			assert.Contains(t, rec.Body.String(), tt.want)
		})
	}
}

func TestUpdate_InvalidJSON(t *testing.T) {
	h := &ServerHandler{Features: allOn, Queries: &mockQuerier{}}
	mid := uuid.New()

	req := authReq(http.MethodPut, "/api/servers/"+mid.String(), nil)
	req.SetPathValue("id", mid.String())
	req.Body = http.NoBody
	rec := serve(h.Update, req)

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
	h := &ServerHandler{Features: allOn, Queries: mock}

	mid := uuid.New()
	req := authReq(http.MethodDelete, "/api/servers/"+mid.String(), nil)
	req.SetPathValue("id", mid.String())
	rec := serve(h.Delete, req)

	assert.Equal(t, http.StatusNoContent, rec.Code)
	assert.Empty(t, rec.Body.String())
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
	h := &ServerHandler{Features: allOn, Queries: mock}

	mid := uuid.New()
	req := authReq(http.MethodPost, "/api/servers/"+mid.String()+"/rotate", nil)
	req.SetPathValue("id", mid.String())
	rec := serve(h.RotateKey, req)

	assert.Equal(t, http.StatusOK, rec.Code)

	var got map[string]string
	require.NoError(t, json.NewDecoder(rec.Body).Decode(&got))
	assert.Equal(t, newKey.String(), got["api_key"])
}

// --- Cross-cutting: body size / malformed input ---

func TestCreate_HugeBody_Rejected(t *testing.T) {
	h := &ServerHandler{Features: allOn, Queries: &mockQuerier{checkMonitorLimitFn: unlimitedUser(0)}}

	// Body exceeds maxBodySize (1 MB) — should be rejected by MaxBytesReader.
	huge := `{"name":"` + strings.Repeat("x", 1<<20+1) + `","interval_sec":60,"grace_period":3}`
	req := authReq(http.MethodPost, "/api/servers", json.RawMessage(huge))
	rec := serve(h.Create, req)

	assert.Equal(t, http.StatusBadRequest, rec.Code)
}

// --- List nil from DB ---

func TestList_NilFromDB(t *testing.T) {
	mock := &mockQuerier{
		listFn: func(context.Context, sqlc.ListMonitorsByUserIDParams) ([]sqlc.ListMonitorsByUserIDRow, error) {
			return nil, nil
		},
	}
	h := &ServerHandler{Features: allOn, Queries: mock}

	req := authReq(http.MethodGet, "/api/servers", nil)
	rec := serve(h.List, req)

	assert.Equal(t, http.StatusOK, rec.Code)

	var got listResponse
	require.NoError(t, json.NewDecoder(rec.Body).Decode(&got))
	assert.Empty(t, got.Servers)
	assert.NotNil(t, got.Servers, "servers should be [] not null")
}

// --- Invalid session user ID ---

func TestCreate_InvalidSessionUserID(t *testing.T) {
	h := &ServerHandler{Features: allOn, Queries: &mockQuerier{}}

	req := httptest.NewRequest(http.MethodPost, "/api/servers", nil)
	req.Header.Set("Content-Type", "application/json")
	ctx := auth.ContextWithUser(req.Context(), auth.SessionUser{
		UserID: "not-a-uuid",
		Email:  "test@example.com",
	})
	req = req.WithContext(ctx)

	rec := serve(h.Create, req)

	assert.Equal(t, http.StatusUnauthorized, rec.Code)
	assert.Contains(t, rec.Body.String(), "invalid session")
}

// --- Update huge body ---

func TestUpdate_HugeBody_Rejected(t *testing.T) {
	h := &ServerHandler{Features: allOn, Queries: &mockQuerier{}}

	mid := uuid.New()
	huge := `{"name":"` + strings.Repeat("x", 1<<20+1) + `","interval_sec":60,"grace_period":3}`
	req := authReq(http.MethodPut, "/api/servers/"+mid.String(), json.RawMessage(huge))
	req.SetPathValue("id", mid.String())
	rec := serve(h.Update, req)

	assert.Equal(t, http.StatusBadRequest, rec.Code)
}

// --- Cross-user ownership tests ---
// These verify that query-level ownership scoping (AND user_id = $N) causes
// the handler to return 404 (not 403) when a different user tries to access
// another user's monitor. We don't reveal resource existence to non-owners.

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
		{"nil channels defaults to email", nil, true, false},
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
				createMonitorFn: func(_ context.Context, arg sqlc.CreateMonitorParams) (sqlc.MonitorsLive, error) {
					assert.Equal(t, tt.wantEmail, arg.NotifyEmail)
					assert.Equal(t, tt.wantSlack, arg.NotifySlack)
					return want, nil
				},
			}
			h := &ServerHandler{Features: allOn, Queries: mock}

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
			rec := serve(h.Create, req)

			assert.Equal(t, http.StatusCreated, rec.Code)
		})
	}
}

func TestCreate_EmptyChannels_Rejected(t *testing.T) {
	h := &ServerHandler{Features: allOn, Queries: &mockQuerier{}}
	body := serverRequest{
		Name:           "test",
		IntervalSec:    60,
		GracePeriod:    3,
		NotifyChannels: []string{},
	}
	req := authReq(http.MethodPost, "/api/servers", body)
	rec := serve(h.Create, req)

	assert.Equal(t, http.StatusBadRequest, rec.Code)
	assert.Contains(t, rec.Body.String(), "at least one notification channel")
}

func TestUpdate_NotifyEmail_FromChannels(t *testing.T) {
	want := sampleMonitor(testUserID)
	want.NotifyEmail = false

	mock := &mockQuerier{
		updateMonitorFn: func(_ context.Context, arg sqlc.UpdateMonitorParams) (sqlc.MonitorsLive, error) {
			assert.False(t, arg.NotifyEmail, "notify_email should be false when email is not in channels")
			return want, nil
		},
	}
	h := &ServerHandler{Features: allOn, Queries: mock}

	body := serverRequest{
		Name:           "updated",
		IntervalSec:    60,
		GracePeriod:    3,
		NotifyChannels: []string{"discord"},
	}
	req := authReq(http.MethodPut, "/api/servers/"+want.ID.String(), body)
	req.SetPathValue("id", want.ID.String())
	rec := serve(h.Update, req)

	assert.Equal(t, http.StatusOK, rec.Code)

	var got monitorResponse
	require.NoError(t, json.NewDecoder(rec.Body).Decode(&got))
	assert.False(t, got.NotifyEmail)
}

func TestGet_ReturnsNotifyEmail(t *testing.T) {
	want := sampleMonitor(testUserID)
	want.NotifyEmail = true

	mock := &mockQuerier{
		getMonitorFn: func(_ context.Context, _ sqlc.GetMonitorParams) (sqlc.MonitorsLive, error) {
			return want, nil
		},
	}
	h := &ServerHandler{Features: allOn, Queries: mock}

	req := authReq(http.MethodGet, "/api/servers/"+want.ID.String(), nil)
	req.SetPathValue("id", want.ID.String())
	rec := serve(h.Get, req)

	assert.Equal(t, http.StatusOK, rec.Code)

	var got monitorResponse
	require.NoError(t, json.NewDecoder(rec.Body).Decode(&got))
	assert.True(t, got.NotifyEmail)
}

// --- Search tests ---

func TestList_SearchParam(t *testing.T) {
	mock := &mockQuerier{
		listFn: func(_ context.Context, arg sqlc.ListMonitorsByUserIDParams) ([]sqlc.ListMonitorsByUserIDRow, error) {
			assert.Equal(t, "prod", arg.Search, "search param should be passed to query")
			return []sqlc.ListMonitorsByUserIDRow{}, nil
		},
	}
	h := &ServerHandler{Features: allOn, Queries: mock}

	req := authReq(http.MethodGet, "/api/servers?search=prod", nil)
	rec := serve(h.List, req)

	assert.Equal(t, http.StatusOK, rec.Code)
}

func TestList_SearchWithSortAndPagination(t *testing.T) {
	mock := &mockQuerier{
		listFn: func(_ context.Context, arg sqlc.ListMonitorsByUserIDParams) ([]sqlc.ListMonitorsByUserIDRow, error) {
			assert.Equal(t, "api", arg.Search, "search param should be passed to the query")
			assert.Equal(t, "name", arg.Sort)
			assert.Equal(t, int32(5), arg.PageLimit)
			assert.Equal(t, int32(5), arg.PageOffset, "page 2 should offset by 5")
			return []sqlc.ListMonitorsByUserIDRow{}, nil
		},
	}
	h := &ServerHandler{Features: allOn, Queries: mock}

	req := authReq(http.MethodGet, "/api/servers?search=api&sort=name&page=2", nil)
	rec := serve(h.List, req)

	assert.Equal(t, http.StatusOK, rec.Code)
}

func TestList_SearchTrimmed(t *testing.T) {
	mock := &mockQuerier{
		listFn: func(_ context.Context, arg sqlc.ListMonitorsByUserIDParams) ([]sqlc.ListMonitorsByUserIDRow, error) {
			assert.Equal(t, "prod", arg.Search, "search param should be trimmed")
			return []sqlc.ListMonitorsByUserIDRow{}, nil
		},
	}
	h := &ServerHandler{Features: allOn, Queries: mock}

	req := authReq(http.MethodGet, "/api/servers?search=%20prod%20", nil)
	rec := serve(h.List, req)

	assert.Equal(t, http.StatusOK, rec.Code)
}

func TestList_EmptySearchReturnsAll(t *testing.T) {
	rows := []sqlc.ListMonitorsByUserIDRow{sampleListRow(testUserID, 2), sampleListRow(testUserID, 2)}
	mock := &mockQuerier{
		listFn: func(_ context.Context, arg sqlc.ListMonitorsByUserIDParams) ([]sqlc.ListMonitorsByUserIDRow, error) {
			assert.Equal(t, "", arg.Search, "empty search should pass empty string")
			return rows, nil
		},
	}
	h := &ServerHandler{Features: allOn, Queries: mock}

	req := authReq(http.MethodGet, "/api/servers", nil)
	rec := serve(h.List, req)

	assert.Equal(t, http.StatusOK, rec.Code)

	var got listResponse
	require.NoError(t, json.NewDecoder(rec.Body).Decode(&got))
	assert.Len(t, got.Servers, 2)
}

func TestList_ReturnsNotifyEmail(t *testing.T) {
	row := sampleListRow(testUserID, 1)
	row.MonitorsLive.NotifyEmail = true

	mock := &mockQuerier{
		listFn: func(_ context.Context, _ sqlc.ListMonitorsByUserIDParams) ([]sqlc.ListMonitorsByUserIDRow, error) {
			return []sqlc.ListMonitorsByUserIDRow{row}, nil
		},
	}
	h := &ServerHandler{Features: allOn, Queries: mock}

	req := authReq(http.MethodGet, "/api/servers", nil)
	rec := serve(h.List, req)

	assert.Equal(t, http.StatusOK, rec.Code)

	var got listResponse
	require.NoError(t, json.NewDecoder(rec.Body).Decode(&got))
	require.Len(t, got.Servers, 1)
	assert.True(t, got.Servers[0].NotifyEmail)
}

// --- Workspace name in list response ---

func TestList_ReturnsSlackWorkspaceName(t *testing.T) {
	row := sampleListRow(testUserID, 1)
	row.MonitorsLive.NotifySlack = true
	row.MonitorsLive.SlackChannelID = pgtype.Text{String: "C0123456789", Valid: true}
	row.MonitorsLive.SlackWorkspaceID = pgtype.Text{String: "T12345", Valid: true}
	row.SlackWorkspaceName = pgtype.Text{String: "My Workspace", Valid: true}

	mock := &mockQuerier{
		listFn: func(_ context.Context, _ sqlc.ListMonitorsByUserIDParams) ([]sqlc.ListMonitorsByUserIDRow, error) {
			return []sqlc.ListMonitorsByUserIDRow{row}, nil
		},
	}
	h := &ServerHandler{Features: allOn, Queries: mock}

	req := authReq(http.MethodGet, "/api/servers", nil)
	rec := serve(h.List, req)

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
	row := sampleListRow(testUserID, 1)
	// No workspace set — SlackWorkspaceName should be nil/omitted.

	mock := &mockQuerier{
		listFn: func(_ context.Context, _ sqlc.ListMonitorsByUserIDParams) ([]sqlc.ListMonitorsByUserIDRow, error) {
			return []sqlc.ListMonitorsByUserIDRow{row}, nil
		},
	}
	h := &ServerHandler{Features: allOn, Queries: mock}

	req := authReq(http.MethodGet, "/api/servers", nil)
	rec := serve(h.List, req)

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
				listFn: func(_ context.Context, arg sqlc.ListMonitorsByUserIDParams) ([]sqlc.ListMonitorsByUserIDRow, error) {
					assert.Equal(t, tt.wantSearch, arg.Search, "ILIKE metacharacters should be escaped")
					return []sqlc.ListMonitorsByUserIDRow{}, nil
				},
			}
			h := &ServerHandler{Features: allOn, Queries: mock}

			target := "/api/servers?search=" + url.QueryEscape(tt.search)
			req := authReq(http.MethodGet, target, nil)
			rec := serve(h.List, req)

			assert.Equal(t, http.StatusOK, rec.Code)
		})
	}
}

// The interval and grace limits are inclusive: the boundary values themselves
// are accepted.
func TestValidate_AcceptsIntervalAndGraceBoundaries(t *testing.T) {
	for _, tt := range []struct {
		name     string
		interval int32
		grace    int32
	}{
		{"minimum interval", 10, 1},
		{"maximum interval", 24 * 60 * 60, 3},
		{"maximum grace", 60, 100},
	} {
		t.Run(tt.name, func(t *testing.T) {
			req := serverRequest{Name: "x", IntervalSec: tt.interval, GracePeriod: tt.grace}
			assert.Empty(t, req.validate(allOn))
		})
	}
}

// --- Shared error behaviour of the single-monitor endpoints ---

// byIDEndpoint describes a route that acts on one monitor, so the same error
// classes can be checked across all of them.
type byIDEndpoint struct {
	name   string
	method string
	suffix string // path after /api/servers/{id}
	body   any
	call   func(*ServerHandler) http.HandlerFunc
	// failing returns a querier whose lookup for this endpoint reports "no
	// such monitor for this user" (err == nil) or fails with err.
	failing func(err error) *mockQuerier
	// ownerOnly returns a querier that behaves like the ownership-scoped SQL:
	// the monitor exists only for owner.
	ownerOnly func(owner uuid.UUID) *mockQuerier
}

func byIDEndpoints() []byIDEndpoint {
	return []byIDEndpoint{
		{
			name: "Get", method: http.MethodGet,
			call: func(h *ServerHandler) http.HandlerFunc { return h.Get },
			failing: func(err error) *mockQuerier {
				return &mockQuerier{getMonitorFn: func(context.Context, sqlc.GetMonitorParams) (sqlc.MonitorsLive, error) {
					return sqlc.MonitorsLive{}, cmp.Or(err, pgx.ErrNoRows)
				}}
			},
			ownerOnly: func(owner uuid.UUID) *mockQuerier {
				return &mockQuerier{getMonitorFn: func(_ context.Context, arg sqlc.GetMonitorParams) (sqlc.MonitorsLive, error) {
					if arg.UserID != owner {
						return sqlc.MonitorsLive{}, pgx.ErrNoRows
					}
					return sampleMonitor(owner), nil
				}}
			},
		},
		{
			name: "Update", method: http.MethodPut, body: validBody(),
			call: func(h *ServerHandler) http.HandlerFunc { return h.Update },
			failing: func(err error) *mockQuerier {
				return &mockQuerier{updateMonitorFn: func(context.Context, sqlc.UpdateMonitorParams) (sqlc.MonitorsLive, error) {
					return sqlc.MonitorsLive{}, cmp.Or(err, pgx.ErrNoRows)
				}}
			},
			ownerOnly: func(owner uuid.UUID) *mockQuerier {
				return &mockQuerier{
					updateMonitorFn: func(_ context.Context, arg sqlc.UpdateMonitorParams) (sqlc.MonitorsLive, error) {
						if arg.UserID != owner {
							return sqlc.MonitorsLive{}, pgx.ErrNoRows
						}
						return sampleMonitor(owner), nil
					},
				}
			},
		},
		{
			name: "Delete", method: http.MethodDelete,
			call: func(h *ServerHandler) http.HandlerFunc { return h.Delete },
			failing: func(err error) *mockQuerier {
				return &mockQuerier{deleteMonitorFn: func(context.Context, sqlc.DeleteMonitorParams) (pgconn.CommandTag, error) {
					if err != nil {
						return pgconn.CommandTag{}, err
					}
					return pgconn.NewCommandTag("DELETE 0"), nil
				}}
			},
			ownerOnly: func(owner uuid.UUID) *mockQuerier {
				return &mockQuerier{deleteMonitorFn: func(_ context.Context, arg sqlc.DeleteMonitorParams) (pgconn.CommandTag, error) {
					if arg.UserID != owner {
						return pgconn.NewCommandTag("DELETE 0"), nil
					}
					return pgconn.NewCommandTag("DELETE 1"), nil
				}}
			},
		},
		{
			name: "RotateKey", method: http.MethodPost, suffix: "/rotate",
			call: func(h *ServerHandler) http.HandlerFunc { return h.RotateKey },
			failing: func(err error) *mockQuerier {
				return &mockQuerier{rotateAPIKeyFn: func(context.Context, sqlc.RotateAPIKeyParams) (uuid.UUID, error) {
					return uuid.Nil, cmp.Or(err, pgx.ErrNoRows)
				}}
			},
			ownerOnly: func(owner uuid.UUID) *mockQuerier {
				return &mockQuerier{rotateAPIKeyFn: func(_ context.Context, arg sqlc.RotateAPIKeyParams) (uuid.UUID, error) {
					if arg.UserID != owner {
						return uuid.Nil, pgx.ErrNoRows
					}
					return uuid.New(), nil
				}}
			},
		},
	}
}

// byIDRequest builds an authenticated request to ep for monitor id as uid.
func byIDRequest(ep byIDEndpoint, id string, uid uuid.UUID) *http.Request {
	req := authReqAs(ep.method, "/api/servers/"+id+ep.suffix, ep.body, uid)
	req.SetPathValue("id", id)
	return req
}

func TestByIDEndpoints_ErrorStatuses(t *testing.T) {
	for _, ep := range byIDEndpoints() {
		t.Run(ep.name, func(t *testing.T) {
			t.Run("not found is 404", func(t *testing.T) {
				h := &ServerHandler{Features: allOn, Queries: ep.failing(nil)}
				rec := serve(ep.call(h), byIDRequest(ep, uuid.New().String(), testUserID))
				assert.Equal(t, http.StatusNotFound, rec.Code)
			})
			t.Run("database error is 500", func(t *testing.T) {
				h := &ServerHandler{Features: allOn, Queries: ep.failing(errors.New("connection reset"))}
				rec := serve(ep.call(h), byIDRequest(ep, uuid.New().String(), testUserID))
				assert.Equal(t, http.StatusInternalServerError, rec.Code)
			})
			t.Run("malformed id is 400", func(t *testing.T) {
				h := &ServerHandler{Features: allOn, Queries: &mockQuerier{}}
				rec := serve(ep.call(h), byIDRequest(ep, "not-a-uuid", testUserID))
				assert.Equal(t, http.StatusBadRequest, rec.Code)
			})
			// The ownership-scoped SQL makes another user's monitor look
			// nonexistent, so its existence isn't leaked.
			t.Run("another user's monitor is 404", func(t *testing.T) {
				owner, attacker := uuid.New(), uuid.New()
				h := &ServerHandler{Features: allOn, Queries: ep.ownerOnly(owner)}
				rec := serve(ep.call(h), byIDRequest(ep, uuid.New().String(), attacker))
				assert.Equal(t, http.StatusNotFound, rec.Code)
			})
		})
	}
}

func TestServerEndpoints_RequireAuth(t *testing.T) {
	h := &ServerHandler{Features: allOn, Queries: &mockQuerier{}}
	id := uuid.New().String()
	for _, tc := range []struct {
		name   string
		method string
		path   string
		call   http.HandlerFunc
	}{
		{"Create", http.MethodPost, "/api/servers", h.Create},
		{"List", http.MethodGet, "/api/servers", h.List},
		{"Get", http.MethodGet, "/api/servers/" + id, h.Get},
		{"Update", http.MethodPut, "/api/servers/" + id, h.Update},
		{"Delete", http.MethodDelete, "/api/servers/" + id, h.Delete},
		{"RotateKey", http.MethodPost, "/api/servers/" + id + "/rotate", h.RotateKey},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rec := serve(tc.call, unauthReq(tc.method, tc.path))
			assert.Equal(t, http.StatusUnauthorized, rec.Code)
		})
	}
}

// testNow is a fixed moment for liveness values in handler tests.
var testNow = time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)

func TestValidate_ChannelFeatures(t *testing.T) {
	req := func(channels ...string) serverRequest {
		return serverRequest{Name: "x", IntervalSec: 60, GracePeriod: 3, NotifyChannels: channels,
			SlackWorkspaceID: ptr("T12345"), SlackChannelID: ptr("C012345ABCD")}
	}
	noSlack := map[string]bool{notify.ChannelEmail: true, notify.ChannelDiscord: true}
	discordOnly := map[string]bool{notify.ChannelDiscord: true}
	for _, tc := range []struct {
		name  string
		feats map[string]bool
		req   serverRequest
		want  string
	}{
		{"email on", noSlack, req("email"), ""},
		{"email off", discordOnly, req("email"), `notification channel "email" is turned off`},
		{"slack off", noSlack, req("discord", "slack"), `notification channel "slack" is turned off`},
		{"slack on", allOn, req("slack"), ""},
		{"unknown channel", allOn, req("sms"), `unknown notification channel "sms"`},
		{"unknown beats off", map[string]bool{}, req("sms"), `unknown notification channel "sms"`},
		{"nothing on", map[string]bool{}, serverRequest{Name: "x", IntervalSec: 60, GracePeriod: 3}, "no notification channels are turned on"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := tc.req
			assert.Equal(t, tc.want, r.validate(tc.feats))
		})
	}
}

// Omitting notify_channels picks the first channel that is on.
func TestValidate_DefaultChannelIsFirstOn(t *testing.T) {
	r := serverRequest{Name: "x", IntervalSec: 60, GracePeriod: 3}
	require.Empty(t, r.validate(map[string]bool{notify.ChannelDiscord: true, notify.ChannelSlack: true}))
	assert.Equal(t, []string{"discord"}, r.NotifyChannels)
}

// Update tells the query which channels are on, so a turned-off channel's
// stored settings are kept instead of cleared.
func TestUpdate_PassesWhichChannelsAreOn(t *testing.T) {
	var got sqlc.UpdateMonitorParams
	mock := &mockQuerier{
		updateMonitorFn: func(_ context.Context, arg sqlc.UpdateMonitorParams) (sqlc.MonitorsLive, error) {
			got = arg
			return sampleMonitor(testUserID), nil
		},
	}
	h := &ServerHandler{Features: map[string]bool{notify.ChannelEmail: true, notify.ChannelDiscord: true}, Queries: mock}
	body := serverRequest{Name: "renamed", IntervalSec: 60, GracePeriod: 3, NotifyChannels: []string{"email"}}
	req := authReq(http.MethodPut, "/api/servers/x", body)
	req.SetPathValue("id", uuid.New().String())

	rec := serve(h.Update, req)

	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.True(t, got.EmailOn)
	assert.True(t, got.DiscordOn)
	assert.False(t, got.SlackOn, "slack is off, so its stored settings are kept")
}

func TestCreate_TurnedOffChannelRejected(t *testing.T) {
	h := &ServerHandler{Features: map[string]bool{notify.ChannelEmail: true, notify.ChannelDiscord: true}, Queries: &mockQuerier{}}
	body := serverRequest{Name: "x", IntervalSec: 60, GracePeriod: 3, NotifyChannels: []string{"slack"},
		SlackWorkspaceID: ptr("T12345"), SlackChannelID: ptr("C012345ABCD")}
	rec := serve(h.Create, authReq(http.MethodPost, "/api/servers", body))
	assert.Equal(t, http.StatusBadRequest, rec.Code)
	assert.Contains(t, rec.Body.String(), `notification channel "slack" is turned off`)
}
