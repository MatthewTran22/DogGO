import { describe, expect, it, vi } from 'vitest'
import { renderHook, waitFor } from '@testing-library/react'
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import type { ReactNode } from 'react'
import { useServers } from './useServers'
import * as endpoints from '../endpoints'
import type { ListServersResponse } from '../../types'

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
