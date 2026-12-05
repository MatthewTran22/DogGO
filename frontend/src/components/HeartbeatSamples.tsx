import { useState } from 'react'
import CodeBlock from './CodeBlock'
import styles from './HeartbeatSamples.module.css'
import {
  CURL_CRON_SAMPLE,
  CURL_CRON_TOKENS,
  SAMPLES,
  type Lang,
  type Token,
} from './modals/quickStartSamples'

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

// Heartbeat code samples with a language picker: a one-off cURL request plus a
// cron schedule, or a looping script in Python, Node.js, Go or Java. Shared by
// the dashboard's Quick Start modal and the docs quickstart, so the samples
// live in one place. The docs variant uses h4 headings with distinct titles so
// they nest under the page's own sections without duplicating their names.
type Props = { variant?: 'modal' | 'docs' }

function HeartbeatSamples({ variant = 'modal' }: Props) {
  const [lang, setLang] = useState<Lang>('curl')
  const tokens = SAMPLES[lang]
  const Heading = variant === 'docs' ? 'h4' : 'h3'
  const requestTitle = variant === 'docs' ? 'cURL request' : 'Heartbeat request'
  const loopTitle = variant === 'docs' ? 'Heartbeat loop' : 'Automated heartbeat'

  return (
    <>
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
            aria-pressed={lang === tab.key}
            className={`${styles.tab} ${lang === tab.key ? styles.tabActive : ''}`}
            onClick={() => setLang(tab.key)}
          >
            {tab.label}
          </button>
        ))}
      </div>
      <div className={styles.panel}>
        <Heading className={styles.sectionTitle}>
          {lang === 'curl' ? requestTitle : loopTitle}
        </Heading>
        <CodeBlock
          multiline
          scrollable={lang !== 'curl'}
          value={tokensToString(tokens)}
        >
          {renderTokens(tokens)}
        </CodeBlock>
        {lang === 'curl' ? (
          <div className={styles.cronSection}>
            <Heading className={styles.sectionTitle}>Schedule with cron</Heading>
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
    </>
  )
}

export default HeartbeatSamples
