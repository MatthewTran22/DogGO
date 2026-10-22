package notify

import (
	"context"
	"log"
)

// NewLogNotificationService reuses normal dispatch and retry handling while
// replacing outbound transports with local log entries. No provider is called.
func NewLogNotificationService() *NotificationService {
	return &NotificationService{alerters: []channelAlerter{
		logChannel{"email"}, logChannel{"discord"}, logChannel{"slack"},
	}}
}

type logChannel struct{ name string }

func (c logChannel) Name() string { return c.name }
func (c logChannel) Enabled(ac AlertContext) bool {
	switch c.name {
	case "email":
		return ac.NotifyEmail
	case "discord":
		return ac.NotifyDiscord
	default:
		return ac.NotifySlack
	}
}
func (c logChannel) record(kind string, ac AlertContext) error {
	log.Printf("MOCK ALERT channel=%s type=%s monitor=%q status=%q message=%q (no external delivery)", c.name, kind, ac.MonitorName, ac.ServiceStatus, ac.ServiceMessage)
	return nil
}
func (c logChannel) SendDown(_ context.Context, ac AlertContext) error {
	return c.record("down", ac)
}
func (c logChannel) SendRecovery(_ context.Context, ac AlertContext) error {
	return c.record("recovery", ac)
}
func (c logChannel) SendCustom(_ context.Context, ac AlertContext) error {
	return c.record("custom", ac)
}
func (c logChannel) SendMonitoringGap(_ context.Context, ac AlertContext) error {
	return c.record("monitoring_gap", ac)
}
