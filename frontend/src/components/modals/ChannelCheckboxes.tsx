import type { ChangeEvent } from 'react'
import styles from './ChannelCheckboxes.module.css'

export type Channels = {
  email: boolean
  discord: boolean
  slack: boolean
}

type Props = {
  value: Channels
  onChange: (next: Channels) => void
  idPrefix: string
}

function ChannelCheckboxes({ value, onChange, idPrefix }: Props) {
  function toggle(key: keyof Channels) {
    return (e: ChangeEvent<HTMLInputElement>) =>
      onChange({ ...value, [key]: e.target.checked })
  }

  return (
    <>
      <div className={styles.label}>Notification Channels</div>
      <div className={styles.group}>
        <label className={styles.option}>
          <input
            id={`${idPrefix}-ch-email`}
            type="checkbox"
            checked={value.email}
            onChange={toggle('email')}
          />
          Email
        </label>
        <label className={styles.option}>
          <input
            id={`${idPrefix}-ch-discord`}
            type="checkbox"
            checked={value.discord}
            onChange={toggle('discord')}
          />
          Discord
        </label>
        <label className={styles.option}>
          <input
            id={`${idPrefix}-ch-slack`}
            type="checkbox"
            checked={value.slack}
            onChange={toggle('slack')}
          />
          Slack
        </label>
      </div>
    </>
  )
}

export default ChannelCheckboxes
