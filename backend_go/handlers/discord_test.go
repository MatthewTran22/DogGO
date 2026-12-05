package handlers

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"watchemgo/auth"
	"watchemgo/db/sqlc"
	"watchemgo/encrypt"
	"watchemgo/notify"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// mockDiscordQuerier is a test double for DiscordQuerier.
type mockDiscordQuerier struct {
	tokens        sqlc.GetProviderTokensRow
	tokensErr     error
	getTokensFunc func(ctx context.Context, uid uuid.UUID) (sqlc.GetProviderTokensRow, error)
	mu            sync.Mutex
	updatedArgs   *sqlc.UpdateProviderTokensParams
	updateErr     error
}

func (m *mockDiscordQuerier) GetProviderTokens(ctx context.Context, arg sqlc.GetProviderTokensParams) (sqlc.GetProviderTokensRow, error) {
	if arg.Provider != "discord" {
		return sqlc.GetProviderTokensRow{}, fmt.Errorf("unexpected provider %q", arg.Provider)
	}
	if m.getTokensFunc != nil {
		return m.getTokensFunc(ctx, arg.UserID)
	}
	return m.tokens, m.tokensErr
}

func (m *mockDiscordQuerier) UpdateProviderTokens(_ context.Context, arg sqlc.UpdateProviderTokensParams) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.updatedArgs = &arg
	return m.updateErr
}

// encryptToken is a test helper that encrypts a string for mock token storage.
func encryptToken(t *testing.T, s string) string {
	t.Helper()
	enc, err := encrypt.Encrypt([]byte(s))
	require.NoError(t, err)
	return enc
}

// newTestDiscordAPI creates a test server that handles both bot and user guild requests.
// Bot requests (Authorization: Bot ...) return botGuilds and per-guild channels.
// User requests (Authorization: Bearer ...) return userGuilds.
func newTestDiscordAPI(t *testing.T, botGuilds, userGuilds []notify.Guild, channelsByGuild map[string][]notify.Channel) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")

		if r.URL.Path == "/users/@me/guilds" {
			authHeader := r.Header.Get("Authorization")
			if len(authHeader) > 7 && authHeader[:7] == "Bearer " {
				_ = json.NewEncoder(w).Encode(userGuilds)
			} else {
				_ = json.NewEncoder(w).Encode(botGuilds)
			}
			return
		}
		// Parse /guilds/{id}/channels
		if guildID, ok := parseGuildChannelsPath(r.URL.Path); ok {
			channels, found := channelsByGuild[guildID]
			if !found {
				channels = []notify.Channel{}
			}
			_ = json.NewEncoder(w).Encode(channels)
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}))
}

// parseGuildChannelsPath extracts guild ID from /guilds/{id}/channels.
func parseGuildChannelsPath(path string) (string, bool) {
	if len(path) < len("/guilds/x/channels") {
		return "", false
	}
	if path[:8] != "/guilds/" {
		return "", false
	}
	rest := path[8:]
	slash := -1
	for i := range len(rest) {
		if rest[i] == '/' {
			slash = i
			break
		}
	}
	if slash < 0 || rest[slash:] != "/channels" {
		return "", false
	}
	return rest[:slash], true
}

// withUser attaches an authenticated user to the request context.
func withUser(r *http.Request, uid uuid.UUID) *http.Request {
	ctx := auth.ContextWithUser(r.Context(), auth.SessionUser{
		UserID: uid.String(),
	})
	return r.WithContext(ctx)
}

func TestDiscordHandler_ListChannels_Success(t *testing.T) {
	botGuilds := []notify.Guild{
		{ID: "100000000000000001", Name: "My Server"},
	}
	userGuilds := []notify.Guild{
		{ID: "100000000000000001", Name: "My Server"},
		{ID: "100000000000000099", Name: "User Only Server"},
	}
	channels := map[string][]notify.Channel{
		"100000000000000001": {
			{ID: "200000000000000001", Name: "general", Type: 0},
			{ID: "200000000000000002", Name: "voice", Type: 2},
		},
	}
	api := newTestDiscordAPI(t, botGuilds, userGuilds, channels)
	defer api.Close()

	dhttp := notify.NewDiscordHTTP("test-token")
	dhttp.SetBaseURL(api.URL)
	client := notify.NewDiscordClient(dhttp)

	uid := uuid.New()
	h := &DiscordHandler{
		Client: client,
		Queries: &mockDiscordQuerier{
			tokens: sqlc.GetProviderTokensRow{
				AccessToken:  pgtype.Text{String: encryptToken(t, "user-access-token"), Valid: true},
				RefreshToken: pgtype.Text{String: encryptToken(t, "user-refresh-token"), Valid: true},
			},
		},
	}

	req := withUser(httptest.NewRequest(http.MethodGet, "/api/discord/channels", nil), uid)
	w := httptest.NewRecorder()
	h.ListChannels(w, req)

	assert.Equal(t, http.StatusOK, w.Code)

	var result []notify.GuildChannels
	err := json.Unmarshal(w.Body.Bytes(), &result)
	require.NoError(t, err)
	// Only g1 should be returned (intersection of bot and user guilds).
	require.Len(t, result, 1)
	assert.Equal(t, "My Server", result[0].Guild.Name)
	// Voice channel should be filtered out.
	assert.Len(t, result[0].Channels, 1)
	assert.Equal(t, "general", result[0].Channels[0].Name)
}

func TestDiscordHandler_ListChannels_NilClient(t *testing.T) {
	h := &DiscordHandler{Client: nil}

	req := httptest.NewRequest(http.MethodGet, "/api/discord/channels", nil)
	w := httptest.NewRecorder()
	h.ListChannels(w, req)

	assert.Equal(t, http.StatusOK, w.Code)

	var result []notify.GuildChannels
	err := json.Unmarshal(w.Body.Bytes(), &result)
	require.NoError(t, err)
	assert.Empty(t, result)
}

func TestDiscordHandler_ListChannels_NoTokens_ReauthRequired(t *testing.T) {
	dhttp := notify.NewDiscordHTTP("test-token")
	client := notify.NewDiscordClient(dhttp)

	uid := uuid.New()
	h := &DiscordHandler{
		Client: client,
		Queries: &mockDiscordQuerier{
			tokensErr: pgx.ErrNoRows,
		},
	}

	req := withUser(httptest.NewRequest(http.MethodGet, "/api/discord/channels", nil), uid)
	w := httptest.NewRecorder()
	h.ListChannels(w, req)

	assert.Equal(t, http.StatusForbidden, w.Code)
	assert.Contains(t, w.Body.String(), "discord_reauth_required")
}

func TestDiscordHandler_ListChannels_ExpiredToken_RefreshSuccess(t *testing.T) {
	// First user guilds call returns 401, then after refresh returns guilds.
	callCount := 0
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")

		// Token refresh endpoint.
		if r.URL.Path == "/oauth2/token" && r.Method == http.MethodPost {
			_ = json.NewEncoder(w).Encode(notify.TokenResponse{
				AccessToken:  "new-access-token",
				RefreshToken: "new-refresh-token",
			})
			return
		}

		if r.URL.Path == "/users/@me/guilds" {
			auth := r.Header.Get("Authorization")
			if auth == "Bearer user-access-token" {
				// Old token → 401.
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			if auth == "Bearer new-access-token" {
				// Refreshed token → success.
				callCount++
				_ = json.NewEncoder(w).Encode([]notify.Guild{{ID: "100000000000000001", Name: "Server"}})
				return
			}
			// Bot token → bot guilds.
			_ = json.NewEncoder(w).Encode([]notify.Guild{{ID: "100000000000000001", Name: "Server"}})
			return
		}
		// Guild channels.
		_ = json.NewEncoder(w).Encode([]notify.Channel{})
	}))
	defer api.Close()

	dhttp := notify.NewDiscordHTTP("test-token")
	dhttp.SetBaseURL(api.URL)
	client := notify.NewDiscordClient(dhttp)

	uid := uuid.New()
	mock := &mockDiscordQuerier{
		tokens: sqlc.GetProviderTokensRow{
			AccessToken:  pgtype.Text{String: encryptToken(t, "user-access-token"), Valid: true},
			RefreshToken: pgtype.Text{String: encryptToken(t, "user-refresh-token"), Valid: true},
		},
	}
	h := &DiscordHandler{
		Client:       client,
		Queries:      mock,
		ClientID:     "test-client-id",
		ClientSecret: "test-client-secret",
	}

	req := withUser(httptest.NewRequest(http.MethodGet, "/api/discord/channels", nil), uid)
	w := httptest.NewRecorder()
	h.ListChannels(w, req)

	assert.Equal(t, http.StatusOK, w.Code)
	assert.Equal(t, 1, callCount, "should succeed after token refresh")

	// Verify tokens were persisted.
	require.NotNil(t, mock.updatedArgs)
	assert.Equal(t, "discord", mock.updatedArgs.Provider)
	assert.True(t, mock.updatedArgs.AccessToken.Valid)
	assert.True(t, mock.updatedArgs.RefreshToken.Valid)
}

func TestDiscordHandler_ListChannels_ExpiredToken_RefreshFails(t *testing.T) {
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")

		if r.URL.Path == "/oauth2/token" {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"error": "invalid_grant"}`))
			return
		}
		if r.URL.Path == "/users/@me/guilds" {
			auth := r.Header.Get("Authorization")
			if len(auth) > 7 && auth[:7] == "Bearer " {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	defer api.Close()

	dhttp := notify.NewDiscordHTTP("test-token")
	dhttp.SetBaseURL(api.URL)
	client := notify.NewDiscordClient(dhttp)

	uid := uuid.New()
	h := &DiscordHandler{
		Client: client,
		Queries: &mockDiscordQuerier{
			tokens: sqlc.GetProviderTokensRow{
				AccessToken:  pgtype.Text{String: encryptToken(t, "expired-token"), Valid: true},
				RefreshToken: pgtype.Text{String: encryptToken(t, "bad-refresh"), Valid: true},
			},
		},
		ClientID:     "test-client-id",
		ClientSecret: "test-client-secret",
	}

	req := withUser(httptest.NewRequest(http.MethodGet, "/api/discord/channels", nil), uid)
	w := httptest.NewRecorder()
	h.ListChannels(w, req)

	assert.Equal(t, http.StatusForbidden, w.Code)
	assert.Contains(t, w.Body.String(), "discord_reauth_required")
}

func TestDiscordHandler_ListChannels_EmptyGuilds(t *testing.T) {
	api := newTestDiscordAPI(t, []notify.Guild{}, []notify.Guild{}, nil)
	defer api.Close()

	dhttp := notify.NewDiscordHTTP("test-token")
	dhttp.SetBaseURL(api.URL)
	client := notify.NewDiscordClient(dhttp)

	uid := uuid.New()
	h := &DiscordHandler{
		Client: client,
		Queries: &mockDiscordQuerier{
			tokens: sqlc.GetProviderTokensRow{
				AccessToken:  pgtype.Text{String: encryptToken(t, "token"), Valid: true},
				RefreshToken: pgtype.Text{String: encryptToken(t, "refresh"), Valid: true},
			},
		},
	}

	req := withUser(httptest.NewRequest(http.MethodGet, "/api/discord/channels", nil), uid)
	w := httptest.NewRecorder()
	h.ListChannels(w, req)

	assert.Equal(t, http.StatusOK, w.Code)

	var result []notify.GuildChannels
	err := json.Unmarshal(w.Body.Bytes(), &result)
	require.NoError(t, err)
	assert.Empty(t, result)
}

func TestDiscordHandler_ListChannels_BotAPIError(t *testing.T) {
	// User guilds succeed but bot guilds fail.
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/users/@me/guilds" {
			auth := r.Header.Get("Authorization")
			if len(auth) > 7 && auth[:7] == "Bearer " {
				_ = json.NewEncoder(w).Encode([]notify.Guild{{ID: "100000000000000001", Name: "Server"}})
				return
			}
			// Bot request fails.
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = w.Write([]byte(`{"message": "rate limited"}`))
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	defer api.Close()

	dhttp := notify.NewDiscordHTTP("test-token")
	dhttp.SetBaseURL(api.URL)
	client := notify.NewDiscordClient(dhttp)

	uid := uuid.New()
	h := &DiscordHandler{
		Client: client,
		Queries: &mockDiscordQuerier{
			tokens: sqlc.GetProviderTokensRow{
				AccessToken:  pgtype.Text{String: encryptToken(t, "token"), Valid: true},
				RefreshToken: pgtype.Text{String: encryptToken(t, "refresh"), Valid: true},
			},
		},
	}

	req := withUser(httptest.NewRequest(http.MethodGet, "/api/discord/channels", nil), uid)
	w := httptest.NewRecorder()
	h.ListChannels(w, req)

	assert.Equal(t, http.StatusInternalServerError, w.Code)
}

func TestDiscordHandler_ListChannels_MultipleGuilds_Intersection(t *testing.T) {
	botGuilds := []notify.Guild{
		{ID: "100000000000000001", Name: "Server A"},
		{ID: "100000000000000002", Name: "Server B"},
		{ID: "100000000000000003", Name: "Bot Only Server"},
	}
	userGuilds := []notify.Guild{
		{ID: "100000000000000001", Name: "Server A"},
		{ID: "100000000000000002", Name: "Server B"},
		{ID: "100000000000000099", Name: "User Only Server"},
	}
	channels := map[string][]notify.Channel{
		"100000000000000001": {{ID: "200000000000000001", Name: "general", Type: 0}},
		"100000000000000002": {{ID: "200000000000000002", Name: "alerts", Type: 0}, {ID: "200000000000000003", Name: "news", Type: 5}},
		"100000000000000003": {{ID: "200000000000000004", Name: "bot-only", Type: 0}},
	}
	api := newTestDiscordAPI(t, botGuilds, userGuilds, channels)
	defer api.Close()

	dhttp := notify.NewDiscordHTTP("test-token")
	dhttp.SetBaseURL(api.URL)
	client := notify.NewDiscordClient(dhttp)

	uid := uuid.New()
	h := &DiscordHandler{
		Client: client,
		Queries: &mockDiscordQuerier{
			tokens: sqlc.GetProviderTokensRow{
				AccessToken:  pgtype.Text{String: encryptToken(t, "token"), Valid: true},
				RefreshToken: pgtype.Text{String: encryptToken(t, "refresh"), Valid: true},
			},
		},
	}

	req := withUser(httptest.NewRequest(http.MethodGet, "/api/discord/channels", nil), uid)
	w := httptest.NewRecorder()
	h.ListChannels(w, req)

	assert.Equal(t, http.StatusOK, w.Code)

	var result []notify.GuildChannels
	err := json.Unmarshal(w.Body.Bytes(), &result)
	require.NoError(t, err)
	// Only g1 and g2 should be returned (intersection).
	require.Len(t, result, 2)

	guildMap := make(map[string]notify.GuildChannels)
	for _, gc := range result {
		guildMap[gc.Guild.ID] = gc
	}
	assert.Len(t, guildMap["100000000000000001"].Channels, 1)
	assert.Len(t, guildMap["100000000000000002"].Channels, 2)
	_, hasG3 := guildMap["100000000000000003"]
	assert.False(t, hasG3, "bot-only guild should not be in result")
}

func TestDiscordHandler_ListChannels_CacheHit(t *testing.T) {
	botCallCount := 0
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/users/@me/guilds" {
			auth := r.Header.Get("Authorization")
			if len(auth) > 7 && auth[:7] == "Bearer " {
				_ = json.NewEncoder(w).Encode([]notify.Guild{{ID: "100000000000000001", Name: "Server"}})
				return
			}
			botCallCount++
			_ = json.NewEncoder(w).Encode([]notify.Guild{{ID: "100000000000000001", Name: "Server"}})
			return
		}
		_ = json.NewEncoder(w).Encode([]notify.Channel{})
	}))
	defer api.Close()

	dhttp := notify.NewDiscordHTTP("test-token")
	dhttp.SetBaseURL(api.URL)
	client := notify.NewDiscordClient(dhttp)

	uid := uuid.New()
	mock := &mockDiscordQuerier{
		tokens: sqlc.GetProviderTokensRow{
			AccessToken:  pgtype.Text{String: encryptToken(t, "token"), Valid: true},
			RefreshToken: pgtype.Text{String: encryptToken(t, "refresh"), Valid: true},
		},
	}
	h := &DiscordHandler{Client: client, Queries: mock}

	// First request — cold cache.
	req := withUser(httptest.NewRequest(http.MethodGet, "/api/discord/channels", nil), uid)
	w := httptest.NewRecorder()
	h.ListChannels(w, req)
	assert.Equal(t, http.StatusOK, w.Code)
	assert.Equal(t, 1, botCallCount)

	// Second request — bot guilds should hit cache.
	req2 := withUser(httptest.NewRequest(http.MethodGet, "/api/discord/channels", nil), uid)
	w2 := httptest.NewRecorder()
	h.ListChannels(w2, req2)
	assert.Equal(t, http.StatusOK, w2.Code)
	assert.Equal(t, 1, botCallCount, "second call should use bot guild cache")
}

func TestIntersectGuilds(t *testing.T) {
	botGC := []notify.GuildChannels{
		{Guild: notify.Guild{ID: "100000000000000001"}, Channels: []notify.Channel{{ID: "200000000000000001"}}},
		{Guild: notify.Guild{ID: "100000000000000002"}, Channels: []notify.Channel{{ID: "200000000000000002"}}},
	}

	t.Run("full overlap", func(t *testing.T) {
		userGuilds := []notify.Guild{{ID: "100000000000000001"}, {ID: "100000000000000002"}}
		result := intersectGuilds(botGC, userGuilds)
		assert.Len(t, result, 2)
	})

	t.Run("partial overlap", func(t *testing.T) {
		userGuilds := []notify.Guild{{ID: "100000000000000001"}, {ID: "100000000000000099"}}
		result := intersectGuilds(botGC, userGuilds)
		require.Len(t, result, 1)
		assert.Equal(t, "100000000000000001", result[0].Guild.ID)
		// Verify channel data is carried through (not just guild IDs).
		require.Len(t, result[0].Channels, 1)
		assert.Equal(t, "200000000000000001", result[0].Channels[0].ID)
	})

	t.Run("no overlap", func(t *testing.T) {
		userGuilds := []notify.Guild{{ID: "100000000000000099"}}
		result := intersectGuilds(botGC, userGuilds)
		assert.Empty(t, result)
	})

	t.Run("empty user guilds", func(t *testing.T) {
		result := intersectGuilds(botGC, nil)
		assert.Empty(t, result)
	})

	t.Run("empty bot guilds", func(t *testing.T) {
		userGuilds := []notify.Guild{{ID: "100000000000000001"}}
		result := intersectGuilds(nil, userGuilds)
		assert.Empty(t, result)
	})
}

// DB errors should return 500, not 403 (reauth). Previously, DB errors were
// misclassified as errNoDiscordTokens and silently returned 403.
func TestDiscordHandler_ListChannels_DBError_Returns500(t *testing.T) {
	dhttp := notify.NewDiscordHTTP("test-token")
	client := notify.NewDiscordClient(dhttp)

	uid := uuid.New()
	h := &DiscordHandler{
		Client: client,
		Queries: &mockDiscordQuerier{
			tokensErr: errors.New("connection refused"),
		},
	}

	req := withUser(httptest.NewRequest(http.MethodGet, "/api/discord/channels", nil), uid)
	w := httptest.NewRecorder()
	h.ListChannels(w, req)

	assert.Equal(t, http.StatusInternalServerError, w.Code)
}

// Issue 14: storeTokens failure during refresh does not block the request.
func TestDiscordHandler_ListChannels_RefreshSuccess_StoreFails(t *testing.T) {
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")

		if r.URL.Path == "/oauth2/token" && r.Method == http.MethodPost {
			_ = json.NewEncoder(w).Encode(notify.TokenResponse{
				AccessToken:  "new-access-token",
				RefreshToken: "new-refresh-token",
			})
			return
		}

		if r.URL.Path == "/users/@me/guilds" {
			auth := r.Header.Get("Authorization")
			if auth == "Bearer user-access-token" {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			if auth == "Bearer new-access-token" {
				_ = json.NewEncoder(w).Encode([]notify.Guild{{ID: "100000000000000001", Name: "Server"}})
				return
			}
			// Bot token.
			_ = json.NewEncoder(w).Encode([]notify.Guild{{ID: "100000000000000001", Name: "Server"}})
			return
		}
		_ = json.NewEncoder(w).Encode([]notify.Channel{})
	}))
	defer api.Close()

	dhttp := notify.NewDiscordHTTP("test-token")
	dhttp.SetBaseURL(api.URL)
	client := notify.NewDiscordClient(dhttp)

	uid := uuid.New()
	h := &DiscordHandler{
		Client: client,
		Queries: &mockDiscordQuerier{
			tokens: sqlc.GetProviderTokensRow{
				AccessToken:  pgtype.Text{String: encryptToken(t, "user-access-token"), Valid: true},
				RefreshToken: pgtype.Text{String: encryptToken(t, "user-refresh-token"), Valid: true},
			},
			updateErr: errors.New("db connection lost"),
		},
		ClientID:     "test-client-id",
		ClientSecret: "test-client-secret",
	}

	req := withUser(httptest.NewRequest(http.MethodGet, "/api/discord/channels", nil), uid)
	w := httptest.NewRecorder()
	h.ListChannels(w, req)

	// Request should succeed despite token persistence failure.
	assert.Equal(t, http.StatusOK, w.Code)

	var result []notify.GuildChannels
	err := json.Unmarshal(w.Body.Bytes(), &result)
	require.NoError(t, err)
	assert.Len(t, result, 1)
}

// Concurrent requests with an expired token should coalesce into a single
// refresh via singleflight. Without this, the second request would fail
// because Discord invalidates the old refresh token on first use.
func TestDiscordHandler_ListChannels_ConcurrentRefresh_Coalesced(t *testing.T) {
	var refreshCount int32
	var mu sync.Mutex

	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")

		if r.URL.Path == "/oauth2/token" && r.Method == http.MethodPost {
			mu.Lock()
			refreshCount++
			mu.Unlock()
			// Simulate slight delay so concurrent requests overlap.
			time.Sleep(50 * time.Millisecond)
			_ = json.NewEncoder(w).Encode(notify.TokenResponse{
				AccessToken:  "new-access-token",
				RefreshToken: "new-refresh-token",
			})
			return
		}

		if r.URL.Path == "/users/@me/guilds" {
			authHeader := r.Header.Get("Authorization")
			if authHeader == "Bearer expired-token" {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			_ = json.NewEncoder(w).Encode([]notify.Guild{{ID: "100000000000000001", Name: "Server"}})
			return
		}
		_ = json.NewEncoder(w).Encode([]notify.Channel{{ID: "200000000000000001", Name: "general", Type: 0}})
	}))
	defer api.Close()

	dhttp := notify.NewDiscordHTTP("test-token")
	dhttp.SetBaseURL(api.URL)
	client := notify.NewDiscordClient(dhttp)

	uid := uuid.New()
	h := &DiscordHandler{
		Client: client,
		Queries: &mockDiscordQuerier{
			tokens: sqlc.GetProviderTokensRow{
				AccessToken:  pgtype.Text{String: encryptToken(t, "expired-token"), Valid: true},
				RefreshToken: pgtype.Text{String: encryptToken(t, "refresh-token"), Valid: true},
			},
		},
		ClientID:     "test-client-id",
		ClientSecret: "test-client-secret",
	}

	// Fire 5 concurrent requests — all should see the expired token and
	// attempt refresh, but singleflight should coalesce them.
	const concurrency = 5
	var wg sync.WaitGroup
	results := make([]*httptest.ResponseRecorder, concurrency)
	for i := range concurrency {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			req := withUser(httptest.NewRequest(http.MethodGet, "/api/discord/channels", nil), uid)
			w := httptest.NewRecorder()
			h.ListChannels(w, req)
			results[idx] = w
		}(i)
	}
	wg.Wait()

	// All requests should succeed.
	for i, w := range results {
		assert.Equal(t, http.StatusOK, w.Code, "request %d should succeed", i)
	}

	// Only one refresh call should have been made to Discord.
	mu.Lock()
	count := refreshCount
	mu.Unlock()
	assert.Equal(t, int32(1), count, "singleflight should coalesce concurrent refreshes into one")
}

// Different users should refresh independently — singleflight keys by user ID,
// so user A's refresh must not block or coalesce with user B's.
func TestDiscordHandler_ListChannels_ConcurrentRefresh_DifferentUsers_Independent(t *testing.T) {
	var refreshCount int32
	var mu sync.Mutex

	uidA := uuid.New()
	uidB := uuid.New()

	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")

		if r.URL.Path == "/oauth2/token" && r.Method == http.MethodPost {
			mu.Lock()
			refreshCount++
			mu.Unlock()
			time.Sleep(50 * time.Millisecond)
			_ = json.NewEncoder(w).Encode(notify.TokenResponse{
				AccessToken:  "new-access-token",
				RefreshToken: "new-refresh-token",
			})
			return
		}

		if r.URL.Path == "/users/@me/guilds" {
			authHeader := r.Header.Get("Authorization")
			if authHeader == "Bearer expired-a" || authHeader == "Bearer expired-b" {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			_ = json.NewEncoder(w).Encode([]notify.Guild{{ID: "100000000000000001", Name: "Server"}})
			return
		}
		_ = json.NewEncoder(w).Encode([]notify.Channel{})
	}))
	defer api.Close()

	dhttp := notify.NewDiscordHTTP("test-token")
	dhttp.SetBaseURL(api.URL)
	client := notify.NewDiscordClient(dhttp)

	tokensByUser := map[uuid.UUID]sqlc.GetProviderTokensRow{
		uidA: {
			AccessToken:  pgtype.Text{String: encryptToken(t, "expired-a"), Valid: true},
			RefreshToken: pgtype.Text{String: encryptToken(t, "refresh-a"), Valid: true},
		},
		uidB: {
			AccessToken:  pgtype.Text{String: encryptToken(t, "expired-b"), Valid: true},
			RefreshToken: pgtype.Text{String: encryptToken(t, "refresh-b"), Valid: true},
		},
	}
	h := &DiscordHandler{
		Client: client,
		Queries: &mockDiscordQuerier{
			getTokensFunc: func(_ context.Context, uid uuid.UUID) (sqlc.GetProviderTokensRow, error) {
				row, ok := tokensByUser[uid]
				if !ok {
					return sqlc.GetProviderTokensRow{}, pgx.ErrNoRows
				}
				return row, nil
			},
		},
		ClientID:     "test-client-id",
		ClientSecret: "test-client-secret",
	}

	var wg sync.WaitGroup
	wg.Add(2)

	var wA, wB *httptest.ResponseRecorder
	go func() {
		defer wg.Done()
		req := withUser(httptest.NewRequest(http.MethodGet, "/api/discord/channels", nil), uidA)
		wA = httptest.NewRecorder()
		h.ListChannels(wA, req)
	}()
	go func() {
		defer wg.Done()
		req := withUser(httptest.NewRequest(http.MethodGet, "/api/discord/channels", nil), uidB)
		wB = httptest.NewRecorder()
		h.ListChannels(wB, req)
	}()
	wg.Wait()

	assert.Equal(t, http.StatusOK, wA.Code)
	assert.Equal(t, http.StatusOK, wB.Code)

	// Both users should have triggered independent refreshes.
	mu.Lock()
	count := refreshCount
	mu.Unlock()
	assert.Equal(t, int32(2), count, "different users should refresh independently")
}

// When the singleflight leader's refresh fails, all waiting goroutines
// should receive the same error and return 403 (reauth required).
func TestDiscordHandler_ListChannels_ConcurrentRefresh_LeaderFails_AllGet403(t *testing.T) {
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")

		if r.URL.Path == "/oauth2/token" {
			time.Sleep(50 * time.Millisecond)
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"error": "invalid_grant"}`))
			return
		}
		if r.URL.Path == "/users/@me/guilds" {
			authHeader := r.Header.Get("Authorization")
			if len(authHeader) > 7 && authHeader[:7] == "Bearer " {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	defer api.Close()

	dhttp := notify.NewDiscordHTTP("test-token")
	dhttp.SetBaseURL(api.URL)
	client := notify.NewDiscordClient(dhttp)

	uid := uuid.New()
	h := &DiscordHandler{
		Client: client,
		Queries: &mockDiscordQuerier{
			tokens: sqlc.GetProviderTokensRow{
				AccessToken:  pgtype.Text{String: encryptToken(t, "expired-token"), Valid: true},
				RefreshToken: pgtype.Text{String: encryptToken(t, "refresh-token"), Valid: true},
			},
		},
		ClientID:     "test-client-id",
		ClientSecret: "test-client-secret",
	}

	const concurrency = 3
	var wg sync.WaitGroup
	results := make([]*httptest.ResponseRecorder, concurrency)
	for i := range concurrency {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			req := withUser(httptest.NewRequest(http.MethodGet, "/api/discord/channels", nil), uid)
			w := httptest.NewRecorder()
			h.ListChannels(w, req)
			results[idx] = w
		}(i)
	}
	wg.Wait()

	for i, w := range results {
		assert.Equal(t, http.StatusForbidden, w.Code, "request %d should get 403", i)
		assert.Contains(t, w.Body.String(), "discord_reauth_required", "request %d should prompt reauth", i)
	}
}

func TestDiscordHandler_CacheEvictsExpiredEntries(t *testing.T) {
	h := &DiscordHandler{
		UserGuildTTL: 1 * time.Millisecond,
	}
	uid1 := uuid.New()
	uid2 := uuid.New()

	// Cache two users.
	h.cacheUserGuilds(uid1, []notify.Guild{{ID: "100000000000000001"}})
	h.cacheUserGuilds(uid2, []notify.Guild{{ID: "100000000000000002"}})

	// Both should be present.
	h.userGuildMu.RLock()
	assert.Len(t, h.userGuildCache, 2)
	h.userGuildMu.RUnlock()

	// Wait for entries to expire, then cache a third user.
	time.Sleep(5 * time.Millisecond)
	uid3 := uuid.New()
	h.cacheUserGuilds(uid3, []notify.Guild{{ID: "100000000000000003"}})

	// Expired entries should have been swept; only uid3 remains.
	h.userGuildMu.RLock()
	assert.Len(t, h.userGuildCache, 1)
	_, hasUID1 := h.userGuildCache[uid1]
	assert.False(t, hasUID1, "uid1 should have been evicted")
	_, hasUID2 := h.userGuildCache[uid2]
	assert.False(t, hasUID2, "uid2 should have been evicted")
	_, hasUID3 := h.userGuildCache[uid3]
	assert.True(t, hasUID3)
	h.userGuildMu.RUnlock()
}

// Two users should get independent cache entries — user A's guilds must not
// leak into user B's response.
func TestDiscordHandler_ListChannels_TwoUserCacheIsolation(t *testing.T) {
	userAGuilds := []notify.Guild{{ID: "100000000000000001", Name: "A's Server"}}
	userBGuilds := []notify.Guild{{ID: "100000000000000002", Name: "B's Server"}}
	botGuilds := []notify.Guild{
		{ID: "100000000000000001", Name: "A's Server"},
		{ID: "100000000000000002", Name: "B's Server"},
	}
	channels := map[string][]notify.Channel{
		"100000000000000001": {{ID: "200000000000000001", Name: "general-a", Type: 0}},
		"100000000000000002": {{ID: "200000000000000002", Name: "general-b", Type: 0}},
	}

	uidA := uuid.New()
	uidB := uuid.New()

	// Track which user guilds to return based on the bearer token.
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")

		if r.URL.Path == "/users/@me/guilds" {
			auth := r.Header.Get("Authorization")
			switch auth {
			case "Bearer token-a":
				_ = json.NewEncoder(w).Encode(userAGuilds)
			case "Bearer token-b":
				_ = json.NewEncoder(w).Encode(userBGuilds)
			default:
				// Bot token.
				_ = json.NewEncoder(w).Encode(botGuilds)
			}
			return
		}
		if guildID, ok := parseGuildChannelsPath(r.URL.Path); ok {
			ch, found := channels[guildID]
			if !found {
				ch = []notify.Channel{}
			}
			_ = json.NewEncoder(w).Encode(ch)
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	defer api.Close()

	dhttp := notify.NewDiscordHTTP("test-token")
	dhttp.SetBaseURL(api.URL)
	client := notify.NewDiscordClient(dhttp)

	// Per-user tokens: mock returns different tokens based on user ID.
	tokensByUser := map[uuid.UUID]sqlc.GetProviderTokensRow{
		uidA: {
			AccessToken:  pgtype.Text{String: encryptToken(t, "token-a"), Valid: true},
			RefreshToken: pgtype.Text{String: encryptToken(t, "refresh-a"), Valid: true},
		},
		uidB: {
			AccessToken:  pgtype.Text{String: encryptToken(t, "token-b"), Valid: true},
			RefreshToken: pgtype.Text{String: encryptToken(t, "refresh-b"), Valid: true},
		},
	}
	mock := &mockDiscordQuerier{
		getTokensFunc: func(_ context.Context, uid uuid.UUID) (sqlc.GetProviderTokensRow, error) {
			row, ok := tokensByUser[uid]
			if !ok {
				return sqlc.GetProviderTokensRow{}, pgx.ErrNoRows
			}
			return row, nil
		},
	}

	h := &DiscordHandler{Client: client, Queries: mock}

	// User A request.
	reqA := withUser(httptest.NewRequest(http.MethodGet, "/api/discord/channels", nil), uidA)
	wA := httptest.NewRecorder()
	h.ListChannels(wA, reqA)
	require.Equal(t, http.StatusOK, wA.Code)

	var resultA []notify.GuildChannels
	require.NoError(t, json.Unmarshal(wA.Body.Bytes(), &resultA))
	require.Len(t, resultA, 1)
	assert.Equal(t, "100000000000000001", resultA[0].Guild.ID)

	// User B request.
	reqB := withUser(httptest.NewRequest(http.MethodGet, "/api/discord/channels", nil), uidB)
	wB := httptest.NewRecorder()
	h.ListChannels(wB, reqB)
	require.Equal(t, http.StatusOK, wB.Code)

	var resultB []notify.GuildChannels
	require.NoError(t, json.Unmarshal(wB.Body.Bytes(), &resultB))
	require.Len(t, resultB, 1)
	assert.Equal(t, "100000000000000002", resultB[0].Guild.ID)

	// Verify caches are independent — A shouldn't see B's guild.
	guildsA, ok := h.getCachedUserGuilds(uidA)
	assert.True(t, ok)
	assert.Len(t, guildsA, 1)
	assert.Equal(t, "100000000000000001", guildsA[0].ID)

	guildsB, ok := h.getCachedUserGuilds(uidB)
	assert.True(t, ok)
	assert.Len(t, guildsB, 1)
	assert.Equal(t, "100000000000000002", guildsB[0].ID)
}

// Expired cache entries should cause a fresh fetch from Discord.
func TestDiscordHandler_ListChannels_CacheExpiration_RefetchesGuilds(t *testing.T) {
	userGuildCallCount := 0
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/users/@me/guilds" {
			auth := r.Header.Get("Authorization")
			if len(auth) > 7 && auth[:7] == "Bearer " {
				userGuildCallCount++
				_ = json.NewEncoder(w).Encode([]notify.Guild{{ID: "100000000000000001", Name: "Server"}})
				return
			}
			_ = json.NewEncoder(w).Encode([]notify.Guild{{ID: "100000000000000001", Name: "Server"}})
			return
		}
		_ = json.NewEncoder(w).Encode([]notify.Channel{{ID: "200000000000000001", Name: "general", Type: 0}})
	}))
	defer api.Close()

	dhttp := notify.NewDiscordHTTP("test-token")
	dhttp.SetBaseURL(api.URL)
	client := notify.NewDiscordClient(dhttp)

	uid := uuid.New()
	mock := &mockDiscordQuerier{
		tokens: sqlc.GetProviderTokensRow{
			AccessToken:  pgtype.Text{String: encryptToken(t, "token"), Valid: true},
			RefreshToken: pgtype.Text{String: encryptToken(t, "refresh"), Valid: true},
		},
	}
	h := &DiscordHandler{
		Client:       client,
		Queries:      mock,
		UserGuildTTL: 200 * time.Millisecond, // Short TTL for testing (long enough to survive CI latency).
	}

	// First request — cache miss, fetches from Discord.
	req1 := withUser(httptest.NewRequest(http.MethodGet, "/api/discord/channels", nil), uid)
	w1 := httptest.NewRecorder()
	h.ListChannels(w1, req1)
	assert.Equal(t, http.StatusOK, w1.Code)
	assert.Equal(t, 1, userGuildCallCount)

	// Second request — should hit cache.
	req2 := withUser(httptest.NewRequest(http.MethodGet, "/api/discord/channels", nil), uid)
	w2 := httptest.NewRecorder()
	h.ListChannels(w2, req2)
	assert.Equal(t, http.StatusOK, w2.Code)
	assert.Equal(t, 1, userGuildCallCount, "should use cache")

	// Wait for cache to expire.
	time.Sleep(300 * time.Millisecond)

	// Third request — cache expired, should re-fetch.
	req3 := withUser(httptest.NewRequest(http.MethodGet, "/api/discord/channels", nil), uid)
	w3 := httptest.NewRecorder()
	h.ListChannels(w3, req3)
	assert.Equal(t, http.StatusOK, w3.Code)
	assert.Equal(t, 2, userGuildCallCount, "should re-fetch after cache expiry")
}

// Expired token with no refresh token stored should return 403 (reauth), not 500.
func TestDiscordHandler_ListChannels_ExpiredToken_NoRefreshToken(t *testing.T) {
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/users/@me/guilds" {
			auth := r.Header.Get("Authorization")
			if len(auth) > 7 && auth[:7] == "Bearer " {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	defer api.Close()

	dhttp := notify.NewDiscordHTTP("test-token")
	dhttp.SetBaseURL(api.URL)
	client := notify.NewDiscordClient(dhttp)

	uid := uuid.New()
	h := &DiscordHandler{
		Client: client,
		Queries: &mockDiscordQuerier{
			tokens: sqlc.GetProviderTokensRow{
				// Valid access token but no refresh token.
				AccessToken:  pgtype.Text{String: encryptToken(t, "expired-token"), Valid: true},
				RefreshToken: pgtype.Text{Valid: false},
			},
		},
		ClientID:     "test-client-id",
		ClientSecret: "test-client-secret",
	}

	req := withUser(httptest.NewRequest(http.MethodGet, "/api/discord/channels", nil), uid)
	w := httptest.NewRecorder()
	h.ListChannels(w, req)

	assert.Equal(t, http.StatusForbidden, w.Code)
	assert.Contains(t, w.Body.String(), "discord_reauth_required")
}

// Corrupted/undecryptable tokens are a server-side error, not a reauth case.
func TestDiscordHandler_ListChannels_DecryptionFailure_Returns500(t *testing.T) {
	dhttp := notify.NewDiscordHTTP("test-token")
	client := notify.NewDiscordClient(dhttp)

	uid := uuid.New()
	h := &DiscordHandler{
		Client: client,
		Queries: &mockDiscordQuerier{
			tokens: sqlc.GetProviderTokensRow{
				AccessToken:  pgtype.Text{String: "not-valid-ciphertext", Valid: true},
				RefreshToken: pgtype.Text{String: "also-garbage", Valid: true},
			},
		},
	}

	req := withUser(httptest.NewRequest(http.MethodGet, "/api/discord/channels", nil), uid)
	w := httptest.NewRecorder()
	h.ListChannels(w, req)

	assert.Equal(t, http.StatusInternalServerError, w.Code)
}

func TestDiscordHandler_StoreTokens(t *testing.T) {
	t.Run("success round-trip", func(t *testing.T) {
		mock := &mockDiscordQuerier{}
		h := &DiscordHandler{Queries: mock}
		uid := uuid.New()

		err := h.StoreTokens(context.Background(), uid, "my-access", "my-refresh")
		require.NoError(t, err)

		// Verify the mock received encrypted, non-empty tokens.
		require.NotNil(t, mock.updatedArgs)
		assert.Equal(t, uid, mock.updatedArgs.UserID)
		assert.Equal(t, "discord", mock.updatedArgs.Provider)
		assert.True(t, mock.updatedArgs.AccessToken.Valid)
		assert.True(t, mock.updatedArgs.RefreshToken.Valid)
		assert.NotEmpty(t, mock.updatedArgs.AccessToken.String)
		assert.NotEmpty(t, mock.updatedArgs.RefreshToken.String)

		// Decrypt and verify round-trip.
		decAccess, err := encrypt.DecryptNoTTL(mock.updatedArgs.AccessToken.String)
		require.NoError(t, err)
		assert.Equal(t, "my-access", string(decAccess))

		decRefresh, err := encrypt.DecryptNoTTL(mock.updatedArgs.RefreshToken.String)
		require.NoError(t, err)
		assert.Equal(t, "my-refresh", string(decRefresh))
	})

	t.Run("nil queries returns error", func(t *testing.T) {
		h := &DiscordHandler{Queries: nil}
		err := h.StoreTokens(context.Background(), uuid.New(), "access", "refresh")
		assert.Error(t, err)
		assert.Contains(t, err.Error(), "no queries configured")
	})

	t.Run("db error propagates", func(t *testing.T) {
		mock := &mockDiscordQuerier{updateErr: errors.New("db write failed")}
		h := &DiscordHandler{Queries: mock}

		err := h.StoreTokens(context.Background(), uuid.New(), "access", "refresh")
		assert.Error(t, err)
		assert.Contains(t, err.Error(), "db write failed")
	})
}
