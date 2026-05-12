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
  MonitorWithKey,
  Provider,
  RotateKeyResponse,
  ServerRequest,
  SessionUser,
  SlackChannelsResponse,
  SlackWorkspace,
  UserProfile,
} from '../types'

// ── Session / config ────────────────────────────────────────────────────────

export const getMe = () =>
  apiFetch<SessionUser>('/api/me', { skipUnauthorizedRedirect: true })

export const getConfig = () => apiFetch<AppConfig>('/api/config')

// ── User profile ────────────────────────────────────────────────────────────

export const getUserProfile = () => apiFetch<UserProfile>('/api/user')

export const updateUserProfile = (body: UserProfile) =>
  apiFetch<UserProfile>('/api/user', { method: 'PUT', body })

export const deleteAccount = () =>
  apiFetch<void>('/api/user', { method: 'DELETE' })

// ── Linked OAuth providers ──────────────────────────────────────────────────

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

export const getServer = (id: string) =>
  apiFetch<Monitor>(`/api/servers/${id}`)

export const createServer = (body: ServerRequest) =>
  apiFetch<MonitorWithKey>('/api/servers', { method: 'POST', body })

export const updateServer = (id: string, body: ServerRequest) =>
  apiFetch<Monitor>(`/api/servers/${id}`, { method: 'PUT', body })

export const deleteServer = (id: string) =>
  apiFetch<void>(`/api/servers/${id}`, { method: 'DELETE' })

export const rotateApiKey = (id: string) =>
  apiFetch<RotateKeyResponse>(`/api/servers/${id}/rotate`, { method: 'POST' })

// ── Monitor events ──────────────────────────────────────────────────────────

export type MonitorEventsCursor = { before: string; before_id: string }

export const listMonitorEvents = (
  id: string,
  cursor?: MonitorEventsCursor,
) => {
  const params = new URLSearchParams({ limit: '50' })
  if (cursor) {
    params.set('before', cursor.before)
    params.set('before_id', cursor.before_id)
  }
  return apiFetch<ListMonitorEventsResponse>(
    `/api/servers/${encodeURIComponent(id)}/events?${params.toString()}`,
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
