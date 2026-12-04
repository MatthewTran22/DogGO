import { describe, expect, it, vi } from 'vitest'
import { act, renderHook, waitFor } from '@testing-library/react'
import {
  useUserProfile,
  useUpdateProfile,
  useDeleteAccount,
} from '@/api/hooks/useUser'
import * as endpoints from '@/api/endpoints'
import { createQueryWrapper } from '../../queryWrapper'
import { queryKeys } from '@/api/queryKeys'
import type { UserProfile } from '@/types'

describe('useUserProfile', () => {
  it('returns the profile on success', async () => {
    const profile: UserProfile = { name: 'Ada', email: 'ada@example.com' }
    vi.spyOn(endpoints, 'getUserProfile').mockResolvedValue(profile)

    const { wrapper } = createQueryWrapper()
    const { result } = renderHook(() => useUserProfile(), { wrapper })

    await waitFor(() => expect(result.current.isSuccess).toBe(true))
    expect(result.current.data).toEqual(profile)
  })
})

describe('useUpdateProfile', () => {
  it('invalidates me and userProfile caches on success', async () => {
    const next: UserProfile = { name: 'Grace', email: 'g@example.com' }
    vi.spyOn(endpoints, 'updateUserProfile').mockResolvedValue(next)

    const { wrapper, qc } = createQueryWrapper()
    const invalidate = vi.spyOn(qc, 'invalidateQueries')
    const { result } = renderHook(() => useUpdateProfile(), { wrapper })

    await act(async () => {
      await result.current.mutateAsync(next)
    })

    expect(invalidate).toHaveBeenCalledWith({ queryKey: queryKeys.me })
    expect(invalidate).toHaveBeenCalledWith({
      queryKey: queryKeys.userProfile,
    })
  })
})

describe('useDeleteAccount', () => {
  it('clears all queries on success', async () => {
    vi.spyOn(endpoints, 'deleteAccount').mockResolvedValue(undefined)

    const { wrapper, qc } = createQueryWrapper()
    qc.setQueryData(queryKeys.me, { user_id: 'u1' })
    const clear = vi.spyOn(qc, 'clear')
    const { result } = renderHook(() => useDeleteAccount(), { wrapper })

    await act(async () => {
      await result.current.mutateAsync()
    })

    expect(clear).toHaveBeenCalled()
  })
})
