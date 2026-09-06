import { Link, useParams } from 'react-router-dom'
import StatusBadge from '../components/StatusBadge'
import MonitorEventLog from '../components/MonitorEventLog'
import { useServer } from '../api/hooks/useServers'
import { useMe } from '../api/hooks/useSession'
import { ApiError } from '../api/client'
import styles from './MonitorEvents.module.css'

function MonitorEvents() {
  const me = useMe()
  const { id } = useParams<{ id: string }>()
  const monitor = useServer(id)

  // App-level handler redirects to / on 401; render nothing in the meantime.
  if (me.isError && me.error instanceof ApiError && me.error.status === 401) {
    return null
  }

  if (!me.data) {
    return <p className={styles.statusMessage}>Loading…</p>
  }

  if (!id) {
    return (
      <div className={styles.page}>
        <p className={styles.statusMessage}>Missing monitor id in URL.</p>
      </div>
    )
  }

  return (
    <div className={styles.page}>
      <div className={styles.header}>
        <div className={styles.title}>
          <h1>{monitor.data?.name ?? 'Loading…'}</h1>
          {monitor.data ? <StatusBadge status={monitor.data.status} /> : null}
        </div>
        <Link to="/dashboard" className={styles.backLink}>
          ← Back to dashboard
        </Link>
      </div>

      <section className={styles.section}>
        <div className={styles.sectionHeading}>Event log</div>
        <MonitorEventLog
          monitorId={id}
          suppressedCount={monitor.data?.error_message_suppressed_count ?? 0}
          suppressedSince={monitor.data?.error_message_last_pinged ?? null}
        />
      </section>

      <section className={styles.section}>
        <div className={styles.sectionHeading}>Uptime</div>
        <div className={styles.chartPlaceholder}>Visualization coming soon</div>
      </section>
    </div>
  )
}

export default MonitorEvents
