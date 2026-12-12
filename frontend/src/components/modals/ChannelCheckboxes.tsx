import type { ChangeEvent } from 'react'
import { CHANNEL_LABELS, type Channel, type Channels } from './channels'
import styles from './ChannelCheckboxes.module.css'

type Props = {
  value: Channels
  onChange: (next: Channels) => void
  idPrefix: string
  available: readonly Channel[]
}

function ChannelCheckboxes({ value, onChange, idPrefix, available }: Props) {
  function toggle(key: Channel) {
    return (e: ChangeEvent<HTMLInputElement>) =>
      onChange({ ...value, [key]: e.target.checked })
  }

  return (
    <>
      <div className={styles.label}>Notification Channels</div>
      <div className={styles.group}>
        {available.map((c) => (
          <label key={c} className={styles.option}>
            <input
              id={`${idPrefix}-ch-${c}`}
              type="checkbox"
              checked={value[c]}
              onChange={toggle(c)}
            />
            {CHANNEL_LABELS[c]}
          </label>
        ))}
      </div>
    </>
  )
}

export default ChannelCheckboxes
