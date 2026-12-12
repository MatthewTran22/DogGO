import { afterEach, describe, expect, it, vi } from 'vitest'
import { act, render } from '@testing-library/react'
import CoverageGapNotice from '@/components/CoverageGapNotice'

const day = 24 * 60 * 60 * 1000
const recovery = Date.parse('2026-10-05T12:00:00Z')
const monitor = {
  monitoring_gap_started_at: '2026-10-05T11:30:00Z',
  monitoring_gap_ended_at: new Date(recovery).toISOString(),
}

afterEach(() => vi.useRealTimers())

describe('CoverageGapNotice expiry', () => {
  it('disappears at 24 hours after recovery without requiring a refresh', () => {
    vi.useFakeTimers()
    vi.setSystemTime(recovery + day - 1)
    const { queryByRole } = render(<CoverageGapNotice monitor={monitor} />)
    expect(queryByRole('status')).toBeInTheDocument()
    act(() => vi.advanceTimersByTime(1))
    expect(queryByRole('status')).not.toBeInTheDocument()
  })

  it('does not show an expired banner when opening the page later', () => {
    vi.useFakeTimers()
    vi.setSystemTime(recovery + day)
    const { queryByRole } = render(<CoverageGapNotice monitor={monitor} />)
    expect(queryByRole('status')).not.toBeInTheDocument()
  })

  it('starts a new 24-hour display window for a later recovery', () => {
    vi.useFakeTimers()
    vi.setSystemTime(recovery + day - 1)
    const { queryByRole, rerender } = render(<CoverageGapNotice monitor={monitor} />)
    rerender(<CoverageGapNotice monitor={{ ...monitor, monitoring_gap_ended_at: new Date(Date.now()).toISOString() }} />)
    act(() => vi.advanceTimersByTime(1))
    expect(queryByRole('status')).toBeInTheDocument()
    act(() => vi.advanceTimersByTime(day - 1))
    expect(queryByRole('status')).not.toBeInTheDocument()
  })
})
