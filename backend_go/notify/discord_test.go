package notify

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"watchemgo/auth"
)

func TestNewDiscordAlerter(t *testing.T) {
	a := NewDiscordAlerter(NewDiscordHTTP("test-token"))
	require.NotNil(t, a)
	assert.Equal(t, "test-token", a.token)
	assert.NotNil(t, a.client)
}

func TestDiscordAlerter_ImplementsInterface(t *testing.T) {
	a := NewDiscordAlerter(NewDiscordHTTP("test-token"))
	// Verify the methods exist and are callable.
	assert.NotNil(t, a.SendDownAlert)
	assert.NotNil(t, a.SendRecoveryAlert)
}

func TestDiscordAlerter_SendDownAlert_DM(t *testing.T) {
	var dmCreateBody map[string]string
	var messageBody map[string]any
	var dmChannelPath, messagePath string

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "Bot test-token", r.Header.Get("Authorization"))
		assert.Equal(t, "application/json", r.Header.Get("Content-Type"))

		switch {
		case r.URL.Path == "/users/@me/channels" && r.Method == http.MethodPost:
			dmChannelPath = r.URL.Path
			err := json.NewDecoder(r.Body).Decode(&dmCreateBody)
			require.NoError(t, err)
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"id": "111222333444"}`))
		case r.Method == http.MethodPost:
			messagePath = r.URL.Path
			err := json.NewDecoder(r.Body).Decode(&messageBody)
			require.NoError(t, err)
			w.WriteHeader(http.StatusOK)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer server.Close()

	a := NewDiscordAlerter(NewDiscordHTTP("test-token"))
	a.SetBaseURL(server.URL)

	err := a.SendDownAlert(context.Background(), "prod-api", "user-123", "")
	require.NoError(t, err)

	assert.Equal(t, "/users/@me/channels", dmChannelPath)
	assert.Equal(t, "user-123", dmCreateBody["recipient_id"])
	assert.Equal(t, "/channels/111222333444/messages", messagePath)
	assert.Contains(t, messageBody["content"], "prod-api is DOWN")
	assert.NotContains(t, messageBody["content"], "@here", "DM messages should not contain @here")
}

func TestDiscordAlerter_SendDownAlert_Channel(t *testing.T) {
	var messagePath string
	var messageBody map[string]any

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		messagePath = r.URL.Path
		err := json.NewDecoder(r.Body).Decode(&messageBody)
		require.NoError(t, err)
		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()

	a := NewDiscordAlerter(NewDiscordHTTP("test-token"))
	a.SetBaseURL(server.URL)

	err := a.SendDownAlert(context.Background(), "prod-api", "", "555666777888")
	require.NoError(t, err)

	assert.Equal(t, "/channels/555666777888/messages", messagePath)
	assert.Contains(t, messageBody["content"], "prod-api is DOWN")
	assert.Contains(t, messageBody["content"], "@here", "channel messages should contain @here")
}

func TestDiscordAlerter_SendRecoveryAlert_DM(t *testing.T) {
	var messageBody map[string]any

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/users/@me/channels" {
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"id": "111222333444"}`))
			return
		}
		err := json.NewDecoder(r.Body).Decode(&messageBody)
		require.NoError(t, err)
		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()

	a := NewDiscordAlerter(NewDiscordHTTP("test-token"))
	a.SetBaseURL(server.URL)

	err := a.SendRecoveryAlert(context.Background(), "prod-api", "user-123", "")
	require.NoError(t, err)
	assert.Contains(t, messageBody["content"], "prod-api is back online")
}

func TestDiscordAlerter_SendDownAlert_NoUserIDOrChannelID(t *testing.T) {
	a := NewDiscordAlerter(NewDiscordHTTP("test-token"))

	err := a.SendDownAlert(context.Background(), "prod-api", "", "")
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "no channel ID set and user has not linked Discord")
}

func TestDiscordAlerter_CancelledContext(t *testing.T) {
	a := NewDiscordAlerter(NewDiscordHTTP("test-token"))

	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	err := a.SendDownAlert(ctx, "prod-api", "user-123", "")
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "context cancelled")
}

func TestDiscordAlerter_DMCreateFails(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusForbidden)
		_, _ = w.Write([]byte(`{"message": "Cannot send messages to this user"}`))
	}))
	defer server.Close()

	a := NewDiscordAlerter(NewDiscordHTTP("test-token"))
	a.SetBaseURL(server.URL)

	err := a.SendDownAlert(context.Background(), "prod-api", "user-123", "")
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "discord API error (status 403)")
}

func TestDiscordAlerter_SendMessageFails(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusTooManyRequests)
		_, _ = w.Write([]byte(`{"message": "You are being rate limited."}`))
	}))
	defer server.Close()

	a := NewDiscordAlerter(NewDiscordHTTP("test-token"))
	a.SetBaseURL(server.URL)

	err := a.SendDownAlert(context.Background(), "prod-api", "", "555666777888")
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "discord API error (status 429)")
}

func TestDiscordAlerter_ChannelPreferredOverDM(t *testing.T) {
	// When both channelID and userID are provided, channelID should be used
	// directly without creating a DM channel.
	var dmCreateCalled bool
	var messagePath string

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/users/@me/channels" {
			dmCreateCalled = true
		}
		messagePath = r.URL.Path
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"id": "unused"}`))
	}))
	defer server.Close()

	a := NewDiscordAlerter(NewDiscordHTTP("test-token"))
	a.SetBaseURL(server.URL)

	err := a.SendDownAlert(context.Background(), "prod-api", "user-123", "555666777888")
	require.NoError(t, err)

	assert.False(t, dmCreateCalled, "DM channel creation should be skipped when channelID is provided")
	assert.Equal(t, "/channels/555666777888/messages", messagePath)
}

// ── DiscordClient Tests ─────────────────────────────────────────────────────

func newTestDiscordServer(t *testing.T, guilds []Guild, channelsByGuild map[string][]Channel) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "Bot test-token", r.Header.Get("Authorization"))
		w.Header().Set("Content-Type", "application/json")

		switch {
		case r.URL.Path == "/users/@me/guilds" && r.Method == http.MethodGet:
			_ = json.NewEncoder(w).Encode(guilds)

		case r.Method == http.MethodGet && len(r.URL.Path) > len("/guilds/"):
			// Extract guild ID from /guilds/{id}/channels
			parts := splitPath(r.URL.Path)
			if len(parts) == 3 && parts[0] == "guilds" && parts[2] == "channels" {
				guildID := parts[1]
				channels, ok := channelsByGuild[guildID]
				if !ok {
					channels = []Channel{}
				}
				_ = json.NewEncoder(w).Encode(channels)
			} else {
				w.WriteHeader(http.StatusNotFound)
			}

		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
}

// splitPath splits a URL path into segments, ignoring leading slash.
func splitPath(path string) []string {
	var parts []string
	for _, p := range split(path, '/') {
		if p != "" {
			parts = append(parts, p)
		}
	}
	return parts
}

func split(s string, sep byte) []string {
	var result []string
	start := 0
	for i := range len(s) {
		if s[i] == sep {
			result = append(result, s[start:i])
			start = i + 1
		}
	}
	result = append(result, s[start:])
	return result
}

func withTestDiscordClient(t *testing.T, server *httptest.Server) *DiscordClient {
	t.Helper()
	c := NewDiscordClient(NewDiscordHTTP("test-token"))
	c.SetBaseURL(server.URL)
	c.cacheTTL = 50 * time.Millisecond // Short TTL for testing.
	return c
}

func TestDiscordClient_ListGuildChannels_Success(t *testing.T) {
	guilds := []Guild{
		{ID: "100000000000000001", Name: "Server One"},
		{ID: "100000000000000002", Name: "Server Two"},
	}
	channels := map[string][]Channel{
		"100000000000000001": {
			{ID: "200000000000000001", Name: "general", Type: 0, Position: 0},
			{ID: "200000000000000002", Name: "voice", Type: 2, Position: 1}, // voice — should be filtered
			{ID: "200000000000000003", Name: "announcements", Type: 5, Position: 2},
		},
		"100000000000000002": {
			{ID: "200000000000000004", Name: "alerts", Type: 0, Position: 0},
		},
	}

	server := newTestDiscordServer(t, guilds, channels)
	defer server.Close()
	c := withTestDiscordClient(t, server)

	result, err := c.ListGuildChannels(context.Background())
	require.NoError(t, err)
	require.Len(t, result, 2)

	// g1 should have 2 text channels (general + announcements), voice filtered out.
	assert.Equal(t, "100000000000000001", result[0].Guild.ID)
	assert.Len(t, result[0].Channels, 2)
	assert.Equal(t, "general", result[0].Channels[0].Name)
	assert.Equal(t, "announcements", result[0].Channels[1].Name)

	// g2 should have 1 text channel.
	assert.Equal(t, "100000000000000002", result[1].Guild.ID)
	assert.Len(t, result[1].Channels, 1)
	assert.Equal(t, "alerts", result[1].Channels[0].Name)
}

func TestDiscordClient_ListGuildChannels_EmptyGuilds(t *testing.T) {
	server := newTestDiscordServer(t, []Guild{}, nil)
	defer server.Close()
	c := withTestDiscordClient(t, server)

	result, err := c.ListGuildChannels(context.Background())
	require.NoError(t, err)
	assert.Empty(t, result)
}

func TestDiscordClient_ListGuildChannels_CacheHit(t *testing.T) {
	callCount := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/users/@me/guilds" {
			callCount++
			_ = json.NewEncoder(w).Encode([]Guild{{ID: "100000000000000001", Name: "Server"}})
			return
		}
		_ = json.NewEncoder(w).Encode([]Channel{})
	}))
	defer server.Close()
	c := withTestDiscordClient(t, server)

	_, err := c.ListGuildChannels(context.Background())
	require.NoError(t, err)
	assert.Equal(t, 1, callCount)

	// Second call should use cache.
	_, err = c.ListGuildChannels(context.Background())
	require.NoError(t, err)
	assert.Equal(t, 1, callCount, "should use cache on second call")
}

func TestDiscordClient_ListGuildChannels_CacheExpiry(t *testing.T) {
	callCount := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/users/@me/guilds" {
			callCount++
			_ = json.NewEncoder(w).Encode([]Guild{{ID: "100000000000000001", Name: "Server"}})
			return
		}
		_ = json.NewEncoder(w).Encode([]Channel{})
	}))
	defer server.Close()
	c := withTestDiscordClient(t, server)

	_, err := c.ListGuildChannels(context.Background())
	require.NoError(t, err)
	assert.Equal(t, 1, callCount)

	// Expire the cache by backdating cacheTime.
	c.mu.Lock()
	c.cacheTime = time.Now().Add(-2 * c.cacheTTL)
	c.mu.Unlock()

	_, err = c.ListGuildChannels(context.Background())
	require.NoError(t, err)
	assert.Equal(t, 2, callCount, "should re-fetch after cache expiry")
}

func TestDiscordClient_ListGuildChannels_GuildsAPIError(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = w.Write([]byte(`{"message": "internal error"}`))
	}))
	defer server.Close()
	c := withTestDiscordClient(t, server)

	_, err := c.ListGuildChannels(context.Background())
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "failed to list guilds")
}

func TestDiscordClient_ListGuildChannels_ChannelAPIError(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/users/@me/guilds" {
			_ = json.NewEncoder(w).Encode([]Guild{{ID: "100000000000000001", Name: "Server"}})
			return
		}
		w.WriteHeader(http.StatusForbidden)
		_, _ = w.Write([]byte(`{"message": "Missing Access"}`))
	}))
	defer server.Close()
	c := withTestDiscordClient(t, server)

	_, err := c.ListGuildChannels(context.Background())
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "failed to list channels")
}

func TestDiscordClient_ListGuildChannels_CancelledContext(t *testing.T) {
	c := NewDiscordClient(NewDiscordHTTP("test-token"))

	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	_, err := c.ListGuildChannels(ctx)
	assert.Error(t, err)
}

func TestDiscordClient_FilterTextChannels(t *testing.T) {
	channels := []Channel{
		{ID: "1", Name: "text", Type: 0},
		{ID: "2", Name: "voice", Type: 2},
		{ID: "3", Name: "category", Type: 4},
		{ID: "4", Name: "announcements", Type: 5},
		{ID: "5", Name: "forum", Type: 15},
		{ID: "6", Name: "stage", Type: 13},
	}

	result := filterTextChannels(channels)
	require.Len(t, result, 2)
	assert.Equal(t, "text", result[0].Name)
	assert.Equal(t, "announcements", result[1].Name)
}

// ── ListUserGuilds Tests ────────────────────────────────────────────────────

func TestDiscordClient_ListUserGuilds_Success(t *testing.T) {
	var authHeader string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		authHeader = r.Header.Get("Authorization")
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode([]Guild{
			{ID: "100000000000000001", Name: "My Server"},
			{ID: "100000000000000002", Name: "Other Server"},
		})
	}))
	defer server.Close()

	c := NewDiscordClient(NewDiscordHTTP("bot-token"))
	c.SetBaseURL(server.URL)

	guilds, err := c.ListUserGuilds(context.Background(), "user-access-token")
	require.NoError(t, err)
	require.Len(t, guilds, 2)

	// Must use Bearer auth (user token), NOT Bot auth.
	assert.Equal(t, "Bearer user-access-token", authHeader)
}

func TestDiscordClient_ListUserGuilds_Unauthorized(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte(`{"message": "401: Unauthorized"}`))
	}))
	defer server.Close()

	c := NewDiscordClient(NewDiscordHTTP("bot-token"))
	c.SetBaseURL(server.URL)

	_, err := c.ListUserGuilds(context.Background(), "expired-token")
	assert.ErrorIs(t, err, ErrDiscordUnauthorized)
}

func TestDiscordClient_ListUserGuilds_OtherError(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = w.Write([]byte(`{"message": "internal error"}`))
	}))
	defer server.Close()

	c := NewDiscordClient(NewDiscordHTTP("bot-token"))
	c.SetBaseURL(server.URL)

	_, err := c.ListUserGuilds(context.Background(), "token")
	assert.Error(t, err)
	assert.NotErrorIs(t, err, ErrDiscordUnauthorized)
	assert.Contains(t, err.Error(), "status 500")
}

// ── RefreshToken Tests ──────────────────────────────────────────────────────

func TestDiscordHTTP_RefreshToken_Success(t *testing.T) {
	var formValues map[string]string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "application/x-www-form-urlencoded", r.Header.Get("Content-Type"))
		err := r.ParseForm()
		require.NoError(t, err)
		formValues = map[string]string{
			"grant_type":    r.FormValue("grant_type"),
			"refresh_token": r.FormValue("refresh_token"),
			"client_id":     r.FormValue("client_id"),
			"client_secret": r.FormValue("client_secret"),
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(TokenResponse{
			AccessToken:  "new-access",
			RefreshToken: "new-refresh",
			ExpiresIn:    604800,
			TokenType:    "Bearer",
		})
	}))
	defer server.Close()

	h := NewDiscordHTTP("bot-token")
	h.SetBaseURL(server.URL)

	tokens, err := h.RefreshToken(context.Background(), "old-refresh", "my-client-id", "my-secret")
	require.NoError(t, err)

	assert.Equal(t, "new-access", tokens.AccessToken)
	assert.Equal(t, "new-refresh", tokens.RefreshToken)
	assert.Equal(t, 604800, tokens.ExpiresIn)

	assert.Equal(t, "refresh_token", formValues["grant_type"])
	assert.Equal(t, "old-refresh", formValues["refresh_token"])
	assert.Equal(t, "my-client-id", formValues["client_id"])
	assert.Equal(t, "my-secret", formValues["client_secret"])
}

func TestDiscordHTTP_RefreshToken_Failure(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"error": "invalid_grant"}`))
	}))
	defer server.Close()

	h := NewDiscordHTTP("bot-token")
	h.SetBaseURL(server.URL)

	_, err := h.RefreshToken(context.Background(), "bad-refresh", "id", "secret")
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "status 400")
}

// ── Snowflake Validation Tests ──────────────────────────────────────────────

func TestValidSnowflake(t *testing.T) {
	tests := []struct {
		id   string
		want bool
	}{
		{"123456789012345678", true},
		{"0", true},
		{"", false},
		{"abc", false},
		{"123abc", false},
		{"123/../../admin", false},
		{"123 456", false},
		{"-1", false},
	}
	for _, tt := range tests {
		assert.Equal(t, tt.want, validSnowflake(tt.id), "validSnowflake(%q)", tt.id)
	}
}

func TestDiscordAlerter_SendMessage_InvalidChannelID(t *testing.T) {
	a := NewDiscordAlerter(NewDiscordHTTP("test-token"))
	err := a.SendDownAlert(context.Background(), "prod-api", "", "../../admin")
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "invalid channel ID")
}

func TestDiscordClient_FetchGuildChannels_InvalidGuildID(t *testing.T) {
	server := newTestDiscordServer(t, []Guild{{ID: "abc/../evil", Name: "Bad"}}, map[string][]Channel{})
	defer server.Close()
	c := withTestDiscordClient(t, server)

	_, err := c.ListGuildChannels(context.Background())
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "invalid guild ID")
}

// --- auth.RevokeProviderToken: Discord branch ---
// Lives in notify/discord_test.go (alongside the rest of the Discord coverage)
// because the revocation endpoint is a Discord OAuth concern even though the
// helper itself lives in the auth package.

func TestRevokeProviderToken_Discord(t *testing.T) {
	t.Setenv("DISCORD_CLIENT_ID", "cid")
	t.Setenv("DISCORD_CLIENT_SECRET", "csecret")

	var gotForm, gotAuth string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		gotForm = r.Form.Encode()
		gotAuth = r.Header.Get("Authorization")
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	restore := auth.SetRevokeEndpoints(srv.URL, "http://unused/%s", "http://unused")
	defer restore()

	if err := auth.RevokeProviderToken(context.Background(), "discord", "tok-abc"); err != nil {
		t.Fatalf("unexpected err: %v", err)
	}
	if !strings.Contains(gotForm, "token=tok-abc") || !strings.Contains(gotForm, "token_type_hint=access_token") {
		t.Errorf("bad form body: %q", gotForm)
	}
	if !strings.HasPrefix(gotAuth, "Basic ") {
		t.Errorf("expected basic auth header, got %q", gotAuth)
	}
}

func TestRevokeProviderToken_Discord_UpstreamError(t *testing.T) {
	t.Setenv("DISCORD_CLIENT_ID", "cid")
	t.Setenv("DISCORD_CLIENT_SECRET", "csecret")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer srv.Close()
	restore := auth.SetRevokeEndpoints(srv.URL, "http://unused/%s", "http://unused")
	defer restore()

	err := auth.RevokeProviderToken(context.Background(), "discord", "tok")
	if err == nil || !strings.Contains(err.Error(), "upstream status 500") {
		t.Fatalf("expected upstream status error, got %v", err)
	}
}

// captureDiscordMessage runs fn against a fake Discord API and returns the
// decoded JSON body of the message POST (DM channel creation is answered but
// not captured).
func captureDiscordMessage(t *testing.T, fn func(a *DiscordAlerter) error) map[string]any {
	t.Helper()
	var body map[string]any
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/users/@me/channels" {
			_, _ = w.Write([]byte(`{"id": "111222333444"}`))
			return
		}
		require.NoError(t, json.NewDecoder(r.Body).Decode(&body))
		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()

	a := NewDiscordAlerter(NewDiscordHTTP("test-token"))
	a.SetBaseURL(server.URL)
	require.NoError(t, fn(a))
	require.NotNil(t, body)
	return body
}

func TestAllowedMentions(t *testing.T) {
	assert.Equal(t, map[string]any{"parse": []string{"everyone"}}, allowedMentions(true))
	assert.Equal(t, map[string]any{"parse": []string{}}, allowedMentions(false))
}

func TestDiscordAlerter_DownAndRecoveryKeepOwnChannelPing(t *testing.T) {
	ctx := context.Background()
	tests := []struct {
		name      string
		send      func(a *DiscordAlerter) error
		wantHere  bool
		wantParse []any
	}{
		{"channel down", func(a *DiscordAlerter) error { return a.SendDownAlert(ctx, "prod-api", "", "555666777888") }, true, []any{"everyone"}},
		{"channel recovery", func(a *DiscordAlerter) error { return a.SendRecoveryAlert(ctx, "prod-api", "", "555666777888") }, true, []any{"everyone"}},
		{"DM down", func(a *DiscordAlerter) error { return a.SendDownAlert(ctx, "prod-api", "user-123", "") }, false, []any{}},
		{"DM recovery", func(a *DiscordAlerter) error { return a.SendRecoveryAlert(ctx, "prod-api", "user-123", "") }, false, []any{}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			body := captureDiscordMessage(t, tt.send)
			assert.Equal(t, tt.wantHere, strings.HasPrefix(body["content"].(string), "@here\n"))
			assert.Equal(t, map[string]any{"parse": tt.wantParse}, body["allowed_mentions"])
		})
	}
}

func TestDiscordAlerter_CustomAlertCannotPing(t *testing.T) {
	const injected = "@everyone @here <@111> <@&222>"
	ctx := context.Background()

	tests := []struct {
		name string
		send func(a *DiscordAlerter) error
	}{
		{"channel, clean text", func(a *DiscordAlerter) error {
			return a.SendCustomAlert(ctx, "prod-api", "987654321", "555666777888", "degraded", "pool low")
		}},
		{"channel, injected status", func(a *DiscordAlerter) error {
			return a.SendCustomAlert(ctx, "prod-api", "987654321", "555666777888", injected, "")
		}},
		{"channel, injected message", func(a *DiscordAlerter) error {
			return a.SendCustomAlert(ctx, "prod-api", "987654321", "555666777888", "", injected)
		}},
		{"channel, injected monitor name", func(a *DiscordAlerter) error {
			return a.SendCustomAlert(ctx, injected, "987654321", "555666777888", "degraded", "pool low")
		}},
		{"DM, injected message", func(a *DiscordAlerter) error {
			return a.SendCustomAlert(ctx, "prod-api", "987654321", "", "", injected)
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			body := captureDiscordMessage(t, tt.send)
			// Discord is told to parse no mentions, so nothing can ping.
			assert.Equal(t, map[string]any{"parse": []any{}}, body["allowed_mentions"])
			assert.False(t, strings.HasPrefix(body["content"].(string), "@here"), "no channel ping prefix")
			if strings.Contains(tt.name, "injected") {
				assert.Contains(t, body["content"], injected, "service text is shown verbatim")
			}
		})
	}
}

func TestDiscordUnauthorizedOnlyRefreshesUserTokens(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
	}))
	defer server.Close()
	h := NewDiscordHTTP("bot-token")
	h.SetBaseURL(server.URL)
	c := NewDiscordClient(h)
	_, err := c.fetchGuilds(context.Background())
	require.Error(t, err)
	assert.NotErrorIs(t, err, ErrDiscordUnauthorized)
	_, err = c.ListUserGuilds(context.Background(), "")
	assert.ErrorIs(t, err, ErrDiscordUnauthorized, "an empty user token must not switch to bot auth")
	_, err = h.RefreshToken(context.Background(), "refresh", "id", "secret")
	require.Error(t, err)
	assert.NotErrorIs(t, err, ErrDiscordUnauthorized)
}

func TestDiscordResponseBodyLimits(t *testing.T) {
	for _, tc := range []struct {
		name   string
		limit  int
		suffix string
	}{
		{"guilds", 5 << 20, "[]"},
		{"dm", 1 << 20, `{"id":"123"}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				_, _ = w.Write([]byte(strings.Repeat(" ", tc.limit) + tc.suffix))
			}))
			defer server.Close()
			h := NewDiscordHTTP("token")
			h.SetBaseURL(server.URL)
			var err error
			if tc.name == "guilds" {
				_, err = NewDiscordClient(h).fetchGuilds(context.Background())
			} else {
				_, err = NewDiscordAlerter(h).createDMChannel(context.Background(), "123")
			}
			require.Error(t, err, "valid JSON beyond the response limit must not be read")
		})
	}
}
