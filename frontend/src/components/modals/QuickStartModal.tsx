import { useState } from 'react'
import Modal, { ModalActions } from '../Modal'
import Button from '../Button'
import CodeBlock from '../CodeBlock'
import styles from './QuickStartModal.module.css'
import { SAMPLES, type Lang, type Token } from './quickStartSamples'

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
        <CodeBlock multiline value={tokensToString(tokens)}>
          {renderTokens(tokens)}
        </CodeBlock>
        {lang === 'curl' ? (
          <p className={styles.hint}>
            Tip: automate with cron —{' '}
            <code className={styles.hintCode}>
              {
                '*/1 * * * * curl -sX POST https://doggo.ink/api/heartbeat -H "Authorization: Bearer YOUR_API_KEY"'
              }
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
