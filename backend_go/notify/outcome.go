package notify

import (
	"errors"
	"net/http"
	"net/textproto"
)

// Outcome is how one channel's attempt to deliver one alert ended. The
// alertworker's delivery state machine (cmd/alertworker/delivery.go) decides
// the alert's next state from these; the values are also what
// alert_queue/alert_history.channel_results store.
type Outcome string

const (
	// OutcomeSent: the provider accepted the alert.
	OutcomeSent Outcome = "sent"
	// OutcomeTransient: the provider is unavailable right now (network error,
	// timeout, HTTP 5xx or 429, SMTP 4xx reply); a later attempt may work.
	// Errors nobody classified are transient too.
	OutcomeTransient Outcome = "transient"
	// OutcomePermanent: the alert can never be delivered as configured
	// (Discord 400/401/403/404, Slack channel_not_found/invalid_auth/...,
	// SMTP 5xx reply, unknown alert kind). Retrying cannot help.
	OutcomePermanent Outcome = "permanent"
	// OutcomeUnavailable: the monitor has no target on this channel (Discord
	// with no channel and no linked Discord user, Slack with no bot token).
	// Nothing was attempted.
	OutcomeUnavailable Outcome = "unavailable"
)

// Final reports whether o ends the channel's delivery: every outcome except
// transient. A channel with a final outcome is skipped on later attempts.
func (o Outcome) Final() bool { return o != OutcomeTransient }

// Result is one channel's outcome for one attempt. Err is nil when sent.
type Result struct {
	Outcome Outcome
	Err     error
}

// DeliveryError is an adapter error tagged with its outcome. Its message is
// the underlying error's, so error_detail reads as before classification.
type DeliveryError struct {
	Outcome Outcome
	Err     error
}

func (e *DeliveryError) Error() string { return e.Err.Error() }
func (e *DeliveryError) Unwrap() error { return e.Err }

func transient(err error) error   { return &DeliveryError{OutcomeTransient, err} }
func permanent(err error) error   { return &DeliveryError{OutcomePermanent, err} }
func unavailable(err error) error { return &DeliveryError{OutcomeUnavailable, err} }

// Classify returns the outcome of a delivery that ended with err: sent for
// nil, the tagged outcome for a DeliveryError anywhere in the chain, and
// transient for anything else.
func Classify(err error) Outcome {
	if err == nil {
		return OutcomeSent
	}
	var de *DeliveryError
	if errors.As(err, &de) {
		return de.Outcome
	}
	return OutcomeTransient
}

// classifyDiscordStatus tags an error from a Discord API call by its HTTP
// status (0 when no response arrived). Only 400/401/403/404 are permanent —
// bad request, revoked bot token, missing access, deleted channel or user;
// 429, 5xx, network errors and any other status stay transient so an
// unexpected reply never drops an alert early.
func classifyDiscordStatus(status int, err error) error {
	switch status {
	case http.StatusBadRequest, http.StatusUnauthorized, http.StatusForbidden, http.StatusNotFound:
		return permanent(err)
	}
	return transient(err)
}

// classifySMTP tags an SMTP send error: a 5xx reply is permanent (the server
// rejected the message or recipient), everything else, including a 4xx reply
// and network errors, is transient.
func classifySMTP(err error) error {
	var te *textproto.Error
	if errors.As(err, &te) && te.Code >= 500 && te.Code < 600 {
		return permanent(err)
	}
	return transient(err)
}
