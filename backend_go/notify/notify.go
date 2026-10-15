package notify

import "context"

// Alerter sends alert notifications for monitor state changes.
type Alerter interface {
	SendMonitoringGapAlert(ctx context.Context, monitorName, toEmail string) error
	SendDownAlert(ctx context.Context, monitorName, toEmail string) error
	SendRecoveryAlert(ctx context.Context, monitorName, toEmail string) error
}
