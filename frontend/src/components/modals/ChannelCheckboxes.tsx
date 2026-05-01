import type { ChangeEvent } from 'react'
import styles from './ChannelCheckboxes.module.css'

type Channels = {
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
      {value.discord ? (
        <div className={styles.subConfig}>
          DMs you by default (requires Discord sign-in). To send to a channel
          instead, select a server and channel below.
        </div>
      ) : null}
      {value.slack ? (
        <div className={styles.subConfig}>
          Select a Slack channel to send alerts to.
        </div>
      ) : null}
    </>
  )
}

export default ChannelCheckboxes
