import { describe, expect, it, vi } from 'vitest'
import { fireEvent, render, waitFor, within } from '@testing-library/react'
import Dashboard from './Dashboard'
import * as endpoints from '../api/endpoints'
import { ApiError } from '../api/client'
import { getPendingMonitor, setPendingMonitor } from '../api/hooks/useOAuthReturn'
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

describe('OAuth modal restoration', () => {
  function renderReturn(state: { reopenMonitor?: boolean; openSettings?: string; linkError?: string }) {
    vi.spyOn(endpoints, 'getMe').mockResolvedValue(me)
    vi.spyOn(endpoints, 'listProviders').mockResolvedValue([])
    const { wrapper: Wrapper } = createRouterWrapper([{ pathname: '/dashboard', state }])
    return render(<Wrapper><Dashboard /></Wrapper>)
  }

  it('restores an edit channel after the monitor list arrives', async () => {
    setPendingMonitor({ add: false, editId: 'm1', name: 'web-server', channel: 'discord' })
    let resolveList!: (value: ListServersResponse) => void
    vi.spyOn(endpoints, 'listServers').mockReturnValue(new Promise((resolve) => { resolveList = resolve }))
    const { findByText, findByLabelText, queryByText } = renderReturn({ reopenMonitor: true })
    await findByText('Your Services')
    expect(getPendingMonitor()?.editId).toBe('m1')
    expect(queryByText('Add Service')).not.toBeInTheDocument()
    resolveList({ ...emptyList(), servers: [monitor], total: 1, monitor_count: 1 })
    expect(await findByLabelText('Discord')).toBeChecked()
    expect(await findByLabelText('Service Name')).toHaveValue('web-server')
    expect(getPendingMonitor()).toBeNull()
  })

  it('clears an add-flow error and draft after closing', async () => {
    setPendingMonitor({ add: true, name: 'saved draft', channel: 'google' })
    vi.spyOn(endpoints, 'listServers').mockResolvedValue(emptyList())
    const { findByLabelText, getByRole, getByText, queryByText } = renderReturn({ reopenMonitor: true, linkError: 'provider_taken' })
    expect(await findByLabelText('Service Name')).toHaveValue('saved draft')
    expect(getByText('That account is already linked to a different user.')).toBeInTheDocument()
    fireEvent.click(getByRole('button', { name: 'Cancel' }))
    fireEvent.click(getByRole('button', { name: /Add Service/i }))
    expect(await findByLabelText('Service Name')).toHaveValue('')
    expect(queryByText('That account is already linked to a different user.')).not.toBeInTheDocument()
  })

  it('falls back to a fresh add form if the pending monitor is missing', async () => {
    setPendingMonitor({ editId: 'missing', name: 'old name', channel: 'discord' })
    vi.spyOn(endpoints, 'listServers').mockResolvedValue(emptyList())
    const { findByText, findByLabelText } = renderReturn({ reopenMonitor: true })
    expect(await findByText('Add Service')).toBeInTheDocument()
    expect(await findByLabelText('Service Name')).toHaveValue('')
    expect(getPendingMonitor()).toBeNull()
  })

  it('keeps settings errors out of a subsequently opened add form', async () => {
    sessionStorage.clear()
    vi.spyOn(endpoints, 'listServers').mockResolvedValue(emptyList())
    const { findByText, getByRole, findByLabelText, queryByText } = renderReturn({ openSettings: 'accounts', linkError: 'provider_taken' })
    expect(await findByText('That account is already linked to a different user.')).toBeInTheDocument()
    fireEvent.keyDown(window, { key: 'Escape' })
    fireEvent.click(getByRole('button', { name: /Add Service/i }))
    expect(await findByLabelText('Service Name')).toHaveValue('')
    expect(queryByText('That account is already linked to a different user.')).not.toBeInTheDocument()
  })
})
