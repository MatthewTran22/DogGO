import { describe, expect, it, vi } from 'vitest'
import { act, renderHook, waitFor } from '@testing-library/react'
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import type { ReactNode } from 'react'
import { useMonitorEvents } from './useMonitorEvents'
import * as endpoints from '../endpoints'
import type { ListMonitorEventsResponse } from '../../types'

function wrapper() {
  const qc = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  })
  return ({ children }: { children: ReactNode }) => (
    <QueryClientProvider client={qc}>{children}</QueryClientProvider>
  )
}

const PAGE_1: ListMonitorEventsResponse = {
  events: [
    {
      id: 'e2',
      monitor_id: 'm1',
      event_type: 'recovery',
      occurred_at: '2026-05-10T11:00:00Z',
      service_message: null,
      service_status: null,
    },
    {
      id: 'e1',
      monitor_id: 'm1',
      event_type: 'down',
      occurred_at: '2026-05-10T10:00:00Z',
      service_message: null,
      service_status: null,
    },
  ],
  next_before: '2026-05-10T10:00:00Z',
  next_before_id: 'e1',
}

const PAGE_2: ListMonitorEventsResponse = {
  events: [
    {
      id: 'e0',
      monitor_id: 'm1',
      event_type: 'first_ping',
      occurred_at: '2026-05-09T09:00:00Z',
      service_message: null,
      service_status: null,
    },
  ],
  next_before: null,
  next_before_id: null,
}

describe('useMonitorEvents', () => {
  it('initial fetch calls endpoint without a cursor', async () => {
    const spy = vi.spyOn(endpoints, 'listMonitorEvents').mockResolvedValue(PAGE_1)

    const { result } = renderHook(() => useMonitorEvents('m1'), {
      wrapper: wrapper(),
    })

    await waitFor(() => expect(result.current.isSuccess).toBe(true))
    expect(spy).toHaveBeenCalledWith('m1', undefined)
  })

  it('exposes hasNextPage when both cursor fields are present', async () => {
    vi.spyOn(endpoints, 'listMonitorEvents').mockResolvedValue(PAGE_1)

    const { result } = renderHook(() => useMonitorEvents('m1'), {
      wrapper: wrapper(),
    })

    await waitFor(() => expect(result.current.isSuccess).toBe(true))
    expect(result.current.hasNextPage).toBe(true)
  })

  it('hasNextPage is false when either cursor field is null', async () => {
    vi.spyOn(endpoints, 'listMonitorEvents').mockResolvedValue(PAGE_2)

    const { result } = renderHook(() => useMonitorEvents('m1'), {
      wrapper: wrapper(),
    })

    await waitFor(() => expect(result.current.isSuccess).toBe(true))
    expect(result.current.hasNextPage).toBe(false)
  })

  it('fetchNextPage forwards the cursor and appends events', async () => {
    const spy = vi
      .spyOn(endpoints, 'listMonitorEvents')
      .mockImplementation((_id, cursor) =>
        Promise.resolve(cursor ? PAGE_2 : PAGE_1),
      )

    const { result } = renderHook(() => useMonitorEvents('m1'), {
      wrapper: wrapper(),
    })

    await waitFor(() => expect(result.current.isSuccess).toBe(true))
    // Wait for hasNextPage to settle — getNextPageParam runs after the page
    // arrives, and reading the flag before that flush leaves fetchNextPage
    // a no-op. (This is also nice as an explicit precondition for the test.)
    await waitFor(() => expect(result.current.hasNextPage).toBe(true))

    await act(async () => {
      await result.current.fetchNextPage()
    })

    await waitFor(() =>
      expect(result.current.data?.pages.length ?? 0).toBe(2),
    )
    expect(spy).toHaveBeenNthCalledWith(2, 'm1', {
      before: '2026-05-10T10:00:00Z',
      before_id: 'e1',
    })
    const all = result.current.data?.pages.flatMap((p) => p.events) ?? []
    expect(all.map((e) => e.id)).toEqual(['e2', 'e1', 'e0'])
  })

  it('is disabled when id is undefined', () => {
    const spy = vi.spyOn(endpoints, 'listMonitorEvents')

    renderHook(() => useMonitorEvents(undefined), { wrapper: wrapper() })

    expect(spy).not.toHaveBeenCalled()
  })
})
