import { describe, expect, it, vi } from 'vitest'
import { fireEvent, render, within } from '@testing-library/react'
import UptimeStrip from '@/components/UptimeStrip'
import { formatUptime } from '@/components/uptime'
import * as endpoints from '@/api/endpoints'
import { ApiError } from '@/api/client'
import { createQueryWrapper } from '../queryWrapper'
import type { MonitorUptime } from '@/types'

function renderStrip() {
  const { wrapper: Wrapper } = createQueryWrapper()
  return render(
    <Wrapper>
      <UptimeStrip monitorId="m1" />
    </Wrapper>,
  )
}

const uptime: MonitorUptime = {
  time_zone: 'UTC',
  uptime_percent: 99.3,
  days: [
    { date: '2026-12-02', monitored_seconds: 0, down_seconds: 0 },
    { date: '2026-12-03', monitored_seconds: 86400, down_seconds: 0 },
    { date: '2026-12-04', monitored_seconds: 86400, down_seconds: 1380 },
  ],
}

describe('UptimeStrip', () => {
  it('shows one bar per day with its downtime, and the period uptime', async () => {
    const get = vi.spyOn(endpoints, 'getMonitorUptime').mockResolvedValue(uptime)
    const { findByRole, getByText } = renderStrip()

    const list = await findByRole('list', { name: 'Daily uptime, last 3 days' })
    const bars = within(list).getAllByRole('listitem')
    expect(bars.map((b) => b.getAttribute('aria-label'))).toEqual([
      'Dec 2: no data',
      'Dec 3: no downtime',
      'Dec 4: down 23 min',
    ])
    expect(bars[2]).toHaveAttribute('title', 'Dec 4: down 23 min')
    expect(getByText('99.30%')).toBeInTheDocument()
    expect(get).toHaveBeenCalledWith('m1', Intl.DateTimeFormat().resolvedOptions().timeZone)
  })

  it('says there is no data instead of claiming 100%', async () => {
    vi.spyOn(endpoints, 'getMonitorUptime').mockResolvedValue({ ...uptime, uptime_percent: null })
    const { findByText, queryByText } = renderStrip()
    expect(await findByText('No data yet. Uptime appears after the first ping.')).toBeInTheDocument()
    expect(queryByText(/100%/)).not.toBeInTheDocument()
  })

  it('offers a retry when loading fails', async () => {
    const get = vi
      .spyOn(endpoints, 'getMonitorUptime')
      .mockRejectedValueOnce(new ApiError(500, 'boom'))
      .mockResolvedValue(uptime)
    const { findByRole } = renderStrip()
    fireEvent.click(await findByRole('button', { name: 'Retry' }))
    expect(await findByRole('list', { name: 'Daily uptime, last 3 days' })).toBeInTheDocument()
    expect(get).toHaveBeenCalledTimes(2)
  })
})

describe('formatUptime', () => {
  it.each([
    [100, '100%'],
    [99.999, '99.99%'],
    [99.3, '99.30%'],
    [0, '0.00%'],
  ])('%f → %s, never rounding up to 100%%', (p, text) => expect(formatUptime(p)).toBe(text))
})
