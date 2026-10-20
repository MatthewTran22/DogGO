import type { MonitorStatus } from '../types'
import styles from './StatusBadge.module.css'

type Props = {
  status: MonitorStatus
  withDot?: boolean
}

const LABELS: Record<MonitorStatus, string> = {
  active: 'Active',
  unknown: 'Unknown',
  down: 'Down',
  pending: 'Pending',
  paused: 'Paused',
}

export function StatusDot({ status }: { status: MonitorStatus }) {
  return <span className={`${styles.dot} ${styles[status]}`} aria-hidden />
}

function StatusBadge({ status, withDot = false }: Props) {
  return (
    <span className={styles.row}>
      {withDot ? <StatusDot status={status} /> : null}
      <span className={`${styles.badge} ${styles[status]}`}>{LABELS[status]}</span>
    </span>
  )
}

export default StatusBadge
