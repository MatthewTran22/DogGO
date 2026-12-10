package main

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"watchemgo/db/sqlc"
	"watchemgo/notify"
)

// ---------------------------------------------------------------------------
// Mock AlertQuerier
// ---------------------------------------------------------------------------

type mockAlertQuerier struct {
	getUserNotificationInfoFn      func(ctx context.Context, id uuid.UUID) (sqlc.GetUserNotificationInfoRow, error)
	completeAlertFn                func(ctx context.Context, id uuid.UUID) (int64, error)
	retryAlertFn                   func(ctx context.Context, arg sqlc.RetryAlertParams) error
	failAlertFinalFn               func(ctx context.Context, arg sqlc.FailAlertFinalParams) (int64, error)
	updateAlertChannelsCompletedFn func(ctx context.Context, arg sqlc.UpdateAlertChannelsCompletedParams) error
	dequeueAlertsFn                func(ctx context.Context, batchSize int32) ([]sqlc.AlertQueue, error)
	archiveStaleProcessingFailedFn func(ctx context.Context) (int64, error)
	resetStaleProcessingToRetryFn  func(ctx context.Context) (int64, error)

	// Call tracking
	completeAlertCalls           []uuid.UUID
	retryAlertCalls              []sqlc.RetryAlertParams
	failAlertFinalCalls          []sqlc.FailAlertFinalParams
	updateChannelsCompletedCalls []sqlc.UpdateAlertChannelsCompletedParams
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
		completeAlertFn: func(_ context.Context, _ uuid.UUID) (int64, error) {
			return 1, nil
		},
		retryAlertFn: func(_ context.Context, _ sqlc.RetryAlertParams) error {
			return nil
		},
		failAlertFinalFn: func(_ context.Context, _ sqlc.FailAlertFinalParams) (int64, error) {
			return 1, nil
		},
		updateAlertChannelsCompletedFn: func(_ context.Context, _ sqlc.UpdateAlertChannelsCompletedParams) error {
			return nil
		},
		dequeueAlertsFn: func(_ context.Context, _ int32) ([]sqlc.AlertQueue, error) {
			return nil, nil
		},
		archiveStaleProcessingFailedFn: func(_ context.Context) (int64, error) {
			return 0, nil
		},
		resetStaleProcessingToRetryFn: func(_ context.Context) (int64, error) {
			return 0, nil
		},
	}
}

func (m *mockAlertQuerier) GetUserNotificationInfo(ctx context.Context, id uuid.UUID) (sqlc.GetUserNotificationInfoRow, error) {
	return m.getUserNotificationInfoFn(ctx, id)
}

func (m *mockAlertQuerier) CompleteAlert(ctx context.Context, id uuid.UUID) (int64, error) {
	m.completeAlertCalls = append(m.completeAlertCalls, id)
	return m.completeAlertFn(ctx, id)
}

func (m *mockAlertQuerier) RetryAlert(ctx context.Context, arg sqlc.RetryAlertParams) error {
	m.retryAlertCalls = append(m.retryAlertCalls, arg)
	return m.retryAlertFn(ctx, arg)
}

func (m *mockAlertQuerier) FailAlertFinal(ctx context.Context, arg sqlc.FailAlertFinalParams) (int64, error) {
	m.failAlertFinalCalls = append(m.failAlertFinalCalls, arg)
	return m.failAlertFinalFn(ctx, arg)
}

func (m *mockAlertQuerier) UpdateAlertChannelsCompleted(ctx context.Context, arg sqlc.UpdateAlertChannelsCompletedParams) error {
	m.updateChannelsCompletedCalls = append(m.updateChannelsCompletedCalls, arg)
	return m.updateAlertChannelsCompletedFn(ctx, arg)
}

func (m *mockAlertQuerier) DequeueAlerts(ctx context.Context, batchSize int32) ([]sqlc.AlertQueue, error) {
	return m.dequeueAlertsFn(ctx, batchSize)
}

func (m *mockAlertQuerier) ArchiveStaleProcessingFailed(ctx context.Context) (int64, error) {
	return m.archiveStaleProcessingFailedFn(ctx)
}

func (m *mockAlertQuerier) ResetStaleProcessingToRetry(ctx context.Context) (int64, error) {
	return m.resetStaleProcessingToRetryFn(ctx)
}

// ---------------------------------------------------------------------------
// Mock Notifier
// ---------------------------------------------------------------------------

// mockNotifier records each dispatch by alert type. sendFn overrides the
// result for a type; unset types report "email" as sent.
type mockNotifier struct {
	sendFn map[string]func(ctx context.Context, ac notify.AlertContext, completed map[string]bool) ([]string, error)
	calls  map[string]int

	// lastContext records the AlertContext of the most recent dispatch, so
	// tests can assert the service-reported fields were threaded through.
	lastContext notify.AlertContext
}

func newMockNotifier() *mockNotifier {
	return &mockNotifier{
		sendFn: map[string]func(context.Context, notify.AlertContext, map[string]bool) ([]string, error){},
		calls:  map[string]int{},
	}
}

func (m *mockNotifier) Send(ctx context.Context, kind string, ac notify.AlertContext, completed map[string]bool) ([]string, error) {
	m.calls[kind]++
	m.lastContext = ac
	if fn := m.sendFn[kind]; fn != nil {
		return fn(ctx, ac, completed)
	}
	return []string{"email"}, nil
}

// ---------------------------------------------------------------------------
// Helpers
// ---------------------------------------------------------------------------

func makeAlert(alertType string, retryCount, maxRetries int32) sqlc.AlertQueue {
	return sqlc.AlertQueue{
		ID:                uuid.New(),
		MonitorID:         uuid.New(),
		AlertType:         alertType,
		Status:            "processing",
		RetryCount:        retryCount,
		MaxRetries:        maxRetries,
		ChannelsCompleted: "",
	}
}

// ---------------------------------------------------------------------------
// Tests: dispatchAlert
// ---------------------------------------------------------------------------

// TestDispatchAlert_EveryTypeAndOutcome runs every alert type through every
// dispatch outcome: each type is sent to exactly its own notifier path, and
// success, partial failure, retry and terminal failure are handled the same
// way for all of them.
func TestDispatchAlert_EveryTypeAndOutcome(t *testing.T) {
	kinds := []string{sqlc.AlertTypeDown, sqlc.AlertTypeRecovery, sqlc.AlertTypeCustom, sqlc.AlertTypeMonitoringGap}
	outcomes := []struct {
		name       string
		retryCount int32
		sent       []string
		err        error
		check      func(t *testing.T, q *mockAlertQuerier, alert sqlc.AlertQueue)
	}{
		{"success", 0, []string{"email"}, nil, func(t *testing.T, q *mockAlertQuerier, alert sqlc.AlertQueue) {
			assert.Equal(t, []uuid.UUID{alert.ID}, q.completeAlertCalls)
			assert.Empty(t, q.retryAlertCalls)
			assert.Empty(t, q.failAlertFinalCalls)
		}},
		{"partial failure persists sent channels and retries", 0, []string{"email"}, errors.New("discord: API error 500"), func(t *testing.T, q *mockAlertQuerier, alert sqlc.AlertQueue) {
			assert.Empty(t, q.completeAlertCalls)
			require.Len(t, q.updateChannelsCompletedCalls, 1)
			assert.Equal(t, "email", q.updateChannelsCompletedCalls[0].ChannelsCompleted)
			require.Len(t, q.retryAlertCalls, 1)
			assert.Equal(t, alert.ID, q.retryAlertCalls[0].ID)
		}},
		{"failure with retries left retries", 1, nil, errors.New("temporary failure"), func(t *testing.T, q *mockAlertQuerier, alert sqlc.AlertQueue) {
			require.Len(t, q.retryAlertCalls, 1)
			assert.Equal(t, alert.ID, q.retryAlertCalls[0].ID)
			assert.Empty(t, q.failAlertFinalCalls)
			assert.Empty(t, q.completeAlertCalls)
		}},
		{"failure at max retries archives", 2, nil, errors.New("permanent failure"), func(t *testing.T, q *mockAlertQuerier, alert sqlc.AlertQueue) {
			assert.Empty(t, q.retryAlertCalls)
			require.Len(t, q.failAlertFinalCalls, 1)
			assert.Equal(t, alert.ID, q.failAlertFinalCalls[0].ID)
			assert.True(t, q.failAlertFinalCalls[0].ErrorDetail.Valid)
			assert.Contains(t, q.failAlertFinalCalls[0].ErrorDetail.String, "permanent failure")
		}},
	}
	for _, kind := range kinds {
		for _, oc := range outcomes {
			t.Run(kind+"/"+oc.name, func(t *testing.T) {
				q := newMockAlertQuerier()
				n := newMockNotifier()
				n.sendFn[kind] = func(context.Context, notify.AlertContext, map[string]bool) ([]string, error) {
					return oc.sent, oc.err
				}
				alert := makeAlert(kind, oc.retryCount, 3)

				dispatchAlert(context.Background(), q, n, alert)

				assert.Equal(t, map[string]int{kind: 1}, n.calls, "only the alert's own type is dispatched, once")
				oc.check(t, q, alert)
			})
		}
	}
}

func TestDispatchAlert_GetUserNotificationInfoFailure(t *testing.T) {
	q := newMockAlertQuerier()
	q.getUserNotificationInfoFn = func(_ context.Context, _ uuid.UUID) (sqlc.GetUserNotificationInfoRow, error) {
		return sqlc.GetUserNotificationInfoRow{}, errors.New("db connection lost")
	}
	n := newMockNotifier()
	alert := makeAlert("down", 0, 3)

	dispatchAlert(context.Background(), q, n, alert)

	assert.Equal(t, 0, n.calls[sqlc.AlertTypeDown], "should not attempt dispatch")
	assert.Empty(t, q.completeAlertCalls, "should not complete")
	// Should retry since retryCount (0) + 1 < maxRetries (3)
	require.Len(t, q.retryAlertCalls, 1, "should call RetryAlert")
	assert.Equal(t, alert.ID, q.retryAlertCalls[0].ID)
}

// recordingAdapter is a notify.Adapter that records what it delivers. The
// first failures attempts return an error.
type recordingAdapter struct {
	channel  string
	failures int
	kinds    []string
	contexts []notify.AlertContext
}

func (r *recordingAdapter) Channel() string { return r.channel }

func (r *recordingAdapter) Deliver(_ context.Context, kind string, ac notify.AlertContext) error {
	r.kinds = append(r.kinds, kind)
	r.contexts = append(r.contexts, ac)
	if len(r.kinds) <= r.failures {
		return errors.New("smtp: temporary failure")
	}
	return nil
}

// An unknown alert type is rejected by the real NotificationService before
// any adapter runs, and then takes the normal retry/archive path.
func TestDispatchAlert_UnknownAlertType(t *testing.T) {
	email := &recordingAdapter{channel: notify.ChannelEmail}
	svc := notify.NewNotificationService(allChannels, email)
	for _, tc := range []struct {
		name       string
		retryCount int32
		archived   bool
	}{
		{"retries left", 0, false},
		{"last attempt archives", 2, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			q := newMockAlertQuerier()
			alert := makeAlert("invalid_type", tc.retryCount, 3)

			dispatchAlert(context.Background(), q, svc, alert)

			assert.Empty(t, email.kinds, "nothing is sent for an unknown type")
			assert.Empty(t, q.completeAlertCalls, "should not complete unknown type")
			assert.Empty(t, q.updateChannelsCompletedCalls)
			if tc.archived {
				require.Len(t, q.failAlertFinalCalls, 1)
				assert.Contains(t, q.failAlertFinalCalls[0].ErrorDetail.String, `unknown alert type "invalid_type"`)
			} else {
				require.Len(t, q.retryAlertCalls, 1)
				assert.Contains(t, q.retryAlertCalls[0].ErrorDetail.String, `unknown alert type "invalid_type"`)
			}
		})
	}
}

// A retried alert is rendered with the time it was raised (the row's
// created_at), not the time of the attempt.
func TestDispatchAlert_RetryKeepsOriginalAlertTime(t *testing.T) {
	email := &recordingAdapter{channel: notify.ChannelEmail, failures: 1}
	svc := notify.NewNotificationService(allChannels, email)
	q := newMockAlertQuerier()
	alert := makeAlert(sqlc.AlertTypeDown, 0, 3)
	alert.CreatedAt = time.Now().Add(-3 * time.Hour).Truncate(time.Second)

	dispatchAlert(context.Background(), q, svc, alert)
	require.Len(t, q.retryAlertCalls, 1, "first attempt fails and is retried")

	alert.RetryCount++
	dispatchAlert(context.Background(), q, svc, alert)
	assert.Equal(t, []uuid.UUID{alert.ID}, q.completeAlertCalls)

	require.Len(t, email.contexts, 2)
	for _, ac := range email.contexts {
		assert.True(t, ac.OccurredAt.Equal(alert.CreatedAt), "rendered time is the alert's created_at")
	}
}

// A known type reaches the adapter through the same real service.
func TestDispatchAlert_RealServiceDeliversKnownType(t *testing.T) {
	email := &recordingAdapter{channel: notify.ChannelEmail}
	q := newMockAlertQuerier()
	alert := makeAlert(sqlc.AlertTypeDown, 0, 3)

	dispatchAlert(context.Background(), q, notify.NewNotificationService(allChannels, email), alert)

	assert.Equal(t, []string{sqlc.AlertTypeDown}, email.kinds)
	assert.Equal(t, []uuid.UUID{alert.ID}, q.completeAlertCalls)
}

func TestDispatchAlert_PartialFailure_MergesExistingChannels(t *testing.T) {
	q := newMockAlertQuerier()
	n := newMockNotifier()
	n.sendFn[sqlc.AlertTypeDown] = func(_ context.Context, _ notify.AlertContext, _ map[string]bool) ([]string, error) {
		return []string{"discord"}, errors.New("slack: API error")
	}
	alert := makeAlert("down", 1, 3)
	alert.ChannelsCompleted = "email" // email already succeeded on first attempt

	dispatchAlert(context.Background(), q, n, alert)

	require.Len(t, q.updateChannelsCompletedCalls, 1)
	assert.Equal(t, "email,discord", q.updateChannelsCompletedCalls[0].ChannelsCompleted)
}

func TestDispatchAlert_PartialFailure_NoSucceeded_NoUpdate(t *testing.T) {
	q := newMockAlertQuerier()
	n := newMockNotifier()
	n.sendFn[sqlc.AlertTypeDown] = func(_ context.Context, _ notify.AlertContext, _ map[string]bool) ([]string, error) {
		return nil, errors.New("all channels failed")
	}
	alert := makeAlert("down", 0, 3)

	dispatchAlert(context.Background(), q, n, alert)

	assert.Empty(t, q.updateChannelsCompletedCalls, "should not update channels_completed when none succeeded")
	require.Len(t, q.retryAlertCalls, 1, "should still retry")
}

func TestDispatchAlert_PassesCompletedToNotifier(t *testing.T) {
	q := newMockAlertQuerier()
	var receivedCompleted map[string]bool
	n := newMockNotifier()
	n.sendFn[sqlc.AlertTypeDown] = func(_ context.Context, _ notify.AlertContext, completed map[string]bool) ([]string, error) {
		receivedCompleted = completed
		return []string{"discord"}, nil
	}
	alert := makeAlert("down", 1, 3)
	alert.ChannelsCompleted = "email"

	dispatchAlert(context.Background(), q, n, alert)

	require.NotNil(t, receivedCompleted)
	assert.True(t, receivedCompleted["email"], "email should be in completed set")
}

// ---------------------------------------------------------------------------
// Tests: processAlerts
// ---------------------------------------------------------------------------

func TestProcessAlerts_DequeueError(t *testing.T) {
	q := newMockAlertQuerier()
	q.dequeueAlertsFn = func(_ context.Context, _ int32) ([]sqlc.AlertQueue, error) {
		return nil, errors.New("connection refused")
	}
	n := newMockNotifier()

	// Should not panic; just logs and returns
	processAlerts(context.Background(), q, n, 10)

	assert.Equal(t, 0, n.calls[sqlc.AlertTypeDown], "should not dispatch on dequeue error")
}

func TestProcessAlerts_StaleRecovery(t *testing.T) {
	archiveCalled := false
	resetCalled := false

	q := newMockAlertQuerier()
	q.archiveStaleProcessingFailedFn = func(_ context.Context) (int64, error) {
		archiveCalled = true
		return 2, nil
	}
	q.resetStaleProcessingToRetryFn = func(_ context.Context) (int64, error) {
		resetCalled = true
		return 1, nil
	}
	n := newMockNotifier()

	processAlerts(context.Background(), q, n, 10)

	assert.True(t, archiveCalled, "should call ArchiveStaleProcessingFailed")
	assert.True(t, resetCalled, "should call ResetStaleProcessingToRetry")
}

func TestProcessAlerts_StaleRecoveryErrors_ContinuesProcessing(t *testing.T) {
	q := newMockAlertQuerier()
	q.archiveStaleProcessingFailedFn = func(_ context.Context) (int64, error) {
		return 0, errors.New("archive error")
	}
	q.resetStaleProcessingToRetryFn = func(_ context.Context) (int64, error) {
		return 0, errors.New("reset error")
	}
	alert := makeAlert("down", 0, 3)
	q.dequeueAlertsFn = func(_ context.Context, _ int32) ([]sqlc.AlertQueue, error) {
		return []sqlc.AlertQueue{alert}, nil
	}
	n := newMockNotifier()

	// Should not panic; errors are logged but processing continues
	processAlerts(context.Background(), q, n, 10)

	assert.Equal(t, 1, n.calls[sqlc.AlertTypeDown], "should still dispatch alerts even if stale recovery fails")
}

func TestProcessAlerts_DispatchesMultipleAlerts(t *testing.T) {
	q := newMockAlertQuerier()
	alerts := []sqlc.AlertQueue{
		makeAlert("down", 0, 3),
		makeAlert("recovery", 0, 3),
	}
	q.dequeueAlertsFn = func(_ context.Context, _ int32) ([]sqlc.AlertQueue, error) {
		return alerts, nil
	}
	n := newMockNotifier()

	processAlerts(context.Background(), q, n, 10)

	assert.Equal(t, 1, n.calls[sqlc.AlertTypeDown], "should dispatch 1 down alert")
	assert.Equal(t, 1, n.calls[sqlc.AlertTypeRecovery], "should dispatch 1 recovery alert")
	require.Len(t, q.completeAlertCalls, 2, "should complete both alerts")
}

func TestProcessAlerts_EmptyQueue(t *testing.T) {
	q := newMockAlertQuerier()
	n := newMockNotifier()

	processAlerts(context.Background(), q, n, 10)

	assert.Equal(t, 0, n.calls[sqlc.AlertTypeDown])
	assert.Equal(t, 0, n.calls[sqlc.AlertTypeRecovery])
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
		{"multi-byte runes cut on a rune boundary", strings.Repeat("\u4e16", 300), strings.Repeat("\u4e16", 256) + suffix},
	} {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, sanitizeErrorDetail(errors.New(tc.in)))
		})
	}
}

// ---------------------------------------------------------------------------
// Tests: parseChannelsCompleted
// ---------------------------------------------------------------------------

func TestParseChannelsCompleted(t *testing.T) {
	tests := []struct {
		name     string
		input    string
		expected map[string]bool
	}{
		{
			name:     "empty string",
			input:    "",
			expected: nil,
		},
		{
			name:     "single channel",
			input:    "email",
			expected: map[string]bool{"email": true},
		},
		{
			name:     "multiple channels",
			input:    "email,discord,slack",
			expected: map[string]bool{"email": true, "discord": true, "slack": true},
		},
		{
			name:     "trailing comma ignored",
			input:    "email,discord,",
			expected: map[string]bool{"email": true, "discord": true},
		},
		{
			name:     "leading comma ignored",
			input:    ",email",
			expected: map[string]bool{"email": true},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			result := parseChannelsCompleted(tc.input)
			assert.Equal(t, tc.expected, result)
		})
	}
}

// ---------------------------------------------------------------------------
// Tests: mergeChannelsCompleted
// ---------------------------------------------------------------------------

func TestMergeChannelsCompleted(t *testing.T) {
	tests := []struct {
		name      string
		existing  string
		succeeded []string
		expected  string
	}{
		{
			name:      "empty existing",
			existing:  "",
			succeeded: []string{"email"},
			expected:  "email",
		},
		{
			name:      "empty existing multiple succeeded",
			existing:  "",
			succeeded: []string{"email", "discord"},
			expected:  "email,discord",
		},
		{
			name:      "non-empty existing",
			existing:  "email",
			succeeded: []string{"discord"},
			expected:  "email,discord",
		},
		{
			name:      "non-empty existing multiple succeeded",
			existing:  "email",
			succeeded: []string{"discord", "slack"},
			expected:  "email,discord,slack",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			result := mergeChannelsCompleted(tc.existing, tc.succeeded)
			assert.Equal(t, tc.expected, result)
		})
	}
}

// ---------------------------------------------------------------------------
// Tests: failAlert
// ---------------------------------------------------------------------------

func TestFailAlert_RetryableError(t *testing.T) {
	q := newMockAlertQuerier()
	alert := makeAlert("down", 0, 3) // 0+1 < 3 → retryable
	origErr := errors.New("temporary failure")

	failAlert(context.Background(), q, alert, origErr)

	require.Len(t, q.retryAlertCalls, 1, "should call RetryAlert")
	assert.Equal(t, alert.ID, q.retryAlertCalls[0].ID)
	assert.True(t, q.retryAlertCalls[0].ErrorDetail.Valid)
	assert.Contains(t, q.retryAlertCalls[0].ErrorDetail.String, "temporary failure")
	assert.Empty(t, q.failAlertFinalCalls, "should not call FailAlertFinal")
}

func TestFailAlert_TerminalError(t *testing.T) {
	q := newMockAlertQuerier()
	alert := makeAlert("down", 2, 3) // 2+1 >= 3 → terminal
	origErr := errors.New("permanent failure")

	failAlert(context.Background(), q, alert, origErr)

	assert.Empty(t, q.retryAlertCalls, "should not retry")
	require.Len(t, q.failAlertFinalCalls, 1, "should call FailAlertFinal")
	assert.Equal(t, alert.ID, q.failAlertFinalCalls[0].ID)
}

func TestFailAlert_ExactlyAtMaxRetries(t *testing.T) {
	q := newMockAlertQuerier()
	alert := makeAlert("down", 4, 5) // 4+1 >= 5 → terminal
	origErr := errors.New("failure")

	failAlert(context.Background(), q, alert, origErr)

	assert.Empty(t, q.retryAlertCalls)
	require.Len(t, q.failAlertFinalCalls, 1)
}

func TestFailAlert_ErrorDetailTruncated(t *testing.T) {
	q := newMockAlertQuerier()
	alert := makeAlert("down", 2, 3)
	longErr := errors.New(strings.Repeat("x", 500))

	failAlert(context.Background(), q, alert, longErr)

	require.Len(t, q.failAlertFinalCalls, 1)
	detail := q.failAlertFinalCalls[0].ErrorDetail.String
	assert.True(t, strings.HasSuffix(detail, "...(truncated)"))
}

// ---------------------------------------------------------------------------
// Test: interface compliance (compile-time checks)
// ---------------------------------------------------------------------------

var _ AlertQuerier = (*mockAlertQuerier)(nil)
var _ Notifier = (*mockNotifier)(nil)

// Verify *sqlc.Queries satisfies AlertQuerier at compile time.
// This uses a nil pointer — it won't be called, just verified by the compiler.
var _ AlertQuerier = (*sqlc.Queries)(nil)

// Verify *notify.NotificationService satisfies Notifier at compile time.
var _ Notifier = (*notify.NotificationService)(nil)

// ---------------------------------------------------------------------------
// Test: dispatchAlert with CompleteAlert returning 0 (already archived)
// ---------------------------------------------------------------------------

func TestDispatchAlert_AlreadyArchived(t *testing.T) {
	q := newMockAlertQuerier()
	q.completeAlertFn = func(_ context.Context, _ uuid.UUID) (int64, error) {
		return 0, nil // simulates already archived
	}
	n := newMockNotifier()
	alert := makeAlert("down", 0, 3)

	// Should not panic — just logs
	dispatchAlert(context.Background(), q, n, alert)

	require.Len(t, q.completeAlertCalls, 1)
}

func TestDispatchAlert_CompleteAlertError(t *testing.T) {
	q := newMockAlertQuerier()
	q.completeAlertFn = func(_ context.Context, _ uuid.UUID) (int64, error) {
		return 0, errors.New("db write error")
	}
	n := newMockNotifier()
	alert := makeAlert("down", 0, 3)

	// Should not panic — just logs the error
	dispatchAlert(context.Background(), q, n, alert)

	require.Len(t, q.completeAlertCalls, 1)
}

// ---------------------------------------------------------------------------
// Test: failAlert error paths
// ---------------------------------------------------------------------------

func TestFailAlert_RetryAlertError(t *testing.T) {
	q := newMockAlertQuerier()
	q.retryAlertFn = func(_ context.Context, _ sqlc.RetryAlertParams) error {
		return errors.New("retry db error")
	}
	alert := makeAlert("down", 0, 3)

	// Should not panic — just logs
	failAlert(context.Background(), q, alert, errors.New("original"))

	require.Len(t, q.retryAlertCalls, 1)
}

func TestFailAlert_FailAlertFinalError(t *testing.T) {
	q := newMockAlertQuerier()
	q.failAlertFinalFn = func(_ context.Context, _ sqlc.FailAlertFinalParams) (int64, error) {
		return 0, errors.New("archive db error")
	}
	alert := makeAlert("down", 2, 3)

	// Should not panic — just logs
	failAlert(context.Background(), q, alert, errors.New("original"))

	require.Len(t, q.failAlertFinalCalls, 1)
}

func TestFailAlert_FailAlertFinalAlreadyArchived(t *testing.T) {
	q := newMockAlertQuerier()
	q.failAlertFinalFn = func(_ context.Context, _ sqlc.FailAlertFinalParams) (int64, error) {
		return 0, nil // already archived by another process
	}
	alert := makeAlert("down", 2, 3)

	// Should not panic — just logs
	failAlert(context.Background(), q, alert, errors.New("original"))

	require.Len(t, q.failAlertFinalCalls, 1)
}

// ---------------------------------------------------------------------------
// Test: dispatchAlert properly builds AlertContext from GetUserNotificationInfo
// ---------------------------------------------------------------------------

func TestDispatchAlert_AlertContextFromNotificationInfo(t *testing.T) {
	q := newMockAlertQuerier()
	q.getUserNotificationInfoFn = func(_ context.Context, _ uuid.UUID) (sqlc.GetUserNotificationInfoRow, error) {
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

	var capturedAC notify.AlertContext
	n := newMockNotifier()
	n.sendFn[sqlc.AlertTypeDown] = func(_ context.Context, ac notify.AlertContext, _ map[string]bool) ([]string, error) {
		capturedAC = ac
		return []string{"email", "discord"}, nil
	}
	alert := makeAlert("down", 0, 3)

	dispatchAlert(context.Background(), q, n, alert)

	assert.Equal(t, "prod-server", capturedAC.MonitorName)
	assert.Equal(t, "admin@example.com", capturedAC.Email)
	assert.True(t, capturedAC.NotifyEmail)
	assert.True(t, capturedAC.NotifyDiscord)
	assert.Equal(t, "123456789", capturedAC.DiscordChannelID)
	assert.Equal(t, "987654321", capturedAC.DiscordUserID)
	assert.False(t, capturedAC.NotifySlack)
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
