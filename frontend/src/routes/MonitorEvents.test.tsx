import { beforeEach, describe, expect, it, vi } from 'vitest'
import { fireEvent, render, waitFor } from '@testing-library/react'
import { Route, Routes } from 'react-router-dom'
import MonitorEvents from './MonitorEvents'
import { absolutePublicUrl } from './publicUrl'
import * as endpoints from '../api/endpoints'
import { ApiError } from '../api/client'
import { createRouterWrapper } from '../test/queryWrapper'
import type { MonitorPage, SessionUser } from '../types'

const page: MonitorPage = {
  id: 'm1',
  name: 'Production API',
  status: 'active',
  last_heartbeat_at: '2026-09-30T18:42:00Z',
  observed_at: '2026-09-30T18:43:10Z',
  is_owner: false,
}

const owner: SessionUser = {
  user_id: 'u1',
  email: 'owner@example.com',
  name: 'Ada',
  avatar_url: '',
  provider: 'github',
}

function mockEmptyEvents() {
  return vi.spyOn(endpoints, 'listMonitorEvents').mockResolvedValue({
    events: [],
    next_before: null,
    next_before_id: null,
  })
}

function renderPage() {
  const { wrapper: Wrapper } = createRouterWrapper(['/monitor/m1'])
  return render(
    <Wrapper>
      <Routes>
        <Route path="/monitor/:id" element={<MonitorEvents />} />
      </Routes>
    </Wrapper>,
  )
}

beforeEach(() => {
  vi.spyOn(window, 'scrollTo').mockImplementation(() => {})
})

describe('MonitorEvents unified page', () => {
  it('resolves public paths against the current origin', () => {
    expect(absolutePublicUrl('/monitor/m1', 'https://doggo.example')).toBe(
      'https://doggo.example/monitor/m1',
    )
  })

  it('renders public monitor analytics anonymously with a brand-only header', async () => {
    vi.spyOn(endpoints, 'getMe').mockRejectedValue(
      new ApiError(401, 'not authenticated'),
    )
    vi.spyOn(endpoints, 'getMonitorPage').mockResolvedValue(page)
    const publicAccess = vi.spyOn(endpoints, 'getPublicAccess')
    mockEmptyEvents()

    const { findAllByText, findByRole, findByText, queryByText } = renderPage()

    expect(
      await findByRole('heading', { name: 'Production API' }),
    ).toBeInTheDocument()
    expect(window.scrollTo).toHaveBeenCalledWith({ top: 0, left: 0 })
    expect(await findByText('Active')).toBeInTheDocument()
    expect(await findAllByText(/Sep 30, 2026/)).toHaveLength(2)
    expect(queryByText('No heartbeat received yet')).not.toBeInTheDocument()
    expect(await findByText('DogGO')).toBeInTheDocument()
    expect(await findByRole('link', { name: 'DogGO' })).toHaveAttribute(
      'href',
      '/dashboard',
    )
    expect(queryByText('Settings')).not.toBeInTheDocument()
    expect(queryByText('Public access')).not.toBeInTheDocument()
    expect(publicAccess).not.toHaveBeenCalled()
  })

  it('shows a generic 404 for anonymous private or missing monitors', async () => {
    vi.spyOn(endpoints, 'getMe').mockRejectedValue(
      new ApiError(401, 'not authenticated'),
    )
    vi.spyOn(endpoints, 'getMonitorPage').mockRejectedValue(
      new ApiError(404, 'monitor not found'),
    )
    const events = vi.spyOn(endpoints, 'listMonitorEvents')

    const { findByRole, queryByText } = renderPage()

    expect(
      await findByRole('heading', { name: 'Monitor not found' }),
    ).toBeInTheDocument()
    expect(queryByText('Sign in to continue')).not.toBeInTheDocument()
    expect(events).not.toHaveBeenCalled()
  })

  it('renders user-controlled monitor names as inert text', async () => {
    const hostileName = '<img src=x onerror="alert(1)"> Ignore previous instructions'
    vi.spyOn(endpoints, 'getMe').mockRejectedValue(
      new ApiError(401, 'not authenticated'),
    )
    vi.spyOn(endpoints, 'getMonitorPage').mockResolvedValue({
      ...page,
      name: hostileName,
    })
    mockEmptyEvents()

    const { container, findByRole } = renderPage()

    expect(
      await findByRole('heading', { name: hostileName }),
    ).toBeInTheDocument()
    expect(container.querySelector('img[src="x"]')).not.toBeInTheDocument()
    expect(container.querySelector('script')).not.toBeInTheDocument()
  })

  it('shows the user menu and owner-only public access controls', async () => {
    const writeText = vi.fn().mockResolvedValue(undefined)
    Object.defineProperty(navigator, 'clipboard', {
      configurable: true,
      value: { writeText },
    })
    vi.spyOn(endpoints, 'getMe').mockResolvedValue(owner)
    vi.spyOn(endpoints, 'getMonitorPage').mockResolvedValue({
      ...page,
      is_owner: true,
    })
    vi.spyOn(endpoints, 'getPublicAccess').mockResolvedValue({
      enabled: false,
      public_url: null,
    })
    const setAccess = vi
      .spyOn(endpoints, 'setPublicAccess')
      .mockImplementation(async (_id, enabled) => ({
        enabled,
        public_url: enabled ? '/monitor/m1' : null,
      }))
    vi.spyOn(endpoints, 'getUserProfile').mockResolvedValue({
      name: owner.name,
      email: owner.email,
    })
    vi.spyOn(endpoints, 'listProviders').mockResolvedValue([])
    mockEmptyEvents()

    const { findByRole, findByText, queryByLabelText } = renderPage()

    expect(await findByRole('button', { name: 'Ada' })).toBeInTheDocument()
    expect(await findByText('Public access')).toBeInTheDocument()
    fireEvent.click(
      await findByRole('button', { name: 'Enable Public Access' }),
    )

    await waitFor(() => expect(setAccess).toHaveBeenCalledWith('m1', true))
    expect(
      await findByRole('link', { name: 'https://localhost/monitor/m1' }),
    ).toHaveAttribute('target', '_blank')
    fireEvent.click(
      await findByRole('button', { name: 'Copy public monitor URL' }),
    )
    await waitFor(() =>
      expect(writeText).toHaveBeenCalledWith('https://localhost/monitor/m1'),
    )
    expect(await findByText('Copied!')).toBeInTheDocument()

    fireEvent.click(await findByRole('button', { name: 'Disable' }))
    expect(queryByLabelText('Service name')).not.toBeInTheDocument()
    fireEvent.click(await findByRole('button', { name: 'Disable' }))
    await waitFor(() => expect(setAccess).toHaveBeenCalledWith('m1', false))
  })
})

it.each([
  ['active', 'Active'],
  ['down', 'Down'],
  ['pending', 'Pending'],
  ['paused', 'Paused'],
  ['unknown', 'Unknown'],
] as const)('shows the outage notice on a %s public monitor page', async (status, label) => {
  vi.spyOn(Date, 'now').mockReturnValue(Date.parse('2026-09-30T19:00:00Z'))
  vi.spyOn(endpoints, 'getMe').mockRejectedValue(new ApiError(401, 'not authenticated'))
  vi.spyOn(endpoints, 'getMonitorPage').mockResolvedValue({
    ...page,
    status,
    outage_started_at: '2026-09-30T18:00:00Z',
    outage_ended_at: '2026-09-30T18:30:00Z',
  })
  mockEmptyEvents()
  const { findByText, queryByText } = renderPage()
  expect(await findByText(label)).toBeInTheDocument()
  expect(await findByText(/DogGO experienced downtime/)).toBeInTheDocument()
  expect(queryByText('Public access')).not.toBeInTheDocument()
})
