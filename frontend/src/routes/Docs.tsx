import { Link } from 'react-router-dom'
import Logo from '../components/Logo'
import styles from './Docs.module.css'

function Docs() {
  return (
    <div className={styles.view}>
      <header className={styles.header}>
        <Link to="/" aria-label="DogGO home"><Logo /></Link>
        <Link to="/dashboard">Open dashboard</Link>
      </header>
      <div className={styles.layout}>
        <nav className={styles.contents} aria-label="Documentation sections">
          <p>Documentation</p>
          <ul className={styles.topics}>
            <li>
              <Link to="/docs/error-codes" aria-current="page">Error Handling</Link>
              <ul className={styles.sections}>
                <li><a href="#client-errors">Client-Side Errors</a></li>
                <li><a href="#server-errors">Service-Side Errors</a></li>
              </ul>
            </li>
          </ul>
        </nav>
        <main className={styles.article}>
          <h1>Error handling</h1>
          <p className={styles.intro}>Know when to fix your request, when to retry, and what happens when DogGO is unavailable.</p>

          <section id="client-errors">
            <h2 id="client-errors-heading">Client-Side Errors</h2>
            <p>Most 4XX errors come from request or client configuration issues, such as an incorrect URL, missing credentials, or insufficient permissions. Fix the cause before retrying; timeouts (408) and rate limits (429) are exceptions.</p>
            <table className={styles.decisionTable} aria-labelledby="client-errors-heading">
              <thead><tr><th scope="col">Response</th><th scope="col">Next step</th></tr></thead>
              <tbody>
                <tr><th scope="row">400 Bad Request</th><td>Fix the request format. For heartbeats, check the Bearer header and UUID API key.</td></tr>
                <tr><th scope="row">401 Unauthorized</th><td>Check heartbeat credentials, or sign in again for dashboard requests.</td></tr>
                <tr><th scope="row">403 Forbidden</th><td>Check permissions and account limits. For a dashboard CSRF error, refresh before trying again.</td></tr>
                <tr><th scope="row">404 Not Found</th><td>Check the URL and current API key. Deleted monitors, rotated keys, and private pages without access can return 404.</td></tr>
                <tr><th scope="row">405 Method Not Allowed</th><td>Use the correct HTTP method. Heartbeats require POST.</td></tr>
                <tr><th scope="row">408 Request Timeout</th><td>The request timed out. Retry a current heartbeat with <a href="#retrying">bounded exponential backoff</a>.</td></tr>
                <tr><th scope="row">409 Conflict</th><td>Resolve the account-state conflict first; for example, link another sign-in provider before removing your last one.</td></tr>
                <tr><th scope="row">429 Too Many Requests</th><td>Honor Retry-After; if absent, wait at least 60 seconds plus jitter.</td></tr>
              </tbody>
            </table>
          </section>

          <section id="server-errors">
            <h2 id="server-errors-heading">Service-Side Errors</h2>
            <p>If DogGO goes offline, pings may fail or time out. After recovery, affected overdue monitors show <strong>Unknown</strong> for a fresh interval + grace period. A new ping restores monitoring; no ping by the deadline means <strong>Down</strong>. Use bounded retries to send a fresh ping when DogGO returns.</p>
            <div id="retrying">
              <aside className={styles.note}>
                <h3>Up to 4 attempts in 30 seconds</h3>
                <p>1 initial request + 3 retries. Wait <strong>1 → 2 → 4 seconds</strong>, adding a small random delay. Stop at either limit.</p>
              </aside>
              <ol>
                <li>Retry only temporary failures. Set request timeouts within the deadline, and keep the total budget shorter than your ping interval.</li>
                <li>Honor <code>Retry-After</code>; for 429 without it, wait at least 60 seconds. If that exceeds your budget, stop and defer the next send until the wait expires.</li>
                <li>Use one retry policy. Do not add a retry loop on top of your SDK’s retries.</li>
              </ol>
              <p>A timeout may hide a successful request. Duplicate pings extend deadlines, so retry only fresh heartbeats. Check dashboard changes before repeating them.</p>
            </div>
            <table className={styles.decisionTable} aria-labelledby="server-errors-heading">
              <thead><tr><th scope="col">Response</th><th scope="col">Next step</th></tr></thead>
              <tbody>
                <tr><th scope="row">500 Internal Server Error</th><td>Processing failed. Retry a current heartbeat with <a href="#retrying">bounded exponential backoff</a>.</td></tr>
                <tr><th scope="row">502 Bad Gateway</th><td>The gateway received an invalid backend response. Retry with bounded backoff.</td></tr>
                <tr><th scope="row">503: recovery</th><td>For “monitoring recovery in progress”, allow recovery time, then retry within your budget.</td></tr>
                <tr><th scope="row">503: configuration</th><td>For “Slack integration not configured”, ask the operator to fix configuration. Do not retry unchanged.</td></tr>
                <tr><th scope="row">504 Gateway Timeout</th><td>The gateway timed out waiting for the backend. Retry with bounded backoff; the original request may have been accepted.</td></tr>
              </tbody>
            </table>
            <p>Errors may be plain text, JSON, or gateway HTML. Check the HTTP status before parsing the body, and read the response message. These retry rules are for current heartbeats; verify the result of dashboard changes before repeating them.</p>
          </section>
        </main>
      </div>
    </div>
  )
}

export default Docs
