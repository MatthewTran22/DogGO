import styles from './Skeleton.module.css'

type Props = {
  // Read out by screen readers in place of the shapes, e.g. "Loading services…".
  label: string
  // 'card' matches a ServiceCard; 'row' matches an event-log row;
  // 'page' matches the monitor page heading and summary.
  variant: 'card' | 'row' | 'page'
  count?: number
}

// Gray placeholders shaped like the content that is loading, so the layout
// doesn't jump when data arrives. The shapes are hidden from assistive tech,
// which reads the label instead. No role="status": that role is reserved for
// real notices (e.g. the coverage-gap notice) on the same page.
function Skeleton({ label, variant, count = 3 }: Props) {
  return (
    <div className={styles[variant]} aria-busy="true">
      <span className={styles.label}>{label}</span>
      {Array.from({ length: count }, (_, i) => (
        <div key={i} className={styles.item} aria-hidden="true">
          <span className={`${styles.bar} ${styles.title}`} />
          <span className={`${styles.bar} ${styles.text}`} />
        </div>
      ))}
    </div>
  )
}

export default Skeleton
