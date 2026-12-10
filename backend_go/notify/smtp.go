package notify

import (
	"context"
	"fmt"
	"net"
	"net/mail"
	"net/smtp"
	"strings"
)

// sanitizeHeader strips CR, LF, and null bytes from a string to prevent
// email header injection (CRLF injection).
func sanitizeHeader(s string) string {
	return strings.NewReplacer("\r", "", "\n", "", "\x00", "").Replace(s)
}

// sendMail is smtp.SendMail; tests replace it to return SMTP replies.
var sendMail = smtp.SendMail

// SMTPAlerter is the email Adapter: it sends alerts via SMTP.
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

// email is one rendered alert email.
type email struct{ subject, body string }

// smtpTemplates renders each alert kind as an email. Monitor names pass
// through sanitizeHeader wherever they reach the Subject.
//
// The custom alert's reported text is interpolated into the body unsanitized,
// by design: it is free text WatchEmGo never inspects, and the body sits after
// the header block, so it cannot inject headers the way an unsanitized Subject
// could. Line endings are normalised by textproto's dot-writer inside net/smtp.
var smtpTemplates = byKind[func(ac AlertContext) email]{
	func(ac AlertContext) email { // down
		name := sanitizeHeader(ac.MonitorName)
		return email{
			"dogGO Alert: " + name + " is DOWN",
			fmt.Sprintf(
				"Monitor \"%s\" has stopped sending heartbeats and has been marked as DOWN.\r\n\r\n"+
					"Detected at: %s\r\n\r\n"+
					"Please check the status of your service.\r\n",
				name, formatAlertTime(ac.OccurredAt),
			),
		}
	},
	func(ac AlertContext) email { // recovery
		name := sanitizeHeader(ac.MonitorName)
		return email{
			"dogGO Recovery: " + name + " is back online",
			fmt.Sprintf(
				"Monitor \"%s\" is back online and sending heartbeats again.\r\n\r\n"+
					"Recovered at: %s\r\n",
				name, formatAlertTime(ac.OccurredAt),
			),
		}
	},
	func(ac AlertContext) email { // custom
		name := sanitizeHeader(ac.MonitorName)
		return email{
			"dogGO Notice: " + name + " reported an issue",
			customAlertBody(name, ac.ServiceStatus, ac.ServiceMessage, ac.OccurredAt, "\r\n\r\n") + "\r\n",
		}
	},
	func(ac AlertContext) email { // monitoring gap
		return email{"dogGO monitoring gap: " + sanitizeHeader(ac.MonitorName), gapMessage(ac.MonitorName)}
	},
}

// Channel returns ChannelEmail.
func (s *SMTPAlerter) Channel() string { return ChannelEmail }

// Deliver emails a kind alert to ac.Email.
func (s *SMTPAlerter) Deliver(ctx context.Context, kind string, ac AlertContext) error {
	render, err := smtpTemplates.get(kind)
	if err != nil {
		return permanent(err)
	}
	m := render(ac)
	return s.send(ctx, ac.Email, m.subject, m.body)
}

// send composes and delivers an email via SMTP. The context is checked before
// sending; if already cancelled the send is skipped. SMTP itself doesn't
// support context cancellation, so the context only gates the pre-send check.
func (s *SMTPAlerter) send(ctx context.Context, toEmail, subject, body string) error {
	if err := ctx.Err(); err != nil {
		return transient(fmt.Errorf("context cancelled before sending alert: %w", err))
	}
	if _, err := mail.ParseAddress(toEmail); err != nil {
		return permanent(fmt.Errorf("invalid recipient email address: %w", err))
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

	if err := sendMail(addr, auth, s.from, []string{toEmail}, []byte(msg)); err != nil {
		return classifySMTP(fmt.Errorf("smtp send failed: %w", err))
	}
	return nil
}
