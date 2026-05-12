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
import MonitorEventLog from './MonitorEventLog'
import * as endpoints from '../api/endpoints'
import type { ListMonitorEventsResponse } from '../types'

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
      monitor_id: 'm1',
      event_type: 'recovery',
      occurred_at: '2026-05-10T11:00:00Z', // 1h ago
    },
    {
      id: 'e1',
      monitor_id: 'm1',
      event_type: 'down',
      occurred_at: '2026-05-10T10:00:00Z', // 2h ago
    },
  ],
  next_before: '2026-05-10T10:00:00Z',
  next_before_id: 'e1',
}

const SINGLE_PAGE: ListMonitorEventsResponse = {
  events: [
    {
      id: 'e0',
      monitor_id: 'm1',
      event_type: 'first_ping',
      occurred_at: '2026-05-09T09:00:00Z',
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
