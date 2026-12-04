import { describe, expect, it, vi } from 'vitest'
import { act, renderHook, waitFor } from '@testing-library/react'
import { useProviders, useUnlinkProvider } from '@/api/hooks/useProviders'
import * as endpoints from '@/api/endpoints'
import { createQueryWrapper } from '../../queryWrapper'
import { queryKeys } from '@/api/queryKeys'
import type { LinkedProvider } from '@/types'

describe('useProviders', () => {
  it('returns the linked-provider list on success', async () => {
    const providers: LinkedProvider[] = [
      { provider: 'google', provider_id: '1' },
      { provider: 'github', provider_id: '2' },
    ]
    vi.spyOn(endpoints, 'listProviders').mockResolvedValue(providers)

    const { wrapper } = createQueryWrapper()
    const { result } = renderHook(() => useProviders(), { wrapper })

    await waitFor(() => expect(result.current.isSuccess).toBe(true))
    expect(result.current.data).toEqual(providers)
  })
})

describe('useUnlinkProvider', () => {
  it('invalidates providers, me, and discord channels on success', async () => {
    vi.spyOn(endpoints, 'unlinkProvider').mockResolvedValue(undefined)

    const { wrapper, qc } = createQueryWrapper()
    const invalidate = vi.spyOn(qc, 'invalidateQueries')
    const { result } = renderHook(() => useUnlinkProvider(), { wrapper })

    await act(async () => {
      await result.current.mutateAsync('discord')
    })

    expect(invalidate).toHaveBeenCalledWith({ queryKey: queryKeys.providers })
    expect(invalidate).toHaveBeenCalledWith({ queryKey: queryKeys.me })
    expect(invalidate).toHaveBeenCalledWith({
      queryKey: queryKeys.discord.channels,
    })
  })

  it('passes the provider arg through to the endpoint', async () => {
    const spy = vi
      .spyOn(endpoints, 'unlinkProvider')
      .mockResolvedValue(undefined)

    const { wrapper } = createQueryWrapper()
    const { result } = renderHook(() => useUnlinkProvider(), { wrapper })

    await act(async () => {
      await result.current.mutateAsync('github')
    })

    expect(spy).toHaveBeenCalledWith('github')
  })
})
