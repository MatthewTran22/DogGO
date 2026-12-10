package notify

import (
	"context"
	"errors"
	"log"
	"time"

	"watchemgo/db/sqlc"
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
	// is guaranteed non-empty. Unlike the config fields above they come from
	// the alert row, not from GetUserNotificationInfo.
	ServiceMessage string
	ServiceStatus  string

	// OccurredAt is when the alert was raised (the alert row's created_at).
	// Templates render it as "Detected at"/"Recovered at"/"Reported at", so a
	// retried or backlogged alert keeps its original time. Required: the zero
	// value renders as year 1.
	OccurredAt time.Time
}

// ErrUnknownAlertType is returned by Send for an alert type with no channel
// renderer, before anything is sent: the alert can't be delivered at all.
var ErrUnknownAlertType = errors.New("unknown alert type")

// NotificationService dispatches alerts to all configured channels.
type NotificationService struct {
	on       map[string]bool    // channels turned on (features.AlertChannels)
	adapters map[string]Adapter // configured adapters, keyed by channel name
}

// NewNotificationService creates a NotificationService delivering through the
// given adapters, one per channel. on lists the channels turned on; Send
// restricts every alert to them.
func NewNotificationService(on map[string]bool, adapters ...Adapter) *NotificationService {
	svc := &NotificationService{on: on, adapters: map[string]Adapter{}}
	for _, a := range adapters {
		svc.adapters[a.Channel()] = a
	}
	return svc
}

// Send delivers an alert of the given kind (a sqlc.AlertType* value) to all
// enabled channels in Channels order, skipping any listed in skip (their
// outcome is already final from a prior attempt). It returns this attempt's
// Result for every channel it tried or found unavailable; a channel with no
// configured adapter or that the monitor turned off is absent. Send's error is
// only ever ErrUnknownAlertType, returned before anything is sent: this alert
// kind cannot be delivered at all.
func (s *NotificationService) Send(ctx context.Context, kind string, ac AlertContext, skip map[string]bool) (map[string]Result, error) {
	if err := checkKind(kind); err != nil {
		return nil, err
	}
	ac = ac.Restrict(s.on)
	sw := ac.switches()
	results := map[string]Result{}
	for _, ch := range Channels {
		a := s.adapters[ch]
		if a == nil {
			continue
		}
		if skip[ch] {
			log.Printf("notify: %s %s alert already final for %q, skipping", ch, kind, ac.MonitorName)
			continue
		}
		if !*sw[ch] {
			continue
		}
		sendErr := a.Deliver(ctx, kind, ac)
		r := Result{Outcome: Classify(sendErr), Err: sendErr}
		results[ch] = r
		switch r.Outcome {
		case sqlc.ChannelOutcomeSent:
			log.Printf("notify: %s %s alert sent for %q", ch, kind, ac.MonitorName)
		case sqlc.ChannelOutcomeUnavailable:
			log.Printf("notify: %s %s alert unavailable for %q (no target, skipped): %v", ch, kind, ac.MonitorName, sendErr)
		default:
			log.Printf("notify: %s %s alert failed (%s) for %q: %v", ch, kind, r.Outcome, ac.MonitorName, sendErr)
		}
	}
	return results, nil
}

// logAdapter is the mock-mode adapter: it logs the alert and delivers nothing.
type logAdapter struct{ channel string }

// LogAdapters returns one mock-mode adapter per channel. Each logs a
// "MOCK ALERT" line (the local demo's verification greps for it) instead of
// contacting the provider, and always reports sent, so dispatch and the
// delivery state machine behave exactly as with real, healthy adapters.
func LogAdapters() []Adapter {
	adapters := make([]Adapter, 0, len(Channels))
	for _, ch := range Channels {
		adapters = append(adapters, logAdapter{channel: ch})
	}
	return adapters
}

func (l logAdapter) Channel() string { return l.channel }

func (l logAdapter) Deliver(_ context.Context, kind string, ac AlertContext) error {
	log.Printf("MOCK ALERT channel=%s type=%s monitor=%q status=%q message=%q (no external delivery)", l.channel, kind, ac.MonitorName, ac.ServiceStatus, ac.ServiceMessage)
	return nil
}
