package sqlc

// Values must match the CHECK constraints in db/migrations.

const (
	MonitorStatusPending = "pending"
	MonitorStatusActive  = "active"
	MonitorStatusDown    = "down"
	MonitorStatusPaused  = "paused"
)

const (
	MonitorEventMonitoringGap     = "monitoring_gap"
	MonitorEventMonitoringResumed = "monitoring_resumed"
	MonitorEventFirstPing         = "first_ping"
	MonitorEventDown              = "down"
	MonitorEventRecovery          = "recovery"
)

const (
	AlertTypeMonitoringGap = "monitoring_gap"
	AlertTypeDown          = "down"
	AlertTypeRecovery      = "recovery"
)
