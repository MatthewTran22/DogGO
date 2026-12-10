package notify

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"watchemgo/db/sqlc"
)

// raisedAt is a fixed, clearly-past alert time, so a template that stamped
// time.Now() instead would never match it.
var raisedAt = time.Date(2026, time.March, 4, 13, 5, 0, 0, time.UTC)

const raisedAtText = "Wed, Mar 4 2026 at 1:05 PM UTC"

// renderAll renders kind with every channel's templates.
func renderAll(t *testing.T, kind string, ac AlertContext) map[string]string {
	t.Helper()
	smtp, err := smtpTemplates.get(kind)
	require.NoError(t, err)
	discord, err := discordTemplates.get(kind)
	require.NoError(t, err)
	slack, err := slackTemplates.get(kind)
	require.NoError(t, err)
	m := smtp(ac)
	return map[string]string{
		ChannelEmail:   m.subject + "\n" + m.body,
		ChannelDiscord: discord(ac).content,
		ChannelSlack:   slack(ac),
	}
}

// Every timestamped template renders the alert's OccurredAt, not the send time.
func TestTemplatesRenderOccurredAt(t *testing.T) {
	ac := AlertContext{MonitorName: "prod-api", ServiceMessage: "boom", OccurredAt: raisedAt}
	for kind, label := range map[string]string{
		sqlc.AlertTypeDown:     "Detected at: ",
		sqlc.AlertTypeRecovery: "Recovered at: ",
		sqlc.AlertTypeCustom:   "Reported at: ",
	} {
		for ch, text := range renderAll(t, kind, ac) {
			assert.Contains(t, text, label+raisedAtText, "%s %s", ch, kind)
		}
	}
	for ch, text := range renderAll(t, sqlc.AlertTypeMonitoringGap, ac) {
		assert.Contains(t, text, "monitoring gap", ch)
		assert.NotContains(t, text, "is DOWN", ch)
	}
}

func TestFormatAlertTimeConvertsToUTC(t *testing.T) {
	est := time.FixedZone("EST", -5*3600)
	assert.Equal(t, raisedAtText, formatAlertTime(raisedAt.In(est)))
}

// The core regression: an alert that fails and is retried later still shows
// when it was raised, not when the retry happened.
func TestRetriedAlertShowsOriginalTime(t *testing.T) {
	var attempts atomic.Int32
	var lastContent atomic.Value
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		require.NoError(t, json.NewDecoder(r.Body).Decode(&body))
		lastContent.Store(body["content"].(string))
		if attempts.Add(1) == 1 {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()

	svc := NewNotificationService(allOn, newTestDiscordAlerter(server.URL))
	ac := AlertContext{MonitorName: "prod-api", NotifyDiscord: true, DiscordChannelID: "555666777888", OccurredAt: raisedAt}

	sent, err := svc.Send(context.Background(), sqlc.AlertTypeDown, ac, nil)
	require.Error(t, err)
	assert.Empty(t, sent)

	sent, err = svc.Send(context.Background(), sqlc.AlertTypeDown, ac, nil)
	require.NoError(t, err)
	assert.Equal(t, []string{ChannelDiscord}, sent)
	assert.Contains(t, lastContent.Load(), "Detected at: "+raisedAtText)
	assert.NotContains(t, lastContent.Load(), time.Now().UTC().Format("Jan 2 2006"))
}

// The email Subject strips CR/LF from the monitor name so it cannot inject
// headers; every kind's Subject is a single line.
func TestSMTPTemplatesSanitizeSubject(t *testing.T) {
	ac := AlertContext{MonitorName: "evil\r\nBcc: x@example.com", ServiceStatus: "s"}
	for _, kind := range kinds {
		render, err := smtpTemplates.get(kind)
		require.NoError(t, err)
		subject := render(ac).subject
		assert.NotContains(t, subject, "\r", kind)
		assert.NotContains(t, subject, "\n", kind)
		assert.Contains(t, subject, "evilBcc: x@example.com", kind)
	}
}

// Every real adapter rejects an unknown kind itself, with the shared error and
// without any I/O (the unused base URLs would fail if contacted).
func TestAdaptersRejectUnknownKind(t *testing.T) {
	for _, a := range []Adapter{
		NewSMTPAlerter("localhost", "0", "u", "p", "f@example.com"),
		newTestDiscordAlerter("http://unused.invalid"),
		newTestSlackAlerter("http://unused.invalid"),
	} {
		err := a.Deliver(context.Background(), "bogus", AlertContext{MonitorName: "m", Email: "a@b.com", DiscordChannelID: "1", SlackChannelID: "C01234ABCDE"})
		require.ErrorIs(t, err, ErrUnknownAlertType, a.Channel())
		assert.ErrorContains(t, err, `"bogus"`, a.Channel())
	}
}

// get must map every kind to its own field: a missing case would make that
// kind undeliverable on every channel without failing to compile.
func TestByKindMapsEveryKind(t *testing.T) {
	b := byKind[string]{sqlc.AlertTypeDown, sqlc.AlertTypeRecovery, sqlc.AlertTypeCustom, sqlc.AlertTypeMonitoringGap}
	for _, k := range kinds {
		got, err := b.get(k)
		require.NoError(t, err, k)
		assert.Equal(t, k, got)
	}
	_, err := b.get("bogus")
	assert.ErrorIs(t, err, ErrUnknownAlertType)
}
