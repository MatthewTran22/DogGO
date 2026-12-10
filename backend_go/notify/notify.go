package notify

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"watchemgo/db/sqlc"
)

// Adapter delivers alerts over one notification channel. Deliver renders kind
// (a sqlc.AlertType* value) from ac with the channel's own templates, mention
// rules and escaping, then sends it. SMTPAlerter, DiscordAlerter, SlackAlerter
// and the mock-mode log adapter all implement it; tests can supply fakes.
type Adapter interface {
	// Channel returns the channel name (ChannelEmail, ChannelDiscord or
	// ChannelSlack) this adapter delivers to.
	Channel() string
	Deliver(ctx context.Context, kind string, ac AlertContext) error
}

// kinds lists every alert kind Send can deliver.
var kinds = []string{sqlc.AlertTypeDown, sqlc.AlertTypeRecovery, sqlc.AlertTypeCustom, sqlc.AlertTypeMonitoringGap}

// byKind holds one value per alert kind. Each channel builds its templates as
// a positional (unkeyed) byKind literal, so adding a field here fails to
// compile until every channel renders the new kind. Keep those literals
// positional; TestByKindMapsEveryKind checks get covers every entry in kinds.
type byKind[T any] struct {
	down, recovery, custom, monitoringGap T
}

// get returns the value for kind, or ErrUnknownAlertType for any other kind.
func (b byKind[T]) get(kind string) (T, error) {
	switch kind {
	case sqlc.AlertTypeDown:
		return b.down, nil
	case sqlc.AlertTypeRecovery:
		return b.recovery, nil
	case sqlc.AlertTypeCustom:
		return b.custom, nil
	case sqlc.AlertTypeMonitoringGap:
		return b.monitoringGap, nil
	}
	var zero T
	return zero, fmt.Errorf("%w %q", ErrUnknownAlertType, kind)
}

// checkKind returns ErrUnknownAlertType unless kind is a known alert kind.
func checkKind(kind string) error {
	if !slices.Contains(kinds, kind) {
		return fmt.Errorf("%w %q", ErrUnknownAlertType, kind)
	}
	return nil
}

// formatAlertTime renders when an alert happened. Templates use the alert's
// OccurredAt, never the send time, so a retried or backlogged alert still
// shows when the outage or report actually happened.
func formatAlertTime(t time.Time) string {
	return t.UTC().Format("Mon, Jan 2 2006 at 3:04 PM UTC")
}

// serviceDetail renders the status and message a monitored service reported on
// its heartbeat, omitting whichever field it left empty. At least one is always
// present — the heartbeat handler raises a custom alert only when something was
// reported. sep lets each channel supply its own line ending (SMTP needs CRLF).
//
// Both values are free text the service chose; they are rendered verbatim.
func serviceDetail(status, message, sep string) string {
	var parts []string
	if status != "" {
		parts = append(parts, "Reported status: "+status)
	}
	if message != "" {
		parts = append(parts, "Message: "+message)
	}
	return strings.Join(parts, sep)
}

// customAlertBody renders the body shared by every channel's custom alert:
// the "still sending heartbeats" line, the reported status/message, and when
// it was reported. sep is the line-joining separator — SMTP needs CRLF
// (\r\n\r\n), Discord/Slack use a bare \n\n. Each channel prepends its own
// header (which differs enough per platform — markdown, mentions, a separate
// email Subject — that it isn't worth folding in here) before sending.
func customAlertBody(monitorName, status, message string, at time.Time, sep string) string {
	return fmt.Sprintf(
		"Monitor \"%s\" is still sending heartbeats, but the service reported a problem."+sep+
			"%s"+sep+
			"Reported at: %s",
		monitorName,
		serviceDetail(status, message, sep),
		formatAlertTime(at),
	)
}

// gapMessage is the monitoring-gap text, shared by every channel.
func gapMessage(name string) string {
	return "DogGO monitoring gap: " + name + ". DogGO was unavailable and pings may have been missed. " +
		"This does not mean your service failed. Check the dashboard for current status and coverage details."
}
