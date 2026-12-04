import { describe, expect, it, vi } from 'vitest'
import { act, renderHook, waitFor } from '@testing-library/react'
import {
  useSlackWorkspaces,
  useSlackChannels,
  useUninstallSlackWorkspace,
} from '@/api/hooks/useSlack'
import * as endpoints from '@/api/endpoints'
import { createQueryWrapper } from '../../queryWrapper'
import { queryKeys } from '@/api/queryKeys'
import type {
  SlackWorkspace,
  SlackChannelsResponse,
} from '@/types'

describe('useSlackWorkspaces', () => {
  it('returns workspaces on success', async () => {
    const ws: SlackWorkspace[] = [
      { id: 'w1', team_id: 'T1', team_name: 'Acme', created_at: '2026-01-01' },
    ]
    vi.spyOn(endpoints, 'getSlackWorkspaces').mockResolvedValue(ws)

    const { wrapper } = createQueryWrapper()
    const { result } = renderHook(() => useSlackWorkspaces(), { wrapper })

    await waitFor(() => expect(result.current.isSuccess).toBe(true))
    expect(result.current.data).toEqual(ws)
  })

  it('does not fetch when disabled', async () => {
    const spy = vi
      .spyOn(endpoints, 'getSlackWorkspaces')
      .mockResolvedValue([])

    const { wrapper } = createQueryWrapper()
    renderHook(() => useSlackWorkspaces(false), { wrapper })

    await new Promise((r) => setTimeout(r, 10))
    expect(spy).not.toHaveBeenCalled()
  })
})

describe('useSlackChannels', () => {
  it('fetches channels for a workspace', async () => {
    const resp: SlackChannelsResponse = {
      installed: true,
      channels: [{ id: 'C1', name: 'general' }],
    }
    const spy = vi
      .spyOn(endpoints, 'getSlackChannels')
      .mockResolvedValue(resp)

    const { wrapper } = createQueryWrapper()
    const { result } = renderHook(() => useSlackChannels('w1'), { wrapper })

    await waitFor(() => expect(result.current.isSuccess).toBe(true))
    expect(spy).toHaveBeenCalledWith('w1')
    expect(result.current.data).toEqual(resp)
  })

  it('does not fetch when workspaceId is undefined', async () => {
    const spy = vi
      .spyOn(endpoints, 'getSlackChannels')
      .mockResolvedValue({ installed: false, channels: [] })

    const { wrapper } = createQueryWrapper()
    renderHook(() => useSlackChannels(undefined), { wrapper })

    await new Promise((r) => setTimeout(r, 10))
    expect(spy).not.toHaveBeenCalled()
  })
})

describe('useUninstallSlackWorkspace', () => {
  it('invalidates slack workspaces and servers caches on success', async () => {
    vi.spyOn(endpoints, 'uninstallSlackWorkspace').mockResolvedValue(undefined)

    const { wrapper, qc } = createQueryWrapper()
    const invalidate = vi.spyOn(qc, 'invalidateQueries')
    const { result } = renderHook(() => useUninstallSlackWorkspace(), {
      wrapper,
    })

    await act(async () => {
      await result.current.mutateAsync('w1')
    })

    expect(invalidate).toHaveBeenCalledWith({
      queryKey: queryKeys.slack.workspaces,
    })
    expect(invalidate).toHaveBeenCalledWith({
      queryKey: queryKeys.servers.all,
    })
  })
})
