import Button from './Button'
import styles from './SectionHeader.module.css'

type SortValue = 'created' | 'name' | 'status'

type Props = {
  title: string
  usage?: { used: number; limit: number }
  search: string
  onSearchChange: (value: string) => void
  sort: SortValue
  onSortChange: (value: SortValue) => void
  onQuickStart: () => void
  onAdd: () => void
}

function SectionHeader({
  title,
  usage,
  search,
  onSearchChange,
  sort,
  onSortChange,
  onQuickStart,
  onAdd,
}: Props) {
  const unlimited = usage ? !Number.isFinite(usage.limit) : false
  const usageTone = usage
    ? unlimited
      ? ''
      : usage.used >= usage.limit
        ? styles.full
        : usage.used / usage.limit >= 0.8
          ? styles.warn
          : ''
    : ''

  return (
    <div className={styles.row}>
      <div className={styles.titleGroup}>
        <h2 className={styles.title}>{title}</h2>
        {usage ? (
          <span className={`${styles.usage} ${usageTone}`}>
            {unlimited
              ? `${usage.used} ${usage.used === 1 ? 'monitor' : 'monitors'}`
              : `${usage.used} / ${usage.limit} monitors`}
          </span>
        ) : null}
      </div>
      <div className={styles.actions}>
        <input
          type="text"
          className={styles.search}
          aria-label="Search services"
          placeholder="Search services..."
          value={search}
          onChange={(e) => onSearchChange(e.target.value)}
        />
        <select
          className={styles.sort}
          aria-label="Sort services"
          value={sort}
          onChange={(e) => onSortChange(e.target.value as SortValue)}
        >
          <option value="created">Newest first</option>
          <option value="name">Name (A-Z)</option>
          <option value="status">Status</option>
        </select>
        <Button variant="secondary" onClick={onQuickStart}>
          Quick Start
        </Button>
        <Button variant="secondary" onClick={onAdd}>
          + Add Service
        </Button>
      </div>
    </div>
  )
}

export default SectionHeader
