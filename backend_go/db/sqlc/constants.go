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
	// MonitorEventCustom marks a service-reported message/status carried on a
	// heartbeat. Unlike the others it is not a state transition — the monitor's
	// status is unchanged; the service is just reporting a soft failure.
	MonitorEventCustom = "custom"
)

const (
	AlertTypeMonitoringGap = "monitoring_gap"
	AlertTypeDown          = "down"
	AlertTypeRecovery      = "recovery"
	// AlertTypeCustom is the alert raised for a service-reported message/status.
	AlertTypeCustom = "custom"
)
