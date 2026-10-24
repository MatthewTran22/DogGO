import { describe, expect, it, vi } from 'vitest'
import { fireEvent, render, waitFor, within } from '@testing-library/react'
import Dashboard from './Dashboard'
import * as endpoints from '../api/endpoints'
import { ApiError } from '../api/client'
import { createRouterWrapper } from '../test/queryWrapper'
import type { Monitor, SessionUser, ListServersResponse } from '../types'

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

    expect(await findByText(/No services yet/i)).toBeInTheDocument()
    expect(
      await findByText(/Add one to get started monitoring/i),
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
  expect(getByRole('heading', { name: 'Your Services' }).compareDocumentPosition(notice) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy()
  expect(notice.compareDocumentPosition(card) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy()
  expect(within(card).getByText('Unknown')).toBeInTheDocument()
  expect(within(card).queryByRole('status')).not.toBeInTheDocument()
  expect(within(getByRole('link', { name: 'View long-interval monitor' })).getByText('Active')).toBeInTheDocument()
  expect(queryByText(/was unavailable from/)).not.toBeInTheDocument()
})
