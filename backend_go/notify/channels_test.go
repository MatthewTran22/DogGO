package notify

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"

	"watchemgo/db/sqlc"
)

func TestRestrict(t *testing.T) {
	all := map[string]bool{ChannelEmail: true, ChannelDiscord: true, ChannelSlack: true}
	noSlack := map[string]bool{ChannelEmail: true, ChannelDiscord: true}
	discordOnly := map[string]bool{ChannelDiscord: true}
	for _, tc := range []struct {
		name                  string
		on                    map[string]bool
		in                    AlertContext
		email, discord, slack bool
	}{
		{"all on keeps the choice", all, AlertContext{NotifyDiscord: true, NotifySlack: true}, false, true, true},
		{"slack off drops slack, keeps discord", noSlack, AlertContext{NotifyDiscord: true, NotifySlack: true}, false, true, false},
		{"slack-only falls back to email", noSlack, AlertContext{NotifySlack: true}, true, false, false},
		{"email off: email-only falls back to discord", discordOnly, AlertContext{NotifyEmail: true}, false, true, false},
		{"email stays as chosen", noSlack, AlertContext{NotifyEmail: true, NotifySlack: true}, true, false, false},
		{"nothing chosen stays nothing", noSlack, AlertContext{}, false, false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := tc.in.Restrict(tc.on)
			assert.Equal(t, tc.email, got.NotifyEmail, "email")
			assert.Equal(t, tc.discord, got.NotifyDiscord, "discord")
			assert.Equal(t, tc.slack, got.NotifySlack, "slack")
		})
	}
}

// Send applies the restriction itself: with Slack off, a Slack-only monitor's
// alert goes out by email instead of completing with no channel.
func TestSend_TurnedOffChannelFallsBack(t *testing.T) {
	smtp := &mockSMTPAlerter{}
	svc := NewNotificationService(map[string]bool{ChannelEmail: true, ChannelDiscord: true}, smtp, nil, nil)

	sent, err := svc.Send(context.Background(), sqlc.AlertTypeDown, AlertContext{
		MonitorName: "slack-only", Email: "u@example.com", NotifySlack: true,
	}, nil)

	assert.NoError(t, err)
	assert.Equal(t, []string{ChannelEmail}, sent)
	assert.Len(t, smtp.downCalls, 1)
}

func TestChannelsOn(t *testing.T) {
	on := map[string]bool{ChannelSlack: true, ChannelEmail: true, ChannelDiscord: false}
	assert.Equal(t, []string{"email", "slack"}, ChannelsOn(on), "display order")
	assert.Equal(t, []string{}, ChannelsOn(nil))
}
