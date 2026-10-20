import CodeBlock from '../components/CodeBlock'
import styles from './Docs.module.css'

const PING_CMD = `curl -X POST https://doggo.ink/api/heartbeat \\
  -H "Authorization: Bearer <api_key>"`

const FIELDS_CMD = `curl -X POST https://doggo.ink/api/heartbeat \\
  -H "Authorization: Bearer <api_key>" \\
  -H "Content-Type: application/json" \\
  -d '{"status": "degraded", "message": "DB pool exhausted"}'`

const RESPONSE = `{
  "status": "active",
  "monitor_id": "<monitor_id>"
}`

function HeartbeatDocs() {
  return (
    <section id="heartbeat-request" className={styles.topic}>
      <h2 className={styles.topicTitle}>Heartbeat request</h2>
      <p className={styles.intro}>Ping DogGO from your server on a schedule. If a ping doesn&apos;t arrive in time, DogGO alerts you.</p>

      <section id="send-heartbeat">
        <h3 id="send-heartbeat-heading" className={styles.subsectionTitle}>Send a heartbeat</h3>
        <p className={styles.endpoint}>
          <span className={styles.method}>POST</span> /api/heartbeat
        </p>
        <p>Send the monitor&apos;s API key as a Bearer token. No body is needed.</p>
        <table className={`${styles.decisionTable} ${styles.paramTable}`} aria-labelledby="send-heartbeat-heading">
          <thead><tr><th scope="col">Name</th><th scope="col">Required</th><th scope="col">Description</th></tr></thead>
          <tbody>
            <tr><th scope="row"><code>Authorization</code></th><td>Required</td><td>Header. <code>Bearer &lt;api_key&gt;</code>, the UUID key of the monitor.</td></tr>
          </tbody>
        </table>
        <div className={styles.endpointPanel}>
          <div className={styles.tabs} role="tablist" aria-label="Request language">
            <span role="tab" aria-selected="true" className={styles.tab}>curl ping</span>
          </div>
          <p className={styles.exampleLabel}>Standard ping</p>
          <CodeBlock multiline value={PING_CMD}>{PING_CMD}</CodeBlock>
          <p className={styles.exampleLabel}>Response · 200 OK</p>
          <CodeBlock multiline value={RESPONSE}>{RESPONSE}</CodeBlock>
        </div>
      </section>

      <section id="optional-fields">
        <h3 id="optional-fields-heading" className={styles.subsectionTitle}>Optional fields</h3>
        <p>A server can ping successfully and still be unhealthy inside, for example an exhausted database pool. Add an optional JSON body to report it. DogGO logs the report on the monitor&apos;s event log and alerts the monitor&apos;s channels, while the monitor stays <strong>Active</strong>.</p>
        <table className={`${styles.decisionTable} ${styles.paramTable}`} aria-labelledby="optional-fields-heading">
          <thead><tr><th scope="col">Name</th><th scope="col">Required</th><th scope="col">Description</th></tr></thead>
          <tbody>
            <tr><th scope="row"><code>status</code></th><td>Optional</td><td>Free text in your own words, such as <code>degraded</code>. It labels the event in the log. Max 2000 bytes; longer values are cut, not rejected.</td></tr>
            <tr><th scope="row"><code>message</code></th><td>Optional</td><td>Free text describing the problem. Max 2000 bytes; longer values are cut, not rejected.</td></tr>
          </tbody>
        </table>
        <p>Send either field or both. Empty values count as not sent. Reports never ping <code>@here</code> or <code>@everyone</code>, and only the monitor&apos;s owner sees them.</p>
        <div className={styles.endpointPanel}>
          <div className={styles.tabs} role="tablist" aria-label="Request language">
            <span role="tab" aria-selected="true" className={styles.tab}>curl ping</span>
          </div>
          <p className={styles.exampleLabel}>Ping with status and message</p>
          <CodeBlock multiline value={FIELDS_CMD}>{FIELDS_CMD}</CodeBlock>
          <p className={styles.exampleLabel}>Response · 200 OK</p>
          <CodeBlock multiline value={RESPONSE}>{RESPONSE}</CodeBlock>
        </div>
      </section>
    </section>
  )
}

export default HeartbeatDocs
