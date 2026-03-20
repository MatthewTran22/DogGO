package notify

import (
	"context"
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
}

// NotificationInfoLike abstracts the sqlc.GetUserNotificationInfoRow type so
// the notify package doesn't import sqlc. Both pgtype.Text fields expose a
// String field that is empty when the column is NULL.
type NotificationInfoLike interface {
	GetEmail() string
	GetNotifyEmail() bool
	GetNotifyDiscord() bool
	GetDiscordChannelID() string
	GetDiscordUserID() string
	GetNotifySlack() bool
	GetSlackChannelID() string
	GetSlackBotToken() string
}

// NewAlertContext builds an AlertContext from a monitor name and the DB
// notification info row. Centralises the conversion so callers don't
// repeat the field mapping.
func NewAlertContext(monitorName string, info NotificationInfoLike) AlertContext {
	return AlertContext{
		MonitorName:      monitorName,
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

// ChannelAlerter dispatches alerts via a specific notification channel.
type ChannelAlerter interface {
	SendDown(ctx context.Context, ac AlertContext) error
	SendRecovery(ctx context.Context, ac AlertContext) error
	Enabled(ac AlertContext) bool
	Name() string
}

// smtpChannel adapts an Alerter (SMTP) to ChannelAlerter.
type smtpChannel struct{ a Alerter }

func (s smtpChannel) SendDown(ctx context.Context, ac AlertContext) error {
	return s.a.SendDownAlert(ctx, ac.MonitorName, ac.Email)
}
func (s smtpChannel) SendRecovery(ctx context.Context, ac AlertContext) error {
	return s.a.SendRecoveryAlert(ctx, ac.MonitorName, ac.Email)
}
func (s smtpChannel) Enabled(ac AlertContext) bool { return ac.NotifyEmail }
func (s smtpChannel) Name() string                 { return "email" }

// discordChannel adapts *DiscordAlerter to ChannelAlerter.
type discordChannel struct{ a *DiscordAlerter }

func (d discordChannel) SendDown(ctx context.Context, ac AlertContext) error {
	return d.a.SendDownAlert(ctx, ac.MonitorName, ac.DiscordUserID, ac.DiscordChannelID)
}
func (d discordChannel) SendRecovery(ctx context.Context, ac AlertContext) error {
	return d.a.SendRecoveryAlert(ctx, ac.MonitorName, ac.DiscordUserID, ac.DiscordChannelID)
}
func (d discordChannel) Enabled(ac AlertContext) bool { return ac.NotifyDiscord }
func (d discordChannel) Name() string                 { return "discord" }

// slackChannel adapts *SlackAlerter to ChannelAlerter.
type slackChannel struct{ a *SlackAlerter }

func (s slackChannel) SendDown(ctx context.Context, ac AlertContext) error {
	return s.a.SendDownAlert(ctx, ac.MonitorName, ac.SlackChannelID, ac.SlackBotToken)
}
func (s slackChannel) SendRecovery(ctx context.Context, ac AlertContext) error {
	return s.a.SendRecoveryAlert(ctx, ac.MonitorName, ac.SlackChannelID, ac.SlackBotToken)
}
func (s slackChannel) Enabled(ac AlertContext) bool { return ac.NotifySlack }
func (s slackChannel) Name() string                 { return "slack" }

// NotificationService dispatches alerts to all configured channels.
type NotificationService struct {
	alerters []ChannelAlerter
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

// dispatch sends an alert of the given kind to all enabled channels.
// Errors are logged but not returned — delivery is best-effort.
func (s *NotificationService) dispatch(ctx context.Context, ac AlertContext, kind string, send func(ChannelAlerter, context.Context, AlertContext) error) {
	for _, a := range s.alerters {
		if !a.Enabled(ac) {
			continue
		}
		if err := send(a, ctx, ac); err != nil {
			log.Printf("notify: %s %s alert failed for %q: %v", a.Name(), kind, ac.MonitorName, err)
		} else {
			log.Printf("notify: %s %s alert sent for %q", a.Name(), kind, ac.MonitorName)
		}
	}
}

// SendDownAlert dispatches a down alert to all enabled channels.
func (s *NotificationService) SendDownAlert(ctx context.Context, ac AlertContext) {
	s.dispatch(ctx, ac, "down", ChannelAlerter.SendDown)
}

// SendRecoveryAlert dispatches a recovery alert to all enabled channels.
func (s *NotificationService) SendRecoveryAlert(ctx context.Context, ac AlertContext) {
	s.dispatch(ctx, ac, "recovery", ChannelAlerter.SendRecovery)
}
