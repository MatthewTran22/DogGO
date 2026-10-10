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
  ['408 Request Timeout', 'The server or gateway timed out while waiting for the complete request.', 'Retry a current heartbeat using exponential backoff with jitter and a bounded attempt budget. See Retry safely above for an example policy.'],
  ['409 Conflict', 'The operation conflicts with the current account state.', 'For example, you cannot unlink your last sign-in provider. Link another provider first, then retry the operation.'],
  ['429 Too Many Requests', 'You have reached a rate limit.', 'Pause requests. Honor Retry-After if present; otherwise wait at least 60 seconds, then try again with some random delay. Check for duplicate cron jobs or several senders using the same key.'],
]

const serverErrors = [
  ['500 Internal Server Error', 'DogGO could not finish processing the request.', 'Retry a current heartbeat with bounded backoff. If failures continue, record the time, endpoint, status, and response message for the operator. Keep API keys out of logs.'],
  ['502 Bad Gateway', 'The gateway received an invalid response from the backend.', 'Retry a current heartbeat with bounded backoff. A valid backend error response is not itself a 502. Failure to receive a valid response does not prove the heartbeat was not accepted.'],
  ['503 Service Unavailable', 'The service is unavailable; the response message determines the next step.', 'For “monitoring recovery in progress”, wait and retry with bounded backoff. For “Slack integration not configured”, ask the operator to configure Slack; do not retry the unchanged request. Check other 503 messages before deciding to retry.'],
  ['504 Gateway Timeout', 'The gateway timed out waiting for a response from the backend.', 'Retry a current heartbeat with bounded backoff. A timeout does not prove the first attempt failed: the backend may have accepted it before the connection was lost.'],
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
          <a href="#quick-reference">Quick reference</a>
          <a href="#heartbeats">Send a heartbeat</a>
          <a href="#retrying">Retry safely</a>
          <a href="#client-errors">4XX errors</a>
          <a href="#server-errors">5XX errors</a>
          <a href="#coverage">After an outage</a>
        </nav>
        <main className={styles.article}>
          <h1>Heartbeats &amp; error handling</h1>
          <p className={styles.intro}>Know when to fix your request, when to retry, and what happens when DogGO is unavailable.</p>

          <section id="quick-reference">
            <h2>What should I do?</h2>
            <table className={styles.decisionTable}>
              <caption>Choose your next step from the response</caption>
              <thead><tr><th scope="col">Response</th><th scope="col">Next step</th></tr></thead>
              <tbody>
                <tr><th scope="row"><a href="#heartbeats">200</a></th><td>Heartbeat accepted. Continue your normal schedule.</td></tr>
                <tr><th scope="row"><a href="#http-400">400</a>, <a href="#http-401">401</a>, <a href="#http-403">403</a>, <a href="#http-404">404</a>, <a href="#http-405">405</a>, <a href="#http-409">409</a></th><td>Fix the request, credentials, permissions, or account state first.</td></tr>
                <tr><th scope="row"><a href="#http-408">408</a>, <a href="#http-500">500</a>, <a href="#http-502">502</a>, <a href="#http-504">504</a></th><td>Retry a current heartbeat with <a href="#retrying">bounded exponential backoff</a>.</td></tr>
                <tr><th scope="row"><a href="#http-429">429</a></th><td>Honor Retry-After; if absent, wait at least 60 seconds plus jitter.</td></tr>
                <tr><th scope="row"><a href="#http-503">503: recovery</a></th><td>Allow recovery time, then retry within your budget.</td></tr>
                <tr><th scope="row"><a href="#http-503">503: configuration</a></th><td>Ask the operator to fix configuration. Do not retry unchanged.</td></tr>
                <tr><th scope="row"><a href="#retrying">No HTTP response</a></th><td>Retry temporary connection failures within your budget. Fix persistent URL, DNS, or TLS configuration errors.</td></tr>
              </tbody>
            </table>
            <p>Read the response message as well as the status. These retry rules are for current heartbeats; verify the result of dashboard changes before repeating them.</p>
          </section>

          <section id="heartbeats">
            <h2>Send a heartbeat</h2>
            <p>Set <code>DOGGO_API_KEY</code> in your environment to the key shown when you create or rotate a monitor. Use that monitor’s key, not its page ID. Keep it private.</p>
            <CodeBlock value={heartbeat} multiline />
            <p>This is one attempt. Schedule it at your monitor’s configured interval and check its exit status. For a job monitor, send a heartbeat only after the job succeeds.</p>
            <p>A successful heartbeat returns <strong>200 OK</strong> with JSON containing <code>monitor_id</code> and <code>status</code>. A paused monitor stays paused. Errors may be plain text, JSON, or a gateway HTML page: check the HTTP status before parsing the body.</p>
            <p><code>--fail-with-body</code> requires curl 7.76 or later and makes HTTP errors fail the command while preserving the response message. See the <a href="https://curl.se/docs/manpage.html#--fail-with-body" target="_blank" rel="noreferrer">curl reference</a>.</p>
          </section>

          <section id="retrying">
            <h2>Retry safely</h2>
            <aside className={styles.note}>
              <h3>Example: at most 4 attempts in 30 seconds</h3>
              <p>Count the initial request plus up to 3 retries. For transient failures, wait about <strong>1 → 2 → 4 seconds</strong> between attempts, adding a small random delay (jitter). Stop when either limit is reached.</p>
            </aside>
            <ol>
              <li><strong>Bound each request.</strong> Set connection and total timeouts, capped by the time left in your overall deadline. Count requests and waiting time toward that deadline. Connection failures or timeouts may have no HTTP response at all.</li>
              <li><strong>Use exponential backoff only for transient failures.</strong> Retry 408, 500, 502, 504, temporary recovery-related 503, or a temporary connection failure. A configuration-related 503 requires an operator fix, not another unchanged request. Honor <code>Retry-After</code> if supplied; for 429 without it, wait at least 60 seconds.</li>
              <li><strong>Keep the budget shorter than your sending interval.</strong> The 30-second example fits a one-minute schedule; use a smaller budget for shorter intervals. If a required delay does not fit (such as a 60-second rate-limit wait), stop this retry sequence and log the failure. Do not send again before that delay expires, even if another scheduled run starts.</li>
              <li><strong>Use one retry policy.</strong> Check whether your SDK or HTTP client already retries. Configure that policy or disable it before adding an outer retry loop; otherwise nested retries multiply the total attempts.</li>
              <li><strong>Keep the next scheduled run.</strong> Do not wait a whole six-hour cycle before making a few bounded retries, but do not retry an old heartbeat indefinitely either.</li>
            </ol>
            <aside className={styles.note}>
              <h3>A retry is a new observation</h3>
              <p>DogGO timestamps heartbeats when they arrive. There is no historical replay or idempotency-key API. A duplicate accepted ping can extend the deadline. Never drain hours of stashed pings as proof that a job is healthy now; send fresh evidence instead.</p>
            </aside>
            <p>For dashboard changes such as creating a monitor or rotating its key, check the current state after a timeout before submitting again. Retrying those operations blindly can create duplicates or rotate a key twice.</p>
            <p>In the browser, wait and refresh after a temporary 5xx error. Sign in again for 401, fix the reported problem for other 4xx errors, and reduce refreshing when you see 429. If errors persist, share the time, action, status code, and sanitized response with the operator.</p>
          </section>

          <section id="client-errors">
            <h2>4XX errors</h2>
            <p>Repeating an unchanged request usually will not help. Rate limits (429) and request timeouts (408) are exceptions.</p>
            <div className={styles.codes}>
              {clientErrors.map(([title, meaning, action]) => (
                <article className={styles.codeRow} id={`http-${title.slice(0, 3)}`} key={title}>
                  <h3>{title}</h3>
                  <div><p>{meaning}</p><p>{action}</p></div>
                </article>
              ))}
            </div>
            <p>For other 4xx codes, read the response and correct the request before trying again.</p>
          </section>

          <section id="server-errors">
            <h2>5XX errors</h2>
            <p>A server error does not mean your monitored job failed. It means you do not have confirmation that DogGO accepted the request.</p>
            <div className={styles.codes}>
              {serverErrors.map(([title, meaning, action]) => (
                <article className={styles.codeRow} id={`http-${title.slice(0, 3)}`} key={title}>
                  <h3>{title}</h3>
                  <div><p>{meaning}</p><p>{action}</p></div>
                </article>
              ))}
            </div>
            <p>For other 5XX errors, inspect the message before retrying. An unsupported operation (501), for example, needs a request or server change.</p>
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
