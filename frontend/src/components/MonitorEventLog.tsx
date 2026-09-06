import { useMonitorEvents } from '../api/hooks/useMonitorEvents'
import type { MonitorEvent, MonitorEventType } from '../types'
import styles from './MonitorEventLog.module.css'

type Props = {
  monitorId: string
  // Reports the 5-minute cooldown withheld since the most recent logged
  // 'custom' event. Rendered inline on that event's row rather than as a
  // page-level banner — without it a service reporting on every heartbeat
  // would look like it had gone quiet after its one logged row.
  suppressedCount?: number
  suppressedSince?: string | null
}

const EVENT_LABELS: Record<MonitorEventType, string> = {
  first_ping: 'First ping',
  recovery: 'Recovered',
  down: 'Down',
  custom: 'Reported',
}

function timeAgo(iso: string): string {
  const diff = Math.floor((Date.now() - new Date(iso).getTime()) / 1000)
  if (diff < 0) return 'just now'
  if (diff < 60) return `${diff}s ago`
  if (diff < 3600) {
    const m = Math.floor(diff / 60)
    const s = diff % 60
    return s > 0 ? `${m}m ${s}s ago` : `${m}m ago`
  }
  if (diff < 86400) {
    const h = Math.floor(diff / 3600)
    const m = Math.floor((diff % 3600) / 60)
    return m > 0 ? `${h}h ${m}m ago` : `${h}h ago`
  }
  const d = Math.floor(diff / 86400)
  const h = Math.floor((diff % 86400) / 3600)
  return h > 0 ? `${d}d ${h}h ago` : `${d}d ago`
}

function formatDuration(ms: number): string {
  if (ms < 1000) return '<1s'
  const sec = Math.floor(ms / 1000)
  if (sec < 60) return `${sec}s`
  const min = Math.floor(sec / 60)
  if (min < 60) return `${min}m ${sec % 60}s`
  const hr = Math.floor(min / 60)
  if (hr < 24) return `${hr}h ${min % 60}m`
  const day = Math.floor(hr / 24)
  return `${day}d ${hr % 24}h`
}

// "Time since previous" walks newest→older. The cell is the gap between this
// event and the next-older event, blank for the oldest in the loaded set.
function sinceText(event: MonitorEvent, older: MonitorEvent | undefined): string {
  if (!older) return ''
  const ms =
    new Date(event.occurred_at).getTime() -
    new Date(older.occurred_at).getTime()
  return formatDuration(ms)
}

// Renders whatever the monitored service reported alongside its heartbeat.
// Both fields are optional and independent, so each is rendered only when
// present; older event types have both null and render nothing.
// suppressedCount/suppressedSince are only ever passed for the most recent
// 'custom' event — earlier ones can't have withheld anything after them.
function ReportedDetail({
  event,
  suppressedCount,
  suppressedSince,
}: {
  event: MonitorEvent
  suppressedCount?: number
  suppressedSince?: string | null
}) {
  if (event.service_status === null && event.service_message === null) {
    return null
  }
  const since =
    suppressedCount && suppressedSince
      ? new Date(suppressedSince).toLocaleTimeString([], {
          hour: 'numeric',
          minute: '2-digit',
        })
      : null
  return (
    <div className={styles.reported}>
      {event.service_status !== null ? (
        <p className={styles.reportedStatus}>
          {`Service status: ${event.service_status}`}
        </p>
      ) : null}
      {event.service_message !== null ? (
        <p className={styles.reportedMessage}>
          {`Service message: ${event.service_message}`}
        </p>
      ) : null}
      {suppressedCount ? (
        <p className={styles.suppressedNote}>
          Received {suppressedCount} similar {suppressedCount === 1 ? 'report' : 'reports'}
          {since ? ` since ${since}` : ''}
        </p>
      ) : null}
    </div>
  )
}

function MonitorEventLog({ monitorId, suppressedCount = 0, suppressedSince = null }: Props) {
  const query = useMonitorEvents(monitorId)

  if (query.isLoading) {
    return <div className={styles.empty}>Loading events…</div>
  }

  if (query.isError) {
    return (
      <div className={styles.error} role="alert">
        Could not load events: {query.error?.message ?? 'unknown error'}
      </div>
    )
  }

  const events = query.data?.pages.flatMap((p) => p.events) ?? []

  if (events.length === 0) {
    return <div className={styles.empty}>No events recorded yet.</div>
  }

  // Events are newest-first, so the first 'custom' row hit is the most recent
  // one — the only one that can have suppressions accumulated after it.
  const latestCustomIndex = events.findIndex((e) => e.event_type === 'custom')

  return (
    <>
      <table className={styles.table}>
        <thead>
          <tr>
            <th className={styles.colWhen}>When</th>
            <th className={styles.colEvent}>Event</th>
            <th>Time since previous</th>
          </tr>
        </thead>
        <tbody>
          {events.map((e, i) => (
            <tr key={e.id}>
              <td className={styles.colWhen}>
                <span title={new Date(e.occurred_at).toLocaleString()}>
                  {timeAgo(e.occurred_at)}
                </span>
              </td>
              <td className={styles.colEvent}>
                <span className={`${styles.pill} ${styles[e.event_type]}`}>
                  {EVENT_LABELS[e.event_type]}
                </span>
                <ReportedDetail
                  event={e}
                  suppressedCount={i === latestCustomIndex ? suppressedCount : 0}
                  suppressedSince={i === latestCustomIndex ? suppressedSince : null}
                />
              </td>
              <td className={styles.colSince}>
                {sinceText(e, events[i + 1])}
              </td>
            </tr>
          ))}
        </tbody>
      </table>
      {query.hasNextPage ? (
        <div className={styles.loadMoreRow}>
          <button
            type="button"
            className={styles.loadMoreBtn}
            disabled={query.isFetchingNextPage}
            onClick={() => {
              void query.fetchNextPage()
            }}
          >
            {query.isFetchingNextPage ? 'Loading…' : 'Load more'}
          </button>
        </div>
      ) : null}
    </>
  )
}

export default MonitorEventLog
