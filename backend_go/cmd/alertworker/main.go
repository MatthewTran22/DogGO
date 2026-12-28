package main

import (
	"bytes"
	"context"
	"fmt"
	"log"
	"os"
	"slices"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/joho/godotenv"

	"watchemgo/db/sqlc"
	"watchemgo/encrypt"
	"watchemgo/features"
	"watchemgo/metrics"
	"watchemgo/mockmode"
	"watchemgo/notify"
	"watchemgo/workerutil"
)

// AlertQuerier abstracts the sqlc.Queries methods used by alertworker,
// enabling unit tests with mock implementations.
type AlertQuerier interface {
	GetUserNotificationInfo(ctx context.Context, id uuid.UUID) (sqlc.GetUserNotificationInfoRow, error)
	CompleteAlert(ctx context.Context, arg sqlc.CompleteAlertParams) (int64, error)
	RetryAlert(ctx context.Context, arg sqlc.RetryAlertParams) (int64, error)
	FailAlertFinal(ctx context.Context, arg sqlc.FailAlertFinalParams) (int64, error)
	DequeueAlerts(ctx context.Context, arg sqlc.DequeueAlertsParams) ([]sqlc.AlertQueue, error)
	ClaimStaleProcessing(ctx context.Context, batchSize int32) ([]sqlc.AlertQueue, error)
}

// Notifier abstracts the notification service for unit testing.
type Notifier interface {
	Send(ctx context.Context, kind string, ac notify.AlertContext, skip map[string]bool) (map[string]notify.Result, error)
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
			var notifier Notifier = buildNotifier(features.AlertChannels)
			batchSize := int32(10)
			return func(ctx context.Context) {
				processAlerts(ctx, queries, notifier, batchSize)
			}
		},
	})
}

// buildNotifier creates an adapter for each configured channel; on restricts
// every alert to the channels turned on. In mock mode every channel gets a
// log adapter instead, and no provider configuration is read.
func buildNotifier(on map[string]bool) *notify.NotificationService {
	if mockmode.Enabled() {
		log.Println("MOCK MODE: alerts are logged locally; no external notifications will be sent")
		return notify.NewNotificationService(on, notify.LogAdapters()...)
	}
	var adapters []notify.Adapter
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
		adapters = append(adapters, notify.NewSMTPAlerter(host, smtpPort, smtpUser, smtpPass, smtpFrom))
		log.Println("alertworker: SMTP alerter configured")
	}

	if token := os.Getenv("DISCORD_BOT_TOKEN"); token != "" {
		adapters = append(adapters, notify.NewDiscordAlerter(notify.NewDiscordHTTP(token)))
		log.Println("alertworker: Discord alerter configured")
	}

	if os.Getenv("SLACK_CLIENT_ID") != "" {
		adapters = append(adapters, notify.NewSlackAlerter(notify.NewSlackHTTP()))
		log.Println("alertworker: Slack alerter configured")
	}

	return notify.NewNotificationService(on, adapters...)
}

func processAlerts(ctx context.Context, queries AlertQuerier, notifier Notifier, batchSize int32) {
	// The budget governs admission only. A claim and its delivery use the
	// parent context, even if the batch runs past the admission deadline.
	deadline := time.Now().Add(5 * time.Second)
	var excludedIDs []uuid.UUID

	// Alerts stuck in processing (their worker died mid-attempt) count as a
	// transient attempt: retried while retries remain, archived otherwise.
	// The claim uses SKIP LOCKED and is a no-op when nothing is stuck.
	stuck, err := queries.ClaimStaleProcessing(ctx, batchSize)
	if err != nil {
		log.Printf("alertworker: failed to claim stale processing alerts: %v", err)
	}
	for _, alert := range stuck {
		excludedIDs = append(excludedIDs, alert.ID)
		log.Printf("alertworker: alert %s was stuck in processing", alert.ID)
		apply(ctx, queries, alert, decide(attempt{
			prior:       priorOutcomes(alert),
			abort:       &notify.Result{Outcome: sqlc.ChannelOutcomeTransient, Err: errStuck},
			retriesLeft: retriesLeft(alert),
		}))
	}

	for ctx.Err() == nil && time.Now().Before(deadline) {
		alerts, err := queries.DequeueAlerts(ctx, sqlc.DequeueAlertsParams{
			BatchSize:   batchSize,
			ExcludedIds: excludedIDs,
		})
		if err != nil {
			log.Printf("alertworker: failed to dequeue alerts: %v", err)
			return
		}

		for _, alert := range alerts {
			excludedIDs = append(excludedIDs, alert.ID)
		}
		dispatchBatch(ctx, queries, notifier, alerts)
		if len(alerts) < int(batchSize) {
			return
		}
	}
}

// dispatchBatch waits for all monitor groups before another batch can be
// claimed. Each worker delivers one group's alerts in order.
func dispatchBatch(ctx context.Context, queries AlertQuerier, notifier Notifier, alerts []sqlc.AlertQueue) {
	const maxConcurrent = 5
	groups := make(map[uuid.UUID][]sqlc.AlertQueue)
	for _, alert := range alerts {
		groups[alert.MonitorID] = append(groups[alert.MonitorID], alert)
	}

	work := make(chan []sqlc.AlertQueue, len(groups))
	for _, group := range groups {
		work <- group
	}
	close(work)

	var workers sync.WaitGroup
	for range min(maxConcurrent, len(groups)) {
		workers.Go(func() {
			for group := range work {
				// UPDATE RETURNING does not guarantee the claim's selection order.
				slices.SortFunc(group, func(a, b sqlc.AlertQueue) int {
					if order := a.CreatedAt.Compare(b.CreatedAt); order != 0 {
						return order
					}
					return bytes.Compare(a.ID[:], b.ID[:])
				})
				for _, alert := range group {
					dispatchAlert(ctx, queries, notifier, alert)
				}
			}
		})
	}
	workers.Wait()
}

// alertContext builds the channel-agnostic alert input. NULL text columns map
// to empty strings. The service-reported text and OccurredAt come from the
// alert row rather than the monitor's notification config: they are per-alert
// data. The service text is captured from the heartbeat that raised it (empty
// for down/recovery, where both columns are NULL); OccurredAt is the row's
// created_at, so a retried or backlogged alert shows when it happened.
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
		OccurredAt:       alert.CreatedAt,
	}
}

// dispatchAlert runs one delivery attempt for a dequeued alert: load the
// monitor's notification info, send on every channel not yet final, decide
// the next state, and apply exactly one transition.
func dispatchAlert(ctx context.Context, queries AlertQuerier, notifier Notifier, alert sqlc.AlertQueue) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()

	a := attempt{prior: priorOutcomes(alert), retriesLeft: retriesLeft(alert)}

	info, err := queries.GetUserNotificationInfo(ctx, alert.MonitorID)
	if err != nil {
		log.Printf("alertworker: failed to get notification info for monitor %s: %v", alert.MonitorID, err)
		a.abort = &notify.Result{Outcome: sqlc.ChannelOutcomeTransient, Err: fmt.Errorf("load notification info: %w", err)}
		apply(ctx, queries, alert, decide(a))
		return
	}

	results, err := notifier.Send(ctx, alert.AlertType, alertContext(info, alert), finalChannels(a.prior))
	if err != nil {
		// Send fails as a whole only for an unknown alert kind: it can never
		// be delivered, so the attempt is permanent.
		a.abort = &notify.Result{Outcome: sqlc.ChannelOutcomePermanent, Err: err}
	}
	a.results = results
	for ch, r := range results {
		metrics.AlertChannelOutcomesTotal.WithLabelValues(ch, string(r.Outcome)).Inc()
	}
	apply(ctx, queries, alert, decide(a))
}

// retriesLeft reports whether the alert may be retried after this attempt.
func retriesLeft(alert sqlc.AlertQueue) bool {
	return alert.RetryCount+1 < alert.MaxRetries
}

// apply performs the one transition s chose and, if the row moved, that
// transition's logging and metrics. Each query only moves a row that is still
// processing, so a row another worker already moved is left alone.
func apply(ctx context.Context, queries AlertQuerier, alert sqlc.AlertQueue, s step) {
	detail := pgtype.Text{}
	if s.detail != "" {
		detail = pgtype.Text{String: sanitizeErrorDetail(s.detail), Valid: true}
	}
	results := s.channelResults

	switch s.to {
	case toRetry:
		n, err := queries.RetryAlert(ctx, sqlc.RetryAlertParams{
			ID:                alert.ID,
			ErrorDetail:       detail,
			ChannelResults:    results,
			ChannelsCompleted: sentChannels(results),
		})
		if moved(alert, "retry", n, err) {
			log.Printf("alertworker: alert %s will be retried: %s", alert.ID, s.detail)
		}
	case toCompleted:
		n, err := queries.CompleteAlert(ctx, sqlc.CompleteAlertParams{ID: alert.ID, ErrorDetail: detail, ChannelResults: results})
		if moved(alert, "complete", n, err) {
			metrics.AlertsProcessedTotal.WithLabelValues(alert.AlertType).Inc()
		}
	case toFailed:
		n, err := queries.FailAlertFinal(ctx, sqlc.FailAlertFinalParams{ID: alert.ID, ErrorDetail: detail, ChannelResults: results})
		if moved(alert, "fail", n, err) {
			log.Printf("alertworker: alert %s failed: %s", alert.ID, s.detail)
			metrics.AlertsFailedTotal.Inc()
		}
	}
}

// moved reports whether a transition query moved the alert, logging why not.
func moved(alert sqlc.AlertQueue, what string, n int64, err error) bool {
	switch {
	case err != nil:
		log.Printf("alertworker: failed to %s alert %s: %v", what, alert.ID, err)
		return false
	case n == 0:
		log.Printf("alertworker: alert %s is no longer processing; %s skipped", alert.ID, what)
		return false
	}
	return true
}

// sanitizeErrorDetail returns a truncated error string safe for DB storage.
// External API errors (Discord, Slack, SMTP) may contain response bodies
// with internal URLs or tokens — cap to 256 chars to limit exposure.
func sanitizeErrorDetail(s string) string {
	const maxLen = 256
	runes := []rune(s)
	if len(runes) > maxLen {
		s = string(runes[:maxLen]) + "...(truncated)"
	}
	return s
}
