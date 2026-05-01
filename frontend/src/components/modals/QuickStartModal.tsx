import { useState } from 'react'
import Modal, { ModalActions } from '../Modal'
import Button from '../Button'
import CodeBlock from '../CodeBlock'
import styles from './QuickStartModal.module.css'

type Lang = 'curl' | 'python' | 'node' | 'go' | 'java'

type Props = {
  open: boolean
  onClose: () => void
}

const SAMPLES: Record<Lang, string> = {
  curl: `curl -X POST https://doggo.ink/api/heartbeat \\
  -H "Authorization: Bearer YOUR_API_KEY"`,
  python: `import requests

requests.post(
    "https://doggo.ink/api/heartbeat",
    headers={"Authorization": "Bearer YOUR_API_KEY"},
)`,
  node: `fetch("https://doggo.ink/api/heartbeat", {
  method: "POST",
  headers: { "Authorization": "Bearer YOUR_API_KEY" },
});`,
  go: `req, _ := http.NewRequest("POST",
    "https://doggo.ink/api/heartbeat", nil)
req.Header.Set("Authorization", "Bearer YOUR_API_KEY")
http.DefaultClient.Do(req)`,
  java: `HttpClient client = HttpClient.newHttpClient();
HttpRequest req = HttpRequest.newBuilder()
    .uri(URI.create("https://doggo.ink/api/heartbeat"))
    .header("Authorization", "Bearer YOUR_API_KEY")
    .POST(HttpRequest.BodyPublishers.noBody())
    .build();
client.send(req, HttpResponse.BodyHandlers.ofString());`,
}

const TABS: Array<{ key: Lang; label: string }> = [
  { key: 'curl', label: 'cURL' },
  { key: 'python', label: 'Python' },
  { key: 'node', label: 'Node.js' },
  { key: 'go', label: 'Go' },
  { key: 'java', label: 'Java' },
]

function QuickStartModal({ open, onClose }: Props) {
  const [lang, setLang] = useState<Lang>('curl')

  return (
    <Modal open={open} onClose={onClose} title="Quick Start" size="lg">
      <p className={styles.intro}>
        Send a heartbeat from your service using any HTTP client. Replace{' '}
        <code className={styles.inlineCode}>YOUR_API_KEY</code> with the key
        shown after creating a service.
      </p>
      <div className={styles.tabs}>
        {TABS.map((tab) => (
          <button
            key={tab.key}
            type="button"
            className={`${styles.tab} ${lang === tab.key ? styles.tabActive : ''}`}
            onClick={() => setLang(tab.key)}
          >
            {tab.label}
          </button>
        ))}
      </div>
      <div className={styles.panel}>
        <CodeBlock multiline value={SAMPLES[lang]}>
          {SAMPLES[lang]}
        </CodeBlock>
        {lang === 'curl' ? (
          <p className={styles.hint}>
            Tip: automate with cron —{' '}
            <code className={styles.inlineCode}>
              */1 * * * * curl -sX POST https://doggo.ink/api/heartbeat -H
              &quot;Authorization: Bearer YOUR_API_KEY&quot;
            </code>
          </p>
        ) : null}
      </div>
      <ModalActions>
        <Button variant="primary" onClick={onClose}>
          Done
        </Button>
      </ModalActions>
    </Modal>
  )
}

export default QuickStartModal
