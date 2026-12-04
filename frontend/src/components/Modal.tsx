import { useEffect, useId } from 'react'
import type { MouseEvent, ReactNode } from 'react'
import styles from './Modal.module.css'

type ModalSize = 'sm' | 'md' | 'lg' | 'settings'

type ModalProps = {
  open: boolean
  onClose: () => void
  title?: string
  titleTone?: 'default' | 'danger'
  size?: ModalSize
  flush?: boolean
  // For modals that render their own heading instead of `title`: the id of
  // that heading, so the dialog is still announced by name.
  labelledBy?: string
  children: ReactNode
}

function Modal({
  open,
  onClose,
  title,
  titleTone = 'default',
  size = 'md',
  flush = false,
  labelledBy,
  children,
}: ModalProps) {
  const titleId = useId()

  useEffect(() => {
    if (!open) return
    function onKey(event: KeyboardEvent) {
      if (event.key === 'Escape') onClose()
    }
    window.addEventListener('keydown', onKey)
    return () => window.removeEventListener('keydown', onKey)
  }, [open, onClose])

  if (!open) return null

  function onOverlayClick(event: MouseEvent<HTMLDivElement>) {
    if (event.target === event.currentTarget) onClose()
  }

  const modalClass = [styles.modal, styles[size], flush && styles.flush]
    .filter(Boolean)
    .join(' ')
  const titleClass = [styles.title, titleTone === 'danger' && styles.titleDanger]
    .filter(Boolean)
    .join(' ')

  return (
    <div className={styles.overlay} onClick={onOverlayClick}>
      <div
        className={modalClass}
        role="dialog"
        aria-modal="true"
        aria-labelledby={title ? titleId : labelledBy}
      >
        {title ? <div id={titleId} className={titleClass}>{title}</div> : null}
        {children}
      </div>
    </div>
  )
}

export function ModalActions({ children }: { children: ReactNode }) {
  return <div className={styles.actions}>{children}</div>
}

export default Modal
