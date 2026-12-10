package main

import (
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"

	"watchemgo/db/sqlc"
	"watchemgo/notify"
)

// Shorthands for the table below.
const (
	sent        = notify.OutcomeSent
	transient   = notify.OutcomeTransient
	permanent   = notify.OutcomePermanent
	unavailable = notify.OutcomeUnavailable
)

func ok() notify.Result { return notify.Result{Outcome: sent} }
func fail(o notify.Outcome, msg string) notify.Result {
	return notify.Result{Outcome: o, Err: errors.New(msg)}
}

type outcomes = map[string]notify.Outcome
type results = map[string]notify.Result

// TestDecide covers every transition of the delivery state machine.
func TestDecide(t *testing.T) {
	for _, tc := range []struct {
		name        string
		prior       outcomes
		results     results
		abort       *notify.Result
		retriesLeft bool

		want        transition
		wantResults outcomes
		wantDetail  string
	}{
		{
			name:        "all sent completes",
			results:     results{"email": ok(), "discord": ok()},
			retriesLeft: true,
			want:        toCompleted,
			wantResults: outcomes{"email": sent, "discord": sent},
		},
		{
			name:        "sent + transient with retries left retries",
			results:     results{"email": ok(), "discord": fail(transient, "status 503")},
			retriesLeft: true,
			want:        toRetry,
			wantResults: outcomes{"email": sent, "discord": transient},
			wantDetail:  "discord (transient): status 503",
		},
		{
			name:        "sent + transient out of retries completes",
			results:     results{"email": ok(), "discord": fail(transient, "status 503")},
			want:        toCompleted,
			wantResults: outcomes{"email": sent, "discord": transient},
			wantDetail:  "discord (transient): status 503",
		},
		{
			name:        "all transient with retries left retries",
			results:     results{"email": fail(transient, "421 busy")},
			retriesLeft: true,
			want:        toRetry,
			wantResults: outcomes{"email": transient},
			wantDetail:  "email (transient): 421 busy",
		},
		{
			name:        "all transient out of retries fails",
			results:     results{"email": fail(transient, "421 busy"), "slack": fail(transient, "ratelimited")},
			want:        toFailed,
			wantResults: outcomes{"email": transient, "slack": transient},
			wantDetail:  "email (transient): 421 busy; slack (transient): ratelimited",
		},
		{
			name:        "permanent only fails at once, retries left or not",
			results:     results{"discord": fail(permanent, "status 403")},
			retriesLeft: true,
			want:        toFailed,
			wantResults: outcomes{"discord": permanent},
			wantDetail:  "discord (permanent): status 403",
		},
		{
			name:        "sent + permanent completes",
			results:     results{"email": ok(), "slack": fail(permanent, "channel_not_found")},
			retriesLeft: true,
			want:        toCompleted,
			wantResults: outcomes{"email": sent, "slack": permanent},
			wantDetail:  "slack (permanent): channel_not_found",
		},
		{
			name:        "permanent + transient with retries left retries the transient one",
			results:     results{"discord": fail(permanent, "status 404"), "slack": fail(transient, "timeout")},
			retriesLeft: true,
			want:        toRetry,
			wantResults: outcomes{"discord": permanent, "slack": transient},
			wantDetail:  "discord (permanent): status 404; slack (transient): timeout",
		},
		{
			name:        "unavailable only fails",
			results:     results{"discord": fail(unavailable, "no target")},
			retriesLeft: true,
			want:        toFailed,
			wantResults: outcomes{"discord": unavailable},
			wantDetail:  "discord (unavailable): no target",
		},
		{
			name:        "sent + unavailable completes",
			results:     results{"email": ok(), "slack": fail(unavailable, "no bot token")},
			want:        toCompleted,
			wantResults: outcomes{"email": sent, "slack": unavailable},
			wantDetail:  "slack (unavailable): no bot token",
		},
		{
			name:        "prior final results carry over; earlier sent completes",
			prior:       outcomes{"email": sent, "discord": permanent},
			results:     results{"slack": ok()},
			retriesLeft: true,
			want:        toCompleted,
			wantResults: outcomes{"email": sent, "discord": permanent, "slack": sent},
			wantDetail:  "discord (permanent): on an earlier attempt",
		},
		{
			name:        "prior sent, retried channel still transient out of retries completes",
			prior:       outcomes{"email": sent, "discord": transient},
			results:     results{"discord": fail(transient, "status 502")},
			want:        toCompleted,
			wantResults: outcomes{"email": sent, "discord": transient},
			wantDetail:  "discord (transient): status 502",
		},
		{
			name:        "prior transient overwritten by sent",
			prior:       outcomes{"discord": transient},
			results:     results{"discord": ok()},
			retriesLeft: true,
			want:        toCompleted,
			wantResults: outcomes{"discord": sent},
		},
		{
			name:        "no channel applicable completes",
			results:     results{},
			retriesLeft: true,
			want:        toCompleted,
			wantResults: outcomes{},
		},
		{
			name:        "unknown kind fails now despite retries left",
			abort:       &notify.Result{Outcome: permanent, Err: errors.New(`unknown alert type "bogus"`)},
			retriesLeft: true,
			want:        toFailed,
			wantResults: outcomes{},
			wantDetail:  `permanent: unknown alert type "bogus"`,
		},
		{
			name:        "info lookup error with retries left retries",
			abort:       &notify.Result{Outcome: transient, Err: errors.New("db down")},
			retriesLeft: true,
			want:        toRetry,
			wantResults: outcomes{},
			wantDetail:  "transient: db down",
		},
		{
			name:        "info lookup error out of retries fails",
			abort:       &notify.Result{Outcome: transient, Err: errors.New("db down")},
			want:        toFailed,
			wantResults: outcomes{},
			wantDetail:  "transient: db down",
		},
		{
			name:        "abort out of retries after an earlier send completes",
			prior:       outcomes{"email": sent},
			abort:       &notify.Result{Outcome: transient, Err: errStuck},
			want:        toCompleted,
			wantResults: outcomes{"email": sent},
			wantDetail:  "transient: " + errStuck.Error(),
		},
		{
			name:        "stuck in processing with retries left retries, keeping prior results",
			prior:       outcomes{"email": sent, "discord": transient},
			abort:       &notify.Result{Outcome: transient, Err: errStuck},
			retriesLeft: true,
			want:        toRetry,
			wantResults: outcomes{"email": sent, "discord": transient},
			wantDetail:  "transient: " + errStuck.Error() + "; discord (transient): on an earlier attempt",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := decide(attempt{prior: tc.prior, results: tc.results, abort: tc.abort, retriesLeft: tc.retriesLeft})
			assert.Equal(t, tc.want, got.to, "transition")
			assert.Equal(t, tc.wantResults, got.channelResults, "channel_results")
			assert.Equal(t, tc.wantDetail, got.detail, "error_detail")
		})
	}
}

// decide must not mutate its inputs: the alert's prior map is reused by the
// caller (for the skip set).
func TestDecideDoesNotMutatePrior(t *testing.T) {
	prior := outcomes{"email": sent}
	decide(attempt{prior: prior, results: results{"discord": ok()}})
	assert.Equal(t, outcomes{"email": sent}, prior)
}

func TestPriorOutcomes(t *testing.T) {
	for _, tc := range []struct {
		name   string
		alert  sqlc.AlertQueue
		expect outcomes
	}{
		{"empty", sqlc.AlertQueue{}, outcomes{}},
		{"channel_results", sqlc.AlertQueue{ChannelResults: sqlc.ChannelResults{"email": "sent", "discord": "permanent"}}, outcomes{"email": sent, "discord": permanent}},
		{
			"legacy channels_completed counts as sent and wins",
			sqlc.AlertQueue{ChannelsCompleted: ",email,slack,", ChannelResults: sqlc.ChannelResults{"slack": "transient"}},
			outcomes{"email": sent, "slack": sent},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.expect, priorOutcomes(tc.alert))
		})
	}
}

func TestFinalChannels(t *testing.T) {
	assert.Equal(t,
		map[string]bool{"email": true, "discord": true, "slack": true},
		finalChannels(outcomes{"email": sent, "discord": permanent, "slack": unavailable, "other": transient}),
	)
}

func TestSentChannelsAndColumn(t *testing.T) {
	m := outcomes{"slack": sent, "discord": transient, "email": sent, "zz": sent}
	assert.Equal(t, "email,slack,zz", sentChannels(m), "notify.Channels order, then unknown names sorted")
	assert.Equal(t, sqlc.ChannelResults{"slack": "sent", "discord": "transient", "email": "sent", "zz": "sent"}, toColumn(m))
	assert.Equal(t, sqlc.ChannelResults{}, toColumn(nil))
	assert.Equal(t, "", sentChannels(nil))
}

func TestTransitionString(t *testing.T) {
	assert.Equal(t, "retry", toRetry.String())
	assert.Equal(t, "completed", toCompleted.String())
	assert.Equal(t, "failed", toFailed.String())
	assert.Equal(t, "unknown", transition(99).String())
}
