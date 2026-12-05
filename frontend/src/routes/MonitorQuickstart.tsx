import { Link } from 'react-router-dom'
import HeartbeatSamples from '../components/HeartbeatSamples'
import styles from './Docs.module.css'

// Step-by-step guide to setting up a first monitor. Deadline examples follow
// the backend rule: deadline = last ping + interval + min(interval × grace, 1 hour).
function MonitorQuickstart() {
  return (
    <section id="quickstart" className={styles.topic}>
      <h2 className={styles.topicTitle}>Quickstart: set up a monitor</h2>
      <p className={styles.intro}>
        Watch a cron job or background task in about five minutes: create a monitor, ping it from
        your job, and DogGO alerts you when a ping is late.
      </p>

      <section id="create-monitor">
        <h3 className={styles.subsectionTitle}>1. Create a monitor</h3>
        <ol>
          <li>
            <Link to="/login">Sign in</Link> with Google, GitHub or Discord.
          </li>
          <li>
            On the <Link to="/dashboard">dashboard</Link>, choose <strong>+ Add Service</strong>.
          </li>
          <li>Fill in the form:</li>
        </ol>
        <table className={styles.decisionTable} aria-label="Monitor settings">
          <thead>
            <tr>
              <th scope="col">Field</th>
              <th scope="col">What to enter</th>
            </tr>
          </thead>
          <tbody>
            <tr>
              <th scope="row">Service Name</th>
              <td>A name you’ll recognize in alerts, such as <code>nightly-backup</code>.</td>
            </tr>
            <tr>
              <th scope="row">Heartbeat Interval</th>
              <td>
                How often your job runs, as <code>HH:MM:SS</code>: from <code>00:00:10</code> (10
                seconds) to <code>720:00:00</code> (30 days).
              </td>
            </tr>
            <tr>
              <th scope="row">Grace Period</th>
              <td>
                How many missed runs to tolerate before alerting (1 to 100). The extra time is
                capped at one hour, so long-interval jobs are still flagged promptly.
              </td>
            </tr>
            <tr>
              <th scope="row">Notification Channels</th>
              <td>
                Where alerts go: Email, Discord (a channel you pick) or Slack (a workspace channel).
                Choose one or more.
              </td>
            </tr>
          </tbody>
        </table>
        <aside className={styles.note}>
          <h4>When is a job marked down?</h4>
          <p>
            After one interval plus the grace period with no ping. For example, a job every 5
            minutes with a grace of 3 is marked down <strong>20 minutes</strong> after its last ping.
            An hourly job with a grace of 2 is marked down after <strong>2 hours</strong> (the grace
            part is capped at one hour).
          </p>
        </aside>
        <p>The hosted service is free for up to 5 monitors.</p>
      </section>

      <section id="copy-api-key">
        <h3 className={styles.subsectionTitle}>2. Copy the API key</h3>
        <p>
          After you create the monitor, DogGO shows its API key <strong>once</strong>. Copy it now and
          store it as a secret, for example an environment variable on the server that runs your job.
          If you lose it, rotate it from the monitor’s <strong>⋮</strong> menu (<strong>Rotate API
          key</strong>) and update your job with the new one.
        </p>
      </section>

      <section id="send-first-heartbeat">
        <h3 className={styles.subsectionTitle}>3. Ping DogGO from your job</h3>
        <p>
          Send a heartbeat when your job finishes successfully. For a script, put the request at the
          end, for example <code>./backup.sh &amp;&amp; curl …</code>, so a failed run doesn’t
          report success.
        </p>
        <div className={styles.endpointPanel}>
          <HeartbeatSamples variant="docs" />
        </div>
      </section>

      <section id="confirm-monitor">
        <h3 className={styles.subsectionTitle}>4. Confirm it’s working</h3>
        <p>
          A new monitor shows <strong>Pending</strong> until its first ping, then{' '}
          <strong>Active</strong>; the dashboard refreshes every 10 seconds. To see an alert end to
          end, create a test monitor with a short interval, ping it once, then stop: it turns{' '}
          <strong>Down</strong> and alerts your channels, and the next ping brings it back with a
          recovery alert.
        </p>
      </section>

      <section id="next-steps">
        <h3 className={styles.subsectionTitle}>Next steps</h3>
        <ul>
          <li>
            Report a problem without failing: send a <a href="#optional-fields">status and message</a>{' '}
            with the heartbeat.
          </li>
          <li>
            Share a monitor’s status: open it from the dashboard and turn on public access to get a
            link anyone can view.
          </li>
          <li>
            Handle network errors: retry with <a href="#retrying">bounded backoff</a>.
          </li>
        </ul>
      </section>
    </section>
  )
}

export default MonitorQuickstart
