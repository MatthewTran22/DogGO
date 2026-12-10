package notify

import (
	"context"
	"errors"
	"fmt"
	"log"
	"time"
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
	// retried or backlogged alert keeps its original time.
	OccurredAt time.Time
}

// ErrUnknownAlertType is returned by Send for an alert type with no channel
// renderer. Send returns it before sending anything; the alertworker then
// routes the alert through the normal retry/archive path.
var ErrUnknownAlertType = errors.New("unknown alert type")

// NotificationService dispatches alerts to all configured channels.
type NotificationService struct {
	on       map[string]bool    // channels turned on (features.AlertChannels)
	adapters map[string]Adapter // configured adapters, keyed by channel name
}

// NewNotificationService creates a NotificationService delivering through the
// given adapters, at most one per channel. on lists the channels turned on;
// Send restricts every alert to them. Nil adapters are skipped. An adapter for
// an unknown or already-registered channel is a wiring bug and panics.
func NewNotificationService(on map[string]bool, adapters ...Adapter) *NotificationService {
	svc := &NotificationService{on: on, adapters: map[string]Adapter{}}
	known := (&AlertContext{}).switches()
	for _, a := range adapters {
		if a == nil {
			continue
		}
		ch := a.Channel()
		if _, ok := known[ch]; !ok {
			panic(fmt.Sprintf("notify: adapter for unknown channel %q", ch))
		}
		if _, dup := svc.adapters[ch]; dup {
			panic(fmt.Sprintf("notify: two adapters for channel %q", ch))
		}
		svc.adapters[ch] = a
	}
	return svc
}

// Send delivers an alert of the given kind (a sqlc.AlertType* value) to all
// enabled channels in Channels order, skipping any listed in completed
// (already sent on a prior attempt). Returns the names of newly succeeded
// channels and a joined error for failures; an unknown kind returns
// ErrUnknownAlertType before sending.
func (s *NotificationService) Send(ctx context.Context, kind string, ac AlertContext, completed map[string]bool) (succeeded []string, err error) {
	if err := checkKind(kind); err != nil {
		return nil, err
	}
	ac = ac.Restrict(s.on)
	sw := ac.switches()
	var errs []error
	for _, ch := range Channels {
		a := s.adapters[ch]
		if a == nil {
			continue
		}
		if completed[ch] {
			log.Printf("notify: %s %s alert already sent for %q, skipping", ch, kind, ac.MonitorName)
			continue
		}
		if !*sw[ch] {
			continue
		}
		if sendErr := a.Deliver(ctx, kind, ac); sendErr != nil {
			log.Printf("notify: %s %s alert failed for %q: %v", ch, kind, ac.MonitorName, sendErr)
			errs = append(errs, sendErr)
		} else {
			log.Printf("notify: %s %s alert sent for %q", ch, kind, ac.MonitorName)
			succeeded = append(succeeded, ch)
		}
	}
	return succeeded, errors.Join(errs...)
}

// logAdapter is the mock-mode adapter: it logs the alert and delivers nothing.
type logAdapter struct{ channel string }

// LogAdapters returns one mock-mode adapter per channel. Each logs a
// "MOCK ALERT" line (the local demo's verification greps for it) instead of
// contacting the provider, so dispatch, retry tracking and channels_completed
// behave exactly as with real adapters.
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
