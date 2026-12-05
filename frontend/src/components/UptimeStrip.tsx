import { useMonitorUptime } from '../api/hooks/useMonitorPage'
import type { UptimeDay } from '../types'
import { formatDuration } from './deadline'
import { formatUptime } from './uptime'
import styles from './UptimeStrip.module.css'

type DayState = 'none' | 'up' | 'down'

function dayState(day: UptimeDay): DayState {
  if (day.monitored_seconds <= 0) return 'none'
  return day.down_seconds > 0 ? 'down' : 'up'
}

// "Dec 4", from the server's YYYY-MM-DD (already in the viewer's time zone),
// so it is formatted as a calendar date, not converted again.
function formatDay(date: string): string {
  const [y, m, d] = date.split('-').map(Number)
  return new Date(Date.UTC(y, m - 1, d)).toLocaleDateString(undefined, {
    month: 'short',
    day: 'numeric',
    timeZone: 'UTC',
  })
}

function describeDay(day: UptimeDay): string {
  const label = formatDay(day.date)
  switch (dayState(day)) {
    case 'none':
      return `${label}: no data`
    case 'up':
      return `${label}: no downtime`
    case 'down':
      return `${label}: down ${formatDuration(day.down_seconds)}`
  }
}

// One bar per day for the last 30 days: green with no downtime, orange with
// some, grey before monitoring started. Hover (or a screen reader) gives the
// day's downtime.
function UptimeStrip({ monitorId }: { monitorId: string }) {
  const uptime = useMonitorUptime(monitorId)

  if (uptime.isLoading) return <p className={styles.note}>Loading uptime…</p>
  if (uptime.isError || !uptime.data) {
    return (
      <p className={styles.note} role="alert">
        Couldn’t load uptime.{' '}
        <button type="button" className={styles.retry} onClick={() => void uptime.refetch()}>
          Retry
        </button>
      </p>
    )
  }

  const { days, uptime_percent: percent } = uptime.data
  return (
    <div>
      <p className={styles.summary}>
        {percent === null ? (
          'No data yet. Uptime appears after the first ping.'
        ) : (
          <>
            <strong className={styles.percent}>{formatUptime(percent)}</strong> over the last{' '}
            {days.length} days
          </>
        )}
      </p>
      <ol className={styles.bars} aria-label={`Daily uptime, last ${days.length} days`}>
        {days.map((day) => (
          <li
            key={day.date}
            className={`${styles.bar} ${styles[dayState(day)]}`}
            title={describeDay(day)}
            aria-label={describeDay(day)}
          />
        ))}
      </ol>
      <div className={styles.axis} aria-hidden="true">
        <span>{days.length} days ago</span>
        <span>Today</span>
      </div>
    </div>
  )
}

export default UptimeStrip
