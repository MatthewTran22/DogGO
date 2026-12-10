package notify

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/smtp"
	"net/textproto"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"watchemgo/db/sqlc"
)

// sendFlat calls svc.Send and flattens the per-channel results the way the
// pre-state-machine Send reported them: the channels sent, in Channels order,
// and every other channel's error joined.
func sendFlat(svc *NotificationService, kind string, ac AlertContext, skip map[string]bool) ([]string, error) {
	results, err := svc.Send(context.Background(), kind, ac, skip)
	if err != nil {
		return nil, err
	}
	sent := []string{}
	var errs []error
	for _, ch := range Channels {
		r, ok := results[ch]
		switch {
		case !ok:
		case r.Outcome == OutcomeSent:
			sent = append(sent, ch)
		default:
			errs = append(errs, r.Err)
		}
	}
	return sent, errors.Join(errs...)
}

func TestClassify(t *testing.T) {
	base := errors.New("x")
	for _, tc := range []struct {
		name string
		err  error
		want Outcome
	}{
		{"nil is sent", nil, OutcomeSent},
		{"untagged is transient", base, OutcomeTransient},
		{"transient", transient(base), OutcomeTransient},
		{"permanent", permanent(base), OutcomePermanent},
		{"unavailable", unavailable(base), OutcomeUnavailable},
		{"tag survives wrapping", fmt.Errorf("outer: %w", permanent(base)), OutcomePermanent},
	} {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, Classify(tc.err))
		})
	}
	// The tag does not change the message, and the cause stays reachable.
	err := permanent(base)
	assert.Equal(t, "x", err.Error())
	assert.ErrorIs(t, err, base)
}

func TestOutcomeFinal(t *testing.T) {
	assert.True(t, OutcomeSent.Final())
	assert.True(t, OutcomePermanent.Final())
	assert.True(t, OutcomeUnavailable.Final())
	assert.False(t, OutcomeTransient.Final())
}

// Send reports one Result per channel tried, classified, and skips channels
// whose outcome is already final.
func TestSend_ReportsPerChannelOutcomes(t *testing.T) {
	email := &fakeAdapter{channel: ChannelEmail, err: permanent(errors.New("550 no such user"))}
	discord := &fakeAdapter{channel: ChannelDiscord, err: unavailable(errors.New("no target"))}
	slack := &fakeAdapter{channel: ChannelSlack, err: errors.New("unclassified")}
	svc := NewNotificationService(allOn, email, discord, slack)
	ac := AlertContext{MonitorName: "m", NotifyEmail: true, NotifyDiscord: true, NotifySlack: true}

	buf := captureLog(t)
	results, err := svc.Send(context.Background(), sqlc.AlertTypeDown, ac, nil)
	require.NoError(t, err)
	assert.Equal(t, OutcomePermanent, results[ChannelEmail].Outcome)
	assert.EqualError(t, results[ChannelEmail].Err, "550 no such user")
	assert.Equal(t, OutcomeUnavailable, results[ChannelDiscord].Outcome)
	assert.Equal(t, OutcomeTransient, results[ChannelSlack].Outcome, "unclassified errors are transient")
	assert.Contains(t, buf.String(), `notify: discord down alert unavailable for "m" (no target, skipped): no target`)
	assert.Contains(t, buf.String(), `notify: email down alert failed (permanent) for "m": 550 no such user`)

	results, err = svc.Send(context.Background(), sqlc.AlertTypeDown, ac, map[string]bool{ChannelEmail: true, ChannelDiscord: true})
	require.NoError(t, err)
	assert.Equal(t, []string{ChannelSlack}, keys(results), "final channels are skipped")
	assert.Len(t, email.calls, 1)
	assert.Len(t, discord.calls, 1)
}

// An unknown alert kind is permanent, before any adapter runs; every adapter
// classifies its own unknown-kind error the same way.
func TestUnknownKindIsPermanent(t *testing.T) {
	email := newFakeEmail()
	_, err := NewNotificationService(allOn, email).Send(context.Background(), "bogus", AlertContext{NotifyEmail: true}, nil)
	require.ErrorIs(t, err, ErrUnknownAlertType)
	assert.Equal(t, OutcomePermanent, Classify(err))
	assert.Empty(t, email.calls)

	for _, a := range []Adapter{NewSMTPAlerter("h", "25", "u", "p", "f@x.y"), NewDiscordAlerter(NewDiscordHTTP("t")), NewSlackAlerter(NewSlackHTTP())} {
		err := a.Deliver(context.Background(), "bogus", AlertContext{})
		assert.ErrorIs(t, err, ErrUnknownAlertType, a.Channel())
		assert.Equal(t, OutcomePermanent, Classify(err), a.Channel())
	}
}

func keys(m map[string]Result) []string {
	out := []string{}
	for _, ch := range Channels {
		if _, ok := m[ch]; ok {
			out = append(out, ch)
		}
	}
	return out
}

// --- Discord classification ---

func TestDiscordClassification(t *testing.T) {
	for _, tc := range []struct {
		status int
		want   Outcome
	}{
		{http.StatusBadRequest, OutcomePermanent},
		{http.StatusUnauthorized, OutcomePermanent},
		{http.StatusForbidden, OutcomePermanent},
		{http.StatusNotFound, OutcomePermanent},
		{http.StatusTooManyRequests, OutcomeTransient},
		{http.StatusInternalServerError, OutcomeTransient},
		{http.StatusBadGateway, OutcomeTransient},
		{http.StatusServiceUnavailable, OutcomeTransient},
		{http.StatusConflict, OutcomeTransient}, // unlisted: default transient
	} {
		t.Run(fmt.Sprintf("send message %d", tc.status), func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(tc.status)
				_, _ = w.Write([]byte(`{"message":"nope"}`))
			}))
			defer srv.Close()
			err := newTestDiscordAlerter(srv.URL).Deliver(context.Background(), sqlc.AlertTypeDown, AlertContext{DiscordChannelID: "123"})
			require.Error(t, err)
			assert.Equal(t, tc.want, Classify(err))
			assert.Contains(t, err.Error(), fmt.Sprintf("status %d", tc.status), "message unchanged by classification")
		})
		t.Run(fmt.Sprintf("DM create %d", tc.status), func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(tc.status)
			}))
			defer srv.Close()
			err := newTestDiscordAlerter(srv.URL).Deliver(context.Background(), sqlc.AlertTypeDown, AlertContext{DiscordUserID: "456"})
			require.Error(t, err)
			assert.Equal(t, tc.want, Classify(err))
		})
	}

	t.Run("network error is transient", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
		url := srv.URL
		srv.Close()
		err := newTestDiscordAlerter(url).Deliver(context.Background(), sqlc.AlertTypeDown, AlertContext{DiscordChannelID: "123"})
		require.Error(t, err)
		assert.Equal(t, OutcomeTransient, Classify(err))
	})
	t.Run("undecodable DM reply is transient", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			_, _ = w.Write([]byte("not json"))
		}))
		defer srv.Close()
		err := newTestDiscordAlerter(srv.URL).Deliver(context.Background(), sqlc.AlertTypeDown, AlertContext{DiscordUserID: "456"})
		require.Error(t, err)
		assert.Equal(t, OutcomeTransient, Classify(err))
	})
	t.Run("no channel and no linked user is unavailable", func(t *testing.T) {
		err := NewDiscordAlerter(NewDiscordHTTP("t")).Deliver(context.Background(), sqlc.AlertTypeDown, AlertContext{})
		require.Error(t, err)
		assert.Equal(t, OutcomeUnavailable, Classify(err))
	})
	t.Run("malformed channel ID is permanent", func(t *testing.T) {
		err := NewDiscordAlerter(NewDiscordHTTP("t")).Deliver(context.Background(), sqlc.AlertTypeDown, AlertContext{DiscordChannelID: "../x"})
		require.Error(t, err)
		assert.Equal(t, OutcomePermanent, Classify(err))
	})
	t.Run("cancelled context is transient", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		err := NewDiscordAlerter(NewDiscordHTTP("t")).Deliver(ctx, sqlc.AlertTypeDown, AlertContext{DiscordChannelID: "123"})
		require.Error(t, err)
		assert.Equal(t, OutcomeTransient, Classify(err))
	})
}

// --- Slack classification ---

func TestSlackClassification(t *testing.T) {
	token := encryptToken(t, "xoxb-test-token")
	ac := AlertContext{SlackChannelID: "C01234ABCDE", SlackBotToken: token}

	reply := func(status int, body string) *httptest.Server {
		return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(status)
			_, _ = io.WriteString(w, body)
		}))
	}
	for _, tc := range []struct {
		name   string
		status int
		body   string
		want   Outcome
	}{
		{"channel_not_found", 200, `{"ok":false,"error":"channel_not_found"}`, OutcomePermanent},
		{"not_in_channel", 200, `{"ok":false,"error":"not_in_channel"}`, OutcomePermanent},
		{"is_archived", 200, `{"ok":false,"error":"is_archived"}`, OutcomePermanent},
		{"invalid_auth", 200, `{"ok":false,"error":"invalid_auth"}`, OutcomePermanent},
		{"account_inactive", 200, `{"ok":false,"error":"account_inactive"}`, OutcomePermanent},
		{"token_revoked", 200, `{"ok":false,"error":"token_revoked"}`, OutcomePermanent},
		{"ratelimited in body", 200, `{"ok":false,"error":"ratelimited"}`, OutcomeTransient},
		{"unknown error code", 200, `{"ok":false,"error":"internal_error"}`, OutcomeTransient},
		{"empty error code", 200, `{"ok":false}`, OutcomeTransient},
		{"HTTP 429", 429, `{"ok":false,"error":"ratelimited"}`, OutcomeTransient},
		{"HTTP 503", 503, `oops`, OutcomeTransient},
		{"undecodable 200", 200, `not json`, OutcomeTransient},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv := reply(tc.status, tc.body)
			defer srv.Close()
			err := newTestSlackAlerter(srv.URL).Deliver(context.Background(), sqlc.AlertTypeDown, ac)
			require.Error(t, err)
			assert.Equal(t, tc.want, Classify(err))
		})
	}

	t.Run("ok is sent", func(t *testing.T) {
		srv := reply(200, `{"ok":true}`)
		defer srv.Close()
		assert.Equal(t, OutcomeSent, Classify(newTestSlackAlerter(srv.URL).Deliver(context.Background(), sqlc.AlertTypeDown, ac)))
	})
	t.Run("network error is transient", func(t *testing.T) {
		srv := reply(200, `{"ok":true}`)
		url := srv.URL
		srv.Close()
		err := newTestSlackAlerter(url).Deliver(context.Background(), sqlc.AlertTypeDown, ac)
		require.Error(t, err)
		assert.Equal(t, OutcomeTransient, Classify(err))
	})
	t.Run("no bot token is unavailable", func(t *testing.T) {
		err := NewSlackAlerter(NewSlackHTTP()).Deliver(context.Background(), sqlc.AlertTypeDown, AlertContext{SlackChannelID: "C01234ABCDE"})
		require.Error(t, err)
		assert.Equal(t, OutcomeUnavailable, Classify(err))
	})
	t.Run("malformed channel is permanent", func(t *testing.T) {
		err := NewSlackAlerter(NewSlackHTTP()).Deliver(context.Background(), sqlc.AlertTypeDown, AlertContext{SlackChannelID: "bad", SlackBotToken: token})
		require.Error(t, err)
		assert.Equal(t, OutcomePermanent, Classify(err))
	})
	t.Run("undecryptable token is permanent", func(t *testing.T) {
		err := NewSlackAlerter(NewSlackHTTP()).Deliver(context.Background(), sqlc.AlertTypeDown, AlertContext{SlackChannelID: "C01234ABCDE", SlackBotToken: "garbage"})
		require.Error(t, err)
		assert.Equal(t, OutcomePermanent, Classify(err))
	})
	t.Run("cancelled context is transient", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		err := NewSlackAlerter(NewSlackHTTP()).Deliver(ctx, sqlc.AlertTypeDown, ac)
		require.Error(t, err)
		assert.Equal(t, OutcomeTransient, Classify(err))
	})
}

// --- SMTP classification ---

func TestSMTPClassification(t *testing.T) {
	ac := AlertContext{Email: "user@example.com"}
	for _, tc := range []struct {
		name string
		err  error
		want Outcome
	}{
		{"421 service unavailable", &textproto.Error{Code: 421, Msg: "try again later"}, OutcomeTransient},
		{"450 mailbox busy", &textproto.Error{Code: 450, Msg: "mailbox busy"}, OutcomeTransient},
		{"550 no such user", &textproto.Error{Code: 550, Msg: "no such user"}, OutcomePermanent},
		{"535 auth failed", &textproto.Error{Code: 535, Msg: "authentication failed"}, OutcomePermanent},
		{"network error", &net.OpError{Op: "dial", Net: "tcp", Err: errors.New("connection refused")}, OutcomeTransient},
		{"other error", errors.New("tls handshake failed"), OutcomeTransient},
	} {
		t.Run(tc.name, func(t *testing.T) {
			stubSendMail(t, tc.err)
			err := NewSMTPAlerter("smtp.example.com", "587", "u", "p", "from@example.com").Deliver(context.Background(), sqlc.AlertTypeDown, ac)
			require.Error(t, err)
			assert.Equal(t, tc.want, Classify(err))
			assert.ErrorIs(t, err, tc.err)
		})
	}

	t.Run("accepted is sent", func(t *testing.T) {
		stubSendMail(t, nil)
		err := NewSMTPAlerter("smtp.example.com", "587", "u", "p", "from@example.com").Deliver(context.Background(), sqlc.AlertTypeDown, ac)
		assert.Equal(t, OutcomeSent, Classify(err))
	})
	t.Run("invalid recipient is permanent", func(t *testing.T) {
		stubSendMail(t, nil)
		err := NewSMTPAlerter("smtp.example.com", "587", "u", "p", "from@example.com").Deliver(context.Background(), sqlc.AlertTypeDown, AlertContext{Email: "not an address"})
		require.Error(t, err)
		assert.Equal(t, OutcomePermanent, Classify(err))
	})
	t.Run("cancelled context is transient", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		err := NewSMTPAlerter("smtp.example.com", "587", "u", "p", "from@example.com").Deliver(ctx, sqlc.AlertTypeDown, ac)
		require.Error(t, err)
		assert.Equal(t, OutcomeTransient, Classify(err))
	})
}

// stubSendMail replaces the SMTP transport for the rest of the test.
func stubSendMail(t *testing.T, err error) {
	t.Helper()
	prev := sendMail
	sendMail = func(string, smtp.Auth, string, []string, []byte) error { return err }
	t.Cleanup(func() { sendMail = prev })
}

// Mock-mode log adapters always report sent.
func TestLogAdaptersAlwaysSent(t *testing.T) {
	captureLog(t)
	for _, a := range LogAdapters() {
		assert.Equal(t, OutcomeSent, Classify(a.Deliver(context.Background(), sqlc.AlertTypeDown, AlertContext{})))
	}
}
