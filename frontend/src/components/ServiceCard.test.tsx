import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { fireEvent, render } from '@testing-library/react'
import ServiceCard from './ServiceCard'
import type { Monitor } from '../types'

const NOW = new Date('2026-05-10T12:00:00Z')

const baseMonitor: Monitor = {
  id: 'm1',
  user_id: 'u1',
  name: 'web',
  interval_sec: 300,
  grace_period: 2,
  status: 'active',
  last_ping_at: '2026-05-10T11:59:30Z', // 30s ago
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

  it('formats interval as 5m for 300s', () => {
    const { getByText } = render(
      <ServiceCard
        service={baseMonitor}
        onEdit={() => {}}
        onRotate={() => {}}
        onDelete={() => {}}
      />,
    )
    expect(getByText('5m')).toBeInTheDocument()
  })

  it('formats interval combining hours, minutes, seconds', () => {
    const { getByText } = render(
      <ServiceCard
        service={{ ...baseMonitor, interval_sec: 3723 }}
        onEdit={() => {}}
        onRotate={() => {}}
        onDelete={() => {}}
      />,
    )
    expect(getByText('1h 2m 3s')).toBeInTheDocument()
  })

  it('shows "never" when last_ping_at is null', () => {
    const { getByText } = render(
      <ServiceCard
        service={{ ...baseMonitor, last_ping_at: null }}
        onEdit={() => {}}
        onRotate={() => {}}
        onDelete={() => {}}
      />,
    )
    expect(getByText('never')).toBeInTheDocument()
  })

  it('formats last ping as seconds ago', () => {
    const { getByText } = render(
      <ServiceCard
        service={baseMonitor}
        onEdit={() => {}}
        onRotate={() => {}}
        onDelete={() => {}}
      />,
    )
    expect(getByText('30s ago')).toBeInTheDocument()
  })

  it('formats created_at as a long date', () => {
    const { getByText } = render(
      <ServiceCard
        service={baseMonitor}
        onEdit={() => {}}
        onRotate={() => {}}
        onDelete={() => {}}
      />,
    )
    expect(getByText(/Apr 1, 2026|Mar 31, 2026/)).toBeInTheDocument()
  })

  it('hides slack workspace name when notify_slack is false', () => {
    const { queryByText } = render(
      <ServiceCard
        service={{ ...baseMonitor, slack_workspace_name: 'Acme' }}
        onEdit={() => {}}
        onRotate={() => {}}
        onDelete={() => {}}
      />,
    )
    expect(queryByText('Acme')).not.toBeInTheDocument()
  })

  it('shows slack workspace name when notify_slack is true', () => {
    const { getByText } = render(
      <ServiceCard
        service={{
          ...baseMonitor,
          notify_slack: true,
          slack_workspace_name: 'Acme',
        }}
        onEdit={() => {}}
        onRotate={() => {}}
        onDelete={() => {}}
      />,
    )
    expect(getByText('Acme')).toBeInTheDocument()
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

    fireEvent.click(getByRole('button', { name: '⋮' }))
    fireEvent.click(getByText('Edit'))
    expect(onEdit).toHaveBeenCalledWith(baseMonitor)

    fireEvent.click(getByRole('button', { name: '⋮' }))
    fireEvent.click(getByText('Rotate API key'))
    expect(onRotate).toHaveBeenCalledWith(baseMonitor)

    fireEvent.click(getByRole('button', { name: '⋮' }))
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
  expect(getByText(/DogGO had one or more monitoring gaps/)).toBeInTheDocument()
  expect(queryByText('Down')).not.toBeInTheDocument()
})

it('shows lost coverage even before the unchanged deadline expires', () => {
  const { getByText } = render(
    <ServiceCard service={{ ...baseMonitor, monitoring_gap_started_at: '2026-05-10T11:30:00Z', monitoring_gap_ended_at: '2026-05-10T12:00:00Z' }} onEdit={() => {}} onRotate={() => {}} onDelete={() => {}} />,
  )
  expect(getByText(/DogGO had one or more monitoring gaps/)).toBeInTheDocument()
})

it('describes repeated gaps without claiming a continuous outage', () => {
  const { getByText, queryByText } = render(
    <ServiceCard service={{ ...baseMonitor, monitoring_gap_started_at: '2026-05-10T08:00:00Z', monitoring_gap_ended_at: '2026-05-10T12:00:00Z' }} onEdit={() => {}} onRotate={() => {}} onDelete={() => {}} />,
  )
  expect(getByText(/one or more monitoring gaps/)).toBeInTheDocument()
  expect(queryByText(/was unavailable from/)).not.toBeInTheDocument()
})
