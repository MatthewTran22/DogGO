package metrics

import (
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promauto"
)

// Stale checker metrics — instrumented by the stalechecker process.

// StaleChecksTotal counts stale monitors detected and marked as down.
var StaleChecksTotal = promauto.NewCounter(prometheus.CounterOpts{
	Namespace: "watchemgo",
	Name:      "stale_checks_total",
	Help:      "Total monitors detected as stale and marked down.",
})

// Alert queue metrics — instrumented by stalechecker and alertworker processes.

// AlertsEnqueuedTotal counts alerts added to the queue, labeled by alert_type.
var AlertsEnqueuedTotal = promauto.NewCounterVec(prometheus.CounterOpts{
	Namespace: "watchemgo",
	Name:      "alerts_enqueued_total",
	Help:      "Total alerts enqueued for processing.",
}, []string{"alert_type"})

// AlertsProcessedTotal counts alerts successfully processed, labeled by alert_type.
var AlertsProcessedTotal = promauto.NewCounterVec(prometheus.CounterOpts{
	Namespace: "watchemgo",
	Name:      "alerts_processed_total",
	Help:      "Total alerts successfully processed.",
}, []string{"alert_type"})

// AlertsEnqueueFailedTotal counts alerts that failed to enqueue (alert silently lost).
var AlertsEnqueueFailedTotal = promauto.NewCounterVec(prometheus.CounterOpts{
	Namespace: "watchemgo",
	Name:      "alerts_enqueue_failed_total",
	Help:      "Total alerts that failed to enqueue (monitor marked down but alert lost).",
}, []string{"alert_type"})

// AlertChannelOutcomesTotal counts per-channel delivery attempt outcomes,
// labeled by channel (email/discord/slack) and outcome
// (sent/transient/permanent/unavailable; see sqlc.ChannelOutcome).
var AlertChannelOutcomesTotal = promauto.NewCounterVec(prometheus.CounterOpts{
	Namespace: "watchemgo",
	Name:      "alert_channel_outcomes_total",
	Help:      "Total per-channel alert delivery attempts, by outcome.",
}, []string{"channel", "outcome"})

// AlertsFailedTotal counts alerts archived as failed: no channel was ever
// sent (permanent/unavailable outcomes, or transient ones out of retries).
var AlertsFailedTotal = promauto.NewCounter(prometheus.CounterOpts{
	Namespace: "watchemgo",
	Name:      "alerts_failed_total",
	Help:      "Total alerts archived as failed (no channel was ever sent).",
})

// Monitor event-log metrics — instrumented by the heartbeat handler and stalechecker.

// MonitorEventInsertFailedTotal counts monitor_events rows that the heartbeat
// handler or stalechecker failed to insert. The status flip and any alert
// already committed; a non-zero value here means the analytics page is missing
// rows. Labeled by event_type ("first_ping" / "recovery" come from the
// heartbeat handler, "down" comes from stalechecker), which doubles as a
// source proxy. Stalechecker batch failures increment by len(ids), so the
// counter reflects rows lost rather than call-site failures.
var MonitorEventInsertFailedTotal = promauto.NewCounterVec(prometheus.CounterOpts{
	Namespace: "watchemgo",
	Name:      "monitor_event_insert_failed_total",
	Help:      "Total monitor_events rows that failed to insert (event log row lost; status change already committed).",
}, []string{"event_type"})
