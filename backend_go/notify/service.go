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
	}
}

// NotificationService dispatches alerts to all configured channels.
// Both fields are nil-safe — if nil, that channel is silently skipped.
type NotificationService struct {
	SMTP    Alerter          // nil if SMTP is not configured
	Discord *DiscordAlerter  // nil if Discord bot token is not set
}

// SendDownAlert dispatches a down alert to all enabled channels.
// Errors are logged but not returned — delivery is best-effort.
func (s *NotificationService) SendDownAlert(ctx context.Context, ac AlertContext) {
	if s.SMTP != nil && ac.NotifyEmail {
		if err := s.SMTP.SendDownAlert(ctx, ac.MonitorName, ac.Email); err != nil {
			log.Printf("notify: email down alert failed for %q: %v", ac.MonitorName, err)
		} else {
			log.Printf("notify: email down alert sent for %q", ac.MonitorName)
		}
	}

	if s.Discord != nil && ac.NotifyDiscord {
		if err := s.Discord.SendDownAlert(ctx, ac.MonitorName, ac.DiscordUserID, ac.DiscordChannelID); err != nil {
			log.Printf("notify: discord down alert failed for %q: %v", ac.MonitorName, err)
		} else {
			log.Printf("notify: discord down alert sent for %q", ac.MonitorName)
		}
	}
}

// SendRecoveryAlert dispatches a recovery alert to all enabled channels.
// Errors are logged but not returned — delivery is best-effort.
func (s *NotificationService) SendRecoveryAlert(ctx context.Context, ac AlertContext) {
	if s.SMTP != nil && ac.NotifyEmail {
		if err := s.SMTP.SendRecoveryAlert(ctx, ac.MonitorName, ac.Email); err != nil {
			log.Printf("notify: email recovery alert failed for %q: %v", ac.MonitorName, err)
		} else {
			log.Printf("notify: email recovery alert sent for %q", ac.MonitorName)
		}
	}

	if s.Discord != nil && ac.NotifyDiscord {
		if err := s.Discord.SendRecoveryAlert(ctx, ac.MonitorName, ac.DiscordUserID, ac.DiscordChannelID); err != nil {
			log.Printf("notify: discord recovery alert failed for %q: %v", ac.MonitorName, err)
		} else {
			log.Printf("notify: discord recovery alert sent for %q", ac.MonitorName)
		}
	}
}
