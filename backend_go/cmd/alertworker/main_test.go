package main

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/prometheus/client_golang/prometheus"
	dto "github.com/prometheus/client_model/go"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"watchemgo/db/sqlc"
	"watchemgo/metrics"
	"watchemgo/notify"
)

// ---------------------------------------------------------------------------
// Mock AlertQuerier
// ---------------------------------------------------------------------------

type mockAlertQuerier struct {
	getUserNotificationInfoFn func(ctx context.Context, id uuid.UUID) (sqlc.GetUserNotificationInfoRow, error)
	completeAlertFn           func(ctx context.Context, arg sqlc.CompleteAlertParams) (int64, error)
	retryAlertFn              func(ctx context.Context, arg sqlc.RetryAlertParams) (int64, error)
	failAlertFinalFn          func(ctx context.Context, arg sqlc.FailAlertFinalParams) (int64, error)
	dequeueAlertsFn           func(ctx context.Context, arg sqlc.DequeueAlertsParams) ([]sqlc.AlertQueue, error)
	claimStaleProcessingFn    func(ctx context.Context, batchSize int32) ([]sqlc.AlertQueue, error)

	// Call tracking
	mu                  sync.Mutex
	completeAlertCalls  []sqlc.CompleteAlertParams
	retryAlertCalls     []sqlc.RetryAlertParams
	failAlertFinalCalls []sqlc.FailAlertFinalParams
}

func newMockAlertQuerier() *mockAlertQuerier {
	return &mockAlertQuerier{
		getUserNotificationInfoFn: func(_ context.Context, _ uuid.UUID) (sqlc.GetUserNotificationInfoRow, error) {
			return sqlc.GetUserNotificationInfoRow{
				MonitorName: "test-monitor",
				Email:       "user@example.com",
				NotifyEmail: true,
			}, nil
		},
		completeAlertFn:        func(context.Context, sqlc.CompleteAlertParams) (int64, error) { return 1, nil },
		retryAlertFn:           func(context.Context, sqlc.RetryAlertParams) (int64, error) { return 1, nil },
		failAlertFinalFn:       func(context.Context, sqlc.FailAlertFinalParams) (int64, error) { return 1, nil },
		dequeueAlertsFn:        func(context.Context, sqlc.DequeueAlertsParams) ([]sqlc.AlertQueue, error) { return nil, nil },
		claimStaleProcessingFn: func(context.Context, int32) ([]sqlc.AlertQueue, error) { return nil, nil },
	}
}

func (m *mockAlertQuerier) GetUserNotificationInfo(ctx context.Context, id uuid.UUID) (sqlc.GetUserNotificationInfoRow, error) {
	return m.getUserNotificationInfoFn(ctx, id)
}

func (m *mockAlertQuerier) CompleteAlert(ctx context.Context, arg sqlc.CompleteAlertParams) (int64, error) {
	m.mu.Lock()
	m.completeAlertCalls = append(m.completeAlertCalls, arg)
	m.mu.Unlock()
	return m.completeAlertFn(ctx, arg)
}

func (m *mockAlertQuerier) RetryAlert(ctx context.Context, arg sqlc.RetryAlertParams) (int64, error) {
	m.mu.Lock()
	m.retryAlertCalls = append(m.retryAlertCalls, arg)
	m.mu.Unlock()
	return m.retryAlertFn(ctx, arg)
}

func (m *mockAlertQuerier) FailAlertFinal(ctx context.Context, arg sqlc.FailAlertFinalParams) (int64, error) {
	m.mu.Lock()
	m.failAlertFinalCalls = append(m.failAlertFinalCalls, arg)
	m.mu.Unlock()
	return m.failAlertFinalFn(ctx, arg)
}

func (m *mockAlertQuerier) DequeueAlerts(ctx context.Context, arg sqlc.DequeueAlertsParams) ([]sqlc.AlertQueue, error) {
	return m.dequeueAlertsFn(ctx, arg)
}

func (m *mockAlertQuerier) ClaimStaleProcessing(ctx context.Context, batchSize int32) ([]sqlc.AlertQueue, error) {
	return m.claimStaleProcessingFn(ctx, batchSize)
}

// transitions counts the transition queries applied: exactly one per attempt.
func (m *mockAlertQuerier) transitions() int {
	return len(m.completeAlertCalls) + len(m.retryAlertCalls) + len(m.failAlertFinalCalls)
}

// ---------------------------------------------------------------------------
// Mock Notifier
// ---------------------------------------------------------------------------

type sendFunc func(ctx context.Context, ac notify.AlertContext, skip map[string]bool) (map[string]notify.Result, error)

// mockNotifier records each dispatch by alert type. sendFn overrides the
// result for a type; unset types report "email" as sent.
type mockNotifier struct {
	mu     sync.Mutex
	sendFn map[string]sendFunc
	calls  map[string]int

	// lastContext and lastSkip record the most recent dispatch, so tests can
	// assert what was threaded through.
	lastContext notify.AlertContext
	lastSkip    map[string]bool
}

func newMockNotifier() *mockNotifier {
	return &mockNotifier{sendFn: map[string]sendFunc{}, calls: map[string]int{}}
}

func (m *mockNotifier) Send(ctx context.Context, kind string, ac notify.AlertContext, skip map[string]bool) (map[string]notify.Result, error) {
	m.mu.Lock()
	m.calls[kind]++
	m.lastContext = ac
	m.lastSkip = skip
	m.mu.Unlock()
	if fn := m.sendFn[kind]; fn != nil {
		return fn(ctx, ac, skip)
	}
	return map[string]notify.Result{"email": ok()}, nil
}

// returning makes a sendFunc that always reports r.
func returning(r map[string]notify.Result, err error) sendFunc {
	return func(context.Context, notify.AlertContext, map[string]bool) (map[string]notify.Result, error) {
		return r, err
	}
}

// ---------------------------------------------------------------------------
// Helpers
// ---------------------------------------------------------------------------

func makeAlert(alertType string, retryCount, maxRetries int32) sqlc.AlertQueue {
	return sqlc.AlertQueue{
		ID:         uuid.New(),
		MonitorID:  uuid.New(),
		AlertType:  alertType,
		Status:     "processing",
		RetryCount: retryCount,
		MaxRetries: maxRetries,
	}
}

// counterValue reads a counter's current value.
func counterValue(c prometheus.Counter) float64 {
	m := &dto.Metric{}
	if err := c.Write(m); err != nil {
		panic(err)
	}
	return m.GetCounter().GetValue()
}

// sentNames lists the channels results reports as sent, in notify.Channels order.
func sentNames(results map[string]notify.Result) []string {
	names := []string{}
	for _, ch := range notify.Channels {
		if r, ok := results[ch]; ok && r.Outcome == sqlc.ChannelOutcomeSent {
			names = append(names, ch)
		}
	}
	return names
}

// ---------------------------------------------------------------------------
// Tests: dispatchAlert
// ---------------------------------------------------------------------------

// TestDispatchAlert_EveryTypeAndOutcome runs every alert type through the
// main transitions: each type is sent to exactly its own notifier path, the
// attempt's outcomes are persisted, and exactly one transition is applied.
func TestDispatchAlert_EveryTypeAndOutcome(t *testing.T) {
	kinds := []string{sqlc.AlertTypeDown, sqlc.AlertTypeRecovery, sqlc.AlertTypeCustom, sqlc.AlertTypeMonitoringGap}
	cases := []struct {
		name       string
		retryCount int32
		results    map[string]notify.Result
		check      func(t *testing.T, q *mockAlertQuerier, alert sqlc.AlertQueue)
	}{
		{"all sent completes", 0, map[string]notify.Result{"email": ok()}, func(t *testing.T, q *mockAlertQuerier, alert sqlc.AlertQueue) {
			require.Len(t, q.completeAlertCalls, 1)
			c := q.completeAlertCalls[0]
			assert.Equal(t, alert.ID, c.ID)
			assert.Equal(t, sqlc.ChannelResults{"email": "sent"}, c.ChannelResults)
			assert.False(t, c.ErrorDetail.Valid, "nothing to report")
		}},
		{"sent + transient retries, persisting results", 0, map[string]notify.Result{"email": ok(), "discord": fail(transient, "discord API error (status 500)")}, func(t *testing.T, q *mockAlertQuerier, alert sqlc.AlertQueue) {
			require.Len(t, q.retryAlertCalls, 1)
			r := q.retryAlertCalls[0]
			assert.Equal(t, alert.ID, r.ID)
			assert.Equal(t, sqlc.ChannelResults{"email": "sent", "discord": "transient"}, r.ChannelResults)
			assert.Equal(t, "email", r.ChannelsCompleted, "legacy column mirrors the sent channels")
			assert.Equal(t, "discord (transient): discord API error (status 500)", r.ErrorDetail.String)
		}},
		{"transient on the last attempt fails", 2, map[string]notify.Result{"email": fail(transient, "421 try later")}, func(t *testing.T, q *mockAlertQuerier, alert sqlc.AlertQueue) {
			require.Len(t, q.failAlertFinalCalls, 1)
			f := q.failAlertFinalCalls[0]
			assert.Equal(t, alert.ID, f.ID)
			assert.Equal(t, sqlc.ChannelResults{"email": "transient"}, f.ChannelResults)
			assert.Equal(t, "email (transient): 421 try later", f.ErrorDetail.String)
		}},
		{"permanent fails on the first attempt", 0, map[string]notify.Result{"email": fail(permanent, "550 no such user")}, func(t *testing.T, q *mockAlertQuerier, _ sqlc.AlertQueue) {
			require.Len(t, q.failAlertFinalCalls, 1)
			assert.Equal(t, sqlc.ChannelResults{"email": "permanent"}, q.failAlertFinalCalls[0].ChannelResults)
		}},
	}
	for _, kind := range kinds {
		for _, tc := range cases {
			t.Run(kind+"/"+tc.name, func(t *testing.T) {
				q := newMockAlertQuerier()
				n := newMockNotifier()
				n.sendFn[kind] = returning(tc.results, nil)
				alert := makeAlert(kind, tc.retryCount, 3)

				dispatchAlert(context.Background(), q, n, alert)

				assert.Equal(t, map[string]int{kind: 1}, n.calls, "only the alert's own type is dispatched, once")
				assert.Equal(t, 1, q.transitions(), "exactly one transition")
				tc.check(t, q, alert)
			})
		}
	}
}

// A failed notification-info lookup is a transient attempt: nothing is sent.
func TestDispatchAlert_GetUserNotificationInfoFailure(t *testing.T) {
	for _, tc := range []struct {
		name       string
		retryCount int32
		retried    bool
	}{
		{"retries left", 0, true},
		{"last attempt fails", 2, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			q := newMockAlertQuerier()
			q.getUserNotificationInfoFn = func(context.Context, uuid.UUID) (sqlc.GetUserNotificationInfoRow, error) {
				return sqlc.GetUserNotificationInfoRow{}, errors.New("db connection lost")
			}
			n := newMockNotifier()

			dispatchAlert(context.Background(), q, n, makeAlert(sqlc.AlertTypeDown, tc.retryCount, 3))

			assert.Empty(t, n.calls, "should not attempt dispatch")
			assert.Equal(t, 1, q.transitions())
			if tc.retried {
				require.Len(t, q.retryAlertCalls, 1)
				assert.Equal(t, "transient: load notification info: db connection lost", q.retryAlertCalls[0].ErrorDetail.String)
			} else {
				require.Len(t, q.failAlertFinalCalls, 1)
				assert.Contains(t, q.failAlertFinalCalls[0].ErrorDetail.String, "db connection lost")
			}
		})
	}
}

// recordingAdapter is a notify.Adapter that records what it delivers. The
// first failures attempts return err (a transient error when nil).
type recordingAdapter struct {
	channel  string
	failures int
	err      error
	kinds    []string
	contexts []notify.AlertContext
}

func (r *recordingAdapter) Channel() string { return r.channel }

func (r *recordingAdapter) Deliver(_ context.Context, kind string, ac notify.AlertContext) error {
	r.kinds = append(r.kinds, kind)
	r.contexts = append(r.contexts, ac)
	if len(r.kinds) <= r.failures {
		if r.err != nil {
			return r.err
		}
		return errors.New("smtp: temporary failure")
	}
	return nil
}

// An unknown alert type is rejected by the real NotificationService before
// any adapter runs. It is permanent: archived as failed on the first attempt.
func TestDispatchAlert_UnknownAlertTypeFailsNow(t *testing.T) {
	email := &recordingAdapter{channel: notify.ChannelEmail}
	svc := notify.NewNotificationService(allChannels, email)
	q := newMockAlertQuerier()

	dispatchAlert(context.Background(), q, svc, makeAlert("invalid_type", 0, 3))

	assert.Empty(t, email.kinds, "nothing is sent for an unknown type")
	assert.Empty(t, q.retryAlertCalls, "no pointless retries")
	assert.Empty(t, q.completeAlertCalls)
	require.Len(t, q.failAlertFinalCalls, 1)
	assert.Equal(t, `permanent: unknown alert type "invalid_type"`, q.failAlertFinalCalls[0].ErrorDetail.String)
}

// A retried alert is rendered with the time it was raised (the row's
// created_at), not the time of the attempt; the retry skips nothing because
// the failure was transient.
func TestDispatchAlert_RetryKeepsOriginalAlertTime(t *testing.T) {
	email := &recordingAdapter{channel: notify.ChannelEmail, failures: 1}
	svc := notify.NewNotificationService(allChannels, email)
	q := newMockAlertQuerier()
	alert := makeAlert(sqlc.AlertTypeDown, 0, 3)
	alert.CreatedAt = time.Now().Add(-3 * time.Hour).Truncate(time.Second)

	dispatchAlert(context.Background(), q, svc, alert)
	require.Len(t, q.retryAlertCalls, 1, "first attempt fails transiently and is retried")

	alert.RetryCount++
	alert.ChannelResults = q.retryAlertCalls[0].ChannelResults
	dispatchAlert(context.Background(), q, svc, alert)
	require.Len(t, q.completeAlertCalls, 1)
	assert.Equal(t, sqlc.ChannelResults{"email": "sent"}, q.completeAlertCalls[0].ChannelResults)

	require.Len(t, email.contexts, 2)
	for _, ac := range email.contexts {
		assert.True(t, ac.OccurredAt.Equal(alert.CreatedAt), "rendered time is the alert's created_at")
	}
}

// Through the real service: a permanent channel is not retried while a
// transient one is, and the next attempt only re-sends the transient one.
func TestDispatchAlert_RealServiceRetriesOnlyTransientChannels(t *testing.T) {
	email := &recordingAdapter{channel: notify.ChannelEmail}
	discord := &recordingAdapter{channel: notify.ChannelDiscord, failures: 1}
	slack := &recordingAdapter{channel: notify.ChannelSlack, failures: 99, err: &notify.DeliveryError{Outcome: sqlc.ChannelOutcomePermanent, Err: errors.New("slack API error: channel_not_found")}}
	svc := notify.NewNotificationService(allChannels, email, discord, slack)
	q := newMockAlertQuerier()
	q.getUserNotificationInfoFn = func(context.Context, uuid.UUID) (sqlc.GetUserNotificationInfoRow, error) {
		return sqlc.GetUserNotificationInfoRow{MonitorName: "m", Email: "a@b.c", NotifyEmail: true, NotifyDiscord: true, NotifySlack: true}, nil
	}
	alert := makeAlert(sqlc.AlertTypeDown, 0, 3)

	dispatchAlert(context.Background(), q, svc, alert)
	require.Len(t, q.retryAlertCalls, 1)
	assert.Equal(t, sqlc.ChannelResults{"email": "sent", "discord": "transient", "slack": "permanent"}, q.retryAlertCalls[0].ChannelResults)

	alert.RetryCount++
	alert.ChannelResults = q.retryAlertCalls[0].ChannelResults
	alert.ChannelsCompleted = q.retryAlertCalls[0].ChannelsCompleted
	dispatchAlert(context.Background(), q, svc, alert)

	assert.Len(t, email.kinds, 1, "sent channel is not re-sent")
	assert.Len(t, discord.kinds, 2, "transient channel is retried")
	assert.Len(t, slack.kinds, 1, "permanent channel is not retried")
	require.Len(t, q.completeAlertCalls, 1)
	assert.Equal(t, sqlc.ChannelResults{"email": "sent", "discord": "sent", "slack": "permanent"}, q.completeAlertCalls[0].ChannelResults)
	assert.Equal(t, "slack (permanent): on an earlier attempt", q.completeAlertCalls[0].ErrorDetail.String)
}

// The skip set passed to Send holds exactly the channels whose outcome is
// final, including those listed only in the legacy channels_completed column.
func TestDispatchAlert_SkipsFinalChannels(t *testing.T) {
	q := newMockAlertQuerier()
	n := newMockNotifier()
	n.sendFn[sqlc.AlertTypeDown] = returning(map[string]notify.Result{"slack": ok()}, nil)
	alert := makeAlert(sqlc.AlertTypeDown, 1, 3)
	alert.ChannelResults = sqlc.ChannelResults{"discord": "unavailable", "slack": "transient"}
	alert.ChannelsCompleted = "email"

	dispatchAlert(context.Background(), q, n, alert)

	assert.Equal(t, map[string]bool{"email": true, "discord": true}, n.lastSkip)
	require.Len(t, q.completeAlertCalls, 1)
	assert.Equal(t, sqlc.ChannelResults{"email": "sent", "discord": "unavailable", "slack": "sent"}, q.completeAlertCalls[0].ChannelResults)
}

// No channel applicable (none configured or all turned off) completes as before.
func TestDispatchAlert_NoChannelApplicableCompletes(t *testing.T) {
	q := newMockAlertQuerier()
	n := newMockNotifier()
	n.sendFn[sqlc.AlertTypeDown] = returning(map[string]notify.Result{}, nil)

	dispatchAlert(context.Background(), q, n, makeAlert(sqlc.AlertTypeDown, 0, 3))

	require.Len(t, q.completeAlertCalls, 1)
	assert.Equal(t, sqlc.ChannelResults{}, q.completeAlertCalls[0].ChannelResults)
}

// Every channel outcome of an attempt is counted once.
func TestDispatchAlert_CountsChannelOutcomes(t *testing.T) {
	counter := func(ch string, o sqlc.ChannelOutcome) float64 {
		return counterValue(metrics.AlertChannelOutcomesTotal.WithLabelValues(ch, string(o)))
	}
	beforeSent, beforeUnavailable := counter("email", sent), counter("discord", unavailable)

	q := newMockAlertQuerier()
	n := newMockNotifier()
	n.sendFn[sqlc.AlertTypeDown] = returning(map[string]notify.Result{"email": ok(), "discord": fail(unavailable, "no target")}, nil)
	dispatchAlert(context.Background(), q, n, makeAlert(sqlc.AlertTypeDown, 0, 3))

	assert.Equal(t, beforeSent+1, counter("email", sent))
	assert.Equal(t, beforeUnavailable+1, counter("discord", unavailable))
}

// ---------------------------------------------------------------------------
// Tests: apply
// ---------------------------------------------------------------------------

// apply survives every query error and the "already moved" (0 rows) case, and
// only counts processed/failed when a row actually moved.
func TestApply_QueryResults(t *testing.T) {
	processed := func() float64 {
		return counterValue(metrics.AlertsProcessedTotal.WithLabelValues(sqlc.AlertTypeDown))
	}
	failed := func() float64 { return counterValue(metrics.AlertsFailedTotal) }

	for _, tc := range []struct {
		name          string
		to            transition
		n             int64
		err           error
		wantProcessed float64
		wantFailed    float64
	}{
		{"retry ok", toRetry, 1, nil, 0, 0},
		{"retry error", toRetry, 0, errors.New("db"), 0, 0},
		{"retry already moved", toRetry, 0, nil, 0, 0},
		{"complete ok", toCompleted, 1, nil, 1, 0},
		{"complete error", toCompleted, 0, errors.New("db"), 0, 0},
		{"complete already moved", toCompleted, 0, nil, 0, 0},
		{"fail ok", toFailed, 1, nil, 0, 1},
		{"fail error", toFailed, 0, errors.New("db"), 0, 0},
		{"fail already moved", toFailed, 0, nil, 0, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			q := newMockAlertQuerier()
			q.retryAlertFn = func(context.Context, sqlc.RetryAlertParams) (int64, error) { return tc.n, tc.err }
			q.completeAlertFn = func(context.Context, sqlc.CompleteAlertParams) (int64, error) { return tc.n, tc.err }
			q.failAlertFinalFn = func(context.Context, sqlc.FailAlertFinalParams) (int64, error) { return tc.n, tc.err }
			p0, f0 := processed(), failed()

			apply(context.Background(), q, makeAlert(sqlc.AlertTypeDown, 0, 3), step{to: tc.to, detail: "x"})

			assert.Equal(t, 1, q.transitions())
			assert.Equal(t, p0+tc.wantProcessed, processed())
			assert.Equal(t, f0+tc.wantFailed, failed())
		})
	}
}

// error_detail is stored sanitized, and NULL when there is nothing to report.
func TestApply_ErrorDetail(t *testing.T) {
	q := newMockAlertQuerier()
	apply(context.Background(), q, makeAlert(sqlc.AlertTypeDown, 0, 3), step{to: toFailed, detail: strings.Repeat("x", 500)})
	require.Len(t, q.failAlertFinalCalls, 1)
	assert.True(t, strings.HasSuffix(q.failAlertFinalCalls[0].ErrorDetail.String, "...(truncated)"))

	apply(context.Background(), q, makeAlert(sqlc.AlertTypeDown, 0, 3), step{to: toCompleted})
	require.Len(t, q.completeAlertCalls, 1)
	assert.False(t, q.completeAlertCalls[0].ErrorDetail.Valid)
}

func TestRetriesLeft(t *testing.T) {
	assert.True(t, retriesLeft(makeAlert(sqlc.AlertTypeDown, 0, 3)))
	assert.True(t, retriesLeft(makeAlert(sqlc.AlertTypeDown, 1, 3)))
	assert.False(t, retriesLeft(makeAlert(sqlc.AlertTypeDown, 2, 3)))
	assert.False(t, retriesLeft(makeAlert(sqlc.AlertTypeDown, 4, 5)))
}

// ---------------------------------------------------------------------------
// Tests: processAlerts
// ---------------------------------------------------------------------------

// backlog holds independent alerts and records the size of each claim.
type backlog struct {
	mu      sync.Mutex
	pending []sqlc.AlertQueue
	batches []int
}

func newBacklog(count int) *backlog {
	q := &backlog{}
	for range count {
		q.pending = append(q.pending, makeAlert(sqlc.AlertTypeDown, 0, 3))
	}
	return q
}

func (q *backlog) dequeue(_ context.Context, arg sqlc.DequeueAlertsParams) ([]sqlc.AlertQueue, error) {
	q.mu.Lock()
	defer q.mu.Unlock()
	var batch, remaining []sqlc.AlertQueue
	for _, alert := range q.pending {
		if len(batch) < int(arg.BatchSize) && !slices.Contains(arg.ExcludedIds, alert.ID) {
			batch = append(batch, alert)
		} else {
			remaining = append(remaining, alert)
		}
	}
	q.pending = remaining
	q.batches = append(q.batches, len(batch))
	return batch, nil
}

func TestProcessAlerts_DrainsBacklog(t *testing.T) {
	for _, tc := range []struct {
		count   int
		batches []int
	}{
		{0, []int{0}},
		{3, []int{3}},
		{10, []int{10, 0}},
		{25, []int{10, 10, 5}},
	} {
		t.Run(fmt.Sprint(tc.count), func(t *testing.T) {
			queue := newBacklog(tc.count)
			wantAttempts := make(map[uuid.UUID]int)
			for _, alert := range queue.pending {
				wantAttempts[alert.ID] = 1
			}
			q := newMockAlertQuerier()
			q.dequeueAlertsFn = queue.dequeue
			staleClaims := 0
			q.claimStaleProcessingFn = func(context.Context, int32) ([]sqlc.AlertQueue, error) {
				staleClaims++
				return nil, nil
			}

			processAlerts(context.Background(), q, newMockNotifier(), 10)

			attempts := make(map[uuid.UUID]int)
			for _, call := range q.completeAlertCalls {
				attempts[call.ID]++
			}
			assert.Empty(t, queue.pending, "%d alerts still pending", len(queue.pending))
			assert.Equal(t, tc.batches, queue.batches)
			assert.Equal(t, wantAttempts, attempts)
			assert.Equal(t, 1, staleClaims)
		})
	}
}

func TestProcessAlerts_RetriesOnFreshTick(t *testing.T) {
	queue := newBacklog(11)
	old := queue.pending[0]
	stuck := makeAlert(sqlc.AlertTypeRecovery, 0, 3)
	q := newMockAlertQuerier()
	q.dequeueAlertsFn = queue.dequeue
	q.claimStaleProcessingFn = func(context.Context, int32) ([]sqlc.AlertQueue, error) {
		claimed := []sqlc.AlertQueue{stuck}
		q.claimStaleProcessingFn = func(context.Context, int32) ([]sqlc.AlertQueue, error) { return nil, nil }
		return claimed, nil
	}
	q.retryAlertFn = func(_ context.Context, arg sqlc.RetryAlertParams) (int64, error) {
		alert := old
		if arg.ID == stuck.ID {
			alert = stuck
		}
		alert.RetryCount++
		alert.ChannelResults = arg.ChannelResults
		queue.mu.Lock()
		queue.pending = append([]sqlc.AlertQueue{alert}, queue.pending...)
		queue.mu.Unlock()
		return 1, nil
	}
	q.getUserNotificationInfoFn = func(_ context.Context, id uuid.UUID) (sqlc.GetUserNotificationInfoRow, error) {
		return sqlc.GetUserNotificationInfoRow{MonitorName: id.String()}, nil
	}
	n := newMockNotifier()
	var oldAttempts atomic.Int32
	n.sendFn[sqlc.AlertTypeDown] = func(_ context.Context, ac notify.AlertContext, _ map[string]bool) (map[string]notify.Result, error) {
		if ac.MonitorName == old.MonitorID.String() && oldAttempts.Add(1) == 1 {
			return map[string]notify.Result{"email": fail(transient, "try again")}, nil
		}
		return map[string]notify.Result{"email": ok()}, nil
	}

	processAlerts(context.Background(), q, n, 10)

	assert.Equal(t, []int{10, 1}, queue.batches)
	require.Len(t, q.retryAlertCalls, 2)
	assert.Equal(t, stuck.ID, q.retryAlertCalls[0].ID)
	assert.Equal(t, old.ID, q.retryAlertCalls[1].ID)
	assert.Equal(t, int32(1), oldAttempts.Load())
	assert.Zero(t, n.calls[sqlc.AlertTypeRecovery])
	assert.Len(t, q.completeAlertCalls, 10)
	require.Len(t, queue.pending, 2)

	processAlerts(context.Background(), q, n, 10)

	assert.Equal(t, []int{10, 1, 2}, queue.batches)
	assert.Equal(t, int32(2), oldAttempts.Load())
	assert.Equal(t, 1, n.calls[sqlc.AlertTypeRecovery])
	assert.Len(t, q.completeAlertCalls, 12)
	assert.Empty(t, queue.pending)
}

// BenchmarkAlertBacklog measures processing time for 25 independent alerts.
// Ticks are invoked back-to-back, so ns/op excludes simulated polling waits.
func BenchmarkAlertBacklog(b *testing.B) {
	const alertCount = 25
	var totalBatches, totalCompleted, totalTicks int
	var peak atomic.Int32
	for range b.N {
		q := newMockAlertQuerier()
		queue := newBacklog(alertCount)
		q.dequeueAlertsFn = queue.dequeue
		n := newMockNotifier()
		var active atomic.Int32
		n.sendFn[sqlc.AlertTypeDown] = func(context.Context, notify.AlertContext, map[string]bool) (map[string]notify.Result, error) {
			now := active.Add(1)
			for previous := peak.Load(); now > previous && !peak.CompareAndSwap(previous, now); previous = peak.Load() {
			}
			time.Sleep(5 * time.Millisecond)
			active.Add(-1)
			return map[string]notify.Result{"email": ok()}, nil
		}
		for len(queue.pending) != 0 {
			processAlerts(context.Background(), q, n, 10)
			totalTicks++
		}
		if len(q.completeAlertCalls) != alertCount {
			b.Fatalf("completed %d alerts, want %d", len(q.completeAlertCalls), alertCount)
		}
		totalCompleted += len(q.completeAlertCalls)
		totalBatches += len(queue.batches)
	}
	b.ReportMetric(float64(totalBatches)/float64(b.N), "batches/op")
	b.ReportMetric(float64(totalCompleted)/float64(b.N), "completed/op")
	b.ReportMetric(float64(peak.Load()), "peak-sends")
	b.ReportMetric(float64(totalTicks)/float64(b.N), "ticks/op")
}

func TestProcessAlerts_LimitsConcurrentSends(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		queue := newBacklog(6)
		q := newMockAlertQuerier()
		q.dequeueAlertsFn = queue.dequeue
		n := newMockNotifier()
		started := make(chan struct{}, 6)
		release := make(chan struct{}, 6)
		defer close(release)
		n.sendFn[sqlc.AlertTypeDown] = func(ctx context.Context, _ notify.AlertContext, _ map[string]bool) (map[string]notify.Result, error) {
			started <- struct{}{}
			select {
			case <-release:
			case <-ctx.Done():
				t.Error("fake send timed out waiting for release")
			}
			return map[string]notify.Result{"email": ok()}, nil
		}
		done := make(chan struct{})
		go func() {
			processAlerts(context.Background(), q, n, 10)
			close(done)
		}()

		synctest.Wait()
		require.Len(t, started, 5, "five independent sends start while all slots are held")
		release <- struct{}{}
		synctest.Wait()
		require.Len(t, started, 6, "the sixth send starts when a slot opens")
		for range 5 {
			release <- struct{}{}
		}
		synctest.Wait()
		require.Len(t, q.completeAlertCalls, 6)
		select {
		case <-done:
		default:
			t.Fatal("worker did not finish after all sends were released")
		}
	})
}

func TestProcessAlerts_OrdersAlertsWithinMonitor(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		down := makeAlert(sqlc.AlertTypeDown, 0, 3)
		down.CreatedAt = time.Now()
		recovery := makeAlert(sqlc.AlertTypeRecovery, 0, 3)
		recovery.MonitorID = down.MonitorID
		recovery.CreatedAt = down.CreatedAt.Add(time.Second)
		recovery.ID = uuid.UUID{1}
		custom := makeAlert(sqlc.AlertTypeCustom, 0, 3)
		custom.MonitorID = down.MonitorID
		custom.CreatedAt = recovery.CreatedAt
		custom.ID = uuid.UUID{2}
		other := makeAlert(sqlc.AlertTypeMonitoringGap, 0, 3)
		queue := &backlog{pending: []sqlc.AlertQueue{custom, other, recovery, down}}
		q := newMockAlertQuerier()
		q.dequeueAlertsFn = queue.dequeue
		n := newMockNotifier()
		started := make(chan string, 4)
		releaseDown := make(chan struct{}, 1)
		releaseOther := make(chan struct{}, 1)
		defer close(releaseDown)
		defer close(releaseOther)
		for _, alert := range []sqlc.AlertQueue{down, recovery, custom, other} {
			n.sendFn[alert.AlertType] = func(ctx context.Context, _ notify.AlertContext, _ map[string]bool) (map[string]notify.Result, error) {
				started <- alert.AlertType
				switch alert.ID {
				case down.ID:
					select {
					case <-releaseDown:
					case <-ctx.Done():
						t.Error("down send timed out waiting for release")
					}
					return map[string]notify.Result{"email": fail(transient, "try again")}, nil
				case other.ID:
					select {
					case <-releaseOther:
					case <-ctx.Done():
						t.Error("independent send timed out waiting for release")
					}
					assert.NoError(t, ctx.Err(), "failure in another monitor did not cancel this send")
				}
				return map[string]notify.Result{"email": ok()}, nil
			}
		}
		done := make(chan struct{})
		go func() {
			processAlerts(context.Background(), q, n, 10)
			close(done)
		}()

		synctest.Wait()
		require.Len(t, started, 2)
		assert.ElementsMatch(t, []string{down.AlertType, other.AlertType}, []string{<-started, <-started})
		releaseDown <- struct{}{}
		synctest.Wait()
		require.Len(t, started, 2)
		assert.Equal(t, recovery.AlertType, <-started)
		assert.Equal(t, custom.AlertType, <-started)
		releaseOther <- struct{}{}
		synctest.Wait()
		require.Len(t, q.retryAlertCalls, 1)
		assert.Equal(t, down.ID, q.retryAlertCalls[0].ID)
		require.Len(t, q.completeAlertCalls, 3)
		assert.Equal(t, other.ID, q.completeAlertCalls[2].ID)
		select {
		case <-done:
		default:
			t.Fatal("worker did not finish after both monitor groups were released")
		}
	})
}

func TestProcessAlerts_StopsAfterSecondDequeueError(t *testing.T) {
	queue := newBacklog(25)
	q := newMockAlertQuerier()
	claims := 0
	q.dequeueAlertsFn = func(ctx context.Context, arg sqlc.DequeueAlertsParams) ([]sqlc.AlertQueue, error) {
		claims++
		if claims > 1 {
			return nil, errors.New("dequeue failed")
		}
		return queue.dequeue(ctx, arg)
	}

	processAlerts(context.Background(), q, newMockNotifier(), 10)

	assert.Equal(t, 2, claims)
	assert.Len(t, q.completeAlertCalls, 10)
	assert.Len(t, queue.pending, 15)
}

func TestProcessAlerts_CancellationStopsNewClaims(t *testing.T) {
	queue := newBacklog(25)
	q := newMockAlertQuerier()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	q.dequeueAlertsFn = func(ctx context.Context, arg sqlc.DequeueAlertsParams) ([]sqlc.AlertQueue, error) {
		batch, err := queue.dequeue(ctx, arg)
		cancel()
		return batch, err
	}

	processAlerts(ctx, q, newMockNotifier(), 10)

	assert.Equal(t, []int{10}, queue.batches)
	assert.Len(t, q.completeAlertCalls, 10, "the already claimed batch is processed")
	assert.Len(t, queue.pending, 15)
}

func TestProcessAlerts_AdmissionBudgetDoesNotCancelDelivery(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		queue := newBacklog(25)
		q := newMockAlertQuerier()
		q.dequeueAlertsFn = queue.dequeue
		n := newMockNotifier()
		started := make(chan struct{}, 10)
		release := make(chan struct{})
		n.sendFn[sqlc.AlertTypeDown] = func(ctx context.Context, _ notify.AlertContext, _ map[string]bool) (map[string]notify.Result, error) {
			started <- struct{}{}
			select {
			case <-release:
			case <-ctx.Done():
			}
			assert.NoError(t, ctx.Err(), "the admission deadline does not cancel delivery")
			return map[string]notify.Result{"email": ok()}, nil
		}
		done := make(chan struct{})
		go func() {
			processAlerts(context.Background(), q, n, 10)
			close(done)
		}()

		synctest.Wait()
		assert.NotEmpty(t, started, "delivery is in flight")
		time.Sleep(5 * time.Second)
		synctest.Wait()
		assert.Equal(t, []int{10}, queue.batches)
		assert.Empty(t, q.completeAlertCalls, "the claimed batch is still in flight")
		close(release)
		synctest.Wait()
		assert.Equal(t, []int{10}, queue.batches)
		assert.Len(t, q.completeAlertCalls, 10)
		select {
		case <-done:
		default:
			t.Fatal("worker did not finish after the batch was released")
		}
	})
}

func TestProcessAlerts_AdmissionBudgetStopsFullQueue(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		q := newMockAlertQuerier()
		claims := 0
		q.dequeueAlertsFn = func(ctx context.Context, arg sqlc.DequeueAlertsParams) ([]sqlc.AlertQueue, error) {
			claims++
			assert.Len(t, arg.ExcludedIds, (claims-1)*10)
			time.Sleep(2 * time.Second)
			assert.NoError(t, ctx.Err(), "a claim may finish after the admission deadline")
			return newBacklog(10).pending, nil
		}

		processAlerts(context.Background(), q, newMockNotifier(), 10)

		assert.Equal(t, 3, claims, "new claims may start at 0s, 2s and 4s")
		assert.Len(t, q.completeAlertCalls, 30)
	})
}

func TestProcessAlerts_DequeueError(t *testing.T) {
	q := newMockAlertQuerier()
	q.dequeueAlertsFn = func(context.Context, sqlc.DequeueAlertsParams) ([]sqlc.AlertQueue, error) {
		return nil, errors.New("connection refused")
	}
	n := newMockNotifier()

	processAlerts(context.Background(), q, n, 10)

	assert.Empty(t, n.calls, "should not dispatch on dequeue error")
}

// Alerts stuck in processing are a transient attempt: retried while retries
// remain, archived otherwise (completed if a channel was already sent).
func TestProcessAlerts_StaleProcessing(t *testing.T) {
	retryable := makeAlert(sqlc.AlertTypeDown, 0, 3)
	exhausted := makeAlert(sqlc.AlertTypeDown, 2, 3)
	exhaustedSent := makeAlert(sqlc.AlertTypeDown, 2, 3)
	exhaustedSent.ChannelResults = sqlc.ChannelResults{"email": "sent"}

	q := newMockAlertQuerier()
	var batch int32
	q.claimStaleProcessingFn = func(_ context.Context, b int32) ([]sqlc.AlertQueue, error) {
		batch = b
		return []sqlc.AlertQueue{retryable, exhausted, exhaustedSent}, nil
	}
	n := newMockNotifier()

	processAlerts(context.Background(), q, n, 10)

	assert.Equal(t, int32(10), batch)
	assert.Empty(t, n.calls, "stuck alerts are not re-sent in the same tick")
	require.Len(t, q.retryAlertCalls, 1)
	assert.Equal(t, retryable.ID, q.retryAlertCalls[0].ID)
	assert.Equal(t, "transient: "+errStuck.Error(), q.retryAlertCalls[0].ErrorDetail.String)
	require.Len(t, q.failAlertFinalCalls, 1)
	assert.Equal(t, exhausted.ID, q.failAlertFinalCalls[0].ID)
	require.Len(t, q.completeAlertCalls, 1)
	assert.Equal(t, exhaustedSent.ID, q.completeAlertCalls[0].ID)
}

func TestProcessAlerts_StaleClaimError_ContinuesProcessing(t *testing.T) {
	q := newMockAlertQuerier()
	q.claimStaleProcessingFn = func(context.Context, int32) ([]sqlc.AlertQueue, error) {
		return nil, errors.New("claim error")
	}
	q.dequeueAlertsFn = func(context.Context, sqlc.DequeueAlertsParams) ([]sqlc.AlertQueue, error) {
		return []sqlc.AlertQueue{makeAlert(sqlc.AlertTypeDown, 0, 3)}, nil
	}
	n := newMockNotifier()

	processAlerts(context.Background(), q, n, 10)

	assert.Equal(t, 1, n.calls[sqlc.AlertTypeDown], "should still dispatch alerts even if the stale claim fails")
}

func TestProcessAlerts_DispatchesMultipleAlerts(t *testing.T) {
	q := newMockAlertQuerier()
	q.dequeueAlertsFn = func(context.Context, sqlc.DequeueAlertsParams) ([]sqlc.AlertQueue, error) {
		return []sqlc.AlertQueue{makeAlert(sqlc.AlertTypeDown, 0, 3), makeAlert(sqlc.AlertTypeRecovery, 0, 3)}, nil
	}
	n := newMockNotifier()

	processAlerts(context.Background(), q, n, 10)

	assert.Equal(t, 1, n.calls[sqlc.AlertTypeDown])
	assert.Equal(t, 1, n.calls[sqlc.AlertTypeRecovery])
	require.Len(t, q.completeAlertCalls, 2, "should complete both alerts")
}

func TestProcessAlerts_EmptyQueue(t *testing.T) {
	q := newMockAlertQuerier()
	n := newMockNotifier()

	processAlerts(context.Background(), q, n, 10)

	assert.Empty(t, n.calls)
	assert.Equal(t, 0, q.transitions())
}

// ---------------------------------------------------------------------------
// Tests: sanitizeErrorDetail
// ---------------------------------------------------------------------------

// sanitizeErrorDetail keeps up to 256 runes (not bytes) and marks a cut.
func TestSanitizeErrorDetail(t *testing.T) {
	const suffix = "...(truncated)"
	for _, tc := range []struct{ name, in, want string }{
		{"short error unchanged", "short error", "short error"},
		{"exactly at limit unchanged", strings.Repeat("a", 256), strings.Repeat("a", 256)},
		{"long error truncated", strings.Repeat("a", 300), strings.Repeat("a", 256) + suffix},
		{"multi-byte runes cut on a rune boundary", strings.Repeat("世", 300), strings.Repeat("世", 256) + suffix},
	} {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, sanitizeErrorDetail(tc.in))
		})
	}
}

// ---------------------------------------------------------------------------
// Test: interface compliance (compile-time checks)
// ---------------------------------------------------------------------------

var _ AlertQuerier = (*mockAlertQuerier)(nil)
var _ Notifier = (*mockNotifier)(nil)
var _ AlertQuerier = (*sqlc.Queries)(nil)
var _ Notifier = (*notify.NotificationService)(nil)

// ---------------------------------------------------------------------------
// Test: dispatchAlert builds AlertContext from GetUserNotificationInfo
// ---------------------------------------------------------------------------

func TestDispatchAlert_AlertContextFromNotificationInfo(t *testing.T) {
	q := newMockAlertQuerier()
	q.getUserNotificationInfoFn = func(context.Context, uuid.UUID) (sqlc.GetUserNotificationInfoRow, error) {
		return sqlc.GetUserNotificationInfoRow{
			MonitorName:      "prod-server",
			Email:            "admin@example.com",
			NotifyEmail:      true,
			NotifyDiscord:    true,
			DiscordChannelID: pgtype.Text{String: "123456789", Valid: true},
			DiscordUserID:    pgtype.Text{String: "987654321", Valid: true},
			NotifySlack:      false,
		}, nil
	}
	n := newMockNotifier()

	dispatchAlert(context.Background(), q, n, makeAlert(sqlc.AlertTypeDown, 0, 3))

	ac := n.lastContext
	assert.Equal(t, "prod-server", ac.MonitorName)
	assert.Equal(t, "admin@example.com", ac.Email)
	assert.True(t, ac.NotifyEmail)
	assert.True(t, ac.NotifyDiscord)
	assert.Equal(t, "123456789", ac.DiscordChannelID)
	assert.Equal(t, "987654321", ac.DiscordUserID)
	assert.False(t, ac.NotifySlack)
}

func TestAlertContext(t *testing.T) {
	t.Run("all fields populated", func(t *testing.T) {
		info := sqlc.GetUserNotificationInfoRow{
			MonitorName:      "prod-api",
			Email:            "user@example.com",
			NotifyEmail:      true,
			NotifyDiscord:    true,
			DiscordChannelID: pgtype.Text{String: "123456789012345678", Valid: true},
			DiscordUserID:    pgtype.Text{String: "987654321098765432", Valid: true},
			NotifySlack:      true,
			SlackChannelID:   pgtype.Text{String: "C01234ABCDE", Valid: true},
			SlackBotToken:    pgtype.Text{String: "encrypted-token", Valid: true},
		}
		alert := makeCustomAlert("pool exhausted", "degraded")
		alert.CreatedAt = time.Date(2026, time.March, 4, 13, 5, 0, 0, time.UTC)

		assert.Equal(t, notify.AlertContext{
			MonitorName:      "prod-api",
			Email:            "user@example.com",
			NotifyEmail:      true,
			NotifyDiscord:    true,
			DiscordChannelID: "123456789012345678",
			DiscordUserID:    "987654321098765432",
			NotifySlack:      true,
			SlackChannelID:   "C01234ABCDE",
			SlackBotToken:    "encrypted-token",
			ServiceMessage:   "pool exhausted",
			ServiceStatus:    "degraded",
			OccurredAt:       alert.CreatedAt,
		}, alertContext(info, alert))
	})

	t.Run("NULL columns map to empty strings", func(t *testing.T) {
		info := sqlc.GetUserNotificationInfoRow{MonitorName: "my-monitor", Email: "user@example.com", NotifyEmail: true}

		assert.Equal(t, notify.AlertContext{
			MonitorName: "my-monitor",
			Email:       "user@example.com",
			NotifyEmail: true,
		}, alertContext(info, makeAlert("down", 0, 3)))
	})
}

// ---------------------------------------------------------------------------
// Tests: custom (service-reported) alerts
// ---------------------------------------------------------------------------

// makeCustomAlert builds a queued custom alert carrying service-reported text.
// Either field may be NULL, matching what the heartbeat handler can enqueue.
func makeCustomAlert(message, status string) sqlc.AlertQueue {
	alert := makeAlert(sqlc.AlertTypeCustom, 0, 3)
	alert.ServiceMessage = pgtype.Text{String: message, Valid: message != ""}
	alert.ServiceStatus = pgtype.Text{String: status, Valid: status != ""}
	return alert
}

// TestDispatchAlert_CustomThreadsServiceFields is the core regression guard:
// the reported text is per-alert data and must be merged into the AlertContext,
// which is otherwise built purely from the monitor's notification config.
func TestDispatchAlert_CustomThreadsServiceFields(t *testing.T) {
	tests := []struct {
		name        string
		message     string
		status      string
		wantMessage string
		wantStatus  string
	}{
		{"both fields", "db pool exhausted", "error", "db pool exhausted", "error"},
		{"message only, status NULL", "disk full", "", "disk full", ""},
		{"status only, message NULL", "", "warning", "", "warning"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			q := newMockAlertQuerier()
			n := newMockNotifier()

			dispatchAlert(context.Background(), q, n, makeCustomAlert(tt.message, tt.status))

			require.Equal(t, 1, n.calls[sqlc.AlertTypeCustom])
			assert.Equal(t, tt.wantMessage, n.lastContext.ServiceMessage)
			assert.Equal(t, tt.wantStatus, n.lastContext.ServiceStatus)
		})
	}
}

// TestDispatchAlert_NonCustomHasEmptyServiceFields confirms down/recovery
// alerts carry no service text — their columns are NULL.
func TestDispatchAlert_NonCustomHasEmptyServiceFields(t *testing.T) {
	for _, alertType := range []string{sqlc.AlertTypeDown, sqlc.AlertTypeRecovery} {
		t.Run(alertType, func(t *testing.T) {
			q := newMockAlertQuerier()
			n := newMockNotifier()

			dispatchAlert(context.Background(), q, n, makeAlert(alertType, 0, 3))

			assert.Equal(t, 0, n.calls[sqlc.AlertTypeCustom])
			assert.Empty(t, n.lastContext.ServiceMessage)
			assert.Empty(t, n.lastContext.ServiceStatus)
		})
	}
}
