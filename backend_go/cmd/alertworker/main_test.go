package main

import (
	"context"
	"errors"
	"strings"
	"testing"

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

type mockNotifier struct {
	sendDownAlertFn     func(ctx context.Context, ac notify.AlertContext, completed map[string]bool) ([]string, error)
	sendRecoveryAlertFn func(ctx context.Context, ac notify.AlertContext, completed map[string]bool) ([]string, error)
	sendCustomAlertFn   func(ctx context.Context, ac notify.AlertContext, completed map[string]bool) ([]string, error)

	sendDownAlertCalls     int
	sendRecoveryAlertCalls int
	sendCustomAlertCalls   int

	// lastContext records the AlertContext of the most recent dispatch, so
	// tests can assert the service-reported fields were threaded through.
	lastContext notify.AlertContext
}

func newMockNotifier() *mockNotifier {
	ok := func(_ context.Context, _ notify.AlertContext, _ map[string]bool) ([]string, error) {
		return []string{"email"}, nil
	}
	return &mockNotifier{
		sendDownAlertFn:     ok,
		sendRecoveryAlertFn: ok,
		sendCustomAlertFn:   ok,
	}
}

func (m *mockNotifier) SendDownAlert(ctx context.Context, ac notify.AlertContext, completed map[string]bool) ([]string, error) {
	m.sendDownAlertCalls++
	m.lastContext = ac
	return m.sendDownAlertFn(ctx, ac, completed)
}

func (m *mockNotifier) SendRecoveryAlert(ctx context.Context, ac notify.AlertContext, completed map[string]bool) ([]string, error) {
	m.sendRecoveryAlertCalls++
	m.lastContext = ac
	return m.sendRecoveryAlertFn(ctx, ac, completed)
}

func (m *mockNotifier) SendCustomAlert(ctx context.Context, ac notify.AlertContext, completed map[string]bool) ([]string, error) {
	m.sendCustomAlertCalls++
	m.lastContext = ac
	return m.sendCustomAlertFn(ctx, ac, completed)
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

func TestDispatchAlert_DownSuccess(t *testing.T) {
	q := newMockAlertQuerier()
	n := newMockNotifier()
	alert := makeAlert("down", 0, 3)

	dispatchAlert(context.Background(), q, n, alert)

	assert.Equal(t, 1, n.sendDownAlertCalls, "should call SendDownAlert once")
	assert.Equal(t, 0, n.sendRecoveryAlertCalls, "should not call SendRecoveryAlert")
	require.Len(t, q.completeAlertCalls, 1, "should call CompleteAlert once")
	assert.Equal(t, alert.ID, q.completeAlertCalls[0])
}

func TestDispatchAlert_RecoverySuccess(t *testing.T) {
	q := newMockAlertQuerier()
	n := newMockNotifier()
	alert := makeAlert("recovery", 0, 3)

	dispatchAlert(context.Background(), q, n, alert)

	assert.Equal(t, 0, n.sendDownAlertCalls)
	assert.Equal(t, 1, n.sendRecoveryAlertCalls, "should call SendRecoveryAlert once")
	require.Len(t, q.completeAlertCalls, 1)
	assert.Equal(t, alert.ID, q.completeAlertCalls[0])
}

func TestDispatchAlert_GetUserNotificationInfoFailure(t *testing.T) {
	q := newMockAlertQuerier()
	q.getUserNotificationInfoFn = func(_ context.Context, _ uuid.UUID) (sqlc.GetUserNotificationInfoRow, error) {
		return sqlc.GetUserNotificationInfoRow{}, errors.New("db connection lost")
	}
	n := newMockNotifier()
	alert := makeAlert("down", 0, 3)

	dispatchAlert(context.Background(), q, n, alert)

	assert.Equal(t, 0, n.sendDownAlertCalls, "should not attempt dispatch")
	assert.Empty(t, q.completeAlertCalls, "should not complete")
	// Should retry since retryCount (0) + 1 < maxRetries (3)
	require.Len(t, q.retryAlertCalls, 1, "should call RetryAlert")
	assert.Equal(t, alert.ID, q.retryAlertCalls[0].ID)
}

func TestDispatchAlert_UnknownAlertType(t *testing.T) {
	q := newMockAlertQuerier()
	n := newMockNotifier()
	alert := makeAlert("invalid_type", 0, 3)

	dispatchAlert(context.Background(), q, n, alert)

	assert.Equal(t, 0, n.sendDownAlertCalls)
	assert.Equal(t, 0, n.sendRecoveryAlertCalls)
	assert.Empty(t, q.completeAlertCalls, "should not complete unknown type")
	// With retryCount=0, maxRetries=3: should retry
	require.Len(t, q.retryAlertCalls, 1)
}

func TestDispatchAlert_PartialFailure_UpdatesChannelsCompleted(t *testing.T) {
	q := newMockAlertQuerier()
	n := newMockNotifier()
	n.sendDownAlertFn = func(_ context.Context, _ notify.AlertContext, _ map[string]bool) ([]string, error) {
		// email succeeded, but discord failed
		return []string{"email"}, errors.New("discord: API error 500")
	}
	alert := makeAlert("down", 0, 3)

	dispatchAlert(context.Background(), q, n, alert)

	assert.Empty(t, q.completeAlertCalls, "should not complete on partial failure")
	// Should update channels_completed with the succeeded channel
	require.Len(t, q.updateChannelsCompletedCalls, 1, "should persist succeeded channels")
	assert.Equal(t, "email", q.updateChannelsCompletedCalls[0].ChannelsCompleted)
	// Should retry
	require.Len(t, q.retryAlertCalls, 1)
}

func TestDispatchAlert_PartialFailure_MergesExistingChannels(t *testing.T) {
	q := newMockAlertQuerier()
	n := newMockNotifier()
	n.sendDownAlertFn = func(_ context.Context, _ notify.AlertContext, _ map[string]bool) ([]string, error) {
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
	n.sendDownAlertFn = func(_ context.Context, _ notify.AlertContext, _ map[string]bool) ([]string, error) {
		return nil, errors.New("all channels failed")
	}
	alert := makeAlert("down", 0, 3)

	dispatchAlert(context.Background(), q, n, alert)

	assert.Empty(t, q.updateChannelsCompletedCalls, "should not update channels_completed when none succeeded")
	require.Len(t, q.retryAlertCalls, 1, "should still retry")
}

func TestDispatchAlert_RetryPath(t *testing.T) {
	q := newMockAlertQuerier()
	n := newMockNotifier()
	n.sendDownAlertFn = func(_ context.Context, _ notify.AlertContext, _ map[string]bool) ([]string, error) {
		return nil, errors.New("temporary failure")
	}
	// retryCount=1, maxRetries=3 → 1+1 < 3, so should retry
	alert := makeAlert("down", 1, 3)

	dispatchAlert(context.Background(), q, n, alert)

	require.Len(t, q.retryAlertCalls, 1, "should call RetryAlert when retries remain")
	assert.Empty(t, q.failAlertFinalCalls, "should not call FailAlertFinal")
}

func TestDispatchAlert_TerminalFailure(t *testing.T) {
	q := newMockAlertQuerier()
	n := newMockNotifier()
	n.sendDownAlertFn = func(_ context.Context, _ notify.AlertContext, _ map[string]bool) ([]string, error) {
		return nil, errors.New("permanent failure")
	}
	// retryCount=2, maxRetries=3 → 2+1 >= 3, terminal
	alert := makeAlert("down", 2, 3)

	dispatchAlert(context.Background(), q, n, alert)

	assert.Empty(t, q.retryAlertCalls, "should not retry at max retries")
	require.Len(t, q.failAlertFinalCalls, 1, "should call FailAlertFinal")
	assert.Equal(t, alert.ID, q.failAlertFinalCalls[0].ID)
	assert.True(t, q.failAlertFinalCalls[0].ErrorDetail.Valid)
	assert.Contains(t, q.failAlertFinalCalls[0].ErrorDetail.String, "permanent failure")
}

func TestDispatchAlert_PassesCompletedToNotifier(t *testing.T) {
	q := newMockAlertQuerier()
	var receivedCompleted map[string]bool
	n := newMockNotifier()
	n.sendDownAlertFn = func(_ context.Context, _ notify.AlertContext, completed map[string]bool) ([]string, error) {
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

	assert.Equal(t, 0, n.sendDownAlertCalls, "should not dispatch on dequeue error")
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

	assert.Equal(t, 1, n.sendDownAlertCalls, "should still dispatch alerts even if stale recovery fails")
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

	assert.Equal(t, 1, n.sendDownAlertCalls, "should dispatch 1 down alert")
	assert.Equal(t, 1, n.sendRecoveryAlertCalls, "should dispatch 1 recovery alert")
	require.Len(t, q.completeAlertCalls, 2, "should complete both alerts")
}

func TestProcessAlerts_EmptyQueue(t *testing.T) {
	q := newMockAlertQuerier()
	n := newMockNotifier()

	processAlerts(context.Background(), q, n, 10)

	assert.Equal(t, 0, n.sendDownAlertCalls)
	assert.Equal(t, 0, n.sendRecoveryAlertCalls)
}

// ---------------------------------------------------------------------------
// Tests: sanitizeErrorDetail
// ---------------------------------------------------------------------------

func TestSanitizeErrorDetail_ShortError(t *testing.T) {
	err := errors.New("short error")
	result := sanitizeErrorDetail(err)
	assert.Equal(t, "short error", result)
}

func TestSanitizeErrorDetail_ExactlyAtLimit(t *testing.T) {
	msg := strings.Repeat("a", 256)
	err := errors.New(msg)
	result := sanitizeErrorDetail(err)
	assert.Equal(t, msg, result, "should not truncate at exactly 256 runes")
}

func TestSanitizeErrorDetail_TruncatesLongError(t *testing.T) {
	msg := strings.Repeat("a", 300)
	err := errors.New(msg)
	result := sanitizeErrorDetail(err)
	assert.Len(t, []rune(result), 256+len("...(truncated)"))
	assert.True(t, strings.HasSuffix(result, "...(truncated)"))
	// First 256 runes should be preserved
	assert.True(t, strings.HasPrefix(result, strings.Repeat("a", 256)))
}

func TestSanitizeErrorDetail_RuneSafe(t *testing.T) {
	// Use multi-byte runes (Chinese characters are 3 bytes each in UTF-8)
	msg := strings.Repeat("\u4e16", 300) // 300 runes of "世"
	err := errors.New(msg)
	result := sanitizeErrorDetail(err)
	runes := []rune(result)

	// Should truncate at 256 runes, not bytes
	truncSuffix := "...(truncated)"
	expectedRuneLen := 256 + len([]rune(truncSuffix))
	assert.Equal(t, expectedRuneLen, len(runes), "should truncate at rune boundary, not byte boundary")
	assert.True(t, strings.HasSuffix(result, truncSuffix))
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
	n.sendDownAlertFn = func(_ context.Context, ac notify.AlertContext, _ map[string]bool) ([]string, error) {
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

func TestDispatchAlert_CustomSuccess(t *testing.T) {
	q := newMockAlertQuerier()
	n := newMockNotifier()
	alert := makeCustomAlert("db pool exhausted", "error")

	dispatchAlert(context.Background(), q, n, alert)

	assert.Equal(t, 1, n.sendCustomAlertCalls, "should call SendCustomAlert once")
	assert.Equal(t, 0, n.sendDownAlertCalls)
	assert.Equal(t, 0, n.sendRecoveryAlertCalls)
	require.Len(t, q.completeAlertCalls, 1)
	assert.Equal(t, alert.ID, q.completeAlertCalls[0])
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

			require.Equal(t, 1, n.sendCustomAlertCalls)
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

			assert.Equal(t, 0, n.sendCustomAlertCalls)
			assert.Empty(t, n.lastContext.ServiceMessage)
			assert.Empty(t, n.lastContext.ServiceStatus)
		})
	}
}

// TestDispatchAlert_CustomRetryPath keeps custom alerts on the same retry
// machinery as the other types rather than being dropped on first failure.
func TestDispatchAlert_CustomRetryPath(t *testing.T) {
	q := newMockAlertQuerier()
	n := newMockNotifier()
	n.sendCustomAlertFn = func(_ context.Context, _ notify.AlertContext, _ map[string]bool) ([]string, error) {
		return nil, errors.New("discord unreachable")
	}
	alert := makeCustomAlert("boom", "error")

	dispatchAlert(context.Background(), q, n, alert)

	require.Len(t, q.retryAlertCalls, 1, "a retryable custom alert should be retried")
	assert.Equal(t, alert.ID, q.retryAlertCalls[0].ID)
	assert.Empty(t, q.completeAlertCalls)
}

// TestDispatchAlert_CustomTerminalFailure archives an exhausted custom alert
// instead of retrying it forever.
func TestDispatchAlert_CustomTerminalFailure(t *testing.T) {
	q := newMockAlertQuerier()
	n := newMockNotifier()
	n.sendCustomAlertFn = func(_ context.Context, _ notify.AlertContext, _ map[string]bool) ([]string, error) {
		return nil, errors.New("permanently broken")
	}
	alert := makeCustomAlert("boom", "error")
	alert.RetryCount = 2
	alert.MaxRetries = 3

	dispatchAlert(context.Background(), q, n, alert)

	require.Len(t, q.failAlertFinalCalls, 1, "exhausted custom alert should be archived")
	assert.Equal(t, alert.ID, q.failAlertFinalCalls[0].ID)
	assert.Empty(t, q.retryAlertCalls)
}

// TestDispatchAlert_CustomPartialFailure_UpdatesChannelsCompleted ensures the
// per-channel dedup on retry applies to custom alerts too.
func TestDispatchAlert_CustomPartialFailure_UpdatesChannelsCompleted(t *testing.T) {
	q := newMockAlertQuerier()
	n := newMockNotifier()
	n.sendCustomAlertFn = func(_ context.Context, _ notify.AlertContext, _ map[string]bool) ([]string, error) {
		return []string{"email"}, errors.New("discord failed")
	}
	alert := makeCustomAlert("boom", "error")

	dispatchAlert(context.Background(), q, n, alert)

	require.Len(t, q.updateChannelsCompletedCalls, 1)
	assert.Equal(t, "email", q.updateChannelsCompletedCalls[0].ChannelsCompleted)
}

func (m *mockNotifier) SendMonitoringGapAlert(_ context.Context, _ notify.AlertContext, _ map[string]bool) ([]string, error) {
	return []string{"email"}, nil
}

func TestDispatchAlert_MonitoringGap(t *testing.T) {
	q := newMockAlertQuerier()
	n := newMockNotifier()
	alert := makeAlert("monitoring_gap", 0, 3)
	dispatchAlert(context.Background(), q, n, alert)
	require.Equal(t, 0, n.sendDownAlertCalls)
	require.Equal(t, 0, n.sendRecoveryAlertCalls)
	require.Equal(t, []uuid.UUID{alert.ID}, q.completeAlertCalls)
}
