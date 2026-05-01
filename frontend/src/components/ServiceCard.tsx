import { useState } from 'react'
import Button from './Button'
import { StatusDot } from './StatusBadge'
import StatusBadge from './StatusBadge'
import { DropdownMenu, MenuItem } from './DropdownMenu'
import type { Monitor } from '../types'
import styles from './ServiceCard.module.css'

type Props = {
  service: Monitor
  onEdit: (service: Monitor) => void
  onRotate: (service: Monitor) => void
  onDelete: (service: Monitor) => void
}

function formatInterval(seconds: number) {
  const h = Math.floor(seconds / 3600)
  const m = Math.floor((seconds % 3600) / 60)
  const s = seconds % 60
  return [h, m, s].map((n) => String(n).padStart(2, '0')).join(':')
}

function formatRelative(iso: string | null) {
  if (!iso) return 'never'
  const delta = (Date.now() - new Date(iso).getTime()) / 1000
  if (delta < 60) return `${Math.floor(delta)}s ago`
  if (delta < 3600) return `${Math.floor(delta / 60)}m ago`
  if (delta < 86400) return `${Math.floor(delta / 3600)}h ago`
  return `${Math.floor(delta / 86400)}d ago`
}

function ServiceCard({ service, onEdit, onRotate, onDelete }: Props) {
  const [menuOpen, setMenuOpen] = useState(false)

  const channels = [
    service.notify_email && 'Email',
    service.notify_discord && 'Discord',
    service.notify_slack && 'Slack',
  ].filter(Boolean) as string[]

  return (
    <div className={styles.card}>
      <div className={styles.row}>
        <StatusDot status={service.status} />
        <span className={styles.name}>{service.name}</span>
        <StatusBadge status={service.status} />
        <div className={styles.meta}>
          <span>Last ping: {formatRelative(service.last_ping_at)}</span>
          <span>Every {formatInterval(service.interval_sec)}</span>
          <div className={styles.kebabWrap}>
            <Button variant="kebab" onClick={() => setMenuOpen((v) => !v)}>
              ⋮
            </Button>
            <DropdownMenu open={menuOpen} onClose={() => setMenuOpen(false)}>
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
      </div>
      <div className={styles.details}>
        <span className={styles.detailItem}>
          <span className={styles.detailLabel}>Grace:</span>
          {service.grace_period} missed
        </span>
        <span className={styles.detailItem}>
          <span className={styles.detailLabel}>Channels:</span>
          {channels.length ? channels.join(', ') : 'none'}
        </span>
        <span className={styles.detailItem}>
          <span className={styles.detailLabel}>ID:</span>
          <code className={styles.idCode}>{service.id}</code>
        </span>
      </div>
    </div>
  )
}

export default ServiceCard
