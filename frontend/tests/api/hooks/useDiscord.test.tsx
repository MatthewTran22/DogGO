import { describe, expect, it, vi } from 'vitest'
import { renderHook, waitFor } from '@testing-library/react'
import { useDiscordChannels } from '@/api/hooks/useDiscord'
import * as endpoints from '@/api/endpoints'
import { ApiError } from '@/api/client'
import { createQueryWrapper } from '../../queryWrapper'
import type { DiscordGuildChannels } from '@/types'

describe('useDiscordChannels', () => {
  it('returns guilds + channels on success', async () => {
    const data: DiscordGuildChannels[] = [
      {
        guild: { id: '1', name: 'Server', icon: '' },
        channels: [{ id: 'c1', name: 'general', type: 0, position: 0 }],
      },
    ]
    vi.spyOn(endpoints, 'getDiscordChannels').mockResolvedValue(data)

    const { wrapper } = createQueryWrapper()
    const { result } = renderHook(() => useDiscordChannels(), { wrapper })

    await waitFor(() => expect(result.current.isSuccess).toBe(true))
    expect(result.current.data).toEqual(data)
  })

  it('does not retry on 403 (reauth required)', async () => {
    const spy = vi
      .spyOn(endpoints, 'getDiscordChannels')
      .mockRejectedValue(new ApiError(403, 'discord_reauth_required'))

    const { wrapper } = createQueryWrapper()
    const { result } = renderHook(() => useDiscordChannels(), { wrapper })

    await waitFor(() => expect(result.current.isError).toBe(true))
    expect(spy).toHaveBeenCalledTimes(1)
  })

  it('retries once on non-403 errors', async () => {
    const spy = vi
      .spyOn(endpoints, 'getDiscordChannels')
      .mockRejectedValue(new ApiError(500, 'boom'))

    const { wrapper } = createQueryWrapper()
    const { result } = renderHook(() => useDiscordChannels(), { wrapper })

    await waitFor(() => expect(result.current.isError).toBe(true))
    expect(spy).toHaveBeenCalledTimes(2)
  })

  it('does not fetch when disabled', async () => {
    const spy = vi
      .spyOn(endpoints, 'getDiscordChannels')
      .mockResolvedValue([])

    const { wrapper } = createQueryWrapper()
    renderHook(() => useDiscordChannels(false), { wrapper })

    // Allow microtasks to flush
    await new Promise((r) => setTimeout(r, 10))
    expect(spy).not.toHaveBeenCalled()
  })
})
