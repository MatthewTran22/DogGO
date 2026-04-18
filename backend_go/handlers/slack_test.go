package handlers

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"watchemgo/db/sqlc"
	"watchemgo/encrypt"
	"watchemgo/notify"
)

// mockSlackQuerier implements SlackQuerier for tests.
type mockSlackQuerier struct {
	listSlackInstallationsFn    func(ctx context.Context, userID uuid.UUID) ([]sqlc.ListSlackInstallationsRow, error)
	getSlackInstallationTokenFn func(ctx context.Context, arg sqlc.GetSlackInstallationTokenParams) (string, error)
	upsertSlackInstallFn        func(ctx context.Context, arg sqlc.UpsertSlackInstallationParams) error
	deleteSlackInstallFn        func(ctx context.Context, arg sqlc.DeleteSlackInstallationParams) (pgconn.CommandTag, error)
}

func (m *mockSlackQuerier) ListSlackInstallations(ctx context.Context, userID uuid.UUID) ([]sqlc.ListSlackInstallationsRow, error) {
	if m.listSlackInstallationsFn != nil {
		return m.listSlackInstallationsFn(ctx, userID)
	}
	return []sqlc.ListSlackInstallationsRow{}, nil
}

func (m *mockSlackQuerier) GetSlackInstallationToken(ctx context.Context, arg sqlc.GetSlackInstallationTokenParams) (string, error) {
	if m.getSlackInstallationTokenFn != nil {
		return m.getSlackInstallationTokenFn(ctx, arg)
	}
	return "", pgx.ErrNoRows
}

func (m *mockSlackQuerier) UpsertSlackInstallation(ctx context.Context, arg sqlc.UpsertSlackInstallationParams) error {
	if m.upsertSlackInstallFn != nil {
		return m.upsertSlackInstallFn(ctx, arg)
	}
	return nil
}

func (m *mockSlackQuerier) DeleteSlackInstallation(ctx context.Context, arg sqlc.DeleteSlackInstallationParams) (pgconn.CommandTag, error) {
	if m.deleteSlackInstallFn != nil {
		return m.deleteSlackInstallFn(ctx, arg)
	}
	return pgconn.NewCommandTag("DELETE 0"), nil
}

// --- Install tests ---

// validSlackState generates a valid CSRF state token for the test user.
func validSlackState(t *testing.T) string {
	t.Helper()
	state, err := encrypt.Encrypt([]byte(testUserID.String()))
	require.NoError(t, err)
	return state
}

func TestSlackInstall_Redirect(t *testing.T) {
	h := &SlackHandler{
		ClientID:    "test-client-id",
		CallbackURL: "https://example.com/api/slack/callback",
	}

	req := authReq(http.MethodGet, "/api/slack/install", nil)
	rec := httptest.NewRecorder()
	h.Install(rec, req)

	assert.Equal(t, http.StatusTemporaryRedirect, rec.Code)
	loc := rec.Header().Get("Location")
	assert.Contains(t, loc, "slack.com/oauth/v2/authorize")
	assert.Contains(t, loc, "client_id=test-client-id")
	assert.Contains(t, loc, "scope=chat%3Awrite%2Cchannels%3Aread%2Cgroups%3Aread")
	assert.Contains(t, loc, "state=")
}

func TestSlackInstall_NotConfigured(t *testing.T) {
	h := &SlackHandler{ClientID: ""}

	req := authReq(http.MethodGet, "/api/slack/install", nil)
	rec := httptest.NewRecorder()
	h.Install(rec, req)

	assert.Equal(t, http.StatusServiceUnavailable, rec.Code)
}

// --- Callback tests ---

func TestSlackCallback_Success(t *testing.T) {
	var storedParams sqlc.UpsertSlackInstallationParams

	// Mock Slack token endpoint.
	slackAPI := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{
			"ok": true,
			"access_token": "xoxb-test-token",
			"team": {"id": "T12345", "name": "Test Workspace"}
		}`))
	}))
	defer slackAPI.Close()

	// Override the token URL for this test.
	origURL := slackTokenURL
	slackTokenURL = slackAPI.URL
	defer func() { slackTokenURL = origURL }()

	mock := &mockSlackQuerier{
		upsertSlackInstallFn: func(_ context.Context, arg sqlc.UpsertSlackInstallationParams) error {
			storedParams = arg
			return nil
		},
	}

	h := &SlackHandler{
		Queries:      mock,
		ClientID:     "test-client-id",
		ClientSecret: "test-secret",
		CallbackURL:  "https://example.com/api/slack/callback",
	}

	state := validSlackState(t)
	req := authReq(http.MethodGet, "/api/slack/callback?code=test-code&state="+url.QueryEscape(state), nil)
	rec := httptest.NewRecorder()
	h.Callback(rec, req)

	assert.Equal(t, http.StatusTemporaryRedirect, rec.Code)
	assert.Equal(t, "/?linked=slack", rec.Header().Get("Location"))
	assert.Equal(t, testUserID, storedParams.UserID)
	assert.Equal(t, "T12345", storedParams.TeamID)
	assert.Equal(t, "Test Workspace", storedParams.TeamName)

	// Verify the stored token is actually encrypted and decrypts correctly.
	decrypted, err := encrypt.DecryptNoTTL(storedParams.BotToken)
	require.NoError(t, err)
	assert.Equal(t, "xoxb-test-token", string(decrypted))
}

func TestSlackCallback_MissingState(t *testing.T) {
	h := &SlackHandler{Queries: &mockSlackQuerier{}}

	req := authReq(http.MethodGet, "/api/slack/callback?code=test-code", nil)
	rec := httptest.NewRecorder()
	h.Callback(rec, req)

	assert.Equal(t, http.StatusBadRequest, rec.Code)
	assert.Contains(t, rec.Body.String(), "missing state")
}

func TestSlackCallback_InvalidState(t *testing.T) {
	h := &SlackHandler{Queries: &mockSlackQuerier{}}

	req := authReq(http.MethodGet, "/api/slack/callback?code=test-code&state=garbage", nil)
	rec := httptest.NewRecorder()
	h.Callback(rec, req)

	assert.Equal(t, http.StatusForbidden, rec.Code)
	assert.Contains(t, rec.Body.String(), "invalid or expired state")
}

func TestSlackCallback_StateMismatch(t *testing.T) {
	// Encrypt a different user's ID as the state token.
	otherUID := uuid.New()
	state, err := encrypt.Encrypt([]byte(otherUID.String()))
	require.NoError(t, err)

	h := &SlackHandler{Queries: &mockSlackQuerier{}}

	req := authReq(http.MethodGet, "/api/slack/callback?code=test-code&state="+url.QueryEscape(state), nil)
	rec := httptest.NewRecorder()
	h.Callback(rec, req)

	assert.Equal(t, http.StatusForbidden, rec.Code)
	assert.Contains(t, rec.Body.String(), "state mismatch")
}

func TestSlackCallback_MissingCode(t *testing.T) {
	h := &SlackHandler{Queries: &mockSlackQuerier{}}

	req := authReq(http.MethodGet, "/api/slack/callback", nil)
	rec := httptest.NewRecorder()
	h.Callback(rec, req)

	assert.Equal(t, http.StatusBadRequest, rec.Code)
	assert.Contains(t, rec.Body.String(), "missing code")
}

func TestSlackCallback_ExchangeFailure(t *testing.T) {
	slackAPI := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ok": false, "error": "invalid_code"}`))
	}))
	defer slackAPI.Close()

	origURL := slackTokenURL
	slackTokenURL = slackAPI.URL
	defer func() { slackTokenURL = origURL }()

	h := &SlackHandler{
		Queries:      &mockSlackQuerier{},
		ClientID:     "test-client-id",
		ClientSecret: "test-secret",
	}

	state := validSlackState(t)
	req := authReq(http.MethodGet, "/api/slack/callback?code=bad-code&state="+url.QueryEscape(state), nil)
	rec := httptest.NewRecorder()
	h.Callback(rec, req)

	assert.Equal(t, http.StatusInternalServerError, rec.Code)
}

// --- Issue 9: Callback DB error (upsert failure) ---

func TestSlackCallback_UpsertDBError(t *testing.T) {
	// Mock Slack token endpoint — returns a successful exchange.
	slackAPI := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{
			"ok": true,
			"access_token": "xoxb-test-token",
			"team": {"id": "T12345", "name": "Test Workspace"}
		}`))
	}))
	defer slackAPI.Close()

	origURL := slackTokenURL
	slackTokenURL = slackAPI.URL
	defer func() { slackTokenURL = origURL }()

	mock := &mockSlackQuerier{
		upsertSlackInstallFn: func(_ context.Context, _ sqlc.UpsertSlackInstallationParams) error {
			return assert.AnError
		},
	}

	h := &SlackHandler{
		Queries:      mock,
		ClientID:     "test-client-id",
		ClientSecret: "test-secret",
		CallbackURL:  "https://example.com/api/slack/callback",
	}

	state := validSlackState(t)
	req := authReq(http.MethodGet, "/api/slack/callback?code=test-code&state="+url.QueryEscape(state), nil)
	rec := httptest.NewRecorder()
	h.Callback(rec, req)

	assert.Equal(t, http.StatusInternalServerError, rec.Code)
	assert.Contains(t, rec.Body.String(), "failed to save Slack installation")
}

// --- Issue 11: Install with ?team= parameter ---

func TestSlackInstall_WithTeam(t *testing.T) {
	h := &SlackHandler{
		ClientID:    "test-client-id",
		CallbackURL: "https://example.com/api/slack/callback",
	}

	req := authReq(http.MethodGet, "/api/slack/install?team=T99999", nil)
	rec := httptest.NewRecorder()
	h.Install(rec, req)

	assert.Equal(t, http.StatusTemporaryRedirect, rec.Code)
	loc := rec.Header().Get("Location")
	assert.Contains(t, loc, "team=T99999")
}

// --- ListChannels tests ---

func TestSlackListChannels_Success(t *testing.T) {
	encToken := encryptTestToken(t, "xoxb-test-token")

	slackAPI := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "Bearer xoxb-test-token", r.Header.Get("Authorization"))
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{
			"ok": true,
			"channels": [
				{"id": "C001", "name": "general"},
				{"id": "C002", "name": "alerts"}
			]
		}`))
	}))
	defer slackAPI.Close()

	slackClient := notify.NewSlackClient(notify.NewSlackHTTP())
	slackClient.SetBaseURL(slackAPI.URL)

	mock := &mockSlackQuerier{
		getSlackInstallationTokenFn: func(_ context.Context, arg sqlc.GetSlackInstallationTokenParams) (string, error) {
			assert.Equal(t, testUserID, arg.UserID)
			assert.Equal(t, "T12345", arg.TeamID)
			return encToken, nil
		},
	}

	h := &SlackHandler{Client: slackClient, Queries: mock}

	req := authReq(http.MethodGet, "/api/slack/channels?workspace_id=T12345", nil)
	rec := httptest.NewRecorder()
	h.ListChannels(rec, req)

	assert.Equal(t, http.StatusOK, rec.Code)

	var got slackChannelsResponse
	require.NoError(t, json.NewDecoder(rec.Body).Decode(&got))
	assert.True(t, got.Installed)
	assert.Len(t, got.Channels, 2)
	assert.Equal(t, "C001", got.Channels[0].ID)
}

func TestSlackListChannels_MissingWorkspaceID(t *testing.T) {
	h := &SlackHandler{Queries: &mockSlackQuerier{}}

	req := authReq(http.MethodGet, "/api/slack/channels", nil)
	rec := httptest.NewRecorder()
	h.ListChannels(rec, req)

	assert.Equal(t, http.StatusBadRequest, rec.Code)
	assert.Contains(t, rec.Body.String(), "missing workspace_id")
}

func TestSlackListChannels_WorkspaceNotFound(t *testing.T) {
	mock := &mockSlackQuerier{
		getSlackInstallationTokenFn: func(_ context.Context, _ sqlc.GetSlackInstallationTokenParams) (string, error) {
			return "", pgx.ErrNoRows
		},
	}

	h := &SlackHandler{Queries: mock, Client: &notify.SlackClient{}}

	req := authReq(http.MethodGet, "/api/slack/channels?workspace_id=TNOTFOUND", nil)
	rec := httptest.NewRecorder()
	h.ListChannels(rec, req)

	assert.Equal(t, http.StatusNotFound, rec.Code)
	assert.Contains(t, rec.Body.String(), "workspace not found")
}

func TestSlackListChannels_DBError(t *testing.T) {
	mock := &mockSlackQuerier{
		getSlackInstallationTokenFn: func(_ context.Context, _ sqlc.GetSlackInstallationTokenParams) (string, error) {
			return "", assert.AnError
		},
	}

	h := &SlackHandler{Queries: mock, Client: &notify.SlackClient{}}

	req := authReq(http.MethodGet, "/api/slack/channels?workspace_id=T12345", nil)
	rec := httptest.NewRecorder()
	h.ListChannels(rec, req)

	assert.Equal(t, http.StatusInternalServerError, rec.Code)
}

func TestSlackListChannels_DecryptError(t *testing.T) {
	mock := &mockSlackQuerier{
		getSlackInstallationTokenFn: func(_ context.Context, _ sqlc.GetSlackInstallationTokenParams) (string, error) {
			return "not-encrypted", nil
		},
	}

	h := &SlackHandler{
		Queries: mock,
		Client:  notify.NewSlackClient(notify.NewSlackHTTP()), // non-nil so we reach decrypt
	}

	req := authReq(http.MethodGet, "/api/slack/channels?workspace_id=T12345", nil)
	rec := httptest.NewRecorder()
	h.ListChannels(rec, req)

	assert.Equal(t, http.StatusInternalServerError, rec.Code)
}

func TestSlackListChannels_APIError(t *testing.T) {
	encToken := encryptTestToken(t, "xoxb-test-token")

	slackAPI := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ok": false, "error": "invalid_auth"}`))
	}))
	defer slackAPI.Close()

	slackClient := notify.NewSlackClient(notify.NewSlackHTTP())
	slackClient.SetBaseURL(slackAPI.URL)

	mock := &mockSlackQuerier{
		getSlackInstallationTokenFn: func(_ context.Context, _ sqlc.GetSlackInstallationTokenParams) (string, error) {
			return encToken, nil
		},
	}

	h := &SlackHandler{Client: slackClient, Queries: mock}

	req := authReq(http.MethodGet, "/api/slack/channels?workspace_id=T12345", nil)
	rec := httptest.NewRecorder()
	h.ListChannels(rec, req)

	assert.Equal(t, http.StatusInternalServerError, rec.Code)
}

func TestSlackListChannels_NilClient(t *testing.T) {
	encToken := encryptTestToken(t, "xoxb-test-token")

	mock := &mockSlackQuerier{
		getSlackInstallationTokenFn: func(_ context.Context, _ sqlc.GetSlackInstallationTokenParams) (string, error) {
			return encToken, nil
		},
	}

	h := &SlackHandler{Client: nil, Queries: mock}

	req := authReq(http.MethodGet, "/api/slack/channels?workspace_id=T12345", nil)
	rec := httptest.NewRecorder()
	h.ListChannels(rec, req)

	assert.Equal(t, http.StatusOK, rec.Code)

	var got slackChannelsResponse
	require.NoError(t, json.NewDecoder(rec.Body).Decode(&got))
	assert.True(t, got.Installed)
	assert.Empty(t, got.Channels)
}

// --- ListWorkspaces tests ---

func TestSlackListWorkspaces_Success(t *testing.T) {
	now := time.Now().UTC()
	mock := &mockSlackQuerier{
		listSlackInstallationsFn: func(_ context.Context, uid uuid.UUID) ([]sqlc.ListSlackInstallationsRow, error) {
			assert.Equal(t, testUserID, uid)
			return []sqlc.ListSlackInstallationsRow{
				{ID: uuid.New(), TeamID: "T11111", TeamName: "Workspace One", CreatedAt: now},
				{ID: uuid.New(), TeamID: "T22222", TeamName: "Workspace Two", CreatedAt: now},
			}, nil
		},
	}

	h := &SlackHandler{Queries: mock}

	req := authReq(http.MethodGet, "/api/slack/workspaces", nil)
	rec := httptest.NewRecorder()
	h.ListWorkspaces(rec, req)

	assert.Equal(t, http.StatusOK, rec.Code)

	var got []slackWorkspaceResponse
	require.NoError(t, json.NewDecoder(rec.Body).Decode(&got))
	assert.Len(t, got, 2)
	assert.Equal(t, "T11111", got[0].TeamID)
	assert.Equal(t, "Workspace One", got[0].TeamName)
	assert.Equal(t, "T22222", got[1].TeamID)
}

func TestSlackListWorkspaces_Empty(t *testing.T) {
	mock := &mockSlackQuerier{
		listSlackInstallationsFn: func(_ context.Context, _ uuid.UUID) ([]sqlc.ListSlackInstallationsRow, error) {
			return []sqlc.ListSlackInstallationsRow{}, nil
		},
	}

	h := &SlackHandler{Queries: mock}

	req := authReq(http.MethodGet, "/api/slack/workspaces", nil)
	rec := httptest.NewRecorder()
	h.ListWorkspaces(rec, req)

	assert.Equal(t, http.StatusOK, rec.Code)

	var got []slackWorkspaceResponse
	require.NoError(t, json.NewDecoder(rec.Body).Decode(&got))
	assert.Empty(t, got)
}

func TestSlackListWorkspaces_DBError(t *testing.T) {
	mock := &mockSlackQuerier{
		listSlackInstallationsFn: func(_ context.Context, _ uuid.UUID) ([]sqlc.ListSlackInstallationsRow, error) {
			return nil, assert.AnError
		},
	}

	h := &SlackHandler{Queries: mock}

	req := authReq(http.MethodGet, "/api/slack/workspaces", nil)
	rec := httptest.NewRecorder()
	h.ListWorkspaces(rec, req)

	assert.Equal(t, http.StatusInternalServerError, rec.Code)
}

func TestSlackListWorkspaces_NoAuth(t *testing.T) {
	h := &SlackHandler{Queries: &mockSlackQuerier{}}

	req := unauthReq(http.MethodGet, "/api/slack/workspaces")
	rec := httptest.NewRecorder()
	h.ListWorkspaces(rec, req)

	assert.Equal(t, http.StatusUnauthorized, rec.Code)
}

func TestSlackListWorkspaces_BackfillsEmptyName(t *testing.T) {
	now := time.Now().UTC()
	encToken := encryptTestToken(t, "xoxb-backfill-token")

	// Slack API mock — returns team name for auth.test.
	slackSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Contains(t, r.URL.Path, "auth.test")
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ok": true, "team_id": "T99999", "team": "Backfilled Name"}`))
	}))
	defer slackSrv.Close()

	var upsertCalled bool
	mock := &mockSlackQuerier{
		listSlackInstallationsFn: func(_ context.Context, _ uuid.UUID) ([]sqlc.ListSlackInstallationsRow, error) {
			return []sqlc.ListSlackInstallationsRow{
				{ID: uuid.New(), TeamID: "T99999", TeamName: "", CreatedAt: now}, // empty name
			}, nil
		},
		getSlackInstallationTokenFn: func(_ context.Context, arg sqlc.GetSlackInstallationTokenParams) (string, error) {
			assert.Equal(t, "T99999", arg.TeamID)
			return encToken, nil
		},
		upsertSlackInstallFn: func(_ context.Context, arg sqlc.UpsertSlackInstallationParams) error {
			upsertCalled = true
			assert.Equal(t, "T99999", arg.TeamID)
			assert.Equal(t, "Backfilled Name", arg.TeamName)
			return nil
		},
	}

	slackHTTP := notify.NewSlackHTTP()
	slackHTTP.SetBaseURL(slackSrv.URL)
	client := notify.NewSlackClient(slackHTTP)

	h := &SlackHandler{Queries: mock, Client: client}

	req := authReq(http.MethodGet, "/api/slack/workspaces", nil)
	rec := httptest.NewRecorder()
	h.ListWorkspaces(rec, req)

	assert.Equal(t, http.StatusOK, rec.Code)

	var got []slackWorkspaceResponse
	require.NoError(t, json.NewDecoder(rec.Body).Decode(&got))
	require.Len(t, got, 1)
	assert.Equal(t, "Backfilled Name", got[0].TeamName)
	assert.True(t, upsertCalled, "should persist backfilled name")
}

func TestSlackListWorkspaces_SkipsBackfillWithName(t *testing.T) {
	now := time.Now().UTC()
	mock := &mockSlackQuerier{
		listSlackInstallationsFn: func(_ context.Context, _ uuid.UUID) ([]sqlc.ListSlackInstallationsRow, error) {
			return []sqlc.ListSlackInstallationsRow{
				{ID: uuid.New(), TeamID: "T11111", TeamName: "Already Named", CreatedAt: now},
			}, nil
		},
		getSlackInstallationTokenFn: func(_ context.Context, _ sqlc.GetSlackInstallationTokenParams) (string, error) {
			t.Fatal("should not fetch token when name is already set")
			return "", nil
		},
	}

	h := &SlackHandler{Queries: mock, Client: notify.NewSlackClient(notify.NewSlackHTTP())}

	req := authReq(http.MethodGet, "/api/slack/workspaces", nil)
	rec := httptest.NewRecorder()
	h.ListWorkspaces(rec, req)

	assert.Equal(t, http.StatusOK, rec.Code)

	var got []slackWorkspaceResponse
	require.NoError(t, json.NewDecoder(rec.Body).Decode(&got))
	require.Len(t, got, 1)
	assert.Equal(t, "Already Named", got[0].TeamName)
}

// encryptTestToken encrypts a token for test use.
func encryptTestToken(t *testing.T, plaintext string) string {
	t.Helper()
	enc, err := encrypt.Encrypt([]byte(plaintext))
	require.NoError(t, err)
	return enc
}

// --- Uninstall tests ---

func TestSlackUninstall_Success(t *testing.T) {
	mock := &mockSlackQuerier{
		deleteSlackInstallFn: func(_ context.Context, arg sqlc.DeleteSlackInstallationParams) (pgconn.CommandTag, error) {
			assert.Equal(t, testUserID, arg.UserID)
			assert.Equal(t, "T12345", arg.TeamID)
			return pgconn.NewCommandTag("DELETE 1"), nil
		},
	}

	h := &SlackHandler{Queries: mock}

	req := authReq(http.MethodDelete, "/api/slack/workspaces/T12345", nil)
	req.SetPathValue("workspace_id", "T12345")
	rec := httptest.NewRecorder()
	h.Uninstall(rec, req)

	assert.Equal(t, http.StatusNoContent, rec.Code)
}

func TestSlackUninstall_NotFound(t *testing.T) {
	mock := &mockSlackQuerier{
		deleteSlackInstallFn: func(_ context.Context, _ sqlc.DeleteSlackInstallationParams) (pgconn.CommandTag, error) {
			return pgconn.NewCommandTag("DELETE 0"), nil
		},
	}

	h := &SlackHandler{Queries: mock}

	req := authReq(http.MethodDelete, "/api/slack/workspaces/TNOTFOUND", nil)
	req.SetPathValue("workspace_id", "TNOTFOUND")
	rec := httptest.NewRecorder()
	h.Uninstall(rec, req)

	assert.Equal(t, http.StatusNotFound, rec.Code)
}

func TestSlackUninstall_DBError(t *testing.T) {
	mock := &mockSlackQuerier{
		deleteSlackInstallFn: func(_ context.Context, _ sqlc.DeleteSlackInstallationParams) (pgconn.CommandTag, error) {
			return pgconn.CommandTag{}, assert.AnError
		},
	}

	h := &SlackHandler{Queries: mock}

	req := authReq(http.MethodDelete, "/api/slack/workspaces/T12345", nil)
	req.SetPathValue("workspace_id", "T12345")
	rec := httptest.NewRecorder()
	h.Uninstall(rec, req)

	assert.Equal(t, http.StatusInternalServerError, rec.Code)
}

func TestSlackUninstall_NoAuth(t *testing.T) {
	h := &SlackHandler{Queries: &mockSlackQuerier{}}

	req := unauthReq(http.MethodDelete, "/api/slack/workspaces/T12345")
	req.SetPathValue("workspace_id", "T12345")
	rec := httptest.NewRecorder()
	h.Uninstall(rec, req)

	assert.Equal(t, http.StatusUnauthorized, rec.Code)
}

func TestSlackUninstall_InvalidWorkspaceID(t *testing.T) {
	h := &SlackHandler{Queries: &mockSlackQuerier{}}

	req := authReq(http.MethodDelete, "/api/slack/workspaces/invalid-id!", nil)
	req.SetPathValue("workspace_id", "invalid-id!")
	rec := httptest.NewRecorder()
	h.Uninstall(rec, req)

	assert.Equal(t, http.StatusBadRequest, rec.Code)
	assert.Contains(t, rec.Body.String(), "invalid workspace_id format")
}

func TestSlackListChannels_InvalidWorkspaceID(t *testing.T) {
	h := &SlackHandler{Queries: &mockSlackQuerier{}}

	req := authReq(http.MethodGet, "/api/slack/channels?workspace_id=invalid-id!", nil)
	rec := httptest.NewRecorder()
	h.ListChannels(rec, req)

	assert.Equal(t, http.StatusBadRequest, rec.Code)
	assert.Contains(t, rec.Body.String(), "invalid workspace_id format")
}
