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

// AlertsFailedTotal counts alerts that exhausted retries.
var AlertsFailedTotal = promauto.NewCounter(prometheus.CounterOpts{
	Namespace: "watchemgo",
	Name:      "alerts_failed_total",
	Help:      "Total alerts that failed after exhausting retries.",
})
