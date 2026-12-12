import { useId, useState } from 'react'
import Button from './Button'
import StatusBadge from './StatusBadge'
import { DropdownMenu, MenuItem } from './DropdownMenu'
import DeadlineBar from './DeadlineBar'
import { statusLine } from './deadline'
import { useNow } from '../hooks/useNow'
import type { Monitor } from '../types'
import styles from './ServiceCard.module.css'

type Props = {
  service: Monitor
  onOpen?: (service: Monitor) => void
  onEdit: (service: Monitor) => void
  onRotate: (service: Monitor) => void
  onDelete: (service: Monitor) => void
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
  // Ticks every second so "checked in … ago" and the deadline bar stay live
  // between the dashboard's 10-second refreshes.
  const now = useNow(1000)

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
        <span className={styles.name}>{service.name}</span>
        <span className={styles.badge}>
          <StatusBadge status={service.status} />
        </span>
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
      <p className={styles.line}>{statusLine(service, now)}</p>
      <DeadlineBar service={service} now={now} />
    </div>
  )
}

export default ServiceCard
