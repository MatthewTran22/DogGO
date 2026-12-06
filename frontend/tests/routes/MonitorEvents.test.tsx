import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { act, fireEvent, render, waitFor } from '@testing-library/react'
import { Route, Routes } from 'react-router-dom'
import MonitorEvents from '@/routes/MonitorEvents'
import { absolutePublicUrl } from '@/routes/publicUrl'
import * as endpoints from '@/api/endpoints'
import { ApiError } from '@/api/client'
import { createRouterWrapper } from '../queryWrapper'
import type { MonitorPage, SessionUser } from '@/types'

const page: MonitorPage = {
  id: 'm1',
  name: 'Production API',
  status: 'active',
  last_heartbeat_at: '2026-09-30T18:42:00Z',
  due_at: null,
  deadline_at: null,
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
  vi.spyOn(endpoints, 'getMonitorUptime').mockResolvedValue({
    time_zone: 'UTC',
    uptime_percent: 100,
    days: [{ date: '2026-09-30', monitored_seconds: 3600, down_seconds: 0 }],
  })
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

  it('counts down to the next expected ping', async () => {
    vi.spyOn(endpoints, 'getMe').mockRejectedValue(new ApiError(401, 'not authenticated'))
    vi.spyOn(endpoints, 'getMonitorPage').mockResolvedValue({
      ...page,
      // 30 s into a 5-minute interval, as the API computes due time and deadline.
      last_heartbeat_at: new Date(Date.now() - 30_000).toISOString(),
      due_at: new Date(Date.now() + 270_000).toISOString(),
      deadline_at: new Date(Date.now() + 870_000).toISOString(),
    })
    mockEmptyEvents()
    const { findByText } = renderPage()
    expect(await findByText('Next ping due in 4 min')).toBeInTheDocument()
  })

  it('shows the uptime strip instead of a placeholder', async () => {
    vi.spyOn(endpoints, 'getMe').mockRejectedValue(new ApiError(401, 'not authenticated'))
    vi.spyOn(endpoints, 'getMonitorPage').mockResolvedValue(page)
    mockEmptyEvents()
    const { findByRole, queryByText } = renderPage()
    expect(await findByRole('list', { name: 'Daily uptime, last 1 days' })).toBeInTheDocument()
    expect(queryByText('Visualization coming soon')).not.toBeInTheDocument()
  })

  it('shows no countdown for a monitor that is down', async () => {
    vi.spyOn(endpoints, 'getMe').mockRejectedValue(new ApiError(401, 'not authenticated'))
    vi.spyOn(endpoints, 'getMonitorPage').mockResolvedValue({ ...page, status: 'down' })
    mockEmptyEvents()
    const { findByText, queryByText } = renderPage()
    expect(await findByText('Down')).toBeInTheDocument()
    expect(queryByText(/Next ping due|Marked down in|Missed its deadline/)).not.toBeInTheDocument()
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
      await findByRole('button', { name: 'Enable public access' }),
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

describe('MonitorEvents page states', () => {
  afterEach(() => {
    Reflect.deleteProperty(navigator, 'clipboard')
    Reflect.deleteProperty(document, 'execCommand')
  })

  function signedOut() {
    vi.spyOn(endpoints, 'getMe').mockRejectedValue(new ApiError(401, 'not authenticated'))
  }

  function ownerPage(access: { enabled: boolean; public_url: string | null }) {
    vi.spyOn(endpoints, 'getMe').mockResolvedValue(owner)
    vi.spyOn(endpoints, 'getMonitorPage').mockResolvedValue({ ...page, is_owner: true })
    mockEmptyEvents()
    return vi.spyOn(endpoints, 'getPublicAccess').mockResolvedValue(access)
  }

  const shared = { enabled: true, public_url: '/monitor/m1' }

  it('offers a dashboard link on the 404 page to signed-in viewers', async () => {
    vi.spyOn(endpoints, 'getMe').mockResolvedValue(owner)
    vi.spyOn(endpoints, 'getMonitorPage').mockRejectedValue(new ApiError(404, 'monitor not found'))
    const { findByRole } = renderPage()
    expect(await findByRole('heading', { name: 'Monitor not found' })).toBeInTheDocument()
    expect(await findByRole('link', { name: 'Back to dashboard' })).toHaveAttribute(
      'href',
      '/dashboard',
    )
  })

  it('shows a retryable unavailable state for non-404 failures', async () => {
    signedOut()
    const get = vi
      .spyOn(endpoints, 'getMonitorPage')
      .mockRejectedValue(new ApiError(500, 'boom'))
    mockEmptyEvents()
    const { findByRole, queryByRole } = renderPage()
    expect(
      await findByRole('heading', { name: 'Monitor temporarily unavailable' }),
    ).toBeInTheDocument()
    expect(queryByRole('heading', { name: 'Monitor not found' })).not.toBeInTheDocument()

    get.mockResolvedValue(page)
    fireEvent.click(await findByRole('button', { name: 'Try again' }))
    expect(await findByRole('heading', { name: 'Production API' })).toBeInTheDocument()
  })

  it('treats network errors as temporarily unavailable, not missing', async () => {
    signedOut()
    vi.spyOn(endpoints, 'getMonitorPage').mockRejectedValue(new TypeError('Failed to fetch'))
    const { findByRole } = renderPage()
    expect(
      await findByRole('heading', { name: 'Monitor temporarily unavailable' }),
    ).toBeInTheDocument()
  })

  it('describes missing and invalid timestamps', async () => {
    signedOut()
    vi.spyOn(endpoints, 'getMonitorPage').mockResolvedValue({
      ...page,
      last_heartbeat_at: null,
      observed_at: 'not-a-date',
    })
    mockEmptyEvents()
    const { findByText } = renderPage()
    expect(await findByText('No heartbeat received yet')).toBeInTheDocument()
    expect(await findByText('Unavailable')).toBeInTheDocument()
  })

  it('sets the document title while mounted and restores it afterwards', async () => {
    document.title = 'Before'
    signedOut()
    vi.spyOn(endpoints, 'getMonitorPage').mockResolvedValue(page)
    mockEmptyEvents()
    const { findByRole, unmount } = renderPage()
    await findByRole('heading', { name: 'Production API' })
    expect(document.title).toBe('Production API · DogGO')
    unmount()
    expect(document.title).toBe('Before')
  })

  it('shows the owner a back link and a loading state for sharing settings', async () => {
    vi.spyOn(endpoints, 'getMe').mockResolvedValue(owner)
    vi.spyOn(endpoints, 'getMonitorPage').mockResolvedValue({ ...page, is_owner: true })
    vi.spyOn(endpoints, 'getPublicAccess').mockReturnValue(new Promise(() => {}))
    mockEmptyEvents()
    const { findByRole, findByText } = renderPage()
    expect(await findByRole('link', { name: '← Back to dashboard' })).toHaveAttribute(
      'href',
      '/dashboard',
    )
    expect(await findByText('Loading public access settings…')).toBeInTheDocument()
  })

  it('lets the owner retry loading sharing settings after an error', async () => {
    const access = ownerPage(shared)
    access.mockRejectedValueOnce(new ApiError(500, 'boom'))
    const { findByRole, findByText } = renderPage()
    expect(await findByText(/Couldn.t load public access settings/)).toBeInTheDocument()
    fireEvent.click(await findByRole('button', { name: 'Retry' }))
    expect(
      await findByRole('link', { name: 'https://localhost/monitor/m1' }),
    ).toBeInTheDocument()
    expect(access).toHaveBeenCalledTimes(2)
  })

  it('treats enabled access without a URL as private', async () => {
    ownerPage({ enabled: true, public_url: null })
    const { findByRole, queryByRole } = renderPage()
    expect(await findByRole('button', { name: 'Enable public access' })).toBeInTheDocument()
    expect(queryByRole('button', { name: 'Copy public monitor URL' })).not.toBeInTheDocument()
  })

  it('shows Enabling… while the enable request is pending', async () => {
    ownerPage({ enabled: false, public_url: null })
    let finish: (v: { enabled: boolean; public_url: string | null }) => void = () => {}
    vi.spyOn(endpoints, 'setPublicAccess').mockReturnValue(
      new Promise((resolve) => {
        finish = resolve
      }),
    )
    const { findByRole } = renderPage()
    fireEvent.click(await findByRole('button', { name: 'Enable public access' }))
    expect(await findByRole('button', { name: 'Enabling…' })).toBeDisabled()
    act(() => finish(shared))
    expect(
      await findByRole('link', { name: 'https://localhost/monitor/m1' }),
    ).toBeInTheDocument()
  })

  it('shows the server message when enabling fails', async () => {
    ownerPage({ enabled: false, public_url: null })
    vi.spyOn(endpoints, 'setPublicAccess').mockRejectedValue(
      new ApiError(403, 'forbidden'),
    )
    const { findByRole, findByText } = renderPage()
    fireEvent.click(await findByRole('button', { name: 'Enable public access' }))
    expect(await findByText('forbidden')).toBeInTheDocument()
    expect(await findByRole('button', { name: 'Enable public access' })).toBeEnabled()
  })

  it('shows a generic message when enabling fails without an API error', async () => {
    ownerPage({ enabled: false, public_url: null })
    vi.spyOn(endpoints, 'setPublicAccess').mockRejectedValue(new TypeError('offline'))
    const { findByRole, findByText } = renderPage()
    fireEvent.click(await findByRole('button', { name: 'Enable public access' }))
    expect(await findByText('Could not update public access.')).toBeInTheDocument()
  })

  it('cancels the disable confirmation without calling the API', async () => {
    ownerPage(shared)
    const setAccess = vi.spyOn(endpoints, 'setPublicAccess')
    const { findByRole, findByText, queryByText } = renderPage()
    fireEvent.click(await findByRole('button', { name: 'Disable' }))
    expect(await findByText(/This shared URL will stop working/)).toBeInTheDocument()
    fireEvent.click(await findByRole('button', { name: 'Cancel' }))
    await waitFor(() =>
      expect(queryByText(/This shared URL will stop working/)).not.toBeInTheDocument(),
    )
    expect(setAccess).not.toHaveBeenCalled()
    expect(await findByRole('button', { name: 'Disable' })).toBeInTheDocument()
  })

  it('disables sharing: pending state, then back to the private view', async () => {
    ownerPage(shared)
    let finish: (v: { enabled: boolean; public_url: string | null }) => void = () => {}
    const setAccess = vi.spyOn(endpoints, 'setPublicAccess').mockReturnValue(
      new Promise((resolve) => {
        finish = resolve
      }),
    )
    const { findByRole, getByRole, queryByRole } = renderPage()
    fireEvent.click(await findByRole('button', { name: 'Disable' }))
    fireEvent.click(getByRole('button', { name: 'Disable' }))
    expect(await findByRole('button', { name: 'Disabling…' })).toBeDisabled()
    expect(getByRole('button', { name: 'Cancel' })).toBeDisabled()
    expect(setAccess).toHaveBeenCalledWith('m1', false)

    act(() => finish({ enabled: false, public_url: null }))
    expect(await findByRole('button', { name: 'Enable public access' })).toBeInTheDocument()
    expect(queryByRole('link', { name: 'https://localhost/monitor/m1' })).not.toBeInTheDocument()
  })

  it('keeps the confirmation open with the error when disabling fails, and clears it on cancel', async () => {
    ownerPage(shared)
    vi.spyOn(endpoints, 'setPublicAccess').mockRejectedValue(
      new ApiError(500, 'could not save'),
    )
    const { findByRole, findByText, getByRole, queryByText } = renderPage()
    fireEvent.click(await findByRole('button', { name: 'Disable' }))
    fireEvent.click(getByRole('button', { name: 'Disable' }))
    expect(await findByText('could not save')).toBeInTheDocument()
    expect(queryByText(/This shared URL will stop working/)).toBeInTheDocument()

    fireEvent.click(getByRole('button', { name: 'Cancel' }))
    await waitFor(() => expect(queryByText('could not save')).not.toBeInTheDocument())
    // Re-opening the confirmation starts without the old error.
    fireEvent.click(await findByRole('button', { name: 'Disable' }))
    expect(await findByText(/This shared URL will stop working/)).toBeInTheDocument()
    expect(queryByText('could not save')).not.toBeInTheDocument()
  })

  it('falls back to execCommand when the clipboard API is unavailable', async () => {
    Object.defineProperty(navigator, 'clipboard', { configurable: true, value: undefined })
    let copiedText = ''
    const exec = vi.fn(() => {
      copiedText = document.querySelector('textarea')?.value ?? ''
      return true
    })
    Object.defineProperty(document, 'execCommand', { configurable: true, value: exec })
    ownerPage(shared)
    const { findByRole, findByText } = renderPage()
    fireEvent.click(await findByRole('button', { name: 'Copy public monitor URL' }))
    expect(await findByText('Copied!')).toBeInTheDocument()
    expect(exec).toHaveBeenCalledWith('copy')
    expect(copiedText).toBe('https://localhost/monitor/m1')
    // The temporary textarea is removed again.
    expect(document.querySelector('textarea')).toBeNull()
  })

  it('falls back to execCommand when the clipboard API rejects', async () => {
    Object.defineProperty(navigator, 'clipboard', {
      configurable: true,
      value: { writeText: vi.fn().mockRejectedValue(new Error('denied')) },
    })
    const exec = vi.fn(() => true)
    Object.defineProperty(document, 'execCommand', { configurable: true, value: exec })
    ownerPage(shared)
    const { findByRole, findByText } = renderPage()
    fireEvent.click(await findByRole('button', { name: 'Copy public monitor URL' }))
    expect(await findByText('Copied!')).toBeInTheDocument()
    expect(exec).toHaveBeenCalledWith('copy')
  })

  it('does not claim success when copying fails', async () => {
    Object.defineProperty(navigator, 'clipboard', { configurable: true, value: undefined })
    const exec = vi.fn(() => false)
    Object.defineProperty(document, 'execCommand', { configurable: true, value: exec })
    ownerPage(shared)
    const { findByRole, queryByText } = renderPage()
    const copy = await findByRole('button', { name: 'Copy public monitor URL' })
    fireEvent.click(copy)
    await waitFor(() => expect(exec).toHaveBeenCalled())
    expect(copy).toHaveTextContent('Copy')
    expect(queryByText('Copied!')).not.toBeInTheDocument()
  })

  it('resets the Copied! label after a short delay', async () => {
    const writeText = vi.fn().mockResolvedValue(undefined)
    Object.defineProperty(navigator, 'clipboard', { configurable: true, value: { writeText } })
    ownerPage(shared)
    const { findByRole, findByText } = renderPage()
    const copy = await findByRole('button', { name: 'Copy public monitor URL' })
    vi.useFakeTimers({ shouldAdvanceTime: true })
    try {
      fireEvent.click(copy)
      expect(await findByText('Copied!')).toBeInTheDocument()
      act(() => {
        vi.advanceTimersByTime(1500)
      })
      expect(copy).toHaveTextContent('Copy')
      expect(copy).not.toHaveTextContent('Copied!')
    } finally {
      vi.useRealTimers()
    }
  })

  it('opens and closes Settings from the user menu', async () => {
    ownerPage(shared)
    vi.spyOn(endpoints, 'getUserProfile').mockResolvedValue({
      name: owner.name,
      email: owner.email,
    })
    vi.spyOn(endpoints, 'listProviders').mockResolvedValue([])
    const { findByRole, getByRole, queryByRole } = renderPage()
    fireEvent.click(await findByRole('button', { name: 'Ada' }))
    fireEvent.click(getByRole('button', { name: 'Settings' }))
    expect(await findByRole('heading', { name: 'Settings' })).toBeInTheDocument()
    fireEvent.click(getByRole('button', { name: 'Close' }))
    await waitFor(() =>
      expect(queryByRole('heading', { name: 'Settings' })).not.toBeInTheDocument(),
    )
  })

  it('navigates home after the account is deleted from Settings', async () => {
    ownerPage(shared)
    vi.spyOn(endpoints, 'getUserProfile').mockResolvedValue({
      name: owner.name,
      email: owner.email,
    })
    vi.spyOn(endpoints, 'listProviders').mockResolvedValue([])
    vi.spyOn(endpoints, 'deleteAccount').mockResolvedValue(undefined)
    const { wrapper: Wrapper } = createRouterWrapper(['/monitor/m1'])
    const { findByRole, findByText, findByLabelText, getByRole } = render(
      <Wrapper>
        <Routes>
          <Route path="/monitor/:id" element={<MonitorEvents />} />
          <Route path="/" element={<p>landing page</p>} />
        </Routes>
      </Wrapper>,
    )
    fireEvent.click(await findByRole('button', { name: 'Ada' }))
    fireEvent.click(getByRole('button', { name: 'Settings' }))
    fireEvent.click(await findByRole('button', { name: 'Delete…' }))
    const input = await findByLabelText('Type your email to confirm')
    fireEvent.change(input, { target: { value: owner.email } })
    const dialog = getByRole('dialog')
    const del = Array.from(dialog.querySelectorAll('button')).find(
      (b) => b.textContent === 'Delete',
    )!
    fireEvent.click(del)
    expect(await findByText('landing page')).toBeInTheDocument()
  })

  it('handles sign out from the user menu', async () => {
    ownerPage(shared)
    const { findByRole, getByRole } = renderPage()
    fireEvent.click(await findByRole('button', { name: 'Ada' }))
    // jsdom cannot follow the cross-document navigation to /auth/<p>/logout.
    expect(() => fireEvent.click(getByRole('button', { name: 'Sign out' }))).not.toThrow()
  })
})
