import { describe, expect, it, vi } from 'vitest'
import { renderHook, waitFor } from '@testing-library/react'
import { useMe, useConfig } from '@/api/hooks/useSession'
import * as endpoints from '@/api/endpoints'
import { ApiError } from '@/api/client'
import { createQueryWrapper } from '../../queryWrapper'
import type { SessionUser, AppConfig } from '@/types'

describe('useMe', () => {
  it('returns the session user on success', async () => {
    const me: SessionUser = {
      user_id: 'u1',
      email: 'a@b.com',
      name: 'A',
      avatar_url: '',
      provider: 'google',
    }
    vi.spyOn(endpoints, 'getMe').mockResolvedValue(me)

    const { wrapper } = createQueryWrapper()
    const { result } = renderHook(() => useMe(), { wrapper })

    await waitFor(() => expect(result.current.isSuccess).toBe(true))
    expect(result.current.data).toEqual(me)
  })

  it('does not retry on 401', async () => {
    const spy = vi
      .spyOn(endpoints, 'getMe')
      .mockRejectedValue(new ApiError(401, 'unauthorized'))

    const { wrapper } = createQueryWrapper()
    const { result } = renderHook(() => useMe(), { wrapper })

    await waitFor(() => expect(result.current.isError).toBe(true))
    expect(spy).toHaveBeenCalledTimes(1)
  })

  it('retries once on non-401 errors', async () => {
    const spy = vi
      .spyOn(endpoints, 'getMe')
      .mockRejectedValue(new ApiError(500, 'boom'))

    const { wrapper } = createQueryWrapper()
    const { result } = renderHook(() => useMe(), { wrapper })

    await waitFor(() => expect(result.current.isError).toBe(true))
    expect(spy).toHaveBeenCalledTimes(2)
  })
})

describe('useConfig', () => {
  it('returns the app config on success', async () => {
    const cfg: AppConfig = { discord_client_id: 'abc', slack_client_id: 'xyz', features: ['email', 'discord'] }
    vi.spyOn(endpoints, 'getConfig').mockResolvedValue(cfg)

    const { wrapper } = createQueryWrapper()
    const { result } = renderHook(() => useConfig(), { wrapper })

    await waitFor(() => expect(result.current.isSuccess).toBe(true))
    expect(result.current.data).toEqual(cfg)
  })
})
