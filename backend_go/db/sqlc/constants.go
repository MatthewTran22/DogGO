package sqlc

// Values must match the CHECK constraints in db/migrations.

const (
	MonitorStatusPending = "pending"
	MonitorStatusActive  = "active"
	MonitorStatusDown    = "down"
	MonitorStatusPaused  = "paused"
)

const (
	MonitorEventFirstPing = "first_ping"
	MonitorEventDown      = "down"
	MonitorEventRecovery  = "recovery"
)

const (
	AlertTypeDown     = "down"
	AlertTypeRecovery = "recovery"
)
