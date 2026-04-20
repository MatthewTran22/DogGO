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

// Rate limiter metrics — instrumented by the ratelimiter process.

// RateLimitChecksTotal counts total rate limit checks performed.
var RateLimitChecksTotal = promauto.NewCounter(prometheus.CounterOpts{
	Namespace: "watchemgo",
	Name:      "ratelimit_checks_total",
	Help:      "Total rate limit checks performed.",
})

// RateLimitExceededTotal counts requests rejected due to rate limit.
var RateLimitExceededTotal = promauto.NewCounter(prometheus.CounterOpts{
	Namespace: "watchemgo",
	Name:      "ratelimit_exceeded_total",
	Help:      "Total requests rejected by rate limiter (429).",
})

// RateLimitForwardedTotal counts requests forwarded to upstream.
var RateLimitForwardedTotal = promauto.NewCounter(prometheus.CounterOpts{
	Namespace: "watchemgo",
	Name:      "ratelimit_forwarded_total",
	Help:      "Total requests forwarded to upstream after passing rate limit.",
})
