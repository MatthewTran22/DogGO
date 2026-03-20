package handlers

import (
	"context"

	"github.com/google/uuid"

	"watchemgo/db/sqlc"
	"watchemgo/notify"
)

// --- shared mocks ---

type mockTimerQuerier struct {
	updateMonitorStatusFn       func(ctx context.Context, arg sqlc.UpdateMonitorStatusParams) error
	getActiveMonitorsWithPingFn func(ctx context.Context) ([]sqlc.Monitor, error)
	getMonitorByIDFn            func(ctx context.Context, id uuid.UUID) (sqlc.Monitor, error)
	getUserNotificationInfoFn   func(ctx context.Context, id uuid.UUID) (sqlc.GetUserNotificationInfoRow, error)
}

func (m *mockTimerQuerier) UpdateMonitorStatus(ctx context.Context, arg sqlc.UpdateMonitorStatusParams) error {
	return m.updateMonitorStatusFn(ctx, arg)
}

func (m *mockTimerQuerier) GetActiveMonitorsWithPing(ctx context.Context) ([]sqlc.Monitor, error) {
	return m.getActiveMonitorsWithPingFn(ctx)
}

func (m *mockTimerQuerier) GetMonitorByID(ctx context.Context, id uuid.UUID) (sqlc.Monitor, error) {
	if m.getMonitorByIDFn != nil {
		return m.getMonitorByIDFn(ctx, id)
	}
	return sqlc.Monitor{}, nil
}

func (m *mockTimerQuerier) GetUserNotificationInfo(ctx context.Context, id uuid.UUID) (sqlc.GetUserNotificationInfoRow, error) {
	if m.getUserNotificationInfoFn != nil {
		return m.getUserNotificationInfoFn(ctx, id)
	}
	return sqlc.GetUserNotificationInfoRow{}, nil
}

type mockAlerter struct {
	sendDownAlertFn     func(ctx context.Context, monitorName, toEmail string) error
	sendRecoveryAlertFn func(ctx context.Context, monitorName, toEmail string) error
}

var _ notify.Alerter = (*mockAlerter)(nil)

func (m *mockAlerter) SendDownAlert(ctx context.Context, monitorName, toEmail string) error {
	if m.sendDownAlertFn != nil {
		return m.sendDownAlertFn(ctx, monitorName, toEmail)
	}
	return nil
}

func (m *mockAlerter) SendRecoveryAlert(ctx context.Context, monitorName, toEmail string) error {
	if m.sendRecoveryAlertFn != nil {
		return m.sendRecoveryAlertFn(ctx, monitorName, toEmail)
	}
	return nil
}

// ptr returns a pointer to v. Useful for building test structs with optional fields.
func ptr[T any](v T) *T { return &v }

// --- shared helpers ---

// newTestMgr creates a StaleTimerManager with no notifier for tests that
// don't exercise alerting.
func newTestMgr(q TimerQuerier) *StaleTimerManager {
	return NewStaleTimerManager(q, nil)
}

// newTestNotifier creates a NotificationService with only the SMTP alerter set.
func newTestNotifier(a notify.Alerter) *notify.NotificationService {
	return notify.NewNotificationService(a, nil, nil)
}
