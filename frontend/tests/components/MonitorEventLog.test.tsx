import {
  afterEach,
  beforeEach,
  describe,
  expect,
  it,
  vi,
  type MockInstance,
} from 'vitest'
import { fireEvent, render, waitFor } from '@testing-library/react'
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import type { ReactNode } from 'react'
import MonitorEventLog from '@/components/MonitorEventLog'
import * as endpoints from '@/api/endpoints'
import type { ListMonitorEventsResponse } from '@/types'

const NOW = new Date('2026-05-10T12:00:00Z')

function wrap(ui: ReactNode) {
  const qc = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  })
  return render(<QueryClientProvider client={qc}>{ui}</QueryClientProvider>)
}

beforeEach(() => {
  vi.useFakeTimers({ shouldAdvanceTime: true })
  vi.setSystemTime(NOW)
})

afterEach(() => {
  vi.useRealTimers()
})

const TWO_PAGE_FIRST: ListMonitorEventsResponse = {
  events: [
    {
      id: 'e2',
      event_type: 'recovery',
      occurred_at: '2026-05-10T11:00:00Z', // 1h ago
      service_message: null,
      service_status: null,
    },
    {
      id: 'e1',
      event_type: 'down',
      occurred_at: '2026-05-10T10:00:00Z', // 2h ago
      service_message: null,
      service_status: null,
    },
  ],
  next_before: '2026-05-10T10:00:00Z',
  next_before_id: 'e1',
}

const SINGLE_PAGE: ListMonitorEventsResponse = {
  events: [
    {
      id: 'e0',
      event_type: 'first_ping',
      occurred_at: '2026-05-09T09:00:00Z',
      service_message: null,
      service_status: null,
    },
  ],
  next_before: null,
  next_before_id: null,
}

const EMPTY: ListMonitorEventsResponse = {
  events: [],
  next_before: null,
  next_before_id: null,
}

function deferredEvents(): {
  promise: Promise<ListMonitorEventsResponse>
  resolve: (v: ListMonitorEventsResponse) => void
} {
  let resolve!: (v: ListMonitorEventsResponse) => void
  const promise = new Promise<ListMonitorEventsResponse>((r) => {
    resolve = r
  })
  return { promise, resolve }
}

describe('MonitorEventLog', () => {
  it('shows the loading state on initial fetch', () => {
    const d = deferredEvents()
    vi.spyOn(endpoints, 'listMonitorEvents').mockReturnValue(d.promise)

    const { getByText } = wrap(<MonitorEventLog monitorId="m1" />)
    expect(getByText('Loading events…')).toBeInTheDocument()
  })

  it('shows the empty state when no events are returned', async () => {
    vi.spyOn(endpoints, 'listMonitorEvents').mockResolvedValue(EMPTY)

    const { findByText } = wrap(<MonitorEventLog monitorId="m1" />)
    expect(await findByText('No events recorded yet.')).toBeInTheDocument()
  })

  it('renders pill labels and "since previous" gap', async () => {
    vi.spyOn(endpoints, 'listMonitorEvents').mockResolvedValue(TWO_PAGE_FIRST)

    const { findByText, getByText } = wrap(<MonitorEventLog monitorId="m1" />)

    expect(await findByText('Recovered')).toBeInTheDocument()
    expect(getByText('Down')).toBeInTheDocument()
    // 1h gap between e2 and e1
    expect(getByText('1h 0m')).toBeInTheDocument()
  })

  it('leaves "since previous" blank for the oldest row', async () => {
    vi.spyOn(endpoints, 'listMonitorEvents').mockResolvedValue(TWO_PAGE_FIRST)

    const { findAllByRole } = wrap(<MonitorEventLog monitorId="m1" />)
    const rows = await findAllByRole('row')
    // [header, recovery (with gap), down (oldest, blank gap)]
    expect(rows).toHaveLength(3)
    const oldestSinceCell = rows[2].children[2]
    expect(oldestSinceCell.textContent).toBe('')
  })

  it('hides the load-more button when next cursor is null', async () => {
    vi.spyOn(endpoints, 'listMonitorEvents').mockResolvedValue(SINGLE_PAGE)

    const { findByText, queryByRole } = wrap(<MonitorEventLog monitorId="m1" />)
    await findByText('First ping')
    expect(queryByRole('button', { name: /load more/i })).not.toBeInTheDocument()
  })

  it('fetches the next page with the cursor and disables the button while loading', async () => {
    const second = deferredEvents()
    const spy = vi
      .spyOn(endpoints, 'listMonitorEvents')
      .mockResolvedValueOnce(TWO_PAGE_FIRST)
      .mockReturnValueOnce(second.promise) as MockInstance

    const { findByRole, getByText } = wrap(<MonitorEventLog monitorId="m1" />)
    const btn = (await findByRole('button', { name: /load more/i })) as HTMLButtonElement

    fireEvent.click(btn)

    await waitFor(() => expect(btn.disabled).toBe(true))
    expect(spy).toHaveBeenNthCalledWith(2, 'm1', {
      before: '2026-05-10T10:00:00Z',
      before_id: 'e1',
    })

    second.resolve(SINGLE_PAGE)

    await waitFor(() => expect(getByText('First ping')).toBeInTheDocument())
  })

  it('renders an error banner when the fetch fails', async () => {
    vi.spyOn(endpoints, 'listMonitorEvents').mockRejectedValue(new Error('boom'))

    const { findByRole } = wrap(<MonitorEventLog monitorId="m1" />)
    const alert = await findByRole('alert')
    expect(alert.textContent).toContain('Could not load events')
    expect(alert.textContent).toContain('boom')
  })
})

describe('service-reported message and status', () => {
  function customPage(
    service_status: string | null,
    service_message: string | null,
  ): ListMonitorEventsResponse {
    return {
      events: [
        {
          id: 'c1',
          event_type: 'custom',
          occurred_at: '2026-05-10T11:30:00Z',
          service_status,
          service_message,
        },
      ],
      next_before: null,
      next_before_id: null,
    }
  }

  it('renders both the reported status and message', async () => {
    vi.spyOn(endpoints, 'listMonitorEvents').mockResolvedValue(
      customPage('error', 'db pool exhausted'),
    )

    const { findByText, getByText, queryByText } = wrap(
      <MonitorEventLog monitorId="m1" />,
    )

    expect(await findByText('error')).toBeInTheDocument()
    expect(queryByText(/Service status/)).not.toBeInTheDocument()
    expect(queryByText('Reported')).not.toBeInTheDocument()
    expect(getByText('Service message: db pool exhausted')).toBeInTheDocument()
  })

  it.each([
    ['no status', null],
    ['an empty status', ''],
  ])('falls back to the "Reported" pill with %s', async (_name, status) => {
    vi.spyOn(endpoints, 'listMonitorEvents').mockResolvedValue(
      customPage(status, 'disk almost full'),
    )

    const { findByText } = wrap(<MonitorEventLog monitorId="m1" />)

    expect(await findByText('Reported')).toBeInTheDocument()
  })

  it('renders a status with no message', async () => {
    vi.spyOn(endpoints, 'listMonitorEvents').mockResolvedValue(
      customPage('warning', null),
    )

    const { findByText, queryByText } = wrap(<MonitorEventLog monitorId="m1" />)

    expect(await findByText('warning')).toBeInTheDocument()
    expect(queryByText(/Service status/)).not.toBeInTheDocument()
    expect(queryByText(/db pool exhausted/)).not.toBeInTheDocument()
  })

  it('renders a message with no status', async () => {
    vi.spyOn(endpoints, 'listMonitorEvents').mockResolvedValue(
      customPage(null, 'disk almost full'),
    )

    const { findByText } = wrap(<MonitorEventLog monitorId="m1" />)

    expect(
      await findByText('Service message: disk almost full'),
    ).toBeInTheDocument()
  })

  it('renders no reported detail when the service keys are absent (non-owner view)', async () => {
    vi.spyOn(endpoints, 'listMonitorEvents').mockResolvedValue({
      events: [
        { id: 'p1', event_type: 'down', occurred_at: '2026-05-10T10:00:00Z' },
      ],
      next_before: null,
      next_before_id: null,
    })

    const { findByText, queryByText } = wrap(<MonitorEventLog monitorId="m1" />)

    expect(await findByText('Down')).toBeInTheDocument()
    expect(queryByText(/Service status/)).not.toBeInTheDocument()
    expect(queryByText(/Service message/)).not.toBeInTheDocument()
    expect(queryByText(/undefined/)).not.toBeInTheDocument()
  })

  it('renders free-form status values verbatim, not just error/warning', async () => {
    vi.spyOn(endpoints, 'listMonitorEvents').mockResolvedValue(
      customPage('db_timeout_degraded', null),
    )

    const { findByText } = wrap(<MonitorEventLog monitorId="m1" />)

    expect(await findByText('db_timeout_degraded')).toBeInTheDocument()
  })

  it('preserves line breaks in a multi-line message', async () => {
    vi.spyOn(endpoints, 'listMonitorEvents').mockResolvedValue(
      customPage('error', 'line one\nline two'),
    )

    const { findByText } = wrap(<MonitorEventLog monitorId="m1" />)

    const el = await findByText(/line one/)
    expect(el.textContent).toBe('Service message: line one\nline two')
  })

  it('renders message text as plain text, never as markup', async () => {
    vi.spyOn(endpoints, 'listMonitorEvents').mockResolvedValue(
      customPage(null, '<img src=x onerror=alert(1)>'),
    )

    const { findByText, container } = wrap(<MonitorEventLog monitorId="m1" />)

    expect(
      await findByText('Service message: <img src=x onerror=alert(1)>'),
    ).toBeInTheDocument()
    expect(container.querySelector('img')).toBeNull()
  })

  it('renders nothing extra for events with no reported fields', async () => {
    vi.spyOn(endpoints, 'listMonitorEvents').mockResolvedValue(SINGLE_PAGE)

    const { findByText, container } = wrap(<MonitorEventLog monitorId="m1" />)

    await findByText('First ping')
    // The event cell holds only the pill — no empty reported-detail block.
    const cells = container.querySelectorAll('tbody tr td')
    expect(cells[1].children).toHaveLength(1)
  })
})
