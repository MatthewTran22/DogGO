import { describe, expect, it, vi } from 'vitest'
import { ApiError, UNAUTHORIZED_EVENT, apiFetch } from './client'
import { jsonResponse, noContent } from '../test/setup'

describe('apiFetch', () => {
  it('attaches X-CSRF-Token on POST when cookie is set', async () => {
    document.cookie = '__Host-csrf_token=tok-123; path=/; secure'
    const fetchMock = vi.fn<typeof fetch>(async () => jsonResponse({ ok: true }))
    globalThis.fetch = fetchMock as typeof fetch

    await apiFetch('/api/servers', { method: 'POST', body: { name: 'x' } })

    const init = (fetchMock.mock.calls[0]?.[1] ?? {}) as RequestInit
    const headers = new Headers(init.headers)
    expect(headers.get('X-CSRF-Token')).toBe('tok-123')
    expect(headers.get('Content-Type')).toBe('application/json')
    expect(init.credentials).toBe('include')
  })

  it('does not attach X-CSRF-Token on GET', async () => {
    document.cookie = '__Host-csrf_token=tok-abc; path=/; secure'
    const fetchMock = vi.fn<typeof fetch>(async () => jsonResponse({ servers: [] }))
    globalThis.fetch = fetchMock as typeof fetch

    await apiFetch('/api/servers')

    const init = (fetchMock.mock.calls[0]?.[1] ?? {}) as RequestInit
    const headers = new Headers(init.headers)
    expect(headers.get('X-CSRF-Token')).toBeNull()
  })

  it('throws ApiError carrying status and message on error response', async () => {
    globalThis.fetch = vi.fn(
      async () => new Response('monitor not found', { status: 404 }),
    ) as typeof fetch

    await expect(apiFetch('/api/servers/x')).rejects.toMatchObject({
      name: 'ApiError',
      status: 404,
      message: 'monitor not found',
    })
  })

  it('dispatches UNAUTHORIZED_EVENT on 401', async () => {
    globalThis.fetch = vi.fn(
      async () => new Response('unauth', { status: 401 }),
    ) as typeof fetch

    const handler = vi.fn()
    window.addEventListener(UNAUTHORIZED_EVENT, handler)

    await expect(apiFetch('/api/servers')).rejects.toBeInstanceOf(ApiError)
    expect(handler).toHaveBeenCalledTimes(1)

    window.removeEventListener(UNAUTHORIZED_EVENT, handler)
  })

  it('skips the unauthorized redirect event when opted out', async () => {
    globalThis.fetch = vi.fn(
      async () => new Response('unauth', { status: 401 }),
    ) as typeof fetch

    const handler = vi.fn()
    window.addEventListener(UNAUTHORIZED_EVENT, handler)

    await expect(
      apiFetch('/api/me', { skipUnauthorizedRedirect: true }),
    ).rejects.toBeInstanceOf(ApiError)
    expect(handler).not.toHaveBeenCalled()

    window.removeEventListener(UNAUTHORIZED_EVENT, handler)
  })

  it('returns undefined for 204 No Content', async () => {
    globalThis.fetch = vi.fn(async () => noContent()) as typeof fetch
    const result = await apiFetch<void>('/api/user', { method: 'DELETE' })
    expect(result).toBeUndefined()
  })
})
