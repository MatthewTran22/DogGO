package notify

import (
	"context"
	"fmt"
	"net"
	"net/mail"
	"net/smtp"
	"strings"
	"time"
)

// sanitizeHeader strips CR, LF, and null bytes from a string to prevent
// email header injection (CRLF injection).
func sanitizeHeader(s string) string {
	return strings.NewReplacer("\r", "", "\n", "", "\x00", "").Replace(s)
}

// SMTPAlerter sends email alerts via SMTP.
type SMTPAlerter struct {
	host string
	port string
	user string
	pass string
	from string
}

// NewSMTPAlerter creates a new SMTP-based alerter.
func NewSMTPAlerter(host, port, user, pass, from string) *SMTPAlerter {
	return &SMTPAlerter{
		host: host,
		port: port,
		user: user,
		pass: pass,
		from: from,
	}
}

// SendDownAlert sends an email alert indicating a monitor is down.
func (s *SMTPAlerter) SendDownAlert(ctx context.Context, monitorName, toEmail string) error {
	return s.send(ctx, toEmail,
		fmt.Sprintf("dogGO Alert: %s is DOWN", sanitizeHeader(monitorName)),
		fmt.Sprintf(
			"Monitor \"%s\" has stopped sending heartbeats and has been marked as DOWN.\r\n\r\n"+
				"Detected at: %s\r\n\r\n"+
				"Please check the status of your service.\r\n",
			sanitizeHeader(monitorName),
			time.Now().UTC().Format("Mon, Jan 2 2006 at 3:04 PM UTC"),
		),
	)
}

// SendRecoveryAlert sends an email alert indicating a monitor has recovered.
func (s *SMTPAlerter) SendRecoveryAlert(ctx context.Context, monitorName, toEmail string) error {
	return s.send(ctx, toEmail,
		fmt.Sprintf("dogGO Recovery: %s is back online", sanitizeHeader(monitorName)),
		fmt.Sprintf(
			"Monitor \"%s\" is back online and sending heartbeats again.\r\n\r\n"+
				"Recovered at: %s\r\n",
			sanitizeHeader(monitorName),
			time.Now().UTC().Format("Mon, Jan 2 2006 at 3:04 PM UTC"),
		),
	)
}

// SendCustomAlert sends an email reporting a status/message the monitored
// service supplied itself. Either status or message may be empty, but not both.
//
// The reported text is interpolated into the body unsanitized, by design: it is
// free text WatchEmGo never inspects, and the body sits after the header block,
// so it cannot inject headers the way an unsanitized Subject could. Line
// endings are normalised by textproto's dot-writer inside net/smtp.
//
// The Subject is SMTP-specific (no shared header across channels here); the
// body underneath is shared with Discord/Slack via customAlertBody, with a
// trailing CRLF appended to match this alerter's other bodies.
func (s *SMTPAlerter) SendCustomAlert(ctx context.Context, monitorName, toEmail, status, message string) error {
	return s.send(ctx, toEmail,
		fmt.Sprintf("dogGO Notice: %s reported an issue", sanitizeHeader(monitorName)),
		customAlertBody(sanitizeHeader(monitorName), status, message, "\r\n\r\n")+"\r\n",
	)
}

// send composes and delivers an email via SMTP. The context is checked before
// sending; if already cancelled the send is skipped. SMTP itself doesn't
// support context cancellation, so the context only gates the pre-send check.
func (s *SMTPAlerter) send(ctx context.Context, toEmail, subject, body string) error {
	if err := ctx.Err(); err != nil {
		return fmt.Errorf("context cancelled before sending alert: %w", err)
	}
	if _, err := mail.ParseAddress(toEmail); err != nil {
		return fmt.Errorf("invalid recipient email address: %w", err)
	}

	msg := fmt.Sprintf(
		"From: %s\r\n"+
			"To: %s\r\n"+
			"Subject: %s\r\n"+
			"MIME-Version: 1.0\r\n"+
			"Content-Type: text/plain; charset=UTF-8\r\n"+
			"\r\n"+
			"%s",
		sanitizeHeader(s.from), sanitizeHeader(toEmail), subject, body,
	)

	addr := net.JoinHostPort(s.host, s.port)
	auth := smtp.PlainAuth("", s.user, s.pass, s.host)

	if err := smtp.SendMail(addr, auth, s.from, []string{toEmail}, []byte(msg)); err != nil {
		return fmt.Errorf("smtp send failed: %w", err)
	}
	return nil
}

func (s *SMTPAlerter) SendMonitoringGapAlert(ctx context.Context, monitorName, toEmail string) error {
	return s.send(ctx, toEmail, "dogGO monitoring gap: "+sanitizeHeader(monitorName), gapMessage(monitorName))
}
