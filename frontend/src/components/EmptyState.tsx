import type { ReactNode } from 'react'
import styles from './EmptyState.module.css'

function EmptyState({ children }: { children: ReactNode }) {
  return <div className={styles.empty}>{children}</div>
}

export default EmptyState
