// Pure-HTTP endpoint functions. No React, no caching — just typed fetches.
// Hooks layer wraps these in useQuery/useMutation.

import { apiFetch } from './client'
import type { ServersListParams } from './queryKeys'
import type {
  AppConfig,
  DiscordGuildChannels,
  LinkedProvider,
  ListMonitorEventsResponse,
  ListServersResponse,
  Monitor,
  MonitorPage,
  MonitorWithKey,
  PublicAccessSettings,
  Provider,
  RotateKeyResponse,
  ServerRequest,
  SessionUser,
  SlackChannelsResponse,
  SlackWorkspace,
  UserProfile,
  MonitorUptime,
} from '../types'

// ── Session / config ────────────────────────────────────────────────────────

export const getMe = () =>
  apiFetch<SessionUser>('/api/me', { skipUnauthorizedRedirect: true })

// Public endpoint: a 401 here must not bounce a signed-out visitor off /login.
export const getConfig = () => apiFetch<AppConfig>('/api/config', { skipUnauthorizedRedirect: true })

// ── User profile ────────────────────────────────────────────────────────────

export const getUserProfile = () => apiFetch<UserProfile>('/api/user')

export const updateUserProfile = (body: UserProfile) =>
  apiFetch<UserProfile>('/api/user', { method: 'PUT', body })

export const deleteAccount = () =>
  apiFetch<void>('/api/user', { method: 'DELETE' })

// ── Linked OAuth providers ──────────────────────────────────────────────────

export const signInToMock = () =>
  apiFetch<void>('/api/mock/login', { method: 'POST', skipUnauthorizedRedirect: true })

export const listProviders = () =>
  apiFetch<LinkedProvider[]>('/api/user/providers')

export const unlinkProvider = (provider: Provider) =>
  apiFetch<void>(`/api/user/providers/${provider}`, { method: 'DELETE' })

// ── Monitors / servers ──────────────────────────────────────────────────────

export const listServers = ({ page, sort, search }: ServersListParams) => {
  const params = new URLSearchParams()
  params.set('page', String(page))
  params.set('sort', sort)
  if (search) params.set('search', search)
  return apiFetch<ListServersResponse>(`/api/servers?${params.toString()}`)
}

export const createServer = (body: ServerRequest) =>
  apiFetch<MonitorWithKey>('/api/servers', { method: 'POST', body })

export const updateServer = (id: string, body: ServerRequest) =>
  apiFetch<Monitor>(`/api/servers/${id}`, { method: 'PUT', body })

export const deleteServer = (id: string) =>
  apiFetch<void>(`/api/servers/${id}`, { method: 'DELETE' })

export const rotateApiKey = (id: string) =>
  apiFetch<RotateKeyResponse>(`/api/servers/${id}/rotate`, { method: 'POST' })

// ── Unified monitor page / public access ──────────────────────────────────

export const getMonitorPage = (id: string) =>
  apiFetch<MonitorPage>(`/api/monitors/${encodeURIComponent(id)}`, {
    skipUnauthorizedRedirect: true,
  })

export const getMonitorUptime = (id: string, timeZone: string) =>
  apiFetch<MonitorUptime>(
    `/api/monitors/${encodeURIComponent(id)}/uptime?${new URLSearchParams({ tz: timeZone }).toString()}`,
    { skipUnauthorizedRedirect: true },
  )

export const getPublicAccess = (id: string) =>
  apiFetch<PublicAccessSettings>(
    `/api/monitors/${encodeURIComponent(id)}/public-access`,
  )

export const setPublicAccess = (id: string, enabled: boolean) =>
  apiFetch<PublicAccessSettings>(
    `/api/monitors/${encodeURIComponent(id)}/public-access`,
    { method: 'PUT', body: { enabled } },
  )

// ── Monitor events ──────────────────────────────────────────────────────────

// The event log shows this many events at first and adds this many per
// "Show more", so a flapping monitor doesn't produce a very long page.
export const EVENTS_PAGE_SIZE = 10

export type MonitorEventsCursor = { before: string; before_id: string }

export const listMonitorEvents = (
  id: string,
  cursor?: MonitorEventsCursor,
) => {
  const params = new URLSearchParams({ limit: String(EVENTS_PAGE_SIZE) })
  if (cursor) {
    params.set('before', cursor.before)
    params.set('before_id', cursor.before_id)
  }
  return apiFetch<ListMonitorEventsResponse>(
    `/api/monitors/${encodeURIComponent(id)}/events?${params.toString()}`,
    { skipUnauthorizedRedirect: true },
  )
}

// ── Discord ─────────────────────────────────────────────────────────────────

export const getDiscordChannels = () =>
  apiFetch<DiscordGuildChannels[]>('/api/discord/channels')

// ── Slack ───────────────────────────────────────────────────────────────────

export const getSlackWorkspaces = () =>
  apiFetch<SlackWorkspace[]>('/api/slack/workspaces')

export const getSlackChannels = (workspaceId: string) =>
  apiFetch<SlackChannelsResponse>(
    `/api/slack/channels?workspace_id=${encodeURIComponent(workspaceId)}`,
  )

export const uninstallSlackWorkspace = (workspaceId: string) =>
  apiFetch<void>(`/api/slack/workspaces/${encodeURIComponent(workspaceId)}`, {
    method: 'DELETE',
  })
