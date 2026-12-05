package main

import (
	"context"
	"fmt"
	"log"
	"os"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/joho/godotenv"

	"watchemgo/db/sqlc"
	"watchemgo/encrypt"
	"watchemgo/metrics"
	"watchemgo/mockmode"
	"watchemgo/notify"
	"watchemgo/workerutil"
)

// AlertQuerier abstracts the sqlc.Queries methods used by alertworker,
// enabling unit tests with mock implementations.
type AlertQuerier interface {
	GetUserNotificationInfo(ctx context.Context, id uuid.UUID) (sqlc.GetUserNotificationInfoRow, error)
	CompleteAlert(ctx context.Context, id uuid.UUID) (int64, error)
	RetryAlert(ctx context.Context, arg sqlc.RetryAlertParams) error
	FailAlertFinal(ctx context.Context, arg sqlc.FailAlertFinalParams) (int64, error)
	UpdateAlertChannelsCompleted(ctx context.Context, arg sqlc.UpdateAlertChannelsCompletedParams) error
	DequeueAlerts(ctx context.Context, batchSize int32) ([]sqlc.AlertQueue, error)
	ArchiveStaleProcessingFailed(ctx context.Context) (int64, error)
	ResetStaleProcessingToRetry(ctx context.Context) (int64, error)
}

// Notifier abstracts the notification service for unit testing.
type Notifier interface {
	SendMonitoringGapAlert(ctx context.Context, ac notify.AlertContext, completed map[string]bool) ([]string, error)
	SendDownAlert(ctx context.Context, ac notify.AlertContext, completed map[string]bool) ([]string, error)
	SendRecoveryAlert(ctx context.Context, ac notify.AlertContext, completed map[string]bool) ([]string, error)
	SendCustomAlert(ctx context.Context, ac notify.AlertContext, completed map[string]bool) ([]string, error)
}

func main() {
	_ = godotenv.Load("../.env")
	if err := mockmode.Validate(); err != nil {
		log.Fatal(err)
	}

	if err := encrypt.Init(); err != nil {
		log.Fatalf("Failed to initialize encryption: %v", err)
	}

	workerutil.Run(workerutil.Config{
		Name:                "alertworker",
		DefaultPollInterval: 5 * time.Second,
		DefaultMetricsPort:  "9200",
		Setup: func(queries *sqlc.Queries) workerutil.OnTickFunc {
			var notifier Notifier = buildNotifier()
			batchSize := int32(10)
			return func(ctx context.Context) {
				processAlerts(ctx, queries, notifier, batchSize)
			}
		},
	})
}

func buildNotifier() *notify.NotificationService {
	if mockmode.Enabled() {
		log.Println("MOCK MODE: alerts are logged locally; no external notifications will be sent")
		return notify.NewNotificationService(nil, nil, nil)
	}
	var smtpAlerter notify.Alerter
	if host := os.Getenv("SMTP_HOST"); host != "" {
		smtpPort := os.Getenv("SMTP_PORT")
		smtpUser := os.Getenv("SMTP_USER")
		smtpPass := os.Getenv("SMTP_PASS")
		smtpFrom := os.Getenv("SMTP_FROM")
		var missing []string
		if smtpPort == "" {
			missing = append(missing, "SMTP_PORT")
		}
		if smtpUser == "" {
			missing = append(missing, "SMTP_USER")
		}
		if smtpPass == "" {
			missing = append(missing, "SMTP_PASS")
		}
		if smtpFrom == "" {
			missing = append(missing, "SMTP_FROM")
		}
		if len(missing) > 0 {
			log.Fatalf("SMTP_HOST is set but missing required SMTP vars: %v", missing)
		}
		smtpAlerter = notify.NewSMTPAlerter(host, smtpPort, smtpUser, smtpPass, smtpFrom)
		log.Println("alertworker: SMTP alerter configured")
	}

	var discordAlerter *notify.DiscordAlerter
	if token := os.Getenv("DISCORD_BOT_TOKEN"); token != "" {
		discordHTTP := notify.NewDiscordHTTP(token)
		discordAlerter = notify.NewDiscordAlerter(discordHTTP)
		log.Println("alertworker: Discord alerter configured")
	}

	var slackAlerter *notify.SlackAlerter
	if os.Getenv("SLACK_CLIENT_ID") != "" {
		slackHTTP := notify.NewSlackHTTP()
		slackAlerter = notify.NewSlackAlerter(slackHTTP)
		log.Println("alertworker: Slack alerter configured")
	}

	return notify.NewNotificationService(smtpAlerter, discordAlerter, slackAlerter)
}

func processAlerts(ctx context.Context, queries AlertQuerier, notifier Notifier, batchSize int32) {
	// Archive stale processing alerts that exhausted retries to alert_history.
	if n, err := queries.ArchiveStaleProcessingFailed(ctx); err != nil {
		log.Printf("alertworker: failed to archive stale failed alerts: %v", err)
	} else if n > 0 {
		log.Printf("alertworker: archived %d stale failed alert(s) to history", n)
	}

	// Reset stale processing alerts that still have retries left back to pending.
	// Runs every tick; the query uses SKIP LOCKED and is a no-op when nothing is stale.
	if n, err := queries.ResetStaleProcessingToRetry(ctx); err != nil {
		log.Printf("alertworker: failed to reset stale processing alerts: %v", err)
	} else if n > 0 {
		log.Printf("alertworker: reset %d stale processing alert(s)", n)
	}

	alerts, err := queries.DequeueAlerts(ctx, batchSize)
	if err != nil {
		log.Printf("alertworker: failed to dequeue alerts: %v", err)
		return
	}

	for _, alert := range alerts {
		dispatchAlert(ctx, queries, notifier, alert)
	}
}

// alertContext builds the channel-agnostic alert input. NULL text columns map
// to empty strings. Unlike every other field, the service-reported text comes
// from the alert row rather than the monitor's notification config: it is
// per-alert data captured from the heartbeat that raised it, and empty for
// down/recovery, where both columns are NULL.
func alertContext(info sqlc.GetUserNotificationInfoRow, alert sqlc.AlertQueue) notify.AlertContext {
	return notify.AlertContext{
		MonitorName:      info.MonitorName,
		Email:            info.Email,
		NotifyEmail:      info.NotifyEmail,
		DiscordUserID:    info.DiscordUserID.String,
		DiscordChannelID: info.DiscordChannelID.String,
		NotifyDiscord:    info.NotifyDiscord,
		NotifySlack:      info.NotifySlack,
		SlackChannelID:   info.SlackChannelID.String,
		SlackBotToken:    info.SlackBotToken.String,
		ServiceMessage:   alert.ServiceMessage.String,
		ServiceStatus:    alert.ServiceStatus.String,
	}
}

func dispatchAlert(ctx context.Context, queries AlertQuerier, notifier Notifier, alert sqlc.AlertQueue) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()

	info, err := queries.GetUserNotificationInfo(ctx, alert.MonitorID)
	if err != nil {
		log.Printf("alertworker: failed to get notification info for monitor %s: %v", alert.MonitorID, err)
		failAlert(ctx, queries, alert, err)
		return
	}

	ac := alertContext(info, alert)

	// Build set of channels already sent on prior attempts so we don't
	// re-send to them (prevents duplicate notifications on retry).
	completed := parseChannelsCompleted(alert.ChannelsCompleted)

	var succeeded []string
	var dispatchErr error
	switch alert.AlertType {
	case sqlc.AlertTypeMonitoringGap:
		succeeded, dispatchErr = notifier.SendMonitoringGapAlert(ctx, ac, completed)
	case sqlc.AlertTypeDown:
		succeeded, dispatchErr = notifier.SendDownAlert(ctx, ac, completed)
	case sqlc.AlertTypeRecovery:
		succeeded, dispatchErr = notifier.SendRecoveryAlert(ctx, ac, completed)
	case sqlc.AlertTypeCustom:
		succeeded, dispatchErr = notifier.SendCustomAlert(ctx, ac, completed)
	default:
		unknownErr := fmt.Errorf("unknown alert type %q", alert.AlertType)
		log.Printf("alertworker: %v for alert %s", unknownErr, alert.ID)
		failAlert(ctx, queries, alert, unknownErr)
		return
	}

	if dispatchErr != nil {
		// Persist newly succeeded channels before retry so they're skipped next time.
		if len(succeeded) > 0 {
			merged := mergeChannelsCompleted(alert.ChannelsCompleted, succeeded)
			if updateErr := queries.UpdateAlertChannelsCompleted(ctx, sqlc.UpdateAlertChannelsCompletedParams{
				ID:                alert.ID,
				ChannelsCompleted: merged,
			}); updateErr != nil {
				log.Printf("alertworker: failed to update channels_completed for alert %s: %v", alert.ID, updateErr)
			}
		}
		log.Printf("alertworker: dispatch failed for alert %s: %v", alert.ID, dispatchErr)
		failAlert(ctx, queries, alert, dispatchErr)
		return
	}

	if n, err := queries.CompleteAlert(ctx, alert.ID); err != nil {
		log.Printf("alertworker: failed to mark alert %s as completed: %v", alert.ID, err)
	} else if n == 0 {
		log.Printf("alertworker: alert %s already archived by another process", alert.ID)
	} else {
		metrics.AlertsProcessedTotal.WithLabelValues(alert.AlertType).Inc()
	}
}

// parseChannelsCompleted converts a comma-separated string (e.g. "email,discord")
// into a set for O(1) lookups.
func parseChannelsCompleted(s string) map[string]bool {
	if s == "" {
		return nil
	}
	m := make(map[string]bool)
	for _, ch := range strings.Split(s, ",") {
		if ch != "" {
			m[ch] = true
		}
	}
	return m
}

// mergeChannelsCompleted appends newly succeeded channel names to the existing
// comma-separated string, returning the updated value.
func mergeChannelsCompleted(existing string, succeeded []string) string {
	if existing == "" {
		return strings.Join(succeeded, ",")
	}
	return existing + "," + strings.Join(succeeded, ",")
}

// sanitizeErrorDetail returns a truncated error string safe for DB storage.
// External API errors (Discord, Slack, SMTP) may contain response bodies
// with internal URLs or tokens — cap to 256 chars to limit exposure.
func sanitizeErrorDetail(err error) string {
	s := err.Error()
	const maxLen = 256
	runes := []rune(s)
	if len(runes) > maxLen {
		s = string(runes[:maxLen]) + "...(truncated)"
	}
	return s
}

func failAlert(ctx context.Context, queries AlertQuerier, alert sqlc.AlertQueue, origErr error) {
	errDetail := pgtype.Text{String: sanitizeErrorDetail(origErr), Valid: true}

	if alert.RetryCount+1 >= alert.MaxRetries {
		// Terminal failure — move to alert_history.
		n, err := queries.FailAlertFinal(ctx, sqlc.FailAlertFinalParams{
			ID:          alert.ID,
			ErrorDetail: errDetail,
		})
		switch {
		case err != nil:
			log.Printf("alertworker: failed to archive alert %s to history: %v", alert.ID, err)
		case n == 0:
			log.Printf("alertworker: alert %s already archived by another process", alert.ID)
		default:
			metrics.AlertsFailedTotal.Inc()
		}
	} else {
		// Retryable — increment retry count and reset to pending.
		if err := queries.RetryAlert(ctx, sqlc.RetryAlertParams{
			ID:          alert.ID,
			ErrorDetail: errDetail,
		}); err != nil {
			log.Printf("alertworker: failed to retry alert %s: %v", alert.ID, err)
		}
	}
}
