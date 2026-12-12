import { useEffect } from 'react'
import { useLocation } from 'react-router-dom'
import HeartbeatDocs from './HeartbeatDocs'
import MonitorQuickstart from './MonitorQuickstart'
import DocsLayout from './DocsLayout'
import styles from './Docs.module.css'

function Docs() {
  const { hash } = useLocation()
  useEffect(() => {
    if (hash) document.getElementById(hash.slice(1))?.scrollIntoView()
  }, [hash])
  return (
    <DocsLayout>
      <h1>Documentation</h1>
      <MonitorQuickstart />
      <HeartbeatDocs />
      <section id="error-codes" className={styles.topic}>
        <h2 className={styles.topicTitle}>Error handling</h2>
        <p className={styles.intro}>Know when to fix your request, when to retry, and what happens when DogGO is unavailable.</p>

        <section id="client-errors">
          <h3 id="client-errors-heading" className={styles.subsectionTitle}>Client-Side Errors</h3>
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
          <h3 id="server-errors-heading" className={styles.subsectionTitle}>Service-Side Errors</h3>
          <p>If DogGO goes offline, pings may fail or time out. After recovery, affected overdue monitors show <strong>Unknown</strong>. Each monitor has <strong>24 minutes from becoming Unknown</strong> to send a fresh ping; otherwise it becomes <strong>Down</strong>. Monitors whose original heartbeat deadline has not passed stay active until that deadline, then enter Unknown. A fresh ping restores normal monitoring.</p>
          <div id="retrying">
            <aside className={styles.note}>
              <h4>Up to 4 attempts in 30 seconds</h4>
              <p>1 initial request + 3 retries. Wait <strong>1 → 2 → 4 seconds</strong>, adding a small random delay. Stop at either limit.</p>
            </aside>
            <ol>
              <li>Retry only temporary failures. Set request timeouts within the deadline, and keep the total budget shorter than your ping interval.</li>
              <li>If temporary failures continue after the exponential backoff budget is exhausted, send one fresh heartbeat request every <strong>10 minutes</strong> until a request succeeds. Then resume your normal heartbeat schedule. Honor any longer <code>Retry-After</code> delay.</li>
              <li>Use one retry policy. Do not add a retry loop on top of your SDK’s retries.</li>
            </ol>
            <p>A timeout may hide a successful request. Duplicate pings extend deadlines, so retry only fresh heartbeats. Check dashboard changes before repeating them.</p>
          </div>
          <table className={styles.decisionTable} aria-labelledby="server-errors-heading">
            <thead><tr><th scope="col">Response</th><th scope="col">Next step</th></tr></thead>
            <tbody>
              <tr><th scope="row">500 Internal Server Error</th><td>Processing failed. Retry a current heartbeat with <a href="#retrying">bounded exponential backoff</a>.</td></tr>
              <tr><th scope="row">502 Bad Gateway</th><td>The gateway received an invalid backend response. Retry with bounded backoff.</td></tr>
              <tr><th scope="row">503 Service Unavailable</th><td>The service is temporarily unavailable, for example while its database restarts. Wait at least the <code>Retry-After</code> seconds if it’s longer than your backoff, retry with bounded backoff, then send one fresh heartbeat every 10 minutes until a request succeeds.</td></tr>
              <tr><th scope="row">503: configuration</th><td>An integration is turned on but its credentials aren’t set (“… integration not configured”). Ask the operator to fix the configuration. Do not retry unchanged.</td></tr>
              <tr><th scope="row">504 Gateway Timeout</th><td>The gateway timed out waiting for the backend. Retry with bounded backoff; the original request may have been accepted.</td></tr>
            </tbody>
          </table>
          <p>Errors may be plain text, JSON, or gateway HTML. Check the HTTP status before parsing the body, and read the response message. These retry rules are for current heartbeats; verify the result of dashboard changes before repeating them.</p>
        </section>
      </section>
    </DocsLayout>
  )
}

export default Docs
