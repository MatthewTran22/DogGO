import { useMonitorEvents } from '../api/hooks/useMonitorEvents'
import type { MonitorEvent, MonitorEventType } from '../types'
import Skeleton from './Skeleton'
import styles from './MonitorEventLog.module.css'

type Props = {
  monitorId: string
}

const EVENT_LABELS: Record<MonitorEventType, string> = {
  first_ping: 'First ping',
  monitoring_gap: 'Monitoring gap',
  monitoring_resumed: 'Fresh ping after gap',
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

// Reported events are labelled with the service's own status (e.g. "degraded");
// "Reported" is the fallback when no status was sent or the viewer isn't the owner.
function eventLabel(event: MonitorEvent): string {
  if (event.event_type === 'custom' && event.service_status) {
    return event.service_status
  }
  return EVENT_LABELS[event.event_type]
}

// Renders the message the monitored service reported alongside its heartbeat.
// The status is not repeated here: it is the pill label (see eventLabel).
// Older event types have a null message and render nothing. Non-owner viewers
// get the key omitted (undefined), which must render nothing too.
function ReportedDetail({ event }: { event: MonitorEvent }) {
  const message = event.service_message ?? null
  if (message === null) {
    return null
  }
  return (
    <div className={styles.reported}>
      <p className={styles.reportedMessage}>{`Service message: ${message}`}</p>
    </div>
  )
}

function MonitorEventLog({ monitorId }: Props) {
  const query = useMonitorEvents(monitorId)

  if (query.isLoading) {
    return <Skeleton label="Loading events…" variant="row" count={5} />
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
                  {eventLabel(e)}
                </span>
                <ReportedDetail event={e} />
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
