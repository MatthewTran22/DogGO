import styles from './Mockups.module.css'

// Static illustrations of the product with sample data. Each is one image to
// assistive tech (role="img" with a summary), never presented as live data.

type Status = 'active' | 'down' | 'unknown' | 'pending'

const SERVICES: { name: string; status: Status; detail: string }[] = [
  { name: 'db-backup', status: 'active', detail: 'Checked in 4 min ago, every hour' },
  { name: 'invoice-sync', status: 'down', detail: 'No ping for 2 h, expected every 15 min' },
  { name: 'certbot-renew', status: 'active', detail: 'Checked in 6 h ago, every day' },
  { name: 'zfs-scrub', status: 'pending', detail: 'Waiting for its first ping' },
]

const STATUS_LABEL: Record<Status, string> = { active: 'Active', down: 'Down', unknown: 'Unknown', pending: 'Pending' }

export function DashboardMockup() {
  return (
    <div className={styles.window} role="img" aria-label="Example dashboard: four monitored jobs, one of them down">
      <div className={styles.windowBar} aria-hidden="true">
        <span /><span /><span />
      </div>
      <ul className={styles.services} aria-hidden="true">
        {SERVICES.map(service => (
          <li key={service.name} className={styles.service}>
            <span className={styles.serviceName}>{service.name}</span>
            <span className={`${styles.badge} ${styles[service.status]}`}>{STATUS_LABEL[service.status]}</span>
            <span className={styles.serviceDetail}>{service.detail}</span>
          </li>
        ))}
      </ul>
    </div>
  )
}

export function AlertMockup() {
  return (
    <div className={styles.chat} role="img" aria-label="Example Discord alert: invoice-sync is down, with a recovery message an hour later">
      <div className={styles.message} aria-hidden="true">
        <img className={styles.avatar} src="/doggo-mascot-128.webp" alt="" width={36} height={36} loading="lazy" />
        <div>
          <p className={styles.author}>DogGO <span className={styles.timestamp}>Today at 02:17</span></p>
          <div className={`${styles.embed} ${styles.embedDown}`}>
            <p className={styles.embedTitle}>invoice-sync is down</p>
            <p>No ping since 00:15. It checks in every 15 minutes.</p>
          </div>
        </div>
      </div>
      <div className={styles.message} aria-hidden="true">
        <img className={styles.avatar} src="/doggo-mascot-128.webp" alt="" width={36} height={36} loading="lazy" />
        <div>
          <p className={styles.author}>DogGO <span className={styles.timestamp}>Today at 03:02</span></p>
          <div className={`${styles.embed} ${styles.embedUp}`}>
            <p className={styles.embedTitle}>invoice-sync recovered</p>
            <p>Pinged again at 03:01.</p>
          </div>
        </div>
      </div>
    </div>
  )
}

const EVENTS: { time: string; kind: 'ok' | 'note' | 'gap'; text: string }[] = [
  { time: 'Mar 4, 04:00', kind: 'ok', text: 'Monitoring resumed: pinged again' },
  { time: 'Mar 4, 02:10', kind: 'gap', text: 'Monitoring gap: DogGO was unavailable 02:10 to 02:24. Not counted as downtime.' },
  { time: 'Mar 3, 23:00', kind: 'note', text: 'Reported "degraded": backup finished, 2 files skipped' },
  { time: 'Mar 1, 09:12', kind: 'ok', text: 'First ping received' },
]

export function EventLogMockup() {
  return (
    <div className={styles.window} role="img" aria-label="Example monitor page event log, as its owner sees it: a recovery, a monitoring gap and a warning the job reported">
      <div className={styles.windowBar} aria-hidden="true">
        <span /><span /><span />
        <span className={styles.url}>doggo.ink/monitor/…</span>
      </div>
      <ol className={styles.events} aria-hidden="true">
        {EVENTS.map(event => (
          <li key={event.time} className={styles.event}>
            <span className={`${styles.eventDot} ${styles[event.kind]}`} />
            <span className={styles.eventTime}>{event.time}</span>
            <span className={styles.eventText}>{event.text}</span>
          </li>
        ))}
      </ol>
    </div>
  )
}
