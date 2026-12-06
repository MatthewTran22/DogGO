import { beforeEach, describe, expect, it, vi } from 'vitest'
import { fireEvent, render, waitFor, within } from '@testing-library/react'
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { MemoryRouter, Route, Routes, useLocation } from 'react-router-dom'
import {
  getPendingMonitor,
  setPendingMonitor,
} from '@/api/hooks/useOAuthReturn'
import Dashboard from '@/routes/Dashboard'
import * as endpoints from '@/api/endpoints'
import { ApiError } from '@/api/client'
import { createRouterWrapper } from '../queryWrapper'
import type { Monitor, SessionUser, ListServersResponse } from '@/types'

const me: SessionUser = {
  user_id: 'u1',
  email: 'a@b.com',
  name: 'Ada',
  avatar_url: '',
  provider: 'google',
}

const monitor: Monitor = {
  id: 'm1',
  user_id: 'u1',
  name: 'web-server',
  interval_sec: 300,
  grace_period: 2,
  status: 'active',
  last_ping_at: null,
  due_at: null,
  deadline_at: null,
  created_at: '2026-04-01T00:00:00Z',
  notify_email: true,
  notify_discord: false,
  discord_channel_id: null,
  notify_slack: false,
  slack_channel_id: null,
  slack_workspace_id: null,
  slack_workspace_name: null,
}

function emptyList(): ListServersResponse {
  return {
    servers: [],
    total: 0,
    page: 1,
    per_page: 5,
    monitor_count: 0,
    monitor_limit: 5,
  }
}

describe('Dashboard', () => {
  it('renders the loading message before /api/me resolves', () => {
    vi.spyOn(endpoints, 'getMe').mockReturnValue(new Promise(() => {}))
    vi.spyOn(endpoints, 'listServers').mockResolvedValue(emptyList())

    const { wrapper: Wrapper } = createRouterWrapper(['/dashboard'])
    const { getByText } = render(
      <Wrapper>
        <Dashboard />
      </Wrapper>,
    )
    expect(getByText(/Loading…/i)).toBeInTheDocument()
  })

  it('renders nothing when /api/me returns 401', async () => {
    vi.spyOn(endpoints, 'getMe').mockRejectedValue(
      new ApiError(401, 'unauthorized'),
    )
    vi.spyOn(endpoints, 'listServers').mockResolvedValue(emptyList())

    const { wrapper: Wrapper } = createRouterWrapper(['/dashboard'])
    const { container } = render(
      <Wrapper>
        <Dashboard />
      </Wrapper>,
    )
    await waitFor(() => expect(container).toBeEmptyDOMElement())
  })

  it('shows the empty state when the server list is empty', async () => {
    vi.spyOn(endpoints, 'getMe').mockResolvedValue(me)
    vi.spyOn(endpoints, 'listServers').mockResolvedValue(emptyList())

    const { wrapper: Wrapper } = createRouterWrapper(['/dashboard'])
    const { findByText } = render(
      <Wrapper>
        <Dashboard />
      </Wrapper>,
    )

    expect(await findByText(/No monitors yet/i)).toBeInTheDocument()
    expect(
      await findByText(/Add one for each job you want DogGO to watch/i),
    ).toBeInTheDocument()
  })

  it('renders monitors when the list is populated', async () => {
    vi.spyOn(endpoints, 'getMe').mockResolvedValue(me)
    vi.spyOn(endpoints, 'listServers').mockResolvedValue({
      servers: [monitor],
      total: 1,
      page: 1,
      per_page: 5,
      monitor_count: 1,
      monitor_limit: 5,
    })

    const { wrapper: Wrapper } = createRouterWrapper(['/dashboard'])
    const { findByText } = render(
      <Wrapper>
        <Dashboard />
      </Wrapper>,
    )

    expect(await findByText('web-server')).toBeInTheDocument()
  })

  it('shows the Retry button when /api/servers fails', async () => {
    vi.spyOn(endpoints, 'getMe').mockResolvedValue(me)
    vi.spyOn(endpoints, 'listServers').mockRejectedValue(
      new ApiError(500, 'boom'),
    )

    const { wrapper: Wrapper } = createRouterWrapper(['/dashboard'])
    const { findByRole } = render(
      <Wrapper>
        <Dashboard />
      </Wrapper>,
    )

    expect(
      await findByRole('button', { name: /Retry/i }),
    ).toBeInTheDocument()
  })

  describe('pagination', () => {
    function pageOf(
      n: number,
      names: string[],
      total: number,
    ): ListServersResponse {
      return {
        servers: names.map((name, i) => ({ ...monitor, id: `${name}-${i}`, name })),
        total,
        page: n,
        per_page: 5,
        monitor_count: total,
        monitor_limit: null,
      }
    }
    const firstPage = pageOf(1, ['s1', 's2', 's3', 's4', 's5'], 7)
    const secondPage = pageOf(2, ['s6', 's7'], 7)

    function renderDashboard() {
      const { wrapper: Wrapper } = createRouterWrapper(['/dashboard'])
      return render(
        <Wrapper>
          <Dashboard />
        </Wrapper>,
      )
    }

    it('hides pagination when everything fits on one page', async () => {
      vi.spyOn(endpoints, 'getMe').mockResolvedValue(me)
      vi.spyOn(endpoints, 'listServers').mockResolvedValue(
        pageOf(1, ['s1', 's2', 's3', 's4', 's5'], 5),
      )
      const { findByText, queryByRole } = renderDashboard()
      await findByText('s1')
      expect(queryByRole('navigation', { name: /services pagination/i })).toBeNull()
    })

    it('shows the first page with Previous disabled', async () => {
      vi.spyOn(endpoints, 'getMe').mockResolvedValue(me)
      vi.spyOn(endpoints, 'listServers').mockResolvedValue(firstPage)
      const { findByText, getByRole, queryByText } = renderDashboard()
      expect(await findByText('s5')).toBeInTheDocument()
      expect(queryByText('s6')).toBeNull()
      expect(await findByText('Page 1 of 2')).toBeInTheDocument()
      expect(getByRole('button', { name: 'Previous' })).toBeDisabled()
      expect(getByRole('button', { name: 'Next' })).toBeEnabled()
    })

    it('loads page 2 on Next and disables Next on the last page', async () => {
      vi.spyOn(endpoints, 'getMe').mockResolvedValue(me)
      const list = vi
        .spyOn(endpoints, 'listServers')
        .mockImplementation(async ({ page }) =>
          page === 1 ? firstPage : secondPage,
        )
      const { findByText, getByRole, queryByText } = renderDashboard()
      await findByText('s1')
      fireEvent.click(getByRole('button', { name: 'Next' }))
      expect(await findByText('s6')).toBeInTheDocument()
      expect(list).toHaveBeenCalledWith(expect.objectContaining({ page: 2 }))
      await waitFor(() => expect(queryByText('s1')).toBeNull())
      expect(await findByText('Page 2 of 2')).toBeInTheDocument()
      expect(getByRole('button', { name: 'Next' })).toBeDisabled()
      expect(getByRole('button', { name: 'Previous' })).toBeEnabled()
    })

    it('returns to page 1 on Previous', async () => {
      vi.spyOn(endpoints, 'getMe').mockResolvedValue(me)
      vi.spyOn(endpoints, 'listServers').mockImplementation(async ({ page }) =>
        page === 1 ? firstPage : secondPage,
      )
      const { findByText, getByRole } = renderDashboard()
      await findByText('s1')
      fireEvent.click(getByRole('button', { name: 'Next' }))
      await findByText('s6')
      fireEvent.click(getByRole('button', { name: 'Previous' }))
      expect(await findByText('s1')).toBeInTheDocument()
      expect(await findByText('Page 1 of 2')).toBeInTheDocument()
    })

    it('steps back when the current page no longer exists', async () => {
      vi.spyOn(endpoints, 'getMe').mockResolvedValue(me)
      let shrunk = false
      const list = vi
        .spyOn(endpoints, 'listServers')
        .mockImplementation(async ({ page }) => {
          if (page === 1) return shrunk ? pageOf(1, ['s1'], 5) : firstPage
          shrunk = true
          // Page 2 emptied (e.g. its last monitor was deleted elsewhere).
          return pageOf(2, [], 5)
        })
      const { findByText, getByRole } = renderDashboard()
      await findByText('s1')
      fireEvent.click(getByRole('button', { name: 'Next' }))
      await waitFor(() =>
        expect(list).toHaveBeenLastCalledWith(expect.objectContaining({ page: 1 })),
      )
      expect(await findByText('s1')).toBeInTheDocument()
    })

    it('searches once after typing pauses, not on every keystroke', async () => {
      vi.spyOn(endpoints, 'getMe').mockResolvedValue(me)
      const list = vi.spyOn(endpoints, 'listServers').mockResolvedValue(firstPage)
      const { findByText, getByRole } = renderDashboard()
      await findByText('s1')
      const box = getByRole('textbox')
      for (const value of ['w', 'we', 'web']) fireEvent.change(box, { target: { value } })
      // The input shows every keystroke straight away.
      expect(box).toHaveValue('web')
      await waitFor(() =>
        expect(list).toHaveBeenLastCalledWith(expect.objectContaining({ search: 'web' })),
      )
      const searched = list.mock.calls.map(([params]) => params.search).filter(Boolean)
      expect(searched).toEqual(['web'])
    })

    it('resets to page 1 when the search changes', async () => {
      vi.spyOn(endpoints, 'getMe').mockResolvedValue(me)
      const list = vi
        .spyOn(endpoints, 'listServers')
        .mockImplementation(async ({ page }) =>
          page === 1 ? firstPage : secondPage,
        )
      const { findByText, getByRole } = renderDashboard()
      await findByText('s1')
      fireEvent.click(getByRole('button', { name: 'Next' }))
      await findByText('s6')
      fireEvent.change(getByRole('textbox'), { target: { value: 'web' } })
      await waitFor(() =>
        expect(list).toHaveBeenLastCalledWith(
          expect.objectContaining({ page: 1, search: 'web' }),
        ),
      )
    })
  })
})

it('describes separate gaps as uncertain coverage while preserving monitor statuses', async () => {
  vi.spyOn(Date, 'now').mockReturnValue(Date.parse('2026-05-10T13:00:00Z'))
  vi.spyOn(endpoints, 'getMe').mockResolvedValue(me)
  vi.spyOn(endpoints, 'listServers').mockResolvedValue({
    ...emptyList(),
    servers: [
      { ...monitor, status: 'unknown', monitoring_gap_started_at: '2026-05-10T11:30:00Z', monitoring_gap_ended_at: '2026-05-10T12:00:00Z' },
      { ...monitor, id: 'm2', name: 'long-interval', monitoring_gap_started_at: '2026-05-10T08:00:00Z', monitoring_gap_ended_at: '2026-05-10T09:00:00Z' },
    ],
    total: 2,
    monitor_count: 2,
  })
  const { wrapper: Wrapper } = createRouterWrapper(['/dashboard'])
  const { findByRole, getByRole, getAllByRole, queryByText } = render(<Wrapper><Dashboard /></Wrapper>)
  const notice = await findByRole('status')
  const card = getByRole('link', { name: 'View web-server monitor' })
  expect(getAllByRole('status')).toHaveLength(1)
  expect(notice).toHaveTextContent('Monitoring coverage may be incomplete between')
  expect(notice).toHaveTextContent('This range may include multiple outages and periods of normal operation.')
  expect(notice).not.toHaveTextContent('DogGO experienced downtime')
  expect(notice.querySelectorAll('time')[0]).toHaveAttribute('datetime', '2026-05-10T08:00:00.000Z')
  expect(notice.querySelectorAll('time')[1]).toHaveAttribute('datetime', '2026-05-10T12:00:00.000Z')
  expect(getByRole('heading', { name: 'Monitors' }).compareDocumentPosition(notice) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy()
  expect(notice.compareDocumentPosition(card) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy()
  expect(within(card).getByText('Unknown')).toBeInTheDocument()
  expect(within(card).queryByRole('status')).not.toBeInTheDocument()
  expect(within(getByRole('link', { name: 'View long-interval monitor' })).getByText('Active')).toBeInTheDocument()
  expect(queryByText(/was unavailable from/)).not.toBeInTheDocument()
})

describe('Dashboard page interactions', () => {
  type Entry = string | { pathname: string; state: unknown }

  let lastLocation: { pathname: string; state: unknown } | null = null
  function LocationProbe() {
    const location = useLocation()
    lastLocation = { pathname: location.pathname, state: location.state }
    return null
  }

  function renderAt(entry: Entry = '/dashboard') {
    const qc = new QueryClient({
      defaultOptions: {
        queries: { retry: false, retryDelay: 0 },
        mutations: { retry: false, retryDelay: 0 },
      },
    })
    return render(
      <MemoryRouter initialEntries={[entry]}>
        <QueryClientProvider client={qc}>
          <Routes>
            <Route path="/dashboard" element={<Dashboard />} />
            <Route path="/monitor/:id" element={<p>monitor page</p>} />
            <Route path="/" element={<p>landing page</p>} />
          </Routes>
          <LocationProbe />
        </QueryClientProvider>
      </MemoryRouter>,
    )
  }

  function listOf(servers: Monitor[], extra: Partial<ListServersResponse> = {}) {
    return {
      servers,
      total: servers.length,
      page: 1,
      per_page: 5,
      monitor_count: servers.length,
      monitor_limit: 5,
      ...extra,
    }
  }

  beforeEach(() => {
    sessionStorage.clear()
    lastLocation = null
    vi.spyOn(endpoints, 'getMe').mockResolvedValue(me)
    vi.spyOn(endpoints, 'listProviders').mockResolvedValue([
      { provider: 'google', provider_id: 'g1' },
    ])
    vi.spyOn(endpoints, 'getUserProfile').mockResolvedValue({
      name: me.name,
      email: me.email,
    })
  })

  it('retries the list after a load error', async () => {
    const list = vi
      .spyOn(endpoints, 'listServers')
      .mockRejectedValueOnce(new ApiError(500, 'boom'))
      .mockResolvedValue(listOf([monitor]))
    const { findByRole, findByText, queryByRole } = renderAt()
    expect(await findByRole('alert')).toHaveTextContent('Couldn’t load your monitors.')
    fireEvent.click(await findByRole('button', { name: 'Retry' }))
    expect(await findByText('web-server')).toBeInTheDocument()
    expect(queryByRole('button', { name: 'Retry' })).not.toBeInTheDocument()
    expect(list).toHaveBeenCalledTimes(2)
  })

  it('shows monitor usage against the limit', async () => {
    vi.spyOn(endpoints, 'listServers').mockResolvedValue(
      listOf([monitor], { monitor_count: 3, monitor_limit: 5 }),
    )
    const { findByText } = renderAt()
    expect(await findByText('3 of 5 monitors used')).toBeInTheDocument()
  })

  it('shows only the count when the user has no monitor limit', async () => {
    vi.spyOn(endpoints, 'listServers').mockResolvedValue(
      listOf([monitor], { monitor_count: 1, monitor_limit: null }),
    )
    const { findByText, queryByText } = renderAt()
    expect(await findByText('1 monitor')).toBeInTheDocument()
    expect(queryByText(/\/ .* monitors/)).not.toBeInTheDocument()
  })

  it('says no services match when a search returns nothing', async () => {
    const list = vi
      .spyOn(endpoints, 'listServers')
      .mockImplementation(async ({ search }) =>
        search ? listOf([]) : listOf([monitor]),
      )
    const { findByText, getByRole, queryByText } = renderAt()
    await findByText('web-server')
    fireEvent.change(getByRole('textbox', { name: 'Search monitors' }), {
      target: { value: 'zzz' },
    })
    expect(
      await findByText('No monitors match your search.'),
    ).toBeInTheDocument()
    expect(queryByText('No monitors yet.')).not.toBeInTheDocument()
    expect(list).toHaveBeenLastCalledWith(
      expect.objectContaining({ search: 'zzz', page: 1 }),
    )
  })

  it('requests the chosen sort order', async () => {
    const list = vi
      .spyOn(endpoints, 'listServers')
      .mockResolvedValue(listOf([monitor]))
    const { findByText, getByRole } = renderAt()
    await findByText('web-server')
    fireEvent.change(getByRole('combobox', { name: 'Sort monitors' }), {
      target: { value: 'status' },
    })
    await waitFor(() =>
      expect(list).toHaveBeenLastCalledWith(
        expect.objectContaining({ sort: 'status', page: 1 }),
      ),
    )
  })

  it('navigates to the monitor page when a card is opened', async () => {
    vi.spyOn(endpoints, 'listServers').mockResolvedValue(listOf([monitor]))
    const { findByRole, findByText } = renderAt()
    fireEvent.click(await findByRole('link', { name: 'View web-server monitor' }))
    expect(await findByText('monitor page')).toBeInTheDocument()
    expect(lastLocation?.pathname).toBe('/monitor/m1')
  })

  it('opens and closes the Add Service modal', async () => {
    vi.spyOn(endpoints, 'listServers').mockResolvedValue(listOf([monitor]))
    const { findByRole, getByRole, queryByRole } = renderAt()
    fireEvent.click(await findByRole('button', { name: 'Add monitor' }))
    expect(await findByRole('dialog', { name: 'Add monitor' })).toBeInTheDocument()
    fireEvent.keyDown(window, { key: 'Escape' })
    await waitFor(() => expect(queryByRole('dialog')).not.toBeInTheDocument())
    expect(getByRole('heading', { name: 'Monitors' })).toBeInTheDocument()
  })

  it('opens and closes the Quick Start modal', async () => {
    vi.spyOn(endpoints, 'listServers').mockResolvedValue(listOf([monitor]))
    const { findByRole, queryByRole } = renderAt()
    fireEvent.click(await findByRole('button', { name: 'Quick start' }))
    expect(await findByRole('dialog', { name: 'Quick start' })).toBeInTheDocument()
    fireEvent.keyDown(window, { key: 'Escape' })
    await waitFor(() => expect(queryByRole('dialog')).not.toBeInTheDocument())
  })

  it.each([
    ['Edit', 'Edit Service'],
    ['Rotate API key', 'Rotate API Key'],
    ['Delete', 'Delete Service'],
  ])(
    'opens the %s modal from the card actions menu and closes it',
    async (item, title) => {
      vi.spyOn(endpoints, 'listServers').mockResolvedValue(listOf([monitor]))
      const { findByRole, getByRole, queryByRole } = renderAt()
      fireEvent.click(await findByRole('button', { name: 'Actions for web-server' }))
      fireEvent.click(getByRole('button', { name: item }))
      expect(await findByRole('dialog', { name: title })).toBeInTheDocument()
      // Opening a modal from the menu must not navigate to the monitor page.
      expect(lastLocation?.pathname).toBe('/dashboard')
      fireEvent.keyDown(window, { key: 'Escape' })
      await waitFor(() => expect(queryByRole('dialog')).not.toBeInTheDocument())
      expect(getByRole('link', { name: 'View web-server monitor' })).toBeInTheDocument()
    },
  )

  it('prefills the Edit modal with the chosen service', async () => {
    vi.spyOn(endpoints, 'listServers').mockResolvedValue(listOf([monitor]))
    const { findByRole, getByRole, findByLabelText } = renderAt()
    fireEvent.click(await findByRole('button', { name: 'Actions for web-server' }))
    fireEvent.click(getByRole('button', { name: 'Edit' }))
    expect(await findByLabelText('Service Name')).toHaveValue('web-server')
  })

  it('opens Settings from the user menu and closes it', async () => {
    vi.spyOn(endpoints, 'listServers').mockResolvedValue(listOf([monitor]))
    const { findByRole, getByRole, queryByRole } = renderAt()
    fireEvent.click(await findByRole('button', { name: 'Ada' }))
    fireEvent.click(getByRole('button', { name: 'Settings' }))
    expect(await findByRole('heading', { name: 'Settings' })).toBeInTheDocument()
    fireEvent.click(getByRole('button', { name: 'Close' }))
    await waitFor(() => expect(queryByRole('dialog')).not.toBeInTheDocument())
  })

  it('signs out from the user menu without leaving the page in a broken state', async () => {
    vi.spyOn(endpoints, 'listServers').mockResolvedValue(listOf([monitor]))
    // jsdom logs (rather than performs) the cross-document navigation to
    // /auth/<provider>/logout; window.location cannot be stubbed to assert it.
    const { findByRole, getByRole } = renderAt()
    fireEvent.click(await findByRole('button', { name: 'Ada' }))
    expect(() =>
      fireEvent.click(getByRole('button', { name: 'Sign out' })),
    ).not.toThrow()
  })

  describe('OAuth return state', () => {
    it('opens Settings on the requested tab with the link error, then clears router state', async () => {
      vi.spyOn(endpoints, 'listServers').mockResolvedValue(listOf([monitor]))
      const { findByLabelText, findByText, getByRole, queryByRole, queryByText } = renderAt({
        pathname: '/dashboard',
        state: { openSettings: 'accounts', linkError: 'provider_taken' },
      })
      expect(
        await findByText('That account is already linked to a different user.'),
      ).toBeInTheDocument()
      await waitFor(() => expect(lastLocation?.state).toBeNull())
      expect(lastLocation?.pathname).toBe('/dashboard')
      // The Add modal is for the monitors flow and must not open here.
      expect(queryByRole('dialog', { name: 'Add monitor' })).not.toBeInTheDocument()

      fireEvent.click(getByRole('button', { name: 'Close' }))
      await waitFor(() => expect(queryByRole('dialog')).not.toBeInTheDocument())

      // Reopening from the menu starts fresh: profile tab, no stale error.
      fireEvent.click(getByRole('button', { name: 'Ada' }))
      fireEvent.click(getByRole('button', { name: 'Settings' }))
      expect(await findByLabelText('Display name')).toBeInTheDocument()
      expect(
        queryByText('That account is already linked to a different user.'),
      ).not.toBeInTheDocument()
    })

    it('navigates home after the account is deleted from Settings', async () => {
      vi.spyOn(endpoints, 'listServers').mockResolvedValue(listOf([monitor]))
      const del = vi.spyOn(endpoints, 'deleteAccount').mockResolvedValue(undefined)
      const { findByLabelText, findByText, getByRole } = renderAt({
        pathname: '/dashboard',
        state: { openSettings: 'delete' },
      })
      const input = await findByLabelText('Type your email to confirm')
      await waitFor(() => expect(input).toHaveAttribute('placeholder', me.email))
      fireEvent.change(input, { target: { value: me.email } })
      fireEvent.click(getByRole('button', { name: 'Delete' }))
      expect(await findByText('landing page')).toBeInTheDocument()
      expect(del).toHaveBeenCalledOnce()
      expect(lastLocation?.pathname).toBe('/')
    })

    it('reopens the Add modal with the monitors-flow link error when nothing is stashed', async () => {
      vi.spyOn(endpoints, 'listServers').mockResolvedValue(listOf([monitor]))
      const { findByRole, findByText, getByRole, queryByRole, queryByText } =
        renderAt({
          pathname: '/dashboard',
          state: { reopenMonitor: true, linkError: 'provider_taken' },
        })
      expect(await findByRole('dialog', { name: 'Add monitor' })).toBeInTheDocument()
      expect(
        await findByText('That account is already linked to a different user.'),
      ).toBeInTheDocument()
      // Settings stays closed: the error belongs to the monitors flow.
      expect(queryByRole('heading', { name: 'Settings' })).not.toBeInTheDocument()
      await waitFor(() => expect(lastLocation?.state).toBeNull())

      fireEvent.keyDown(window, { key: 'Escape' })
      await waitFor(() => expect(queryByRole('dialog')).not.toBeInTheDocument())
      fireEvent.click(getByRole('button', { name: 'Add monitor' }))
      await findByRole('dialog', { name: 'Add monitor' })
      expect(
        queryByText('That account is already linked to a different user.'),
      ).not.toBeInTheDocument()
    })

    it('reopens the Edit modal for the stashed monitor once the list loads', async () => {
      vi.spyOn(endpoints, 'listServers').mockResolvedValue(listOf([monitor]))
      setPendingMonitor({ add: false, editId: 'm1', name: 'web-server', channel: 'discord' })
      const { findByRole, findByLabelText, queryByRole } = renderAt({
        pathname: '/dashboard',
        state: { reopenMonitor: true, linkError: null },
      })
      expect(await findByRole('dialog', { name: 'Edit Service' })).toBeInTheDocument()
      expect(await findByLabelText('Service Name')).toHaveValue('web-server')
      expect(queryByRole('dialog', { name: 'Add monitor' })).not.toBeInTheDocument()
    })

    it('falls back to the Add modal and clears the stash when the stashed monitor is gone', async () => {
      vi.spyOn(endpoints, 'listServers').mockResolvedValue(listOf([monitor]))
      setPendingMonitor({ add: false, editId: 'deleted-id', name: 'gone', channel: 'discord' })
      const { findByRole, queryByRole } = renderAt({
        pathname: '/dashboard',
        state: { reopenMonitor: true },
      })
      expect(await findByRole('dialog', { name: 'Add monitor' })).toBeInTheDocument()
      expect(queryByRole('dialog', { name: 'Edit Service' })).not.toBeInTheDocument()
      expect(getPendingMonitor()).toBeNull()
    })

    it('ignores a pending stash when the page was not opened from an OAuth return', async () => {
      vi.spyOn(endpoints, 'listServers').mockResolvedValue(listOf([monitor]))
      setPendingMonitor({ add: false, editId: 'm1', name: 'web-server', channel: 'discord' })
      const { findByText, queryByRole } = renderAt()
      await findByText('web-server')
      expect(queryByRole('dialog')).not.toBeInTheDocument()
      expect(getPendingMonitor()).toEqual({ add: false, editId: 'm1', name: 'web-server', channel: 'discord' })
    })
  })
})
