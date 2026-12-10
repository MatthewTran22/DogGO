package main

// Alert delivery state machine.
//
// An alert row moves through these states:
//
//	alert_queue                              alert_history
//	┌─────────┐  dequeue   ┌────────────┐  complete   ┌───────────┐
//	│ pending │ ─────────▶ │ processing │ ──────────▶ │ completed │
//	└─────────┘            └────────────┘             └───────────┘
//	     ▲                   │        │     fail       ┌───────────┐
//	     └────── retry ──────┘        └──────────────▶ │  failed   │
//	                                                   └───────────┘
//
// Each attempt (a dequeue, or a stale-processing claim) ends in exactly one
// transition out of processing, chosen by decide from the alert's prior
// channel_results, this attempt's per-channel outcomes and whether retries
// remain. The transition queries only apply that choice.

import (
	"errors"
	"slices"
	"strings"

	"watchemgo/db/sqlc"
	"watchemgo/notify"
)

// transition is one way out of the processing state.
type transition int

const (
	// toRetry: back to pending with retry_count + 1 (RetryAlert).
	toRetry transition = iota
	// toCompleted: to alert_history as completed (CompleteAlert).
	toCompleted
	// toFailed: to alert_history as failed (FailAlertFinal).
	toFailed
)

func (t transition) String() string {
	switch t {
	case toRetry:
		return "retry"
	case toCompleted:
		return "completed"
	case toFailed:
		return "failed"
	}
	return "unknown"
}

// attempt is everything decide needs about one delivery attempt.
type attempt struct {
	// prior holds each channel's outcome from earlier attempts.
	prior map[string]notify.Outcome
	// results holds this attempt's outcome per channel tried.
	results map[string]notify.Result
	// abort is set when the attempt failed before any channel could be tried:
	// the notification-info lookup failed (transient), the alert kind is
	// unknown (permanent), or the alert was stuck in processing (transient).
	abort *notify.Result
	// retriesLeft is whether a retry is still allowed after this attempt
	// (retry_count + 1 < max_retries).
	retriesLeft bool
}

// step is decide's answer: the transition to apply and what to persist.
type step struct {
	to transition
	// channelResults is the merged channel_results to store.
	channelResults map[string]notify.Outcome
	// detail lists every channel that was not sent, and why; "" for none.
	detail string
}

// decide picks the alert's next state. It is pure: no I/O, no clock.
//
//	this attempt                              retries left   next state
//	─────────────────────────────────────────────────────────────────────
//	any channel transient (or abort transient)    yes        retry
//	otherwise, some channel ever sent              —         completed
//	otherwise, no channel applied at all           —         completed
//	otherwise (permanent / unavailable /           —         failed
//	  transient with no retries left)
//
// A channel whose prior outcome is final is never attempted again (Send skips
// it), so its prior outcome carries through unchanged.
func decide(a attempt) step {
	merged := map[string]notify.Outcome{}
	for ch, o := range a.prior {
		merged[ch] = o
	}
	for ch, r := range a.results {
		merged[ch] = r.Outcome
	}

	transientNow := a.abort != nil && a.abort.Outcome == notify.OutcomeTransient
	for _, r := range a.results {
		transientNow = transientNow || r.Outcome == notify.OutcomeTransient
	}

	s := step{channelResults: merged, detail: problems(a, merged)}
	switch {
	case transientNow && a.retriesLeft:
		s.to = toRetry
	case anySent(merged):
		s.to = toCompleted
	case len(merged) == 0 && a.abort == nil:
		s.to = toCompleted // nothing applied: no channel to deliver on
	default:
		s.to = toFailed
	}
	return s
}

func anySent(m map[string]notify.Outcome) bool {
	for _, o := range m {
		if o == notify.OutcomeSent {
			return true
		}
	}
	return false
}

// problems renders error_detail: the abort reason, then each channel that was
// not sent ("channel (outcome): error"), in notify.Channels order. A channel
// left non-sent by an earlier attempt has no error text any more; it is listed
// with its outcome only.
func problems(a attempt, merged map[string]notify.Outcome) string {
	var parts []string
	if a.abort != nil {
		parts = append(parts, string(a.abort.Outcome)+": "+a.abort.Err.Error())
	}
	for _, ch := range channelOrder(merged) {
		o := merged[ch]
		if o == notify.OutcomeSent {
			continue
		}
		if r, ok := a.results[ch]; ok && r.Err != nil {
			parts = append(parts, ch+" ("+string(o)+"): "+r.Err.Error())
		} else {
			parts = append(parts, ch+" ("+string(o)+"): on an earlier attempt")
		}
	}
	return strings.Join(parts, "; ")
}

// channelOrder returns m's channels in notify.Channels order, then any
// unrecognised names sorted, so output is deterministic.
func channelOrder(m map[string]notify.Outcome) []string {
	var known, other []string
	for _, ch := range notify.Channels {
		if _, ok := m[ch]; ok {
			known = append(known, ch)
		}
	}
	for ch := range m {
		if !slices.Contains(notify.Channels, ch) {
			other = append(other, ch)
		}
	}
	slices.Sort(other)
	return append(known, other...)
}

// priorOutcomes reads an alert's stored channel_results. Channels listed in
// the legacy channels_completed column (written by workers before migration
// 000020, e.g. after a deploy rollback) count as sent.
func priorOutcomes(alert sqlc.AlertQueue) map[string]notify.Outcome {
	prior := map[string]notify.Outcome{}
	for ch, o := range alert.ChannelResults {
		prior[ch] = notify.Outcome(o)
	}
	for _, ch := range strings.Split(alert.ChannelsCompleted, ",") {
		if ch != "" {
			prior[ch] = notify.OutcomeSent
		}
	}
	return prior
}

// finalChannels is the set Send must skip: channels whose outcome is final.
func finalChannels(prior map[string]notify.Outcome) map[string]bool {
	skip := map[string]bool{}
	for ch, o := range prior {
		if o.Final() {
			skip[ch] = true
		}
	}
	return skip
}

// toColumn converts outcomes to the channel_results column type.
func toColumn(m map[string]notify.Outcome) sqlc.ChannelResults {
	c := sqlc.ChannelResults{}
	for ch, o := range m {
		c[ch] = string(o)
	}
	return c
}

// sentChannels renders the sent channels as the legacy channels_completed
// value, kept for workers older than migration 000020.
func sentChannels(m map[string]notify.Outcome) string {
	var sent []string
	for _, ch := range channelOrder(m) {
		if m[ch] == notify.OutcomeSent {
			sent = append(sent, ch)
		}
	}
	return strings.Join(sent, ",")
}

// errStuck is the abort reason for an alert claimed after sitting in
// processing past the stale threshold (its worker died mid-attempt).
var errStuck = errors.New("stuck in processing for over 5 minutes")
