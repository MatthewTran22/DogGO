import { CHANNELS, CHANNEL_LABELS, type Channels } from './channels'
import styles from './ChannelCheckboxes.module.css'

type Props = {
  value: Channels
  onChange: (next: Channels) => void
  idPrefix: string
}

function ChannelCheckboxes({ value, onChange, idPrefix }: Props) {
  return (
    <>
      <div className={styles.label}>Notification Channels</div>
      <div className={styles.group}>
        {CHANNELS.map((channel) => (
          <label key={channel} className={styles.option}>
            <input
              id={`${idPrefix}-ch-${channel}`}
              type="checkbox"
              checked={value[channel]}
              onChange={(e) => onChange({ ...value, [channel]: e.target.checked })}
            />
            {CHANNEL_LABELS[channel]}
          </label>
        ))}
      </div>
    </>
  )
}

export default ChannelCheckboxes
