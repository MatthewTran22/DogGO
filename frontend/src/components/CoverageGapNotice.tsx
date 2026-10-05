import type { Monitor } from '../types'
import styles from './CoverageGapNotice.module.css'

export default function CoverageGapNotice({ monitor }: { monitor: Pick<Monitor, 'monitoring_gap_started_at' | 'monitoring_gap_ended_at'> }) {
  if (!monitor.monitoring_gap_started_at || !monitor.monitoring_gap_ended_at) return null
  return (
    <div className={styles.notice} role="status">
      <strong>Monitoring gap.</strong> DogGO had one or more monitoring gaps between{' '}
      <time dateTime={monitor.monitoring_gap_started_at}>{new Date(monitor.monitoring_gap_started_at).toLocaleString()}</time>
      {' '}and{' '}
      <time dateTime={monitor.monitoring_gap_ended_at}>{new Date(monitor.monitoring_gap_ended_at).toLocaleString()}</time>.
      {' '}Pings may be missing. Waiting for a fresh ping; the original deadline is unchanged.
    </div>
  )
}
