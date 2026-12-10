package notify

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"watchemgo/encrypt"

	"watchemgo/db/sqlc"
)

// encryptToken encrypts a plaintext token for use in tests.
func encryptToken(t *testing.T, plaintext string) string {
	t.Helper()
	enc, err := encrypt.Encrypt([]byte(plaintext))
	require.NoError(t, err)
	return enc
}

// newTestSlackAlerter creates a SlackAlerter pointed at a test server.
func newTestSlackAlerter(serverURL string) *SlackAlerter {
	a := NewSlackAlerter(NewSlackHTTP())
	a.SetBaseURL(serverURL)
	return a
}

// newTestSlackClient creates a SlackClient pointed at a test server.
func newTestSlackClient(serverURL string) *SlackClient {
	c := NewSlackClient(NewSlackHTTP())
	c.SetBaseURL(serverURL)
	return c
}

func TestSlackAlerter_DeliverDown_Success(t *testing.T) {
	var gotAuth string
	var gotBody map[string]string

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		_ = json.NewDecoder(r.Body).Decode(&gotBody)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ok": true}`))
	}))
	defer srv.Close()

	alerter := newTestSlackAlerter(srv.URL)
	token := encryptToken(t, "xoxb-test-token")

	err := alerter.Deliver(context.Background(), sqlc.AlertTypeDown, AlertContext{MonitorName: "prod-api", SlackChannelID: "C01234ABCDE", SlackBotToken: token})
	require.NoError(t, err)

	assert.Equal(t, "Bearer xoxb-test-token", gotAuth)
	assert.Equal(t, "C01234ABCDE", gotBody["channel"])
	assert.Contains(t, gotBody["text"], "prod-api is DOWN")
}

func TestSlackAlerter_DeliverRecovery_Success(t *testing.T) {
	var gotBody map[string]string

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewDecoder(r.Body).Decode(&gotBody)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ok": true}`))
	}))
	defer srv.Close()

	alerter := newTestSlackAlerter(srv.URL)
	token := encryptToken(t, "xoxb-test-token")

	err := alerter.Deliver(context.Background(), sqlc.AlertTypeRecovery, AlertContext{MonitorName: "prod-api", SlackChannelID: "C01234ABCDE", SlackBotToken: token})
	require.NoError(t, err)

	assert.Contains(t, gotBody["text"], "prod-api is back online")
}

func TestSlackAlerter_EmptyChannel(t *testing.T) {
	alerter := newTestSlackAlerter("http://unused")
	token := encryptToken(t, "xoxb-test-token")

	err := alerter.Deliver(context.Background(), sqlc.AlertTypeDown, AlertContext{MonitorName: "prod-api", SlackBotToken: token})
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "invalid channel ID")
}

func TestSlackAlerter_EmptyToken(t *testing.T) {
	alerter := newTestSlackAlerter("http://unused")

	err := alerter.Deliver(context.Background(), sqlc.AlertTypeDown, AlertContext{MonitorName: "prod-api", SlackChannelID: "C01234ABCDE"})
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "no bot token")
}

func TestSlackAlerter_APIError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ok": false, "error": "channel_not_found"}`))
	}))
	defer srv.Close()

	alerter := newTestSlackAlerter(srv.URL)
	token := encryptToken(t, "xoxb-test-token")

	err := alerter.Deliver(context.Background(), sqlc.AlertTypeDown, AlertContext{MonitorName: "prod-api", SlackChannelID: "C01234ABCDE", SlackBotToken: token})
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "channel_not_found")
}

func TestSlackAlerter_ContextCancelled(t *testing.T) {
	alerter := newTestSlackAlerter("http://unused")
	token := encryptToken(t, "xoxb-test-token")

	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	err := alerter.Deliver(ctx, sqlc.AlertTypeDown, AlertContext{MonitorName: "prod-api", SlackChannelID: "C01234ABCDE", SlackBotToken: token})
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "context cancelled")
}

func TestSlackAlerter_DecryptError(t *testing.T) {
	alerter := newTestSlackAlerter("http://unused")

	err := alerter.Deliver(context.Background(), sqlc.AlertTypeDown, AlertContext{MonitorName: "prod-api", SlackChannelID: "C01234ABCDE", SlackBotToken: "not-valid-encrypted-data"})
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "decrypt")
}

func TestSlackClient_ListChannels_Success(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "Bearer xoxb-test-token", r.Header.Get("Authorization"))
		assert.Contains(t, r.URL.String(), "conversations.list")
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{
			"ok": true,
			"channels": [
				{"id": "C001", "name": "general"},
				{"id": "C002", "name": "alerts"}
			]
		}`))
	}))
	defer srv.Close()

	client := newTestSlackClient(srv.URL)
	channels, err := client.ListChannels(context.Background(), "xoxb-test-token")
	require.NoError(t, err)

	assert.Len(t, channels, 2)
	assert.Equal(t, "C001", channels[0].ID)
	assert.Equal(t, "general", channels[0].Name)
	assert.Equal(t, "C002", channels[1].ID)
	assert.Equal(t, "alerts", channels[1].Name)
}

func TestSlackClient_ListChannels_APIError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ok": false, "error": "invalid_auth"}`))
	}))
	defer srv.Close()

	client := newTestSlackClient(srv.URL)
	_, err := client.ListChannels(context.Background(), "xoxb-bad-token")
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "invalid_auth")
}

func TestSlackClient_ListChannels_Pagination(t *testing.T) {
	callCount := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		callCount++
		w.Header().Set("Content-Type", "application/json")

		cursor := r.URL.Query().Get("cursor")
		if cursor == "" {
			// First page — return cursor for next page.
			_, _ = w.Write([]byte(`{
				"ok": true,
				"channels": [{"id": "C001", "name": "general"}],
				"response_metadata": {"next_cursor": "page2"}
			}`))
		} else {
			assert.Equal(t, "page2", cursor)
			// Second page — no cursor (end of results).
			_, _ = w.Write([]byte(`{
				"ok": true,
				"channels": [{"id": "C002", "name": "alerts"}],
				"response_metadata": {"next_cursor": ""}
			}`))
		}
	}))
	defer srv.Close()

	client := newTestSlackClient(srv.URL)
	channels, err := client.ListChannels(context.Background(), "xoxb-test-token")
	require.NoError(t, err)

	assert.Equal(t, 2, callCount, "should have made 2 API calls")
	assert.Len(t, channels, 2)
	assert.Equal(t, "C001", channels[0].ID)
	assert.Equal(t, "C002", channels[1].ID)
}

func TestSlackClient_GetTeamName_Success(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "Bearer xoxb-test-token", r.Header.Get("Authorization"))
		assert.Contains(t, r.URL.String(), "auth.test")
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ok": true, "team_id": "T12345", "team": "My Workspace"}`))
	}))
	defer srv.Close()

	client := newTestSlackClient(srv.URL)
	name, err := client.GetTeamName(context.Background(), "xoxb-test-token")
	require.NoError(t, err)
	assert.Equal(t, "My Workspace", name)
}

func TestSlackClient_GetTeamName_APIError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ok": false, "error": "invalid_auth"}`))
	}))
	defer srv.Close()

	client := newTestSlackClient(srv.URL)
	_, err := client.GetTeamName(context.Background(), "xoxb-bad-token")
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "invalid_auth")
}

func TestValidSlackChannelID(t *testing.T) {
	tests := []struct {
		name  string
		id    string
		valid bool
	}{
		{"valid short", "C01234ABC", true},
		{"valid long", "C01234ABCDE5678", true},
		{"too short", "C0123456", false},
		{"too long", "C01234ABCDE56789", false},
		{"lowercase", "c01234abcde", false},
		{"with dash", "C01234-ABCDE", false},
		{"empty", "", false},
		{"path traversal", "../users/@me", false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.valid, ValidSlackChannelID(tt.id))
		})
	}
}

func TestSlackEscaper(t *testing.T) {
	tests := []struct {
		name string
		in   string
		want string
	}{
		{"channel mention", "<!channel>", "&lt;!channel&gt;"},
		{"here mention", "<!here>", "&lt;!here&gt;"},
		{"everyone mention", "<!everyone>", "&lt;!everyone&gt;"},
		{"user group", "<!subteam^S123|oncall>", "&lt;!subteam^S123|oncall&gt;"},
		{"user mention", "<@U12345678>", "&lt;@U12345678&gt;"},
		{"disguised link", "<https://evil.com|docs.doggo.ink>", "&lt;https://evil.com|docs.doggo.ink&gt;"},
		{"ampersand escaped first, no double escape", "a & b < c", "a &amp; b &lt; c"},
		{"already-escaped entity is escaped again", "&lt;", "&amp;lt;"},
		{"plain text untouched", "cron job low on cpu", "cron job low on cpu"},
		{"empty", "", ""},
		{"multibyte untouched", "日本語 🚨", "日本語 🚨"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, slackEscaper.Replace(tt.in))
		})
	}
}

// captureSlackText runs fn against a fake Slack API and returns the posted text.
func captureSlackText(t *testing.T, fn func(a *SlackAlerter, token string) error) string {
	t.Helper()
	var body map[string]string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewDecoder(r.Body).Decode(&body)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ok": true}`))
	}))
	defer srv.Close()

	require.NoError(t, fn(newTestSlackAlerter(srv.URL), encryptToken(t, "xoxb-test-token")))
	return body["text"]
}

func TestSlackAlerter_SenderMarkupEscaped(t *testing.T) {
	const injected = "<!channel> <!here> <@U12345678> <https://evil.com|click>"
	ctx := context.Background()

	tests := []struct {
		name string
		send func(a *SlackAlerter, token string) error
	}{
		{"custom status", func(a *SlackAlerter, token string) error {
			return a.Deliver(ctx, sqlc.AlertTypeCustom, AlertContext{MonitorName: "prod-api", SlackChannelID: "C01234ABCDE", SlackBotToken: token, ServiceStatus: injected})
		}},
		{"custom message", func(a *SlackAlerter, token string) error {
			return a.Deliver(ctx, sqlc.AlertTypeCustom, AlertContext{MonitorName: "prod-api", SlackChannelID: "C01234ABCDE", SlackBotToken: token, ServiceMessage: injected})
		}},
		{"custom monitor name", func(a *SlackAlerter, token string) error {
			return a.Deliver(ctx, sqlc.AlertTypeCustom, AlertContext{MonitorName: injected, SlackChannelID: "C01234ABCDE", SlackBotToken: token, ServiceStatus: "degraded", ServiceMessage: "pool low"})
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			text := captureSlackText(t, tt.send)
			assert.NotContains(t, text, "<!channel>", "service-reported text must not ping the channel")
			assert.NotContains(t, text, "<!here>")
			assert.NotContains(t, text, "<@U12345678>")
			assert.NotContains(t, text, "<https://evil.com")
			assert.Contains(t, text, "&lt;!here&gt;", "sender text stays visible")
		})
	}
}

func TestSlackAlerter_DownAlertKeepsOwnChannelPing(t *testing.T) {
	text := captureSlackText(t, func(a *SlackAlerter, token string) error {
		return a.Deliver(context.Background(), sqlc.AlertTypeDown, AlertContext{MonitorName: "prod-api", SlackChannelID: "C01234ABCDE", SlackBotToken: token})
	})
	assert.True(t, strings.HasPrefix(text, "<!channel>"))
}

func TestSlackAlerter_RecoveryAlertHasNoPing(t *testing.T) {
	text := captureSlackText(t, func(a *SlackAlerter, token string) error {
		return a.Deliver(context.Background(), sqlc.AlertTypeRecovery, AlertContext{MonitorName: "prod-api", SlackChannelID: "C01234ABCDE", SlackBotToken: token})
	})
	assert.NotContains(t, text, "<!channel>")
}
