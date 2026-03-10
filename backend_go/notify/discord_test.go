package notify

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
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
	var messageBody map[string]string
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
			_, _ = w.Write([]byte(`{"id": "dm-channel-123"}`))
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
	assert.Equal(t, "/channels/dm-channel-123/messages", messagePath)
	assert.Contains(t, messageBody["content"], "prod-api is DOWN")
	assert.NotContains(t, messageBody["content"], "@here", "DM messages should not contain @here")
}

func TestDiscordAlerter_SendDownAlert_Channel(t *testing.T) {
	var messagePath string
	var messageBody map[string]string

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		messagePath = r.URL.Path
		err := json.NewDecoder(r.Body).Decode(&messageBody)
		require.NoError(t, err)
		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()

	a := NewDiscordAlerter(NewDiscordHTTP("test-token"))
	a.SetBaseURL(server.URL)

	err := a.SendDownAlert(context.Background(), "prod-api", "", "channel-456")
	require.NoError(t, err)

	assert.Equal(t, "/channels/channel-456/messages", messagePath)
	assert.Contains(t, messageBody["content"], "prod-api is DOWN")
	assert.Contains(t, messageBody["content"], "@here", "channel messages should contain @here")
}

func TestDiscordAlerter_SendRecoveryAlert_DM(t *testing.T) {
	var messageBody map[string]string

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/users/@me/channels" {
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"id": "dm-channel-123"}`))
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

	err := a.SendDownAlert(context.Background(), "prod-api", "", "channel-456")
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

	err := a.SendDownAlert(context.Background(), "prod-api", "user-123", "channel-456")
	require.NoError(t, err)

	assert.False(t, dmCreateCalled, "DM channel creation should be skipped when channelID is provided")
	assert.Equal(t, "/channels/channel-456/messages", messagePath)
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
		{ID: "g1", Name: "Server One"},
		{ID: "g2", Name: "Server Two"},
	}
	channels := map[string][]Channel{
		"g1": {
			{ID: "c1", Name: "general", Type: 0, Position: 0},
			{ID: "c2", Name: "voice", Type: 2, Position: 1},   // voice — should be filtered
			{ID: "c3", Name: "announcements", Type: 5, Position: 2},
		},
		"g2": {
			{ID: "c4", Name: "alerts", Type: 0, Position: 0},
		},
	}

	server := newTestDiscordServer(t, guilds, channels)
	defer server.Close()
	c := withTestDiscordClient(t, server)

	result, err := c.ListGuildChannels(context.Background())
	require.NoError(t, err)
	require.Len(t, result, 2)

	// g1 should have 2 text channels (general + announcements), voice filtered out.
	assert.Equal(t, "g1", result[0].Guild.ID)
	assert.Len(t, result[0].Channels, 2)
	assert.Equal(t, "general", result[0].Channels[0].Name)
	assert.Equal(t, "announcements", result[0].Channels[1].Name)

	// g2 should have 1 text channel.
	assert.Equal(t, "g2", result[1].Guild.ID)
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
			_ = json.NewEncoder(w).Encode([]Guild{{ID: "g1", Name: "Server"}})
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
			_ = json.NewEncoder(w).Encode([]Guild{{ID: "g1", Name: "Server"}})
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
			_ = json.NewEncoder(w).Encode([]Guild{{ID: "g1", Name: "Server"}})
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
