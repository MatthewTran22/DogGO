import { describe, expect, it, vi } from 'vitest'
import { render, waitFor } from '@testing-library/react'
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
  error_message_last_pinged: null,
  error_message_suppressed_count: 0,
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
