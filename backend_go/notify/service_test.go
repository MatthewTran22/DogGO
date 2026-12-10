package notify

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"unicode/utf8"
	"watchemgo/db/sqlc"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// fakeAdapter records every Deliver call; err is returned from each one.
type fakeAdapter struct {
	channel string
	calls   []fakeCall
	err     error
}

type fakeCall struct {
	kind string
	ac   AlertContext
}

func (f *fakeAdapter) Channel() string { return f.channel }

func (f *fakeAdapter) Deliver(_ context.Context, kind string, ac AlertContext) error {
	f.calls = append(f.calls, fakeCall{kind, ac})
	return f.err
}

// of returns the contexts delivered for kind, in order.
func (f *fakeAdapter) of(kind string) []AlertContext {
	out := []AlertContext{}
	for _, c := range f.calls {
		if c.kind == kind {
			out = append(out, c.ac)
		}
	}
	return out
}

// kinds lists the alert kinds delivered, in order.
func (f *fakeAdapter) kinds() []string {
	out := []string{}
	for _, c := range f.calls {
		out = append(out, c.kind)
	}
	return out
}

func newFakeEmail() *fakeAdapter { return &fakeAdapter{channel: ChannelEmail} }

var allKinds = []string{sqlc.AlertTypeDown, sqlc.AlertTypeRecovery, sqlc.AlertTypeCustom, sqlc.AlertTypeMonitoringGap}

// captureLog redirects the standard logger for the rest of the test.
func captureLog(t *testing.T) *bytes.Buffer {
	t.Helper()
	var buf bytes.Buffer
	prev := log.Writer()
	log.SetOutput(&buf)
	t.Cleanup(func() { log.SetOutput(prev) })
	return &buf
}

// Every channel sits behind Adapter, so fakes stand in for all three: Send
// visits them in Channels order whatever order they were registered in, hands
// each the restricted context, and reports successes in that order.
func TestSend_FakeAdaptersForEveryChannel(t *testing.T) {
	email, discord, slack := newFakeEmail(), &fakeAdapter{channel: ChannelDiscord}, &fakeAdapter{channel: ChannelSlack}
	svc := NewNotificationService(allOn, slack, nil, discord, email)
	ac := AlertContext{MonitorName: "m", NotifyEmail: true, NotifyDiscord: true, NotifySlack: true}
	for _, kind := range allKinds {
		sent, err := svc.Send(context.Background(), kind, ac, nil)
		require.NoError(t, err)
		assert.Equal(t, []string{"email", "discord", "slack"}, sent)
	}
	for _, f := range []*fakeAdapter{email, discord, slack} {
		assert.Equal(t, allKinds, f.kinds(), f.channel)
		assert.Equal(t, "m", f.calls[0].ac.MonitorName)
	}
}

func TestSend_PartialFailureReportsSucceededInOrder(t *testing.T) {
	email, discord, slack := newFakeEmail(), &fakeAdapter{channel: ChannelDiscord, err: errors.New("boom")}, &fakeAdapter{channel: ChannelSlack}
	svc := NewNotificationService(allOn, email, discord, slack)
	sent, err := svc.Send(context.Background(), sqlc.AlertTypeDown,
		AlertContext{NotifyEmail: true, NotifyDiscord: true, NotifySlack: true}, map[string]bool{"email": true})
	require.ErrorContains(t, err, "boom")
	assert.Equal(t, []string{"slack"}, sent)
	assert.Empty(t, email.calls, "completed channel is skipped")
	assert.Len(t, discord.calls, 1)
}

func TestNewNotificationService_RejectsBadWiring(t *testing.T) {
	assert.PanicsWithValue(t, `notify: adapter for unknown channel "sms"`, func() {
		NewNotificationService(allOn, &fakeAdapter{channel: "sms"})
	})
	assert.PanicsWithValue(t, `notify: two adapters for channel "email"`, func() {
		NewNotificationService(allOn, newFakeEmail(), newFakeEmail())
	})
}

// Mock mode is just the log adapters: each enabled channel logs one MOCK ALERT
// line (format grepped by the local demo verification) and reports success.
func TestMockLogAdaptersLogPerEnabledChannel(t *testing.T) {
	buf := captureLog(t)
	svc := NewNotificationService(allOn, LogAdapters()...)
	ac := AlertContext{MonitorName: "Demo", ServiceStatus: "degraded", ServiceMessage: "pool low", NotifyEmail: true, NotifySlack: true}

	sent, err := svc.Send(context.Background(), sqlc.AlertTypeCustom, ac, nil)

	require.NoError(t, err)
	assert.Equal(t, []string{"email", "slack"}, sent)
	assert.Contains(t, buf.String(), `MOCK ALERT channel=email type=custom monitor="Demo" status="degraded" message="pool low" (no external delivery)`)
	assert.Contains(t, buf.String(), `MOCK ALERT channel=slack type=custom monitor="Demo" status="degraded" message="pool low" (no external delivery)`)
	assert.NotContains(t, buf.String(), "channel=discord")
}

// Log adapters keep the normal retry tracking: completed channels are skipped
// and disabled channels stay disabled, for every alert kind.
func TestMockLogAdaptersRespectCompletedChannels(t *testing.T) {
	svc := NewNotificationService(allOn, LogAdapters()...)
	ac := AlertContext{MonitorName: "Demo", NotifyEmail: true, NotifyDiscord: true, NotifySlack: true}
	for _, kind := range allKinds {
		buf := captureLog(t)
		sent, err := svc.Send(context.Background(), kind, ac, map[string]bool{"email": true})
		require.NoError(t, err)
		assert.Equal(t, []string{"discord", "slack"}, sent)
		assert.NotContains(t, buf.String(), "MOCK ALERT channel=email")

		sent, err = svc.Send(context.Background(), kind, AlertContext{}, nil)
		require.NoError(t, err)
		assert.Empty(t, sent)
	}
}

// A log adapter never touches the network: an AlertContext with no address,
// Discord target or Slack token would fail every real adapter, yet succeeds.
func TestMockLogAdaptersSendNothingExternally(t *testing.T) {
	for _, a := range LogAdapters() {
		for _, kind := range allKinds {
			require.NoError(t, a.Deliver(context.Background(), kind, AlertContext{MonitorName: "m"}), a.Channel())
		}
	}
	assert.Equal(t, Channels, []string{LogAdapters()[0].Channel(), LogAdapters()[1].Channel(), LogAdapters()[2].Channel()})
}

// newFakeDiscordServer stands in for the Discord API: DM-channel creation
// returns a fixed channel ID and every other request is a message, counted in
// the returned counter. The server is closed when the test ends.
func newFakeDiscordServer(t *testing.T) (*httptest.Server, *atomic.Int32) {
	t.Helper()
	var messages atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/users/@me/channels" {
			_, _ = w.Write([]byte(`{"id": "111222333444"}`))
			return
		}
		messages.Add(1)
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(server.Close)
	return server, &messages
}

// newTestDiscordAlerter creates a DiscordAlerter pointed at a test server.
func newTestDiscordAlerter(serverURL string) *DiscordAlerter {
	a := NewDiscordAlerter(NewDiscordHTTP("test-token"))
	a.SetBaseURL(serverURL)
	return a
}

func TestNotificationService_DeliverDown(t *testing.T) {
	discordServer, _ := newFakeDiscordServer(t)

	tests := []struct {
		name           string
		ac             AlertContext
		smtpConfigured bool
		discordToken   bool
		expectEmail    bool
		expectDiscord  bool
	}{
		{
			name: "email only",
			ac: AlertContext{
				MonitorName: "prod-api",
				Email:       "u@example.com",
				NotifyEmail: true,
			},
			smtpConfigured: true,
			expectEmail:    true,
		},
		{
			name: "discord DM only",
			ac: AlertContext{
				MonitorName:   "prod-api",
				NotifyDiscord: true,
				DiscordUserID: "user-123",
			},
			discordToken:  true,
			expectDiscord: true,
		},
		{
			name: "discord channel only",
			ac: AlertContext{
				MonitorName:      "prod-api",
				NotifyDiscord:    true,
				DiscordChannelID: "555666777888",
			},
			discordToken:  true,
			expectDiscord: true,
		},
		{
			name: "both email and discord",
			ac: AlertContext{
				MonitorName:   "prod-api",
				Email:         "u@example.com",
				NotifyEmail:   true,
				NotifyDiscord: true,
				DiscordUserID: "user-123",
			},
			smtpConfigured: true,
			discordToken:   true,
			expectEmail:    true,
			expectDiscord:  true,
		},
		{
			name: "neither enabled",
			ac: AlertContext{
				MonitorName:   "prod-api",
				Email:         "u@example.com",
				NotifyEmail:   false,
				NotifyDiscord: false,
			},
			smtpConfigured: true,
			discordToken:   true,
		},
		{
			name: "email enabled but SMTP not configured",
			ac: AlertContext{
				MonitorName: "prod-api",
				Email:       "u@example.com",
				NotifyEmail: true,
			},
			smtpConfigured: false,
		},
		{
			name: "discord enabled but token not configured",
			ac: AlertContext{
				MonitorName:   "prod-api",
				NotifyDiscord: true,
				DiscordUserID: "user-123",
			},
			discordToken: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			smtp := newFakeEmail()

			var adapters []Adapter
			if tt.smtpConfigured {
				adapters = append(adapters, smtp)
			}
			if tt.discordToken {
				adapters = append(adapters, newTestDiscordAlerter(discordServer.URL))
			}
			svc := NewNotificationService(allOn, adapters...)

			sent, err := svc.Send(context.Background(), sqlc.AlertTypeDown, tt.ac, nil)

			// A channel that is disabled or unconfigured is skipped, not an error.
			require.NoError(t, err)
			want := []string{}
			if tt.expectEmail {
				want = append(want, "email")
			}
			if tt.expectDiscord {
				want = append(want, "discord")
			}
			assert.ElementsMatch(t, want, sent, "channels reported as sent")

			if tt.expectEmail {
				assert.Len(t, smtp.of(sqlc.AlertTypeDown), 1)
				assert.Equal(t, tt.ac.MonitorName, smtp.of(sqlc.AlertTypeDown)[0].MonitorName)
				assert.Equal(t, tt.ac.Email, smtp.of(sqlc.AlertTypeDown)[0].Email)
			} else {
				assert.Empty(t, smtp.of(sqlc.AlertTypeDown))
			}
		})
	}
}

func TestNotificationService_DeliverRecovery(t *testing.T) {
	discordServer, _ := newFakeDiscordServer(t)

	smtp := newFakeEmail()
	svc := NewNotificationService(allOn, smtp, newTestDiscordAlerter(discordServer.URL))

	_, err := svc.Send(context.Background(), sqlc.AlertTypeRecovery, AlertContext{
		MonitorName:   "prod-api",
		Email:         "u@example.com",
		NotifyEmail:   true,
		NotifyDiscord: true,
		DiscordUserID: "user-123",
	}, nil)

	assert.NoError(t, err)
	assert.Len(t, smtp.of(sqlc.AlertTypeRecovery), 1)
	assert.Equal(t, "prod-api", smtp.of(sqlc.AlertTypeRecovery)[0].MonitorName)
}

func TestNotificationService_DeliverRecovery_DiscordChannel(t *testing.T) {
	var messageBody map[string]any

	discordServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewDecoder(r.Body).Decode(&messageBody)
		w.WriteHeader(http.StatusOK)
	}))
	defer discordServer.Close()

	svc := NewNotificationService(allOn, newTestDiscordAlerter(discordServer.URL))

	_, err := svc.Send(context.Background(), sqlc.AlertTypeRecovery, AlertContext{
		MonitorName:      "prod-api",
		NotifyDiscord:    true,
		DiscordChannelID: "999888777666",
	}, nil)

	assert.NoError(t, err)
	assert.Contains(t, messageBody["content"], "prod-api is back online")
	assert.Contains(t, messageBody["content"], "@here", "channel messages should include @here")
}

// With no alerters configured, every alert type is a no-op: no panic, no
// error, nothing reported as sent, even with every channel enabled.
func TestNotificationService_NoAlertersConfigured(t *testing.T) {
	svc := NewNotificationService(allOn)
	ac := AlertContext{
		MonitorName: "prod-api", ServiceMessage: "boom",
		NotifyEmail: true, Email: "u@example.com",
		NotifyDiscord: true, DiscordUserID: "user-123",
		NotifySlack: true, SlackChannelID: "C01234ABCDE", SlackBotToken: "encrypted-token",
	}
	for _, kind := range []string{sqlc.AlertTypeDown, sqlc.AlertTypeRecovery, sqlc.AlertTypeCustom, sqlc.AlertTypeMonitoringGap} {
		sent, err := svc.Send(context.Background(), kind, ac, nil)
		assert.NoError(t, err, kind)
		assert.Empty(t, sent, kind)
	}
}

func TestNotificationService_SMTPError_DoesNotBlockDiscord(t *testing.T) {
	discordServer, discordMessages := newFakeDiscordServer(t)

	smtp := &fakeAdapter{channel: ChannelEmail, err: fmt.Errorf("SMTP failed")}
	svc := NewNotificationService(allOn, smtp, newTestDiscordAlerter(discordServer.URL))

	_, err := svc.Send(context.Background(), sqlc.AlertTypeDown, AlertContext{
		MonitorName:   "prod-api",
		Email:         "u@example.com",
		NotifyEmail:   true,
		NotifyDiscord: true,
		DiscordUserID: "user-123",
	}, nil)

	assert.Error(t, err, "should return error when SMTP fails")
	assert.Len(t, smtp.of(sqlc.AlertTypeDown), 1, "SMTP should have been attempted")
	assert.True(t, discordMessages.Load() > 0, "Discord should still be called even if SMTP fails")
}

func TestNotificationService_Slack(t *testing.T) {
	for _, tc := range []struct {
		kind     string
		wantText string
	}{
		{sqlc.AlertTypeDown, "prod-api is DOWN"},
		{sqlc.AlertTypeRecovery, "prod-api is back online"},
	} {
		t.Run(tc.kind, func(t *testing.T) {
			var gotBody map[string]string
			slackServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				_ = json.NewDecoder(r.Body).Decode(&gotBody)
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(`{"ok": true}`))
			}))
			defer slackServer.Close()
			svc := NewNotificationService(allOn, newTestSlackAlerter(slackServer.URL))

			_, err := svc.Send(context.Background(), tc.kind, AlertContext{
				MonitorName:    "prod-api",
				NotifySlack:    true,
				SlackChannelID: "C01234ABCDE",
				SlackBotToken:  encryptToken(t, "xoxb-test-token"),
			}, nil)

			assert.NoError(t, err)
			assert.Contains(t, gotBody["text"], tc.wantText)
			assert.Equal(t, "C01234ABCDE", gotBody["channel"])
		})
	}
}

func TestNotificationService_AllThreeChannels(t *testing.T) {
	discordServer, _ := newFakeDiscordServer(t)

	slackServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ok": true}`))
	}))
	defer slackServer.Close()

	smtp := newFakeEmail()
	slackAlerter := newTestSlackAlerter(slackServer.URL)

	svc := NewNotificationService(allOn, smtp, newTestDiscordAlerter(discordServer.URL), slackAlerter)

	token := encryptToken(t, "xoxb-test-token")

	_, err := svc.Send(context.Background(), sqlc.AlertTypeDown, AlertContext{
		MonitorName:    "prod-api",
		Email:          "u@example.com",
		NotifyEmail:    true,
		NotifyDiscord:  true,
		DiscordUserID:  "user-123",
		NotifySlack:    true,
		SlackChannelID: "C01234ABCDE",
		SlackBotToken:  token,
	}, nil)

	assert.NoError(t, err)
	assert.Len(t, smtp.of(sqlc.AlertTypeDown), 1, "SMTP should have been called")
}

func TestNotificationService_SlackError_DoesNotBlockOthers(t *testing.T) {
	// Slack returns error, but email should still work.
	slackServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ok": false, "error": "channel_not_found"}`))
	}))
	defer slackServer.Close()

	slackAlerter := newTestSlackAlerter(slackServer.URL)

	smtp := newFakeEmail()
	svc := NewNotificationService(allOn, smtp, slackAlerter)

	token := encryptToken(t, "xoxb-test-token")

	_, err := svc.Send(context.Background(), sqlc.AlertTypeDown, AlertContext{
		MonitorName:    "prod-api",
		Email:          "u@example.com",
		NotifyEmail:    true,
		NotifySlack:    true,
		SlackChannelID: "C01234ABCDE",
		SlackBotToken:  token,
	}, nil)

	assert.Error(t, err, "should return error when Slack fails")
	assert.Len(t, smtp.of(sqlc.AlertTypeDown), 1, "SMTP should still be called even if Slack fails")
}

// --- Custom (service-reported) alert tests ---

// TestServiceDetail renders the reported status/message, omitting whichever the
// service left empty so no stray "Message:" label appears for a field it never
// sent.
func TestServiceDetail(t *testing.T) {
	tests := []struct {
		name    string
		status  string
		message string
		sep     string
		want    string
	}{
		{
			name:    "both fields",
			status:  "error",
			message: "db pool exhausted",
			sep:     "\n\n",
			want:    "Reported status: error\n\nMessage: db pool exhausted",
		},
		{
			name:    "status only",
			status:  "warning",
			message: "",
			sep:     "\n\n",
			want:    "Reported status: warning",
		},
		{
			name:    "message only",
			status:  "",
			message: "disk almost full",
			sep:     "\n\n",
			want:    "Message: disk almost full",
		},
		{
			name:    "CRLF separator for email",
			status:  "error",
			message: "boom",
			sep:     "\r\n\r\n",
			want:    "Reported status: error\r\n\r\nMessage: boom",
		},
		{
			name: "both empty renders nothing",
			want: "",
		},
		{
			name:    "content is rendered verbatim, never interpreted",
			status:  "*not markdown*",
			message: "line1\nline2",
			sep:     "\n\n",
			want:    "Reported status: *not markdown*\n\nMessage: line1\nline2",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, serviceDetail(tt.status, tt.message, tt.sep))
		})
	}
}

func TestNotificationService_DeliverCustom_Email(t *testing.T) {
	smtp := newFakeEmail()
	svc := NewNotificationService(allOn, smtp)

	_, err := svc.Send(context.Background(), sqlc.AlertTypeCustom, AlertContext{
		MonitorName:    "prod-api",
		Email:          "u@example.com",
		NotifyEmail:    true,
		ServiceStatus:  "error",
		ServiceMessage: "db pool exhausted",
	}, nil)

	assert.NoError(t, err)
	require.Len(t, smtp.of(sqlc.AlertTypeCustom), 1)
	assert.Equal(t, "prod-api", smtp.of(sqlc.AlertTypeCustom)[0].MonitorName)
	assert.Equal(t, "u@example.com", smtp.of(sqlc.AlertTypeCustom)[0].Email)
	assert.Equal(t, "error", smtp.of(sqlc.AlertTypeCustom)[0].ServiceStatus)
	assert.Equal(t, "db pool exhausted", smtp.of(sqlc.AlertTypeCustom)[0].ServiceMessage)
	assert.Empty(t, smtp.of(sqlc.AlertTypeDown), "custom must not dispatch as a down alert")
	assert.Empty(t, smtp.of(sqlc.AlertTypeRecovery))
}

// TestNotificationService_DeliverCustom_OneFieldOnly covers the two partial
// cases the trigger condition permits.
func TestNotificationService_DeliverCustom_OneFieldOnly(t *testing.T) {
	tests := []struct {
		name    string
		status  string
		message string
	}{
		{"status only", "warning", ""},
		{"message only", "", "upstream slow"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			smtp := newFakeEmail()
			svc := NewNotificationService(allOn, smtp)

			_, err := svc.Send(context.Background(), sqlc.AlertTypeCustom, AlertContext{
				MonitorName:    "prod-api",
				Email:          "u@example.com",
				NotifyEmail:    true,
				ServiceStatus:  tt.status,
				ServiceMessage: tt.message,
			}, nil)

			assert.NoError(t, err)
			require.Len(t, smtp.of(sqlc.AlertTypeCustom), 1)
			assert.Equal(t, tt.status, smtp.of(sqlc.AlertTypeCustom)[0].ServiceStatus)
			assert.Equal(t, tt.message, smtp.of(sqlc.AlertTypeCustom)[0].ServiceMessage)
		})
	}
}

// TestNotificationService_DeliverCustom_DiscordChannel asserts the reported
// text actually reaches the outgoing Discord payload.
func TestNotificationService_DeliverCustom_DiscordChannel(t *testing.T) {
	var messageBody map[string]any
	discordServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewDecoder(r.Body).Decode(&messageBody)
		w.WriteHeader(http.StatusOK)
	}))
	defer discordServer.Close()

	svc := NewNotificationService(allOn, newTestDiscordAlerter(discordServer.URL))

	_, err := svc.Send(context.Background(), sqlc.AlertTypeCustom, AlertContext{
		MonitorName:      "prod-api",
		NotifyDiscord:    true,
		DiscordChannelID: "111222333444",
		ServiceStatus:    "error",
		ServiceMessage:   "db pool exhausted",
	}, nil)

	assert.NoError(t, err)
	content := messageBody["content"]
	assert.Contains(t, content, "prod-api")
	assert.Contains(t, content, "Reported status: error")
	assert.Contains(t, content, "Message: db pool exhausted")
	assert.NotContains(t, content, "@here", "service-reported text must not ping the channel")
	assert.NotContains(t, content, "is DOWN", "a reporting service is not down")
}

// TestNotificationService_DeliverCustom_DiscordTruncatesToLimit guards
// Discord's hard 2000-character cap: a max-length service message plus the
// surrounding template would otherwise be rejected outright.
func TestNotificationService_DeliverCustom_DiscordTruncatesToLimit(t *testing.T) {
	var messageBody map[string]any
	discordServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewDecoder(r.Body).Decode(&messageBody)
		w.WriteHeader(http.StatusOK)
	}))
	defer discordServer.Close()

	svc := NewNotificationService(allOn, newTestDiscordAlerter(discordServer.URL))

	_, err := svc.Send(context.Background(), sqlc.AlertTypeCustom, AlertContext{
		MonitorName:      "prod-api",
		NotifyDiscord:    true,
		DiscordChannelID: "111222333444",
		ServiceMessage:   strings.Repeat("x", 2000), // the ingest cap
	}, nil)

	assert.NoError(t, err)
	assert.LessOrEqual(t, len([]rune(messageBody["content"].(string))), 2000,
		"content must fit Discord's 2000-character limit")
}

func TestTruncateRunes(t *testing.T) {
	tests := []struct {
		name     string
		in       string
		maxRunes int
		wantLen  int
		wantCut  bool
	}{
		{"under limit", "abc", 10, 3, false},
		{"exactly at limit", "abcde", 5, 5, false},
		{"over limit", "abcdef", 5, 5, true},
		{"multi-byte counted as characters", strings.Repeat("😀", 10), 5, 5, true},
		{"empty string", "", 5, 0, false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := truncateRunes(tt.in, tt.maxRunes)
			assert.Equal(t, tt.wantLen, len([]rune(got)))
			assert.True(t, utf8.ValidString(got))
			if tt.wantCut {
				assert.True(t, strings.HasSuffix(got, "…"), "a cut message is marked incomplete")
			} else {
				assert.Equal(t, tt.in, got)
			}
		})
	}
}

// TestNotificationService_DeliverCustom_DisabledChannelSkipped confirms the
// per-monitor opt-in flags gate custom alerts exactly as they gate down alerts.
func TestNotificationService_DeliverCustom_DisabledChannelSkipped(t *testing.T) {
	smtp := newFakeEmail()
	svc := NewNotificationService(allOn, smtp)

	succeeded, err := svc.Send(context.Background(), sqlc.AlertTypeCustom, AlertContext{
		MonitorName:    "prod-api",
		Email:          "u@example.com",
		NotifyEmail:    false, // opted out
		ServiceMessage: "boom",
	}, nil)

	assert.NoError(t, err)
	assert.Empty(t, succeeded)
	assert.Empty(t, smtp.of(sqlc.AlertTypeCustom))
}

// TestNotificationService_DeliverCustom_SkipsCompletedChannel keeps retries
// from re-notifying a channel that already succeeded.
func TestNotificationService_DeliverCustom_SkipsCompletedChannel(t *testing.T) {
	smtp := newFakeEmail()
	svc := NewNotificationService(allOn, smtp)

	succeeded, err := svc.Send(context.Background(), sqlc.AlertTypeCustom, AlertContext{
		MonitorName:    "prod-api",
		Email:          "u@example.com",
		NotifyEmail:    true,
		ServiceMessage: "boom",
	}, map[string]bool{"email": true})

	assert.NoError(t, err)
	assert.Empty(t, succeeded)
	assert.Empty(t, smtp.of(sqlc.AlertTypeCustom), "already-sent channel must be skipped")
}

// TestNotificationService_DeliverCustom_ErrorPropagates ensures a failing
// channel surfaces an error so the alert is retried rather than silently lost.
func TestNotificationService_DeliverCustom_ErrorPropagates(t *testing.T) {
	smtp := &fakeAdapter{channel: ChannelEmail, err: fmt.Errorf("SMTP failed")}
	svc := NewNotificationService(allOn, smtp)

	succeeded, err := svc.Send(context.Background(), sqlc.AlertTypeCustom, AlertContext{
		MonitorName:    "prod-api",
		Email:          "u@example.com",
		NotifyEmail:    true,
		ServiceMessage: "boom",
	}, nil)

	assert.Error(t, err)
	assert.Empty(t, succeeded)
}

func TestNotificationService_Send_UnknownTypeSendsNothing(t *testing.T) {
	smtp := newFakeEmail()
	svc := NewNotificationService(allOn, smtp)

	sent, err := svc.Send(context.Background(), "bogus", AlertContext{MonitorName: "m", Email: "a@b.com", NotifyEmail: true}, nil)

	require.ErrorIs(t, err, ErrUnknownAlertType)
	assert.Empty(t, sent)
	assert.Empty(t, smtp.of(sqlc.AlertTypeDown))
	assert.Empty(t, smtp.calls)
	for _, kind := range allKinds {
		assert.NoError(t, checkKind(kind), kind)
	}
}
