package metrics

import (
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promauto"
)

// Timer metrics — instrumented by StaleTimerManager in handlers/timers.go.

// ActiveTimers tracks the current number of scheduled stale timers.
var ActiveTimers = promauto.NewGauge(prometheus.GaugeOpts{
	Namespace: "watchemgo",
	Name:      "active_timers",
	Help:      "Number of currently scheduled stale-check timers.",
})

// TimersFired counts the total number of timers that fired and successfully
// marked a monitor as down.
var TimersFired = promauto.NewCounter(prometheus.CounterOpts{
	Namespace: "watchemgo",
	Name:      "timers_fired_total",
	Help:      "Total timers that fired and marked a monitor as down.",
})

// TimerRetries counts the total number of retry attempts after a failed
// UpdateMonitorStatus call in a timer callback.
var TimerRetries = promauto.NewCounter(prometheus.CounterOpts{
	Namespace: "watchemgo",
	Name:      "timer_retries_total",
	Help:      "Total retry attempts for failed timer DB updates.",
})
