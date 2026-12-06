package notify

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/require"

	"watchemgo/db/sqlc"
)

func TestMonitoringGapMessagesDoNotClaimServiceFailure(t *testing.T) {
	calls := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		var body map[string]any
		require.NoError(t, json.NewDecoder(r.Body).Decode(&body))
		message, ok := body["content"].(string)
		require.True(t, ok)
		require.Contains(t, message, "monitoring gap")
		require.Contains(t, message, "does not mean your service failed")
		require.NotContains(t, message, "is DOWN")
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":"123"}`))
	}))
	defer server.Close()
	dc := NewDiscordHTTP("fake")
	dc.SetBaseURL(server.URL)
	service := NewNotificationService(nil, NewDiscordAlerter(dc))
	ac := AlertContext{MonitorName: "cron", NotifyDiscord: true, DiscordChannelID: "123456789012345678"}
	sent, err := service.Send(context.Background(), sqlc.AlertTypeMonitoringGap, ac, nil)
	require.NoError(t, err)
	require.Equal(t, []string{"discord"}, sent)
	require.Equal(t, 1, calls)
	sent, err = service.Send(context.Background(), sqlc.AlertTypeMonitoringGap, ac, map[string]bool{"discord": true})
	require.NoError(t, err)
	require.Empty(t, sent)
	require.Equal(t, 1, calls)
}
