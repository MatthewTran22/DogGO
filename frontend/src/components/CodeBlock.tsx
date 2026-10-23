import { useState } from 'react'
import type { ReactNode } from 'react'
import Button from './Button'
import { writeClipboard } from './clipboard'
import styles from './CodeBlock.module.css'

type Props = {
  value?: string
  children?: ReactNode
  multiline?: boolean
  scrollable?: boolean
}

function CodeBlock({
  value,
  children,
  multiline = false,
  scrollable = false,
}: Props) {
  const [copied, setCopied] = useState(false)
  const text = value ?? (typeof children === 'string' ? children : '')

  async function onCopy() {
    if (await writeClipboard(text)) {
      setCopied(true)
      setTimeout(() => setCopied(false), 1500)
    } else {
      setCopied(false)
    }
  }

  const wrapperClass = multiline
    ? [styles.multiline, scrollable && styles.scrollable]
        .filter(Boolean)
        .join(' ')
    : styles.inline
  return (
    <div className={wrapperClass}>
      {multiline ? (
        <pre className={styles.pre}>
          <code className={styles.code}>{children ?? value}</code>
        </pre>
      ) : (
        <code className={styles.code}>{children ?? value}</code>
      )}
      <Button
        variant="copy"
        onClick={onCopy}
        className={multiline ? styles.copyAbs : undefined}
      >
        {copied ? 'Copied' : 'Copy'}
      </Button>
    </div>
  )
}

export default CodeBlock
