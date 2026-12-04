import { useId, useState } from 'react'
import Button from './Button'
import { StatusDot } from './StatusBadge'
import StatusBadge from './StatusBadge'
import { DropdownMenu, MenuItem } from './DropdownMenu'
import type { Monitor } from '../types'
import styles from './ServiceCard.module.css'

type Props = {
  service: Monitor
  onOpen?: (service: Monitor) => void
  onEdit: (service: Monitor) => void
  onRotate: (service: Monitor) => void
  onDelete: (service: Monitor) => void
}

function formatIntervalShort(seconds: number) {
  if (seconds <= 0) return '0s'
  const h = Math.floor(seconds / 3600)
  const m = Math.floor((seconds % 3600) / 60)
  const s = seconds % 60
  const parts: string[] = []
  if (h > 0) parts.push(`${h}h`)
  if (m > 0) parts.push(`${m}m`)
  if (s > 0) parts.push(`${s}s`)
  return parts.join(' ') || '0s'
}

function formatRelative(iso: string | null) {
  if (!iso) return 'never'
  const delta = (Date.now() - new Date(iso).getTime()) / 1000
  if (delta < 60) return `${Math.floor(delta)}s ago`
  if (delta < 3600) return `${Math.floor(delta / 60)}m ago`
  if (delta < 86400) return `${Math.floor(delta / 3600)}h ago`
  return `${Math.floor(delta / 86400)}d ago`
}

const MONTHS = ['Jan', 'Feb', 'Mar', 'Apr', 'May', 'Jun', 'Jul', 'Aug', 'Sep', 'Oct', 'Nov', 'Dec']

function formatDate(iso: string) {
  const d = new Date(iso)
  return `${MONTHS[d.getMonth()]} ${d.getDate()}, ${d.getFullYear()}`
}

function ServiceCard({
  service,
  onOpen,
  onEdit,
  onRotate,
  onDelete,
}: Props) {
  const [menuOpen, setMenuOpen] = useState(false)
  const menuId = useId()

  return (
    <div
      className={styles.card}
      role="link"
      tabIndex={0}
      aria-label={`View ${service.name} monitor`}
      onClick={() => onOpen?.(service)}
      onKeyDown={(event) => {
        if (event.target !== event.currentTarget) return
        if (event.key === 'Enter' || event.key === ' ') {
          event.preventDefault()
          onOpen?.(service)
        }
      }}
    >
      <div className={styles.row}>
        <StatusDot status={service.status} />
        <span className={styles.name}>{service.name}</span>
        <StatusBadge status={service.status} />
        <div
          className={styles.kebabWrap}
          onClick={(event) => event.stopPropagation()}
        >
          <Button
            variant="kebab"
            aria-label={`Actions for ${service.name}`}
            aria-controls={menuId}
            aria-expanded={menuOpen}
            onClick={() => setMenuOpen((v) => !v)}
          >
            ⋮
          </Button>
          <DropdownMenu id={menuId} open={menuOpen} onClose={() => setMenuOpen(false)}>
            <MenuItem
              onClick={() => {
                setMenuOpen(false)
                onEdit(service)
              }}
            >
              Edit
            </MenuItem>
            <MenuItem
              onClick={() => {
                setMenuOpen(false)
                onRotate(service)
              }}
            >
              Rotate API key
            </MenuItem>
            <MenuItem
              danger
              onClick={() => {
                setMenuOpen(false)
                onDelete(service)
              }}
            >
              Delete
            </MenuItem>
          </DropdownMenu>
        </div>
      </div>
      <div className={styles.details}>
        <span className={styles.detailItem}>
          <span className={styles.detailLabel}>Interval:</span>
          {formatIntervalShort(service.interval_sec)}
        </span>
        <span className={styles.detailItem}>
          <span className={styles.detailLabel}>Grace:</span>
          {service.grace_period} missed
        </span>
        <span className={styles.detailItem}>
          <span className={styles.detailLabel}>Last ping:</span>
          {formatRelative(service.last_ping_at)}
        </span>
        <span className={styles.detailItem}>
          <span className={styles.detailLabel}>Created:</span>
          {formatDate(service.created_at)}
        </span>
        {service.notify_slack && service.slack_workspace_name ? (
          <span className={styles.detailItem}>
            <span className={styles.detailLabel}>Slack:</span>
            {service.slack_workspace_name}
          </span>
        ) : null}
      </div>
    </div>
  )
}

export default ServiceCard
