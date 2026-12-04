import styles from './WorkflowDiagram.module.css'

// How a heartbeat moves through DogGO: the job pings, DogGO compares the ping
// with the job's schedule, and the outcome decides what the owner hears.
// Built from real list markup so it reads in order without the visuals.
function WorkflowDiagram() {
  return (
    <ol className={styles.flow}>
      <li className={styles.node}>
        <span className={styles.where}>Your server</span>
        <p className={styles.nodeTitle}>Cron job or worker</p>
        <p className={styles.nodeText}>Sends one request when it finishes a run.</p>
        <code className={styles.code}>POST /api/heartbeat</code>
      </li>

      <li className={`${styles.node} ${styles.doggo}`}>
        <span className={styles.where}>DogGO</span>
        <p className={styles.nodeTitle}>Checks the schedule</p>
        <p className={styles.nodeText}>Expects the next ping within the job’s interval plus its grace period.</p>
        <p className={styles.side}>Optional: a public status page shows the job’s history.</p>
      </li>

      <li className={styles.outcomes}>
        <span className={styles.where}>You</span>
        <ul className={styles.outcomeList}>
          <li className={`${styles.outcome} ${styles.ok}`}>
            <span className={styles.state}>On time</span>
            <span>Stays Active. Nothing to do.</span>
          </li>
          <li className={`${styles.outcome} ${styles.late}`}>
            <span className={styles.state}>Late</span>
            <span>Marked Down. You get an alert by email, Discord or Slack.</span>
          </li>
          <li className={`${styles.outcome} ${styles.back}`}>
            <span className={styles.state}>Pings again</span>
            <span>Back to Active, with a recovery alert.</span>
          </li>
        </ul>
      </li>
    </ol>
  )
}

export default WorkflowDiagram
