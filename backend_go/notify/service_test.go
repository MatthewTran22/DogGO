package notify

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
)

// mockSMTPAlerter tracks calls for testing.
type mockSMTPAlerter struct {
	downCalls     []alertCall
	recoveryCalls []alertCall
	downErr       error
	recoveryErr   error
}

type alertCall struct {
	MonitorName string
	Email       string
}

func (m *mockSMTPAlerter) SendDownAlert(_ context.Context, monitorName, toEmail string) error {
	m.downCalls = append(m.downCalls, alertCall{monitorName, toEmail})
	return m.downErr
}

func (m *mockSMTPAlerter) SendRecoveryAlert(_ context.Context, monitorName, toEmail string) error {
	m.recoveryCalls = append(m.recoveryCalls, alertCall{monitorName, toEmail})
	return m.recoveryErr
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
	var messageBody map[string]string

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

func (m *mockSMTPAlerter) SendMonitoringGapAlert(_ context.Context, _, _ string) error { return nil }
