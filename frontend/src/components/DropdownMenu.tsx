import { useEffect, useRef } from 'react'
import type { ReactNode } from 'react'
import styles from './DropdownMenu.module.css'

// A disclosure-style popover list: the toggle button carries aria-expanded and
// aria-controls={id}. Not role="menu", which would also require arrow-key
// navigation and focus management.
type Props = {
  id?: string
  open: boolean
  onClose: () => void
  children: ReactNode
}

export function DropdownMenu({ id, open, onClose, children }: Props) {
  const ref = useRef<HTMLDivElement | null>(null)

  useEffect(() => {
    if (!open) return
    function onClick(event: MouseEvent) {
      if (ref.current && !ref.current.contains(event.target as Node)) onClose()
    }
    document.addEventListener('mousedown', onClick)
    return () => document.removeEventListener('mousedown', onClick)
  }, [open, onClose])

  if (!open) return null
  return (
    <div ref={ref} id={id} className={styles.menu}>
      {children}
    </div>
  )
}

type MenuItemProps = {
  onClick?: () => void
  danger?: boolean
  children: ReactNode
}

export function MenuItem({ onClick, danger = false, children }: MenuItemProps) {
  const classes = [styles.item, danger && styles.danger].filter(Boolean).join(' ')
  return (
    <button className={classes} onClick={onClick} type="button">
      {children}
    </button>
  )
}
