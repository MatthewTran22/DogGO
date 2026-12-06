package notify

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"watchemgo/features"
)

func TestRestrict(t *testing.T) {
	all := features.Set{features.Discord: true, features.Slack: true}
	for _, tc := range []struct {
		name           string
		feats          features.Set
		in             AlertContext
		email, discord bool
		slack          bool
	}{
		{"all on keeps the choice", all, AlertContext{NotifyDiscord: true, NotifySlack: true}, false, true, true},
		{"slack off drops slack, keeps discord", features.Set{features.Discord: true}, AlertContext{NotifyDiscord: true, NotifySlack: true}, false, true, false},
		{"slack-only monitor falls back to email", features.Set{features.Discord: true}, AlertContext{NotifySlack: true}, true, false, false},
		{"everything off falls back to email", features.Set{}, AlertContext{NotifyDiscord: true}, true, false, false},
		{"email stays as chosen", features.Set{}, AlertContext{NotifyEmail: true, NotifySlack: true}, true, false, false},
		{"nothing chosen still alerts by email", all, AlertContext{}, true, false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := tc.in.Restrict(tc.feats)
			assert.Equal(t, tc.email, got.NotifyEmail, "email")
			assert.Equal(t, tc.discord, got.NotifyDiscord, "discord")
			assert.Equal(t, tc.slack, got.NotifySlack, "slack")
		})
	}
}
