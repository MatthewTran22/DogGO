package handlers

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"watchemgo/notify"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func newTestDiscordAPI(t *testing.T, guilds []notify.Guild, channelsByGuild map[string][]notify.Channel) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")

		if r.URL.Path == "/users/@me/guilds" {
			_ = json.NewEncoder(w).Encode(guilds)
			return
		}
		// Parse /guilds/{id}/channels
		var guildID string
		if n, _ := parseGuildChannelsPath(r.URL.Path); n != "" {
			guildID = n
		}
		if guildID != "" {
			channels, ok := channelsByGuild[guildID]
			if !ok {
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
	// Minimal parser for test paths.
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

func TestDiscordHandler_ListChannels_Success(t *testing.T) {
	guilds := []notify.Guild{
		{ID: "g1", Name: "My Server"},
	}
	channels := map[string][]notify.Channel{
		"g1": {
			{ID: "c1", Name: "general", Type: 0},
			{ID: "c2", Name: "voice", Type: 2},
		},
	}
	api := newTestDiscordAPI(t, guilds, channels)
	defer api.Close()

	client := notify.NewDiscordClient(notify.NewDiscordHTTP("test-token"))
	client.SetBaseURL(api.URL)

	h := &DiscordHandler{Client: client}

	req := httptest.NewRequest(http.MethodGet, "/api/discord/channels", nil)
	w := httptest.NewRecorder()
	h.ListChannels(w, req)

	assert.Equal(t, http.StatusOK, w.Code)

	var result []notify.GuildChannels
	err := json.Unmarshal(w.Body.Bytes(), &result)
	require.NoError(t, err)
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

func TestDiscordHandler_ListChannels_EmptyGuilds(t *testing.T) {
	api := newTestDiscordAPI(t, []notify.Guild{}, nil)
	defer api.Close()

	client := notify.NewDiscordClient(notify.NewDiscordHTTP("test-token"))
	client.SetBaseURL(api.URL)

	h := &DiscordHandler{Client: client}

	req := httptest.NewRequest(http.MethodGet, "/api/discord/channels", nil)
	w := httptest.NewRecorder()
	h.ListChannels(w, req)

	assert.Equal(t, http.StatusOK, w.Code)

	var result []notify.GuildChannels
	err := json.Unmarshal(w.Body.Bytes(), &result)
	require.NoError(t, err)
	assert.Empty(t, result)
}

func TestDiscordHandler_ListChannels_APIError(t *testing.T) {
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = w.Write([]byte(`{"message": "rate limited"}`))
	}))
	defer api.Close()

	client := notify.NewDiscordClient(notify.NewDiscordHTTP("test-token"))
	client.SetBaseURL(api.URL)

	h := &DiscordHandler{Client: client}

	req := httptest.NewRequest(http.MethodGet, "/api/discord/channels", nil)
	w := httptest.NewRecorder()
	h.ListChannels(w, req)

	assert.Equal(t, http.StatusInternalServerError, w.Code)
}

func TestDiscordHandler_ListChannels_CacheHit(t *testing.T) {
	callCount := 0
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/users/@me/guilds" {
			callCount++
			_ = json.NewEncoder(w).Encode([]notify.Guild{{ID: "g1", Name: "Server"}})
			return
		}
		_ = json.NewEncoder(w).Encode([]notify.Channel{})
	}))
	defer api.Close()

	client := notify.NewDiscordClient(notify.NewDiscordHTTP("test-token"))
	client.SetBaseURL(api.URL)

	h := &DiscordHandler{Client: client}

	// First request — cold cache.
	req := httptest.NewRequest(http.MethodGet, "/api/discord/channels", nil)
	w := httptest.NewRecorder()
	h.ListChannels(w, req)
	assert.Equal(t, http.StatusOK, w.Code)
	assert.Equal(t, 1, callCount)

	// Second request — should hit cache.
	req2 := httptest.NewRequest(http.MethodGet, "/api/discord/channels", nil)
	w2 := httptest.NewRecorder()
	h.ListChannels(w2, req2)
	assert.Equal(t, http.StatusOK, w2.Code)
	assert.Equal(t, 1, callCount, "second call should use cache")
}

func TestDiscordHandler_ListChannels_MultipleGuilds(t *testing.T) {
	guilds := []notify.Guild{
		{ID: "g1", Name: "Server A"},
		{ID: "g2", Name: "Server B"},
	}
	channels := map[string][]notify.Channel{
		"g1": {{ID: "c1", Name: "general", Type: 0}},
		"g2": {{ID: "c2", Name: "alerts", Type: 0}, {ID: "c3", Name: "news", Type: 5}},
	}
	api := newTestDiscordAPI(t, guilds, channels)
	defer api.Close()

	client := notify.NewDiscordClient(notify.NewDiscordHTTP("test-token"))
	client.SetBaseURL(api.URL)

	h := &DiscordHandler{Client: client}

	req := httptest.NewRequest(http.MethodGet, "/api/discord/channels", nil)
	w := httptest.NewRecorder()
	h.ListChannels(w, req)

	assert.Equal(t, http.StatusOK, w.Code)

	var result []notify.GuildChannels
	err := json.Unmarshal(w.Body.Bytes(), &result)
	require.NoError(t, err)
	require.Len(t, result, 2)

	// Find each guild (order may vary due to parallel fetch).
	guildMap := make(map[string]notify.GuildChannels)
	for _, gc := range result {
		guildMap[gc.Guild.ID] = gc
	}
	assert.Len(t, guildMap["g1"].Channels, 1)
	assert.Len(t, guildMap["g2"].Channels, 2)
}
