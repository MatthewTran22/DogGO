// Types mirror the JSON shapes returned by the Go backend (backend_go/handlers/*.go)
// Field names are snake_case to match the json tags exactly. Do not introduce a
// translation layer — keep types and wire format in lockstep.

export type MonitorStatus = 'active' | 'down' | 'pending' | 'paused' | 'unknown'

export type MonitorEventType =
  | 'first_ping'
  | 'down'
  | 'recovery'
  | 'monitoring_gap'
  | 'monitoring_resumed'
  | 'custom'

export type Provider = 'google' | 'github' | 'discord'

// GET /api/monitors/{id}/events — public/owner-safe event response.
// Cursor pagination: when next_before / next_before_id are non-null, supply
// both as ?before=&before_id= on the next request.
// service_message / service_status carry text the monitored service reported on
// its own heartbeat. Non-null only on 'custom' events, and either one alone may
// be set — a service can report just a message or just a status.
// Owner-only: for non-owner viewers the backend omits both keys entirely (and
// never sends 'custom' rows), so they are optional here, not just nullable.
export type MonitorEvent = {
  id: string
  event_type: MonitorEventType
  occurred_at: string
  service_message?: string | null
  service_status?: string | null
}

export type ListMonitorEventsResponse = {
  events: MonitorEvent[]
  next_before: string | null
  next_before_id: string | null
}

// Monitor returned by GET /api/servers (list rows), GET /api/servers/{id},
// PUT /api/servers/{id}. api_key is NOT included on these responses.
export type Monitor = {
  monitoring_gap_started_at?: string | null
  monitoring_gap_ended_at?: string | null
  id: string
  user_id: string
  name: string
  interval_sec: number
  grace_period: number
  status: MonitorStatus
  last_ping_at: string | null
  // Computed by the API; null until the first heartbeat.
  due_at: string | null
  deadline_at: string | null
  created_at: string
  notify_email: boolean
  notify_discord: boolean
  discord_channel_id: string | null
  notify_slack: boolean
  slack_channel_id: string | null
  slack_workspace_id: string | null
  slack_workspace_name?: string | null
}

// POST /api/servers returns the explicit monitor response plus api_key.
export type MonitorWithKey = Monitor & { api_key: string }

// GET /api/servers wraps the list with pagination + usage metadata.
export type ListServersResponse = {
  servers: Monitor[]
  total: number
  page: number
  per_page: number
  monitor_count: number
  monitor_limit: number | null
}

// Body shape accepted by POST /api/servers and PUT /api/servers/{id}.
export type ServerRequest = {
  name: string
  interval_sec: number
  grace_period: number
  notify_channels: string[]
  discord_channel_id?: string | null
  slack_channel_id?: string | null
  slack_workspace_id?: string | null
}

// POST /api/servers/{id}/rotate
export type RotateKeyResponse = { api_key: string }

// GET /api/monitors/{id} — safe for owners and anonymous public viewers.
export type MonitorPage = {
  outage_started_at?: string | null
  outage_ended_at?: string | null
  monitoring_gap_started_at?: string | null
  monitoring_gap_ended_at?: string | null
  id: string
  name: string
  status: MonitorStatus
  last_heartbeat_at: string | null
  due_at: string | null
  deadline_at: string | null
  observed_at: string
  is_owner: boolean
}

// Per-day uptime for the monitor page's 30-day strip, in the viewer's time zone.
export type UptimeDay = {
  date: string // YYYY-MM-DD
  monitored_seconds: number
  down_seconds: number
}

export type MonitorUptime = {
  time_zone: string
  days: UptimeDay[]
  // Null when nothing was monitored in the period.
  uptime_percent: number | null
}

// Owner-only configuration returned by /api/monitors/{id}/public-access.
export type PublicAccessSettings = {
  enabled: boolean
  public_url: string | null
}

// GET /api/me — auth.SessionUser
export type SessionUser = {
  user_id: string
  email: string
  name: string
  avatar_url: string
  provider: string
}

// GET /api/config — the optional keys are only present if the corresponding
// env var is set. `features` lists the optional alert channels turned on
// (e.g. ["discord"]); email is always available and never listed.
export type AppConfig = {
  mock_mode?: 'true'
  discord_client_id?: string
  slack_client_id?: string
  features: string[]
}

// GET /api/user, PUT /api/user
export type UserProfile = {
  name: string
  email: string
}

// GET /api/user/providers — sqlc.GetProvidersByUserIDRow[]
export type LinkedProvider = {
  provider: Provider
  provider_id: string
}

// GET /api/discord/channels — notify.GuildChannels[].
// 403 returns { error: "discord_reauth_required" } instead.
export type DiscordGuild = {
  id: string
  name: string
  icon: string
}

export type DiscordChannel = {
  id: string
  name: string
  type: number
  position: number
}

export type DiscordGuildChannels = {
  guild: DiscordGuild
  channels: DiscordChannel[]
}

// GET /api/slack/workspaces
export type SlackWorkspace = {
  id: string
  team_id: string
  team_name: string
  created_at: string
}

// GET /api/slack/channels?workspace_id=...
export type SlackChannel = {
  id: string
  name: string
}

export type SlackChannelsResponse = {
  installed: boolean
  channels: SlackChannel[]
}
