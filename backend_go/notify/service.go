package notify

import (
	"context"
	"errors"
	"log"
)

// AlertContext holds all the information needed to dispatch alerts across
// multiple notification channels. Handlers populate it from the DB query
// result (GetUserNotificationInfo) and pass it to NotificationService.
type AlertContext struct {
	MonitorName      string
	Email            string
	NotifyEmail      bool
	DiscordUserID    string // from user_providers (empty if user hasn't linked Discord)
	DiscordChannelID string // from monitors (empty = DM mode)
	NotifyDiscord    bool
	NotifySlack      bool
	SlackChannelID   string // from monitors
	SlackBotToken    string // encrypted bot token from user_providers (per-workspace)

	// ServiceMessage and ServiceStatus carry text the monitored service reported
	// on its own heartbeat. Set only for custom alerts, and only one of the two
	// is guaranteed non-empty. Unlike every other field here they come from the
	// alert row, not from GetUserNotificationInfo, so NewAlertContext leaves
	// them empty and the caller fills them in.
	ServiceMessage string
	ServiceStatus  string
}

// NotificationInfoLike abstracts the sqlc.GetUserNotificationInfoRow type so
// the notify package doesn't import sqlc. Both pgtype.Text fields expose a
// String field that is empty when the column is NULL.
type NotificationInfoLike interface {
	GetMonitorName() string
	GetEmail() string
	GetNotifyEmail() bool
	GetNotifyDiscord() bool
	GetDiscordChannelID() string
	GetDiscordUserID() string
	GetNotifySlack() bool
	GetSlackChannelID() string
	GetSlackBotToken() string
}

// NewAlertContext builds an AlertContext from the DB notification info row.
// Centralises the conversion so callers don't repeat the field mapping.
func NewAlertContext(info NotificationInfoLike) AlertContext {
	return AlertContext{
		MonitorName:      info.GetMonitorName(),
		Email:            info.GetEmail(),
		NotifyEmail:      info.GetNotifyEmail(),
		DiscordUserID:    info.GetDiscordUserID(),
		DiscordChannelID: info.GetDiscordChannelID(),
		NotifyDiscord:    info.GetNotifyDiscord(),
		NotifySlack:      info.GetNotifySlack(),
		SlackChannelID:   info.GetSlackChannelID(),
		SlackBotToken:    info.GetSlackBotToken(),
	}
}

// channelAlerter dispatches alerts via a specific notification channel.
type channelAlerter interface {
	SendMonitoringGap(ctx context.Context, ac AlertContext) error
	SendDown(ctx context.Context, ac AlertContext) error
	SendRecovery(ctx context.Context, ac AlertContext) error
	SendCustom(ctx context.Context, ac AlertContext) error
	Enabled(ac AlertContext) bool
	Name() string
}

// smtpChannel adapts an Alerter (SMTP) to channelAlerter.
type smtpChannel struct{ a Alerter }

func (s smtpChannel) SendDown(ctx context.Context, ac AlertContext) error {
	return s.a.SendDownAlert(ctx, ac.MonitorName, ac.Email)
}
func (s smtpChannel) SendRecovery(ctx context.Context, ac AlertContext) error {
	return s.a.SendRecoveryAlert(ctx, ac.MonitorName, ac.Email)
}
func (s smtpChannel) SendCustom(ctx context.Context, ac AlertContext) error {
	return s.a.SendCustomAlert(ctx, ac.MonitorName, ac.Email, ac.ServiceStatus, ac.ServiceMessage)
}
func (s smtpChannel) Enabled(ac AlertContext) bool { return ac.NotifyEmail }
func (s smtpChannel) Name() string                 { return "email" }

// discordChannel adapts *DiscordAlerter to channelAlerter.
type discordChannel struct{ a *DiscordAlerter }

func (d discordChannel) SendDown(ctx context.Context, ac AlertContext) error {
	return d.a.SendDownAlert(ctx, ac.MonitorName, ac.DiscordUserID, ac.DiscordChannelID)
}
func (d discordChannel) SendRecovery(ctx context.Context, ac AlertContext) error {
	return d.a.SendRecoveryAlert(ctx, ac.MonitorName, ac.DiscordUserID, ac.DiscordChannelID)
}
func (d discordChannel) SendCustom(ctx context.Context, ac AlertContext) error {
	return d.a.SendCustomAlert(ctx, ac.MonitorName, ac.DiscordUserID, ac.DiscordChannelID, ac.ServiceStatus, ac.ServiceMessage)
}
func (d discordChannel) Enabled(ac AlertContext) bool { return ac.NotifyDiscord }
func (d discordChannel) Name() string                 { return "discord" }

// slackChannel adapts *SlackAlerter to channelAlerter.
type slackChannel struct{ a *SlackAlerter }

func (s slackChannel) SendDown(ctx context.Context, ac AlertContext) error {
	return s.a.SendDownAlert(ctx, ac.MonitorName, ac.SlackChannelID, ac.SlackBotToken)
}
func (s slackChannel) SendRecovery(ctx context.Context, ac AlertContext) error {
	return s.a.SendRecoveryAlert(ctx, ac.MonitorName, ac.SlackChannelID, ac.SlackBotToken)
}
func (s slackChannel) SendCustom(ctx context.Context, ac AlertContext) error {
	return s.a.SendCustomAlert(ctx, ac.MonitorName, ac.SlackChannelID, ac.SlackBotToken, ac.ServiceStatus, ac.ServiceMessage)
}
func (s slackChannel) Enabled(ac AlertContext) bool { return ac.NotifySlack }
func (s slackChannel) Name() string                 { return "slack" }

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

// NotificationService dispatches alerts to all configured channels.
type NotificationService struct {
	alerters []channelAlerter
}

// NewNotificationService creates a NotificationService with the given alerters.
// Nil arguments are silently skipped.
func NewNotificationService(smtp Alerter, discord *DiscordAlerter, slack *SlackAlerter) *NotificationService {
	svc := &NotificationService{}
	if smtp != nil {
		svc.alerters = append(svc.alerters, smtpChannel{smtp})
	}
	if discord != nil {
		svc.alerters = append(svc.alerters, discordChannel{discord})
	}
	if slack != nil {
		svc.alerters = append(svc.alerters, slackChannel{slack})
	}
	return svc
}

// dispatch sends an alert of the given kind to all enabled channels,
// skipping any channels listed in completed (already sent on a prior attempt).
// Returns the names of newly succeeded channels and a joined error for failures.
func (s *NotificationService) dispatch(ctx context.Context, ac AlertContext, kind string, send func(channelAlerter, context.Context, AlertContext) error, completed map[string]bool) (succeeded []string, err error) {
	var errs []error
	for _, a := range s.alerters {
		if completed[a.Name()] {
			log.Printf("notify: %s %s alert already sent for %q, skipping", a.Name(), kind, ac.MonitorName)
			continue
		}
		if !a.Enabled(ac) {
			continue
		}
		if sendErr := send(a, ctx, ac); sendErr != nil {
			log.Printf("notify: %s %s alert failed for %q: %v", a.Name(), kind, ac.MonitorName, sendErr)
			errs = append(errs, sendErr)
		} else {
			log.Printf("notify: %s %s alert sent for %q", a.Name(), kind, ac.MonitorName)
			succeeded = append(succeeded, a.Name())
		}
	}
	return succeeded, errors.Join(errs...)
}

// SendDownAlert dispatches a down alert to all enabled channels, skipping
// any in completed. Returns newly succeeded channel names and any errors.
func (s *NotificationService) SendDownAlert(ctx context.Context, ac AlertContext, completed map[string]bool) ([]string, error) {
	return s.dispatch(ctx, ac, "down", channelAlerter.SendDown, completed)
}

// SendRecoveryAlert dispatches a recovery alert to all enabled channels,
// skipping any in completed. Returns newly succeeded channel names and any errors.
func (s *NotificationService) SendRecoveryAlert(ctx context.Context, ac AlertContext, completed map[string]bool) ([]string, error) {
	return s.dispatch(ctx, ac, "recovery", channelAlerter.SendRecovery, completed)
}

// SendCustomAlert dispatches a service-reported message/status to all enabled
// channels, skipping any in completed. Returns newly succeeded channel names
// and any errors.
func (s *NotificationService) SendCustomAlert(ctx context.Context, ac AlertContext, completed map[string]bool) ([]string, error) {
	return s.dispatch(ctx, ac, "custom", channelAlerter.SendCustom, completed)
}

// SendMonitoringGapAlert reports missing coverage without asserting failure or recovery.
func (s *NotificationService) SendMonitoringGapAlert(ctx context.Context, ac AlertContext, completed map[string]bool) ([]string, error) {
	return s.dispatch(ctx, ac, "monitoring_gap", channelAlerter.SendMonitoringGap, completed)
}
func (s smtpChannel) SendMonitoringGap(ctx context.Context, ac AlertContext) error {
	return s.a.SendMonitoringGapAlert(ctx, ac.MonitorName, ac.Email)
}
func (d discordChannel) SendMonitoringGap(ctx context.Context, ac AlertContext) error {
	return d.a.send(ctx, ac.DiscordUserID, ac.DiscordChannelID, gapMessage(ac.MonitorName), false)
}
func (s slackChannel) SendMonitoringGap(ctx context.Context, ac AlertContext) error {
	return s.a.send(ctx, ac.SlackChannelID, ac.SlackBotToken, gapMessage(ac.MonitorName))
}

func gapMessage(name string) string {
	return "DogGO monitoring gap: " + name + ". DogGO was unavailable and pings may have been missed. " +
		"This does not mean your service failed. Check the dashboard for current status and coverage details."
}
