import { describe, expect, it, vi } from 'vitest'
import { act, renderHook, waitFor } from '@testing-library/react'
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import type { ReactNode } from 'react'
import {
  useCreateServer,
  useDeleteServer,
  useRotateApiKey,
  useServers,
  useUpdateServer,
} from '@/api/hooks/useServers'
import { queryKeys } from '@/api/queryKeys'
import { createQueryWrapper } from '../../queryWrapper'
import * as endpoints from '@/api/endpoints'
import type { ListServersResponse, Monitor, ServerRequest } from '@/types'

function wrapper() {
  const qc = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  })
  return ({ children }: { children: ReactNode }) => (
    <QueryClientProvider client={qc}>{children}</QueryClientProvider>
  )
}

describe('useServers', () => {
  it('returns the paginated server list on success', async () => {
    const mockResponse: ListServersResponse = {
      servers: [],
      total: 0,
      page: 1,
      per_page: 5,
      monitor_count: 0,
      monitor_limit: 5,
    }
    vi.spyOn(endpoints, 'listServers').mockResolvedValue(mockResponse)

    const { result } = renderHook(
      () => useServers({ page: 1, sort: 'created', search: '' }),
      { wrapper: wrapper() },
    )

    await waitFor(() => expect(result.current.isSuccess).toBe(true))
    expect(result.current.data).toEqual(mockResponse)
  })

  it('surfaces errors from the endpoint', async () => {
    vi.spyOn(endpoints, 'listServers').mockRejectedValue(new Error('boom'))

    const { result } = renderHook(
      () => useServers({ page: 1, sort: 'created', search: '' }),
      { wrapper: wrapper() },
    )

    await waitFor(() => expect(result.current.isError).toBe(true))
    expect(result.current.error).toMatchObject({ message: 'boom' })
  })
})

const body: ServerRequest = {
  name: 'web',
  interval_sec: 60,
  grace_period: 2,
  notify_channels: ['email'],
}

const monitor: Monitor = {
  id: 'm1',
  user_id: 'u1',
  name: 'web',
  interval_sec: 60,
  grace_period: 2,
  status: 'pending',
  last_ping_at: null,
  created_at: '2026-04-01T00:00:00Z',
  notify_email: true,
  notify_discord: false,
  discord_channel_id: null,
  notify_slack: false,
  slack_channel_id: null,
  slack_workspace_id: null,
  slack_workspace_name: null,
}

describe('server mutations', () => {
  function setup() {
    const { wrapper: Wrapper, qc } = createQueryWrapper()
    const invalidate = vi.spyOn(qc, 'invalidateQueries')
    return { Wrapper, invalidate }
  }

  function invalidatedKeys(invalidate: ReturnType<typeof setup>['invalidate']) {
    return invalidate.mock.calls.map(([filters]) => filters?.queryKey)
  }

  it('useCreateServer posts the body and invalidates the server list', async () => {
    const create = vi
      .spyOn(endpoints, 'createServer')
      .mockResolvedValue({ ...monitor, api_key: 'k' })
    const { Wrapper, invalidate } = setup()
    const { result } = renderHook(() => useCreateServer(), { wrapper: Wrapper })

    await act(() => result.current.mutateAsync(body))

    expect(create).toHaveBeenCalledWith(body)
    expect(invalidatedKeys(invalidate)).toEqual([queryKeys.servers.all])
    await waitFor(() =>
      expect(result.current.data).toEqual({ ...monitor, api_key: 'k' }),
    )
  })

  it('useUpdateServer puts to the bound id and invalidates list and detail', async () => {
    const update = vi.spyOn(endpoints, 'updateServer').mockResolvedValue(monitor)
    const { Wrapper, invalidate } = setup()
    const { result } = renderHook(() => useUpdateServer('m1'), { wrapper: Wrapper })

    await act(() => result.current.mutateAsync(body))

    expect(update).toHaveBeenCalledWith('m1', body)
    expect(invalidatedKeys(invalidate)).toEqual([
      queryKeys.servers.all,
      queryKeys.servers.detail('m1'),
    ])
  })

  it('useDeleteServer deletes by id and invalidates the server list', async () => {
    const del = vi.spyOn(endpoints, 'deleteServer').mockResolvedValue(undefined)
    const { Wrapper, invalidate } = setup()
    const { result } = renderHook(() => useDeleteServer(), { wrapper: Wrapper })

    await act(() => result.current.mutateAsync('m1'))

    expect(del).toHaveBeenCalledWith('m1')
    expect(invalidatedKeys(invalidate)).toEqual([queryKeys.servers.all])
  })

  it('useRotateApiKey rotates by id and invalidates the server list', async () => {
    const rotate = vi
      .spyOn(endpoints, 'rotateApiKey')
      .mockResolvedValue({ api_key: 'new-key' })
    const { Wrapper, invalidate } = setup()
    const { result } = renderHook(() => useRotateApiKey(), { wrapper: Wrapper })

    await act(() => result.current.mutateAsync('m1'))

    expect(rotate).toHaveBeenCalledWith('m1')
    await waitFor(() =>
      expect(result.current.data).toEqual({ api_key: 'new-key' }),
    )
    expect(invalidatedKeys(invalidate)).toEqual([queryKeys.servers.all])
  })

  it('does not invalidate anything when a mutation fails', async () => {
    vi.spyOn(endpoints, 'deleteServer').mockRejectedValue(new Error('nope'))
    const { Wrapper, invalidate } = setup()
    const { result } = renderHook(() => useDeleteServer(), { wrapper: Wrapper })

    await act(async () => {
      await result.current.mutateAsync('m1').catch(() => {})
    })

    await waitFor(() => expect(result.current.isError).toBe(true))
    expect(invalidate).not.toHaveBeenCalled()
  })
})

describe('useServers list keys', () => {
  it('keeps the previous page visible while the next page loads', async () => {
    const page = (n: number): ListServersResponse => ({
      servers: [],
      total: 10,
      page: n,
      per_page: 5,
      monitor_count: 10,
      monitor_limit: null,
    })
    let resolveSecond: (v: ListServersResponse) => void = () => {}
    vi.spyOn(endpoints, 'listServers').mockImplementation(({ page: n }) =>
      n === 1
        ? Promise.resolve(page(1))
        : new Promise((r) => {
            resolveSecond = r
          }),
    )
    const { wrapper: Wrapper } = createQueryWrapper()
    const { result, rerender } = renderHook(
      ({ p }) => useServers({ page: p, sort: 'created', search: '' }),
      { wrapper: Wrapper, initialProps: { p: 1 } },
    )
    await waitFor(() => expect(result.current.data?.page).toBe(1))
    rerender({ p: 2 })
    expect(result.current.data?.page).toBe(1)
    expect(result.current.isPlaceholderData).toBe(true)
    act(() => resolveSecond(page(2)))
    await waitFor(() => expect(result.current.data?.page).toBe(2))
  })
})
