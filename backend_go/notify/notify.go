package notify

import (
	"context"
	"fmt"
	"strings"
	"time"
)

// Alerter sends alert notifications for monitor state changes.
type Alerter interface {
	SendMonitoringGapAlert(ctx context.Context, monitorName, toEmail string) error
	SendDownAlert(ctx context.Context, monitorName, toEmail string) error
	SendRecoveryAlert(ctx context.Context, monitorName, toEmail string) error
	SendCustomAlert(ctx context.Context, monitorName, toEmail, status, message string) error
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
// the "still sending heartbeats" line, the reported status/message, and a
// timestamp. sep is the line-joining separator — SMTP needs CRLF (\r\n\r\n),
// Discord/Slack use a bare \n\n. Each channel prepends its own header (which
// differs enough per platform — markdown, mentions, a separate email
// Subject — that it isn't worth folding in here) before sending.
func customAlertBody(monitorName, status, message, sep string) string {
	return fmt.Sprintf(
		"Monitor \"%s\" is still sending heartbeats, but the service reported a problem."+sep+
			"%s"+sep+
			"Reported at: %s",
		monitorName,
		serviceDetail(status, message, sep),
		time.Now().UTC().Format("Mon, Jan 2 2006 at 3:04 PM UTC"),
	)
}
