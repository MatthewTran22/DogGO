import { beforeEach, describe, expect, it, vi, type Mock } from 'vitest'
import * as endpoints from '@/api/endpoints'
import { ApiError, UNAUTHORIZED_EVENT } from '@/api/client'
import { jsonResponse, noContent } from '../setup'

function fetchMock() {
  return globalThis.fetch as unknown as Mock
}

function lastCall() {
  const calls = fetchMock().mock.calls
  const [url, init] = calls[calls.length - 1] as [string, RequestInit]
  return {
    url,
    method: init.method,
    body: init.body === undefined ? undefined : JSON.parse(init.body as string),
  }
}

beforeEach(() => {
  fetchMock().mockImplementation(async () => jsonResponse({ ok: true }))
})

describe('endpoints', () => {
  it.each([
    ['getMe', () => endpoints.getMe(), '/api/me', 'GET'],
    ['getConfig', () => endpoints.getConfig(), '/api/config', 'GET'],
    ['getUserProfile', () => endpoints.getUserProfile(), '/api/user', 'GET'],
    ['deleteAccount', () => endpoints.deleteAccount(), '/api/user', 'DELETE'],
    ['signInToMock', () => endpoints.signInToMock(), '/api/mock/login', 'POST'],
    ['listProviders', () => endpoints.listProviders(), '/api/user/providers', 'GET'],
    [
      'unlinkProvider',
      () => endpoints.unlinkProvider('github'),
      '/api/user/providers/github',
      'DELETE',
    ],
    ['deleteServer', () => endpoints.deleteServer('m1'), '/api/servers/m1', 'DELETE'],
    ['rotateApiKey', () => endpoints.rotateApiKey('m1'), '/api/servers/m1/rotate', 'POST'],
    [
      'getMonitorPage',
      () => endpoints.getMonitorPage('a/b'),
      '/api/monitors/a%2Fb',
      'GET',
    ],
    [
      'getPublicAccess',
      () => endpoints.getPublicAccess('m 1'),
      '/api/monitors/m%201/public-access',
      'GET',
    ],
    ['getDiscordChannels', () => endpoints.getDiscordChannels(), '/api/discord/channels', 'GET'],
    ['getSlackWorkspaces', () => endpoints.getSlackWorkspaces(), '/api/slack/workspaces', 'GET'],
    [
      'getSlackChannels',
      () => endpoints.getSlackChannels('T 1&x'),
      '/api/slack/channels?workspace_id=T%201%26x',
      'GET',
    ],
    [
      'uninstallSlackWorkspace',
      () => endpoints.uninstallSlackWorkspace('T/1'),
      '/api/slack/workspaces/T%2F1',
      'DELETE',
    ],
  ] as const)('%s sends %s %s without a body', async (_name, call, url, method) => {
    await call()
    expect(lastCall()).toEqual({ url, method, body: undefined })
  })

  it('updateUserProfile PUTs the profile as JSON', async () => {
    await endpoints.updateUserProfile({ name: 'Ada', email: 'a@b.com' })
    expect(lastCall()).toEqual({
      url: '/api/user',
      method: 'PUT',
      body: { name: 'Ada', email: 'a@b.com' },
    })
  })

  const serverBody = {
    name: 'web',
    interval_sec: 60,
    grace_period: 2,
    notify_channels: ['email', 'slack'],
    slack_channel_id: 'C123456789',
    slack_workspace_id: 'T1',
  }

  it('createServer POSTs the server request', async () => {
    await endpoints.createServer(serverBody)
    expect(lastCall()).toEqual({ url: '/api/servers', method: 'POST', body: serverBody })
  })

  it('updateServer PUTs the server request to the monitor id', async () => {
    await endpoints.updateServer('m1', serverBody)
    expect(lastCall()).toEqual({ url: '/api/servers/m1', method: 'PUT', body: serverBody })
  })

  it('setPublicAccess PUTs the enabled flag', async () => {
    await endpoints.setPublicAccess('m1', true)
    expect(lastCall()).toEqual({
      url: '/api/monitors/m1/public-access',
      method: 'PUT',
      body: { enabled: true },
    })
    await endpoints.setPublicAccess('m1', false)
    expect(lastCall().body).toEqual({ enabled: false })
  })

  describe('listServers', () => {
    it('sends page and sort, and omits an empty search', async () => {
      await endpoints.listServers({ page: 2, sort: 'name', search: '' })
      expect(lastCall()).toEqual({
        url: '/api/servers?page=2&sort=name',
        method: 'GET',
        body: undefined,
      })
    })

    it('encodes a non-empty search term', async () => {
      await endpoints.listServers({ page: 1, sort: 'status', search: 'web & db' })
      expect(lastCall().url).toBe('/api/servers?page=1&sort=status&search=web+%26+db')
    })

    it('returns the decoded JSON body', async () => {
      const body = {
        servers: [],
        total: 0,
        page: 1,
        per_page: 5,
        monitor_count: 0,
        monitor_limit: null,
      }
      fetchMock().mockImplementation(async () => jsonResponse(body))
      await expect(
        endpoints.listServers({ page: 1, sort: 'created', search: '' }),
      ).resolves.toEqual(body)
    })
  })

  describe('getMonitorUptime', () => {
    it('sends the viewer time zone and skips the global 401 redirect', async () => {
      const listener = vi.fn()
      window.addEventListener(UNAUTHORIZED_EVENT, listener)
      await endpoints.getMonitorUptime('m/1', 'America/Los_Angeles')
      expect(lastCall().url).toBe('/api/monitors/m%2F1/uptime?tz=America%2FLos_Angeles')
      fetchMock().mockImplementation(async () => new Response('nope', { status: 401 }))
      await expect(endpoints.getMonitorUptime('m1', 'UTC')).rejects.toMatchObject({ status: 401 })
      window.removeEventListener(UNAUTHORIZED_EVENT, listener)
      expect(listener).not.toHaveBeenCalled()
    })
  })

  describe('listMonitorEvents', () => {
    it('requests the first page with only a limit', async () => {
      await endpoints.listMonitorEvents('m/1')
      expect(lastCall()).toEqual({
        url: '/api/monitors/m%2F1/events?limit=10',
        method: 'GET',
        body: undefined,
      })
    })

    it('adds both cursor fields when paging back', async () => {
      await endpoints.listMonitorEvents('m1', {
        before: '2026-05-10T12:00:00Z',
        before_id: 'e9',
      })
      const url = new URL(lastCall().url, 'https://x.test')
      expect(url.pathname).toBe('/api/monitors/m1/events')
      expect(Object.fromEntries(url.searchParams)).toEqual({
        limit: '10',
        before: '2026-05-10T12:00:00Z',
        before_id: 'e9',
      })
    })

    it('does not fire the global unauthorized event on 401', async () => {
      const listener = vi.fn()
      window.addEventListener(UNAUTHORIZED_EVENT, listener)
      fetchMock().mockImplementation(
        async () => new Response('nope', { status: 401 }),
      )
      await expect(endpoints.listMonitorEvents('m1')).rejects.toMatchObject({
        status: 401,
      })
      window.removeEventListener(UNAUTHORIZED_EVENT, listener)
      expect(listener).not.toHaveBeenCalled()
    })
  })

  it('maps API errors to ApiError with the server error code', async () => {
    fetchMock().mockImplementation(async () =>
      jsonResponse({ error: 'monitor_limit_reached' }, 403),
    )
    const err = await endpoints
      .createServer(serverBody)
      .catch((e: unknown) => e)
    expect(err).toBeInstanceOf(ApiError)
    expect(err).toMatchObject({ status: 403, code: 'monitor_limit_reached' })
  })

  it('resolves 204 responses to undefined', async () => {
    fetchMock().mockImplementation(async () => noContent())
    await expect(endpoints.deleteServer('m1')).resolves.toBeUndefined()
  })
})
