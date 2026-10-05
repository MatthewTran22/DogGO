import type { Monitor } from '../types'
import styles from './CoverageGapNotice.module.css'

type CoverageGap = Pick<Monitor, 'monitoring_gap_started_at' | 'monitoring_gap_ended_at'>

export function DashboardCoverageGapNotice({ monitors }: { monitors: Monitor[] }) {
  const gaps = monitors.filter((monitor) => monitor.monitoring_gap_started_at && monitor.monitoring_gap_ended_at)
  if (gaps.length === 0) return null

  const start = Math.min(...gaps.map((monitor) => Date.parse(monitor.monitoring_gap_started_at!)))
  const end = Math.max(...gaps.map((monitor) => Date.parse(monitor.monitoring_gap_ended_at!)))
  return <CoverageGapNotice monitor={{ monitoring_gap_started_at: new Date(start).toISOString(), monitoring_gap_ended_at: new Date(end).toISOString() }} multiple />
}

export default function CoverageGapNotice({ monitor, multiple = false }: { monitor: CoverageGap; multiple?: boolean }) {
  if (!monitor.monitoring_gap_started_at || !monitor.monitoring_gap_ended_at) return null
  return (
    <div className={styles.notice} role="status">
      <strong>Monitoring gap.</strong> DogGO had one or more monitoring gaps between{' '}
      <time dateTime={monitor.monitoring_gap_started_at}>{new Date(monitor.monitoring_gap_started_at).toLocaleString()}</time>
      {' '}and{' '}
      <time dateTime={monitor.monitoring_gap_ended_at}>{new Date(monitor.monitoring_gap_ended_at).toLocaleString()}</time>.
      {' '}Pings may be missing. {multiple
        ? 'Affected monitors are waiting for fresh pings. A monitor becomes Down if no ping arrives within its interval plus grace after recovery.'
        : 'Waiting for a fresh ping. This monitor becomes Down if no ping arrives within its interval plus grace after recovery.'}
    </div>
  )
}
