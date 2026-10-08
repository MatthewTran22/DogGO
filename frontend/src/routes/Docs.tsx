import { Link } from 'react-router-dom'
import Logo from '../components/Logo'
import CodeBlock from '../components/CodeBlock'
import styles from './Docs.module.css'

const clientErrors = [
  ['400 Bad Request', 'The request is malformed.', 'For heartbeats, use Authorization: Bearer <monitor API key> with a valid UUID. For dashboard requests, check the fields and response message. Fix the request before retrying.'],
  ['401 Unauthorized', 'Credentials are missing or the session has expired.', 'For heartbeats, check the Authorization header; the gateway can also return 401 for a malformed header. For the dashboard, sign in again. A browser session cannot replace a heartbeat API key.'],
  ['403 Forbidden', 'The requested operation is not allowed.', 'Check account limits and integration permissions. If a dashboard change fails with a CSRF error, refresh and try again; do not disable CSRF protection.'],
  ['404 Not Found', 'The monitor or route is unavailable to this request.', 'For heartbeats, check the URL and current API key: deleted monitors and rotated keys return 404. A private monitor page also returns 404 to visitors without access. Ask the owner to enable sharing.'],
  ['405 Method Not Allowed', 'The URL does not accept this HTTP method.', 'Send heartbeats with POST /api/heartbeat. Opening that URL in a browser sends GET and is not a heartbeat.'],
  ['409 Conflict', 'The operation conflicts with the current account state.', 'For example, you cannot unlink your last sign-in provider. Link another provider first, then retry the operation.'],
  ['429 Too Many Requests', 'You have reached a rate limit.', 'Pause requests. Honor Retry-After if present; otherwise wait at least 60 seconds, then try again with some random delay. Check for duplicate cron jobs or several senders using the same key.'],
]

const serverErrors = [
  ['500 Internal Server Error', 'DogGO could not finish processing the request.', 'Retry a current heartbeat with bounded backoff. If failures continue, record the time, endpoint, status, and response message for the operator. Keep API keys out of logs.'],
  ['502 Bad Gateway / 504 Gateway Timeout', 'The gateway could not get a successful response from the backend.', 'Retry a current heartbeat with bounded backoff. A timeout does not prove the first attempt failed: the backend may have accepted it before the connection was lost.'],
  ['503 Service Unavailable', 'The service is temporarily unavailable.', 'On the heartbeat endpoint, “monitoring recovery in progress” means DogGO is restoring monitoring coverage. Wait and retry. Other endpoints can use 503 for unavailable integrations; read the response message.'],
]

function Docs() {
  const heartbeat = `curl --fail-with-body --silent --show-error \\
  --connect-timeout 5 --max-time 10 \\
  --request POST '${window.location.origin}/api/heartbeat' \\
  --header "Authorization: Bearer $DOGGO_API_KEY"`

  return (
    <div className={styles.view}>
      <header className={styles.header}>
        <Link to="/" aria-label="DogGO home"><Logo /></Link>
        <Link to="/dashboard">Open dashboard</Link>
      </header>
      <div className={styles.layout}>
        <nav className={styles.contents} aria-label="Documentation sections">
          <p>Documentation</p>
          <a href="#heartbeats">Send a heartbeat</a>
          <a href="#client-errors">4xx responses</a>
          <a href="#server-errors">5xx responses</a>
          <a href="#retrying">Retry safely</a>
          <a href="#coverage">After an outage</a>
        </nav>
        <main className={styles.article}>
          <h1>Heartbeats &amp; error handling</h1>
          <p className={styles.intro}>Know when to fix your request, when to retry, and what happens when DogGO is unavailable.</p>

          <section id="heartbeats">
            <h2>Send a heartbeat</h2>
            <p>Set <code>DOGGO_API_KEY</code> in your environment to the key shown when you create or rotate a monitor. Use that monitor’s key, not its page ID. Keep it private.</p>
            <CodeBlock value={heartbeat} multiline />
            <p>This is one attempt. Schedule it at your monitor’s configured interval and check its exit status. For a job monitor, send a heartbeat only after the job succeeds.</p>
            <p>A successful heartbeat returns <strong>200 OK</strong> with JSON containing <code>monitor_id</code> and <code>status</code>. A paused monitor stays paused. Errors may be plain text, JSON, or a gateway HTML page: check the HTTP status before parsing the body.</p>
            <p><code>--fail-with-body</code> requires curl 7.76 or later and makes HTTP errors fail the command while preserving the response message. See the <a href="https://curl.se/docs/manpage.html#--fail-with-body" target="_blank" rel="noreferrer">curl reference</a>.</p>
          </section>

          <section id="client-errors">
            <h2>4xx: check the request</h2>
            <p>Repeating an unchanged request usually will not help. Rate limits (429) and request timeouts (408) are exceptions.</p>
            <div className={styles.codes}>
              {clientErrors.map(([title, meaning, action]) => (
                <article className={styles.codeRow} key={title}>
                  <h3>{title}</h3>
                  <div><p>{meaning}</p><p>{action}</p></div>
                </article>
              ))}
            </div>
            <p>If a gateway returns <strong>408 Request Timeout</strong>, retry a current heartbeat with backoff. For other 4xx codes, read the response and correct the request before trying again.</p>
          </section>

          <section id="server-errors">
            <h2>5xx: allow time to recover</h2>
            <p>A server error does not mean your monitored job failed. It means you do not have confirmation that DogGO accepted the request.</p>
            <div className={styles.codes}>
              {serverErrors.map(([title, meaning, action]) => (
                <article className={styles.codeRow} key={title}>
                  <h3>{title}</h3>
                  <div><p>{meaning}</p><p>{action}</p></div>
                </article>
              ))}
            </div>
            <p>For other 5xx responses, inspect the message before retrying. An unsupported operation (501), for example, needs a request or server change.</p>
          </section>

          <section id="retrying">
            <h2>Retry safely</h2>
            <ol>
              <li><strong>Bound each request.</strong> Set connection and total timeouts. Connection failures or timeouts may have no HTTP response at all.</li>
              <li><strong>Space retries out.</strong> For 408, 500, 502, 503, 504, or a temporary connection failure, wait about 1, 2, 4, then 8 seconds, with a small random delay. Honor <code>Retry-After</code> if supplied. For 429 without that header, wait at least 60 seconds.</li>
              <li><strong>Stop after a small budget.</strong> Use both an attempt limit and an overall deadline. Keep the deadline shorter than your sending interval to avoid overlapping cron runs. If the required delay does not fit, stop this attempt and log the failure.</li>
              <li><strong>Keep the next scheduled run.</strong> Do not wait a whole six-hour cycle before making a few bounded retries, but do not retry an old heartbeat indefinitely either.</li>
            </ol>
            <aside className={styles.note}>
              <h3>A retry is a new observation</h3>
              <p>DogGO timestamps heartbeats when they arrive. There is no historical replay or idempotency-key API. A duplicate accepted ping can extend the deadline. Never drain hours of stashed pings as proof that a job is healthy now; send fresh evidence instead.</p>
            </aside>
            <p>For dashboard changes such as creating a monitor or rotating its key, check the current state after a timeout before submitting again. Retrying those operations blindly can create duplicates or rotate a key twice.</p>
            <p>In the browser, wait and refresh after a temporary 5xx error. Sign in again for 401, fix the reported problem for other 4xx errors, and reduce refreshing when you see 429. If errors persist, share the time, action, status code, and sanitized response with the operator.</p>
          </section>

          <section id="coverage">
            <h2>After a DogGO outage</h2>
            <p>DogGO cannot reconstruct requests that never arrived. When monitoring resumes, affected overdue monitors show <strong>Unknown</strong> and receive a fresh observation window: their interval plus the normal grace period. A fresh ping restores normal monitoring; no ping by the new deadline leads to Down.</p>
            <p>Your last actual ping timestamp is preserved. The outage banner lasts up to 24 hours after recovery and may clear earlier when fresh pings resolve the gap. Enabled notification channels can receive a coverage-gap notice; this is separate from a confirmed Down alert.</p>
          </section>
        </main>
      </div>
    </div>
  )
}

export default Docs
