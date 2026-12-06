import { describe, expect, it, vi } from 'vitest'
import { renderHook, waitFor } from '@testing-library/react'
import { useMonitorPage, usePublicAccess } from '@/api/hooks/useMonitorPage'
import * as endpoints from '@/api/endpoints'
import { createQueryWrapper } from '../../queryWrapper'

describe('unified monitor hooks', () => {
  it('loads the monitor page by primary UUID', async () => {
    const response = {
      id: 'm1',
      name: 'API',
      status: 'active' as const,
      last_heartbeat_at: null,
      interval_sec: 60,
      grace_period: 1,
      observed_at: '2026-10-01T00:00:00Z',
      is_owner: false,
    }
    const getPage = vi
      .spyOn(endpoints, 'getMonitorPage')
      .mockResolvedValue(response)

    const { result } = renderHook(() => useMonitorPage('m1'), {
      wrapper: createQueryWrapper().wrapper,
    })

    await waitFor(() => expect(result.current.data).toEqual(response))
    expect(getPage).toHaveBeenCalledWith('m1')
  })

  it('fetches public access settings only for the owner', async () => {
    const getAccess = vi
      .spyOn(endpoints, 'getPublicAccess')
      .mockResolvedValue({ enabled: false, public_url: null })

    const first = renderHook(() => usePublicAccess('m1', false), {
      wrapper: createQueryWrapper().wrapper,
    })
    expect(first.result.current.fetchStatus).toBe('idle')
    expect(getAccess).not.toHaveBeenCalled()
    first.unmount()

    const second = renderHook(() => usePublicAccess('m1', true), {
      wrapper: createQueryWrapper().wrapper,
    })
    await waitFor(() => expect(second.result.current.isSuccess).toBe(true))
    expect(getAccess).toHaveBeenCalledWith('m1')
  })
})
