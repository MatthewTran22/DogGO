package notify

import (
	"errors"
	"net/http"
	"net/textproto"

	"watchemgo/db/sqlc"
)

// Delivery outcomes are sqlc.ChannelOutcome values, defined once next to the
// other CHECK-mirroring constants because they are also what
// channel_results stores. Adapters tag their errors with one here; Send
// reports one per channel.

// Result is one channel's outcome for one attempt. Err is nil when sent.
type Result struct {
	Outcome sqlc.ChannelOutcome
	Err     error
}

// DeliveryError is an adapter error tagged with its outcome. Its message is
// the underlying error's, so error_detail reads as before classification.
type DeliveryError struct {
	Outcome sqlc.ChannelOutcome
	Err     error
}

func (e *DeliveryError) Error() string { return e.Err.Error() }
func (e *DeliveryError) Unwrap() error { return e.Err }

func transient(err error) error   { return &DeliveryError{sqlc.ChannelOutcomeTransient, err} }
func permanent(err error) error   { return &DeliveryError{sqlc.ChannelOutcomePermanent, err} }
func unavailable(err error) error { return &DeliveryError{sqlc.ChannelOutcomeUnavailable, err} }

// Classify returns the outcome of a delivery that ended with err: sent for
// nil, the tagged outcome for a DeliveryError anywhere in the chain, and
// transient for anything else.
func Classify(err error) sqlc.ChannelOutcome {
	if err == nil {
		return sqlc.ChannelOutcomeSent
	}
	var de *DeliveryError
	if errors.As(err, &de) {
		return de.Outcome
	}
	return sqlc.ChannelOutcomeTransient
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

// slackPermanentErrors are the Slack API error codes for an alert that can
// never be delivered as configured: the channel is gone or the bot can't post
// to it, or the workspace token is no longer valid. Every other code,
// including "ratelimited", is transient.
var slackPermanentErrors = map[string]bool{
	"channel_not_found": true,
	"not_in_channel":    true,
	"is_archived":       true,
	"invalid_auth":      true,
	"not_authed":        true,
	"account_inactive":  true,
	"token_revoked":     true,
	"token_expired":     true,
	"missing_scope":     true,
	"no_permission":     true,
}

// classifySlack tags an error from a Slack API call: a slackAPIError whose
// code is in slackPermanentErrors is permanent; everything else (other codes,
// non-200 HTTP such as 429/5xx, network and decode errors) is transient.
func classifySlack(err error) error {
	var apiErr *slackAPIError
	if errors.As(err, &apiErr) && slackPermanentErrors[apiErr.Code] {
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
