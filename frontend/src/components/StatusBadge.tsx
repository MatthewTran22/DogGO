import type { MonitorStatus } from '../types'
import styles from './StatusBadge.module.css'

const LABELS: Record<MonitorStatus, string> = {
  active: 'Active',
  unknown: 'Unknown',
  down: 'Down',
  pending: 'Pending',
  paused: 'Paused',
}

function StatusBadge({ status }: { status: MonitorStatus }) {
  return <span className={`${styles.badge} ${styles[status]}`}>{LABELS[status]}</span>
}

export default StatusBadge
