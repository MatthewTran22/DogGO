import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { act, fireEvent, render } from '@testing-library/react'
import ServiceCard from '@/components/ServiceCard'
import type { Monitor } from '@/types'

const NOW = new Date('2026-05-10T12:00:00Z')

const baseMonitor: Monitor = {
  id: 'm1',
  user_id: 'u1',
  name: 'web',
  interval_sec: 300,
  grace_period: 2,
  status: 'active',
  last_ping_at: '2026-05-10T11:59:30Z', // 30s ago
  due_at: '2026-05-10T12:04:30Z', // + 300 s interval
  deadline_at: '2026-05-10T12:14:30Z', // + 600 s grace
  created_at: '2026-04-01T00:00:00Z',
  notify_email: true,
  notify_discord: false,
  discord_channel_id: null,
  notify_slack: false,
  slack_channel_id: null,
  slack_workspace_id: null,
  slack_workspace_name: null,
}

beforeEach(() => {
  vi.useFakeTimers()
  vi.setSystemTime(NOW)
})

afterEach(() => {
  vi.useRealTimers()
})

describe('ServiceCard', () => {
  it('renders the monitor name and status badge', () => {
    const { getByText } = render(
      <ServiceCard
        service={baseMonitor}
        onEdit={() => {}}
        onRotate={() => {}}
        onDelete={() => {}}
      />,
    )
    expect(getByText('web')).toBeInTheDocument()
    expect(getByText('Active')).toBeInTheDocument()
  })

  const renderCard = (service: Monitor) =>
    render(<ServiceCard service={service} onEdit={() => {}} onRotate={() => {}} onDelete={() => {}} />)

  it('says when an active monitor last checked in and how often it should', () => {
    const { getByText } = renderCard(baseMonitor)
    expect(getByText('Checked in 30 s ago, every 5 min')).toBeInTheDocument()
  })

  it('shows the deadline bar for an active monitor', () => {
    const { getByText } = renderCard(baseMonitor)
    // 30 s into a 300 s interval.
    expect(getByText('Next ping due in 4 min')).toBeInTheDocument()
  })

  it('counts down live between dashboard refreshes', () => {
    const { getByText } = renderCard({
      ...baseMonitor,
      interval_sec: 60,
      due_at: '2026-05-10T12:00:30Z',
      deadline_at: '2026-05-10T12:02:30Z',
    })
    expect(getByText('Next ping due in 30 s')).toBeInTheDocument()
    act(() => {
      vi.advanceTimersByTime(10_000)
    })
    expect(getByText('Next ping due in 20 s')).toBeInTheDocument()
    expect(getByText('Checked in 40 s ago, every minute')).toBeInTheDocument()
  })

  it('describes a down monitor without a countdown', () => {
    const { getByText, queryByText } = renderCard({
      ...baseMonitor,
      status: 'down',
      last_ping_at: '2026-05-10T10:00:00Z',
    })
    expect(getByText('Down')).toBeInTheDocument()
    expect(getByText('No ping for 2 h, expected every 5 min')).toBeInTheDocument()
    expect(queryByText(/Next ping due/)).not.toBeInTheDocument()
  })

  it('tells a new monitor apart from a silent one', () => {
    const { getByText, queryByText } = renderCard({ ...baseMonitor, status: 'pending', last_ping_at: null, due_at: null, deadline_at: null })
    expect(getByText('Waiting for its first ping')).toBeInTheDocument()
    expect(queryByText(/Next ping due/)).not.toBeInTheDocument()
  })

  it('opens the monitor in the same-tab flow when clicked or keyboard activated', () => {
    const onOpen = vi.fn()
    const { getByRole } = render(
      <ServiceCard
        service={baseMonitor}
        onOpen={onOpen}
        onEdit={() => {}}
        onRotate={() => {}}
        onDelete={() => {}}
      />,
    )

    const card = getByRole('link', { name: 'View web monitor' })
    fireEvent.click(card)
    fireEvent.keyDown(card, { key: 'Enter' })
    expect(onOpen).toHaveBeenCalledTimes(2)
    expect(onOpen).toHaveBeenLastCalledWith(baseMonitor)
  })

  it('opens the dropdown menu and dispatches edit/rotate/delete', () => {
    const onEdit = vi.fn()
    const onOpen = vi.fn()
    const onRotate = vi.fn()
    const onDelete = vi.fn()
    const { getByText, getByRole } = render(
      <ServiceCard
        service={baseMonitor}
        onOpen={onOpen}
        onEdit={onEdit}
        onRotate={onRotate}
        onDelete={onDelete}
      />,
    )

    fireEvent.click(getByRole('button', { name: 'Actions for web' }))
    expect(getByRole('button', { name: 'Actions for web' })).toHaveAttribute('aria-expanded', 'true')
    fireEvent.click(getByText('Edit'))
    expect(onEdit).toHaveBeenCalledWith(baseMonitor)

    fireEvent.click(getByRole('button', { name: 'Actions for web' }))
    fireEvent.click(getByText('Rotate API key'))
    expect(onRotate).toHaveBeenCalledWith(baseMonitor)

    fireEvent.click(getByRole('button', { name: 'Actions for web' }))
    fireEvent.click(getByText('Delete'))
    expect(onDelete).toHaveBeenCalledWith(baseMonitor)
    expect(onOpen).not.toHaveBeenCalled()
    expect(() => getByText('Analytics')).toThrow()
    expect(() => getByText('Public status')).toThrow()
  })
})

it('shows an unresolved coverage gap without calling the service down', () => {
  const { getByText, queryByText } = render(
    <ServiceCard service={{ ...baseMonitor, status: 'unknown', monitoring_gap_started_at: '2026-05-10T11:30:00Z', monitoring_gap_ended_at: '2026-05-10T12:00:00Z' }} onEdit={() => {}} onRotate={() => {}} onDelete={() => {}} />,
  )
  expect(getByText('Unknown')).toBeInTheDocument()
  expect(queryByText(/DogGO experienced downtime/)).not.toBeInTheDocument()
  expect(queryByText('Down')).not.toBeInTheDocument()
})
