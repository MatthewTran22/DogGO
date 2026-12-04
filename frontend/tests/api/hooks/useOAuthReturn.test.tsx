import { describe, expect, it, vi, beforeEach } from 'vitest'
import { render, waitFor } from '@testing-library/react'
import { MemoryRouter, useLocation } from 'react-router-dom'
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import {
  useOAuthReturn,
  getPendingMonitor,
  setPendingMonitor,
  clearPendingMonitor,
} from '@/api/hooks/useOAuthReturn'
import { queryKeys } from '@/api/queryKeys'

function Probe() {
  useOAuthReturn()
  const loc = useLocation()
  return (
    <>
      <div data-testid="path">{loc.pathname}</div>
      <div data-testid="search">{loc.search}</div>
      <div data-testid="state">{JSON.stringify(loc.state)}</div>
    </>
  )
}

function setup(initialEntry: string) {
  const qc = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  })
  const invalidate = vi.spyOn(qc, 'invalidateQueries')
  const view = render(
    <MemoryRouter initialEntries={[initialEntry]}>
      <QueryClientProvider client={qc}>
        <Probe />
      </QueryClientProvider>
    </MemoryRouter>,
  )
  return { ...view, qc, invalidate }
}

beforeEach(() => {
  sessionStorage.clear()
})

describe('useOAuthReturn', () => {
  it('does nothing when neither linked nor link_error is present', async () => {
    const { getByTestId, invalidate } = setup('/auth/return')
    // Allow effects to settle
    await new Promise((r) => setTimeout(r, 10))
    expect(getByTestId('path').textContent).toBe('/auth/return')
    expect(invalidate).not.toHaveBeenCalled()
  })

  it('invalidates providers + me + discord.channels on ?linked=discord', async () => {
    const { invalidate } = setup('/auth/return?linked=discord')

    await waitFor(() => {
      expect(invalidate).toHaveBeenCalledWith({
        queryKey: queryKeys.providers,
      })
    })
    expect(invalidate).toHaveBeenCalledWith({ queryKey: queryKeys.me })
    expect(invalidate).toHaveBeenCalledWith({
      queryKey: queryKeys.discord.channels,
    })
  })

  it('invalidates providers + me + slack.workspaces on ?linked=slack', async () => {
    const { invalidate } = setup('/auth/return?linked=slack')

    await waitFor(() => {
      expect(invalidate).toHaveBeenCalledWith({
        queryKey: queryKeys.slack.workspaces,
      })
    })
    expect(invalidate).toHaveBeenCalledWith({ queryKey: queryKeys.providers })
    expect(invalidate).toHaveBeenCalledWith({ queryKey: queryKeys.me })
  })

  it('does not invalidate channel caches for non-channel providers', async () => {
    const { invalidate } = setup('/auth/return?linked=google')

    await waitFor(() => {
      expect(invalidate).toHaveBeenCalledWith({
        queryKey: queryKeys.providers,
      })
    })
    expect(invalidate).not.toHaveBeenCalledWith({
      queryKey: queryKeys.discord.channels,
    })
    expect(invalidate).not.toHaveBeenCalledWith({
      queryKey: queryKeys.slack.workspaces,
    })
  })

  it('navigates to /dashboard with reopenMonitor when return_to=monitors', async () => {
    const { getByTestId } = setup(
      '/auth/return?linked=discord&return_to=monitors',
    )

    await waitFor(() => {
      expect(getByTestId('path').textContent).toBe('/dashboard')
    })
    const state = JSON.parse(getByTestId('state').textContent || 'null')
    expect(state).toMatchObject({ reopenMonitor: true, linkError: null })
  })

  it('navigates to /dashboard with openSettings:accounts by default', async () => {
    const { getByTestId } = setup('/auth/return?linked=google')

    await waitFor(() => {
      expect(getByTestId('path').textContent).toBe('/dashboard')
    })
    const state = JSON.parse(getByTestId('state').textContent || 'null')
    expect(state).toMatchObject({ openSettings: 'accounts', linkError: null })
  })

  it('forwards link_error into navigation state', async () => {
    const { getByTestId } = setup(
      '/auth/return?link_error=already_linked&return_to=monitors',
    )

    await waitFor(() => {
      expect(getByTestId('path').textContent).toBe('/dashboard')
    })
    const state = JSON.parse(getByTestId('state').textContent || 'null')
    expect(state.linkError).toBe('already_linked')
  })
})

describe('pending monitor sessionStorage helpers', () => {
  beforeEach(() => {
    sessionStorage.clear()
  })

  it('round-trips a value through set/get', () => {
    setPendingMonitor({ name: 'web' })
    expect(getPendingMonitor()).toEqual({ name: 'web' })
  })

  it('returns null when nothing is stashed', () => {
    expect(getPendingMonitor()).toBeNull()
  })

  it('clears the stashed value', () => {
    setPendingMonitor({ name: 'web' })
    clearPendingMonitor()
    expect(getPendingMonitor()).toBeNull()
  })

  it('returns null when stashed value is malformed JSON', () => {
    sessionStorage.setItem('wemgo_pending_monitor', '{not-json')
    expect(getPendingMonitor()).toBeNull()
  })
})
