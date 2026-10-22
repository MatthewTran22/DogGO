package notify

import (
	"context"
	"testing"
)

func TestLogTransportUsesNormalChannelRetryTracking(t *testing.T) {
	svc := NewLogNotificationService()
	ac := AlertContext{MonitorName: "Demo", NotifyEmail: true, NotifyDiscord: true, NotifySlack: true}
	sent, err := svc.SendDownAlert(context.Background(), ac, map[string]bool{"email": true})
	if err != nil || len(sent) != 2 || sent[0] != "discord" || sent[1] != "slack" {
		t.Fatalf("unexpected mock dispatch result: %v, %v", sent, err)
	}
}
