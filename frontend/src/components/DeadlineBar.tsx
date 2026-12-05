import { deadlineFor, deadlineText, type Schedule } from './deadline'
import styles from './DeadlineBar.module.css'

// The last ping against its deadline: the bar fills as the interval runs out,
// crosses a tick into the grace period, and turns orange once it's overdue.
// The text beside it says the same thing in words.
function DeadlineBar({ service, now }: { service: Schedule; now: number }) {
  const d = deadlineFor(service, now)
  if (!d) return null

  return (
    <div className={`${styles.wrap} ${styles[d.state]}`}>
      <div className={styles.track} aria-hidden="true">
        <div className={styles.fill} style={{ width: `${d.fraction * 100}%` }} />
        <div className={styles.tick} style={{ left: `${d.dueAt * 100}%` }} />
      </div>
      <span className={styles.text}>{deadlineText(d)}</span>
    </div>
  )
}

export default DeadlineBar
