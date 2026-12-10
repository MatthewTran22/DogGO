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

// ChannelOutcome is how one channel's attempt to deliver one alert ended: the
// values of alert_queue/alert_history.channel_results (the channel_results
// domain CHECK in migration 000020 mirrors them). notify's adapters classify
// errors into these; the alertworker's delivery state machine decides the
// alert's next state from them.
type ChannelOutcome string

const (
	// ChannelOutcomeSent: the provider accepted the alert.
	ChannelOutcomeSent ChannelOutcome = "sent"
	// ChannelOutcomeTransient: the provider is unavailable right now (network
	// error, timeout, HTTP 5xx or 429, SMTP 4xx reply); a later attempt may
	// work. Errors nobody classified are transient too. The only outcome that
	// is not final: the channel is retried.
	ChannelOutcomeTransient ChannelOutcome = "transient"
	// ChannelOutcomePermanent: the alert can never be delivered as configured
	// (Discord 400/401/403/404, Slack channel_not_found/invalid_auth/...,
	// SMTP 5xx reply). Retrying cannot help.
	ChannelOutcomePermanent ChannelOutcome = "permanent"
	// ChannelOutcomeUnavailable: the monitor has no target on this channel
	// (Discord with no channel and no linked Discord user, Slack with no bot
	// token). Nothing was attempted.
	ChannelOutcomeUnavailable ChannelOutcome = "unavailable"
)
