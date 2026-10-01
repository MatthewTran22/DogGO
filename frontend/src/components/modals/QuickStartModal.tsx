import { useState } from 'react'
import Modal, { ModalActions } from '../Modal'
import Button from '../Button'
import CodeBlock from '../CodeBlock'
import styles from './QuickStartModal.module.css'
import {
  CURL_CRON_SAMPLE,
  CURL_CRON_TOKENS,
  SAMPLES,
  type Lang,
  type Token,
} from './quickStartSamples'

type Props = {
  open: boolean
  onClose: () => void
}

const TABS: Array<{ key: Lang; label: string }> = [
  { key: 'curl', label: 'cURL' },
  { key: 'python', label: 'Python' },
  { key: 'node', label: 'Node.js' },
  { key: 'go', label: 'Go' },
  { key: 'java', label: 'Java' },
]

function renderTokens(tokens: Token[]) {
  return tokens.map(([text, cls], i) =>
    cls ? (
      <span key={i} className={styles[cls]}>
        {text}
      </span>
    ) : (
      <span key={i}>{text}</span>
    ),
  )
}

function tokensToString(tokens: Token[]) {
  return tokens.map(([text]) => text).join('')
}

function QuickStartModal({ open, onClose }: Props) {
  const [lang, setLang] = useState<Lang>('curl')
  const tokens = SAMPLES[lang]

  function handleClose() {
    setLang('curl')
    onClose()
  }

  return (
    <Modal open={open} onClose={handleClose} title="Quick Start" size="lg">
      <p className={styles.intro}>
        {lang === 'curl' ? (
          <>
            Send a heartbeat from your service using any HTTP client. Replace{' '}
            <code className={styles.inlineCode}>YOUR_API_KEY</code> with the key
            shown after creating a service.
          </>
        ) : (
          <>
            This example sends a heartbeat immediately, then repeats every 60
            seconds. Replace{' '}
            <code className={styles.inlineCode}>YOUR_API_KEY</code> with the key
            shown after creating a service, and adjust the interval as needed.
          </>
        )}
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
        <h3 className={styles.sectionTitle}>
          {lang === 'curl' ? 'Heartbeat request' : 'Automated heartbeat'}
        </h3>
        <CodeBlock
          multiline
          scrollable={lang !== 'curl'}
          value={tokensToString(tokens)}
        >
          {renderTokens(tokens)}
        </CodeBlock>
        {lang === 'curl' ? (
          <div className={styles.cronSection}>
            <h3 className={styles.sectionTitle}>Schedule with cron</h3>
            <p className={styles.scheduleHelp}>
              Run <code className={styles.inlineCode}>crontab -e</code> and
              paste this entry.
            </p>
            <CodeBlock multiline value={CURL_CRON_SAMPLE}>
              {renderTokens(CURL_CRON_TOKENS)}
            </CodeBlock>
          </div>
        ) : null}
      </div>
      <ModalActions>
        <Button variant="primary" onClick={handleClose}>
          Done
        </Button>
      </ModalActions>
    </Modal>
  )
}

export default QuickStartModal
