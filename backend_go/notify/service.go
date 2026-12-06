package notify

import (
	"context"
	"errors"
	"fmt"
	"log"

	"watchemgo/db/sqlc"
	"watchemgo/mockmode"
)

// AlertContext holds all the information needed to dispatch alerts across
// multiple notification channels. The alertworker builds it from the
// GetUserNotificationInfo row plus the alert row and passes it to
// NotificationService.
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
	// alert row, not from GetUserNotificationInfo.
	ServiceMessage string
	ServiceStatus  string
}

// ErrUnknownAlertType is returned by Send for an alert type with no channel
// renderer. The alertworker never dispatches such an alert; it goes through
// the normal retry/archive path.
var ErrUnknownAlertType = errors.New("unknown alert type")

// KnownAlertType reports whether kind is an alert type Send can deliver.
func KnownAlertType(kind string) bool {
	switch kind {
	case sqlc.AlertTypeDown, sqlc.AlertTypeRecovery, sqlc.AlertTypeCustom, sqlc.AlertTypeMonitoringGap:
		return true
	}
	return false
}

// channelAlerter sends alerts over one notification channel. Send renders kind
// with that channel's own templates and mention rules.
type channelAlerter interface {
	Send(ctx context.Context, kind string, ac AlertContext) error
	Enabled(ac AlertContext) bool
	Name() string
}

// smtpChannel adapts an Alerter (SMTP) to channelAlerter.
type smtpChannel struct{ a Alerter }

func (s smtpChannel) Send(ctx context.Context, kind string, ac AlertContext) error {
	switch kind {
	case sqlc.AlertTypeDown:
		return s.a.SendDownAlert(ctx, ac.MonitorName, ac.Email)
	case sqlc.AlertTypeRecovery:
		return s.a.SendRecoveryAlert(ctx, ac.MonitorName, ac.Email)
	case sqlc.AlertTypeCustom:
		return s.a.SendCustomAlert(ctx, ac.MonitorName, ac.Email, ac.ServiceStatus, ac.ServiceMessage)
	case sqlc.AlertTypeMonitoringGap:
		return s.a.SendMonitoringGapAlert(ctx, ac.MonitorName, ac.Email)
	}
	return fmt.Errorf("%w %q", ErrUnknownAlertType, kind)
}
func (s smtpChannel) Enabled(ac AlertContext) bool { return ac.NotifyEmail }
func (s smtpChannel) Name() string                 { return ChannelEmail }

// discordChannel adapts *DiscordAlerter to channelAlerter.
type discordChannel struct{ a *DiscordAlerter }

func (d discordChannel) Send(ctx context.Context, kind string, ac AlertContext) error {
	switch kind {
	case sqlc.AlertTypeDown:
		return d.a.SendDownAlert(ctx, ac.MonitorName, ac.DiscordUserID, ac.DiscordChannelID)
	case sqlc.AlertTypeRecovery:
		return d.a.SendRecoveryAlert(ctx, ac.MonitorName, ac.DiscordUserID, ac.DiscordChannelID)
	case sqlc.AlertTypeCustom:
		return d.a.SendCustomAlert(ctx, ac.MonitorName, ac.DiscordUserID, ac.DiscordChannelID, ac.ServiceStatus, ac.ServiceMessage)
	case sqlc.AlertTypeMonitoringGap:
		return d.a.send(ctx, ac.DiscordUserID, ac.DiscordChannelID, gapMessage(ac.MonitorName), false)
	}
	return fmt.Errorf("%w %q", ErrUnknownAlertType, kind)
}
func (d discordChannel) Enabled(ac AlertContext) bool { return ac.NotifyDiscord }
func (d discordChannel) Name() string                 { return ChannelDiscord }

// slackChannel adapts *SlackAlerter to channelAlerter.
type slackChannel struct{ a *SlackAlerter }

func (s slackChannel) Send(ctx context.Context, kind string, ac AlertContext) error {
	switch kind {
	case sqlc.AlertTypeDown:
		return s.a.SendDownAlert(ctx, ac.MonitorName, ac.SlackChannelID, ac.SlackBotToken)
	case sqlc.AlertTypeRecovery:
		return s.a.SendRecoveryAlert(ctx, ac.MonitorName, ac.SlackChannelID, ac.SlackBotToken)
	case sqlc.AlertTypeCustom:
		return s.a.SendCustomAlert(ctx, ac.MonitorName, ac.SlackChannelID, ac.SlackBotToken, ac.ServiceStatus, ac.ServiceMessage)
	case sqlc.AlertTypeMonitoringGap:
		return s.a.send(ctx, ac.SlackChannelID, ac.SlackBotToken, gapMessage(ac.MonitorName))
	}
	return fmt.Errorf("%w %q", ErrUnknownAlertType, kind)
}
func (s slackChannel) Enabled(ac AlertContext) bool { return ac.NotifySlack }
func (s slackChannel) Name() string                 { return ChannelSlack }

// NotificationService dispatches alerts to all configured channels.
type NotificationService struct {
	on       map[string]bool // channels turned on (features.AlertChannels)
	alerters []channelAlerter
}

// NewNotificationService creates a NotificationService with the given alerters.
// on lists the channels turned on; Send restricts every alert to them. Nil
// alerters are silently skipped.
func NewNotificationService(on map[string]bool, smtp Alerter, discord *DiscordAlerter, slack *SlackAlerter) *NotificationService {
	svc := &NotificationService{on: on}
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

// Send delivers an alert of the given kind (a sqlc.AlertType* value) to all
// enabled channels, skipping any listed in completed (already sent on a prior
// attempt). Returns the names of newly succeeded channels and a joined error
// for failures; an unknown kind returns ErrUnknownAlertType before sending.
func (s *NotificationService) Send(ctx context.Context, kind string, ac AlertContext, completed map[string]bool) (succeeded []string, err error) {
	if !KnownAlertType(kind) {
		return nil, fmt.Errorf("%w %q", ErrUnknownAlertType, kind)
	}
	ac = ac.Restrict(s.on)
	if mockmode.Enabled() {
		sw := ac.switches()
		for _, ch := range Channels {
			if *sw[ch] && !completed[ch] {
				log.Printf("MOCK ALERT channel=%s type=%s monitor=%q status=%q message=%q (no external delivery)", ch, kind, ac.MonitorName, ac.ServiceStatus, ac.ServiceMessage)
				succeeded = append(succeeded, ch)
			}
		}
		return succeeded, nil
	}
	var errs []error
	for _, a := range s.alerters {
		if completed[a.Name()] {
			log.Printf("notify: %s %s alert already sent for %q, skipping", a.Name(), kind, ac.MonitorName)
			continue
		}
		if !a.Enabled(ac) {
			continue
		}
		if sendErr := a.Send(ctx, kind, ac); sendErr != nil {
			log.Printf("notify: %s %s alert failed for %q: %v", a.Name(), kind, ac.MonitorName, sendErr)
			errs = append(errs, sendErr)
		} else {
			log.Printf("notify: %s %s alert sent for %q", a.Name(), kind, ac.MonitorName)
			succeeded = append(succeeded, a.Name())
		}
	}
	return succeeded, errors.Join(errs...)
}

func gapMessage(name string) string {
	return "DogGO monitoring gap: " + name + ". DogGO was unavailable and pings may have been missed. " +
		"This does not mean your service failed. Check the dashboard for current status and coverage details."
}
