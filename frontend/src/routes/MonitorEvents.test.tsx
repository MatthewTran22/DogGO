import { beforeEach, describe, expect, it, vi } from 'vitest'
import { render } from '@testing-library/react'
import { Route, Routes } from 'react-router-dom'
import MonitorEvents from './MonitorEvents'
import * as endpoints from '../api/endpoints'
import { createRouterWrapper } from '../test/queryWrapper'
import type {
  ListMonitorEventsResponse,
  Monitor,
  SessionUser,
} from '../types'

const me: SessionUser = {
  user_id: 'u1',
  email: 'a@b.com',
  name: 'Ada',
  avatar_url: '',
  provider: 'google',
}

const baseMonitor: Monitor = {
  id: 'm1',
  user_id: 'u1',
  name: 'web-server',
  interval_sec: 300,
  grace_period: 2,
  status: 'active',
  last_ping_at: '2026-05-10T12:00:00Z',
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

// A single 'custom' event, the only row type the suppressed-report count
// attaches to.
const customEventPage: ListMonitorEventsResponse = {
  events: [
    {
      id: 'c1',
      monitor_id: 'm1',
      event_type: 'custom',
      occurred_at: '2026-05-10T11:30:00Z',
      service_message: 'db connection pool exhausted',
      service_status: 'error',
    },
  ],
  next_before: null,
  next_before_id: null,
}

// The component reads :id via useParams, so it has to be mounted under a
// matching route rather than rendered bare.
function renderPage(monitor: Monitor) {
  vi.spyOn(endpoints, 'getMe').mockResolvedValue(me)
  vi.spyOn(endpoints, 'getServer').mockResolvedValue(monitor)
  vi.spyOn(endpoints, 'listMonitorEvents').mockResolvedValue(customEventPage)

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
  vi.restoreAllMocks()
})

// The suppressed-report count/window itself is rendered by MonitorEventLog
// (see its own test file for formatting/pluralization/most-recent-only
// coverage) — these tests only cover that MonitorEvents wires the monitor's
// error_message_* fields through to it correctly.
describe('MonitorEvents suppressed-report wiring', () => {
  it('passes the count and window through to the event log', async () => {
    const { findByText } = renderPage({
      ...baseMonitor,
      error_message_last_pinged: '2026-05-10T12:05:00Z',
      error_message_suppressed_count: 45,
    })

    const notice = await findByText(/45 similar reports since/i)
    // Rendered in the viewer's locale/timezone, so match the formatted time the
    // browser actually produced rather than hard-coding a clock string.
    const expected = new Date('2026-05-10T12:05:00Z').toLocaleTimeString([], {
      hour: 'numeric',
      minute: '2-digit',
    })
    expect(notice).toHaveTextContent(expected)
  })

  it('renders nothing extra when nothing has been suppressed', async () => {
    const { queryByText, findByText } = renderPage(baseMonitor)

    await findByText('Reported')
    expect(queryByText(/similar report/i)).not.toBeInTheDocument()
  })
})
