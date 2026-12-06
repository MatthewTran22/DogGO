package notify

import (
	"context"
	"encoding/json"
	"github.com/stretchr/testify/require"
	"net/http"
	"net/http/httptest"
	"testing"
	"watchemgo/db/sqlc"
	"watchemgo/encrypt"
)

func TestMonitoringGapMessagesDoNotClaimServiceFailure(t *testing.T) {
	for _, channel := range []string{"discord", "slack"} {
		t.Run(channel, func(t *testing.T) {
			calls := 0
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls++
				var body map[string]any
				require.NoError(t, json.NewDecoder(r.Body).Decode(&body))
				key := "content"
				if channel == "slack" {
					key = "text"
				}
				message, ok := body[key].(string)
				require.True(t, ok)
				require.Contains(t, message, "monitoring gap")
				require.Contains(t, message, "does not mean your service failed")
				require.NotContains(t, message, "is DOWN")
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(`{"ok":true,"id":"123"}`))
			}))
			defer server.Close()
			dc := NewDiscordHTTP("fake")
			dc.SetBaseURL(server.URL)
			sc := NewSlackHTTP()
			sc.SetBaseURL(server.URL)
			token, err := encrypt.Encrypt([]byte("fake"))
			require.NoError(t, err)
			service := NewNotificationService(allOn, nil, NewDiscordAlerter(dc), NewSlackAlerter(sc))
			ac := AlertContext{MonitorName: "cron", NotifyDiscord: channel == "discord", DiscordChannelID: "123456789012345678", NotifySlack: channel == "slack", SlackChannelID: "C123456789", SlackBotToken: token}
			sent, err := service.Send(context.Background(), sqlc.AlertTypeMonitoringGap, ac, nil)
			require.NoError(t, err)
			require.Equal(t, []string{channel}, sent)
			require.Equal(t, 1, calls)
			sent, err = service.Send(context.Background(), sqlc.AlertTypeMonitoringGap, ac, map[string]bool{channel: true})
			require.NoError(t, err)
			require.Empty(t, sent)
			require.Equal(t, 1, calls)
		})
	}
}
