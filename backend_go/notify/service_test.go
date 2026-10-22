package notify

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestMockDispatchUsesNormalChannelRetryTracking(t *testing.T) {
	t.Setenv("MOCK_MODE", "true")
	svc := NewNotificationService(nil, nil, nil)
	assert.Empty(t, svc.alerters, "mock mode must not create wrappers for missing senders")
	ac := AlertContext{MonitorName: "Demo", NotifyEmail: true, NotifyDiscord: true, NotifySlack: true}
	for _, send := range []func(context.Context, AlertContext, map[string]bool) ([]string, error){
		svc.SendDownAlert, svc.SendRecoveryAlert, svc.SendCustomAlert, svc.SendMonitoringGapAlert,
	} {
		sent, err := send(context.Background(), ac, map[string]bool{"email": true})
		require.NoError(t, err)
		assert.Equal(t, []string{"discord", "slack"}, sent)
		// Disabled channels must remain disabled even with no real senders.
		sent, err = send(context.Background(), AlertContext{}, nil)
		require.NoError(t, err)
		assert.Empty(t, sent)
	}
}

func TestMockDispatchSkipsConfiguredSenders(t *testing.T) {
	t.Setenv("MOCK_MODE", "true")
	smtp := &mockSMTPAlerter{}
	configured := NewNotificationService(smtp, nil, nil)
	sent, err := configured.SendDownAlert(context.Background(), AlertContext{NotifyEmail: true}, nil)
	require.NoError(t, err)
	assert.Equal(t, []string{"email"}, sent)
	assert.Empty(t, smtp.downCalls, "mock dispatch must also skip configured senders")
}

// mockSMTPAlerter tracks calls for testing.
type mockSMTPAlerter struct {
	downCalls     []alertCall
	recoveryCalls []alertCall
	customCalls   []alertCall
	downErr       error
	recoveryErr   error
	customErr     error
}

type alertCall struct {
	MonitorName string
	Email       string
	// Status and Message are populated only for custom alerts.
	Status  string
	Message string
}

func (m *mockSMTPAlerter) SendDownAlert(_ context.Context, monitorName, toEmail string) error {
	m.downCalls = append(m.downCalls, alertCall{MonitorName: monitorName, Email: toEmail})
	return m.downErr
}

func (m *mockSMTPAlerter) SendRecoveryAlert(_ context.Context, monitorName, toEmail string) error {
	m.recoveryCalls = append(m.recoveryCalls, alertCall{MonitorName: monitorName, Email: toEmail})
	return m.recoveryErr
}

func (m *mockSMTPAlerter) SendCustomAlert(_ context.Context, monitorName, toEmail, status, message string) error {
	m.customCalls = append(m.customCalls, alertCall{
		MonitorName: monitorName,
		Email:       toEmail,
		Status:      status,
		Message:     message,
	})
	return m.customErr
}

// mockNotificationInfo implements NotificationInfoLike for testing NewAlertContext.
type mockNotificationInfo struct {
	monitorName      string
	email            string
	notifyEmail      bool
	notifyDiscord    bool
	discordChannelID string
	discordUserID    string
	notifySlack      bool
	slackChannelID   string
	slackBotToken    string
}

func (m mockNotificationInfo) GetMonitorName() string      { return m.monitorName }
func (m mockNotificationInfo) GetEmail() string            { return m.email }
func (m mockNotificationInfo) GetNotifyEmail() bool        { return m.notifyEmail }
func (m mockNotificationInfo) GetNotifyDiscord() bool      { return m.notifyDiscord }
func (m mockNotificationInfo) GetDiscordChannelID() string { return m.discordChannelID }
func (m mockNotificationInfo) GetDiscordUserID() string    { return m.discordUserID }
func (m mockNotificationInfo) GetNotifySlack() bool        { return m.notifySlack }
func (m mockNotificationInfo) GetSlackChannelID() string   { return m.slackChannelID }
func (m mockNotificationInfo) GetSlackBotToken() string    { return m.slackBotToken }

func TestNewAlertContext(t *testing.T) {
	t.Run("all fields populated", func(t *testing.T) {
		info := mockNotificationInfo{
			monitorName:      "prod-api",
			email:            "user@example.com",
			notifyEmail:      true,
			notifyDiscord:    true,
			discordChannelID: "123456789012345678",
			discordUserID:    "987654321098765432",
		}
		ac := NewAlertContext(info)

		assert.Equal(t, "prod-api", ac.MonitorName)
		assert.Equal(t, "user@example.com", ac.Email)
		assert.True(t, ac.NotifyEmail)
		assert.True(t, ac.NotifyDiscord)
		assert.Equal(t, "123456789012345678", ac.DiscordChannelID)
		assert.Equal(t, "987654321098765432", ac.DiscordUserID)
	})

	t.Run("NULL discord fields map to empty strings", func(t *testing.T) {
		info := mockNotificationInfo{
			monitorName: "my-monitor",
			email:       "user@example.com",
			notifyEmail: true,
			// discordChannelID and discordUserID are zero-value (empty string),
			// simulating NULL pgtype.Text with Valid=false.
		}
		ac := NewAlertContext(info)

		assert.Equal(t, "", ac.DiscordUserID)
		assert.Equal(t, "", ac.DiscordChannelID)
		assert.False(t, ac.NotifyDiscord)
	})
}

// newTestDiscordAlerter creates a DiscordAlerter pointed at a test server.
func newTestDiscordAlerter(serverURL string) *DiscordAlerter {
	a := NewDiscordAlerter(NewDiscordHTTP("test-token"))
	a.SetBaseURL(serverURL)
	return a
}

func TestNotificationService_SendDownAlert(t *testing.T) {
	discordServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/users/@me/channels" {
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"id": "111222333444"}`))
			return
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer discordServer.Close()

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
			smtp := &mockSMTPAlerter{}

			var smtpArg Alerter
			if tt.smtpConfigured {
				smtpArg = smtp
			}
			var discordArg *DiscordAlerter
			if tt.discordToken {
				discordArg = newTestDiscordAlerter(discordServer.URL)
			}
			svc := NewNotificationService(smtpArg, discordArg, nil)

			_, err := svc.SendDownAlert(context.Background(), tt.ac, nil)

			// When channels are enabled and configured, expect no error.
			// When SMTP errors or channels aren't configured/enabled, behaviour varies per case.
			if tt.expectEmail || tt.expectDiscord {
				assert.NoError(t, err)
			}

			if tt.expectEmail {
				assert.Len(t, smtp.downCalls, 1)
				assert.Equal(t, tt.ac.MonitorName, smtp.downCalls[0].MonitorName)
				assert.Equal(t, tt.ac.Email, smtp.downCalls[0].Email)
			} else {
				assert.Empty(t, smtp.downCalls)
			}
		})
	}
}

func TestNotificationService_SendRecoveryAlert(t *testing.T) {
	discordServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/users/@me/channels" {
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"id": "111222333444"}`))
			return
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer discordServer.Close()

	smtp := &mockSMTPAlerter{}
	svc := NewNotificationService(smtp, newTestDiscordAlerter(discordServer.URL), nil)

	_, err := svc.SendRecoveryAlert(context.Background(), AlertContext{
		MonitorName:   "prod-api",
		Email:         "u@example.com",
		NotifyEmail:   true,
		NotifyDiscord: true,
		DiscordUserID: "user-123",
	}, nil)

	assert.NoError(t, err)
	assert.Len(t, smtp.recoveryCalls, 1)
	assert.Equal(t, "prod-api", smtp.recoveryCalls[0].MonitorName)
}

func TestNotificationService_SendRecoveryAlert_DiscordChannel(t *testing.T) {
	var messageBody map[string]any

	discordServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewDecoder(r.Body).Decode(&messageBody)
		w.WriteHeader(http.StatusOK)
	}))
	defer discordServer.Close()

	svc := NewNotificationService(nil, newTestDiscordAlerter(discordServer.URL), nil)

	_, err := svc.SendRecoveryAlert(context.Background(), AlertContext{
		MonitorName:      "prod-api",
		NotifyDiscord:    true,
		DiscordChannelID: "999888777666",
	}, nil)

	assert.NoError(t, err)
	assert.Contains(t, messageBody["content"], "prod-api is back online")
	assert.Contains(t, messageBody["content"], "@here", "channel messages should include @here")
}

func TestNotificationService_NilService_NoPanic(t *testing.T) {
	svc := NewNotificationService(nil, nil, nil)

	// Should not panic with no alerters configured.
	_, err := svc.SendDownAlert(context.Background(), AlertContext{
		MonitorName: "prod-api",
		NotifyEmail: true,
	}, nil)
	assert.NoError(t, err)
	_, err = svc.SendRecoveryAlert(context.Background(), AlertContext{
		MonitorName:   "prod-api",
		NotifyDiscord: true,
	}, nil)
	assert.NoError(t, err)
}

func TestNotificationService_SMTPError_DoesNotBlockDiscord(t *testing.T) {
	discordCalled := false

	discordServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/users/@me/channels" {
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"id": "111222333444"}`))
			return
		}
		discordCalled = true
		w.WriteHeader(http.StatusOK)
	}))
	defer discordServer.Close()

	smtp := &mockSMTPAlerter{downErr: fmt.Errorf("SMTP failed")}
	svc := NewNotificationService(smtp, newTestDiscordAlerter(discordServer.URL), nil)

	_, err := svc.SendDownAlert(context.Background(), AlertContext{
		MonitorName:   "prod-api",
		Email:         "u@example.com",
		NotifyEmail:   true,
		NotifyDiscord: true,
		DiscordUserID: "user-123",
	}, nil)

	assert.Error(t, err, "should return error when SMTP fails")
	assert.Len(t, smtp.downCalls, 1, "SMTP should have been attempted")
	assert.True(t, discordCalled, "Discord should still be called even if SMTP fails")
}

func TestNotificationService_SlackOnly(t *testing.T) {
	var gotBody map[string]string

	slackServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewDecoder(r.Body).Decode(&gotBody)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ok": true}`))
	}))
	defer slackServer.Close()

	slackAlerter := NewSlackAlerter(NewSlackHTTP())
	slackAlerter.SetBaseURL(slackServer.URL)

	svc := NewNotificationService(nil, nil, slackAlerter)

	token := encryptToken(t, "xoxb-test-token")

	_, err := svc.SendDownAlert(context.Background(), AlertContext{
		MonitorName:    "prod-api",
		NotifySlack:    true,
		SlackChannelID: "C01234ABCDE",
		SlackBotToken:  token,
	}, nil)

	assert.NoError(t, err)
	assert.Contains(t, gotBody["text"], "prod-api is DOWN")
	assert.Equal(t, "C01234ABCDE", gotBody["channel"])
}

func TestNotificationService_SlackRecovery(t *testing.T) {
	var gotBody map[string]string

	slackServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewDecoder(r.Body).Decode(&gotBody)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ok": true}`))
	}))
	defer slackServer.Close()

	slackAlerter := NewSlackAlerter(NewSlackHTTP())
	slackAlerter.SetBaseURL(slackServer.URL)

	svc := NewNotificationService(nil, nil, slackAlerter)

	token := encryptToken(t, "xoxb-test-token")

	_, err := svc.SendRecoveryAlert(context.Background(), AlertContext{
		MonitorName:    "prod-api",
		NotifySlack:    true,
		SlackChannelID: "C01234ABCDE",
		SlackBotToken:  token,
	}, nil)

	assert.NoError(t, err)
	assert.Contains(t, gotBody["text"], "prod-api is back online")
	assert.Equal(t, "C01234ABCDE", gotBody["channel"])
}

func TestNotificationService_AllThreeChannels(t *testing.T) {
	discordServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/users/@me/channels" {
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"id": "111222333444"}`))
			return
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer discordServer.Close()

	slackServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ok": true}`))
	}))
	defer slackServer.Close()

	smtp := &mockSMTPAlerter{}
	slackAlerter := NewSlackAlerter(NewSlackHTTP())
	slackAlerter.SetBaseURL(slackServer.URL)

	svc := NewNotificationService(smtp, newTestDiscordAlerter(discordServer.URL), slackAlerter)

	token := encryptToken(t, "xoxb-test-token")

	_, err := svc.SendDownAlert(context.Background(), AlertContext{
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
	assert.Len(t, smtp.downCalls, 1, "SMTP should have been called")
}

func TestNotificationService_SlackNilSafety(t *testing.T) {
	svc := NewNotificationService(nil, nil, nil)

	// Should not panic with no Slack alerter (no alerters configured = no errors).
	_, err := svc.SendDownAlert(context.Background(), AlertContext{
		MonitorName:    "prod-api",
		NotifySlack:    true,
		SlackChannelID: "C01234ABCDE",
		SlackBotToken:  "encrypted-token",
	}, nil)
	assert.NoError(t, err)
	_, err = svc.SendRecoveryAlert(context.Background(), AlertContext{
		MonitorName:    "prod-api",
		NotifySlack:    true,
		SlackChannelID: "C01234ABCDE",
		SlackBotToken:  "encrypted-token",
	}, nil)
	assert.NoError(t, err)
}

func TestNotificationService_SlackError_DoesNotBlockOthers(t *testing.T) {
	// Slack returns error, but email should still work.
	slackServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ok": false, "error": "channel_not_found"}`))
	}))
	defer slackServer.Close()

	slackAlerter := NewSlackAlerter(NewSlackHTTP())
	slackAlerter.SetBaseURL(slackServer.URL)

	smtp := &mockSMTPAlerter{}
	svc := NewNotificationService(smtp, nil, slackAlerter)

	token := encryptToken(t, "xoxb-test-token")

	_, err := svc.SendDownAlert(context.Background(), AlertContext{
		MonitorName:    "prod-api",
		Email:          "u@example.com",
		NotifyEmail:    true,
		NotifySlack:    true,
		SlackChannelID: "C01234ABCDE",
		SlackBotToken:  token,
	}, nil)

	assert.Error(t, err, "should return error when Slack fails")
	assert.Len(t, smtp.downCalls, 1, "SMTP should still be called even if Slack fails")
}

func TestNewAlertContext_SlackFields(t *testing.T) {
	info := mockNotificationInfo{
		monitorName:    "prod-api",
		email:          "user@example.com",
		notifyEmail:    true,
		notifySlack:    true,
		slackChannelID: "C01234ABCDE",
		slackBotToken:  "encrypted-token",
	}
	ac := NewAlertContext(info)

	assert.True(t, ac.NotifySlack)
	assert.Equal(t, "C01234ABCDE", ac.SlackChannelID)
	assert.Equal(t, "encrypted-token", ac.SlackBotToken)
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

func TestNotificationService_SendCustomAlert_Email(t *testing.T) {
	smtp := &mockSMTPAlerter{}
	svc := NewNotificationService(smtp, nil, nil)

	_, err := svc.SendCustomAlert(context.Background(), AlertContext{
		MonitorName:    "prod-api",
		Email:          "u@example.com",
		NotifyEmail:    true,
		ServiceStatus:  "error",
		ServiceMessage: "db pool exhausted",
	}, nil)

	assert.NoError(t, err)
	require.Len(t, smtp.customCalls, 1)
	assert.Equal(t, "prod-api", smtp.customCalls[0].MonitorName)
	assert.Equal(t, "u@example.com", smtp.customCalls[0].Email)
	assert.Equal(t, "error", smtp.customCalls[0].Status)
	assert.Equal(t, "db pool exhausted", smtp.customCalls[0].Message)
	assert.Empty(t, smtp.downCalls, "custom must not dispatch as a down alert")
	assert.Empty(t, smtp.recoveryCalls)
}

// TestNotificationService_SendCustomAlert_OneFieldOnly covers the two partial
// cases the trigger condition permits.
func TestNotificationService_SendCustomAlert_OneFieldOnly(t *testing.T) {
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
			smtp := &mockSMTPAlerter{}
			svc := NewNotificationService(smtp, nil, nil)

			_, err := svc.SendCustomAlert(context.Background(), AlertContext{
				MonitorName:    "prod-api",
				Email:          "u@example.com",
				NotifyEmail:    true,
				ServiceStatus:  tt.status,
				ServiceMessage: tt.message,
			}, nil)

			assert.NoError(t, err)
			require.Len(t, smtp.customCalls, 1)
			assert.Equal(t, tt.status, smtp.customCalls[0].Status)
			assert.Equal(t, tt.message, smtp.customCalls[0].Message)
		})
	}
}

// TestNotificationService_SendCustomAlert_DiscordChannel asserts the reported
// text actually reaches the outgoing Discord payload.
func TestNotificationService_SendCustomAlert_DiscordChannel(t *testing.T) {
	var messageBody map[string]any
	discordServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewDecoder(r.Body).Decode(&messageBody)
		w.WriteHeader(http.StatusOK)
	}))
	defer discordServer.Close()

	svc := NewNotificationService(nil, newTestDiscordAlerter(discordServer.URL), nil)

	_, err := svc.SendCustomAlert(context.Background(), AlertContext{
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

// TestNotificationService_SendCustomAlert_DiscordTruncatesToLimit guards
// Discord's hard 2000-character cap: a max-length service message plus the
// surrounding template would otherwise be rejected outright.
func TestNotificationService_SendCustomAlert_DiscordTruncatesToLimit(t *testing.T) {
	var messageBody map[string]any
	discordServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewDecoder(r.Body).Decode(&messageBody)
		w.WriteHeader(http.StatusOK)
	}))
	defer discordServer.Close()

	svc := NewNotificationService(nil, newTestDiscordAlerter(discordServer.URL), nil)

	_, err := svc.SendCustomAlert(context.Background(), AlertContext{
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

// TestNotificationService_SendCustomAlert_NilSafety mirrors the existing
// nil-channel coverage for the new alert type.
func TestNotificationService_SendCustomAlert_NilSafety(t *testing.T) {
	svc := NewNotificationService(nil, nil, nil)

	succeeded, err := svc.SendCustomAlert(context.Background(), AlertContext{
		MonitorName:    "prod-api",
		ServiceMessage: "boom",
	}, nil)

	assert.NoError(t, err)
	assert.Empty(t, succeeded)
}

// TestNotificationService_SendCustomAlert_DisabledChannelSkipped confirms the
// per-monitor opt-in flags gate custom alerts exactly as they gate down alerts.
func TestNotificationService_SendCustomAlert_DisabledChannelSkipped(t *testing.T) {
	smtp := &mockSMTPAlerter{}
	svc := NewNotificationService(smtp, nil, nil)

	succeeded, err := svc.SendCustomAlert(context.Background(), AlertContext{
		MonitorName:    "prod-api",
		Email:          "u@example.com",
		NotifyEmail:    false, // opted out
		ServiceMessage: "boom",
	}, nil)

	assert.NoError(t, err)
	assert.Empty(t, succeeded)
	assert.Empty(t, smtp.customCalls)
}

// TestNotificationService_SendCustomAlert_SkipsCompletedChannel keeps retries
// from re-notifying a channel that already succeeded.
func TestNotificationService_SendCustomAlert_SkipsCompletedChannel(t *testing.T) {
	smtp := &mockSMTPAlerter{}
	svc := NewNotificationService(smtp, nil, nil)

	succeeded, err := svc.SendCustomAlert(context.Background(), AlertContext{
		MonitorName:    "prod-api",
		Email:          "u@example.com",
		NotifyEmail:    true,
		ServiceMessage: "boom",
	}, map[string]bool{"email": true})

	assert.NoError(t, err)
	assert.Empty(t, succeeded)
	assert.Empty(t, smtp.customCalls, "already-sent channel must be skipped")
}

// TestNotificationService_SendCustomAlert_ErrorPropagates ensures a failing
// channel surfaces an error so the alert is retried rather than silently lost.
func TestNotificationService_SendCustomAlert_ErrorPropagates(t *testing.T) {
	smtp := &mockSMTPAlerter{customErr: fmt.Errorf("SMTP failed")}
	svc := NewNotificationService(smtp, nil, nil)

	succeeded, err := svc.SendCustomAlert(context.Background(), AlertContext{
		MonitorName:    "prod-api",
		Email:          "u@example.com",
		NotifyEmail:    true,
		ServiceMessage: "boom",
	}, nil)

	assert.Error(t, err)
	assert.Empty(t, succeeded)
}

func (m *mockSMTPAlerter) SendMonitoringGapAlert(_ context.Context, _, _ string) error { return nil }
