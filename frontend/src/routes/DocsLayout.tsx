import type { ReactNode } from 'react'
import { Link } from 'react-router-dom'
import Logo from '../components/Logo'
import styles from './Docs.module.css'

type Topic = {
  id: string
  path: string
  title: string
  sections: { href: string; label: string }[]
}

const TOPICS: Topic[] = [
  {
    id: 'heartbeat-request',
    path: '/docs/heartbeat-request',
    title: 'Heartbeat request',
    sections: [
      { href: '#send-heartbeat', label: 'Send a heartbeat' },
      { href: '#optional-fields', label: 'Optional fields' },
    ],
  },
  {
    id: 'error-codes',
    path: '/docs/error-codes',
    title: 'Error Handling',
    sections: [
      { href: '#client-errors', label: 'Client-Side Errors' },
      { href: '#server-errors', label: 'Service-Side Errors' },
    ],
  },
]

type Props = {
  active: string
  children: ReactNode
}

function DocsLayout({ active, children }: Props) {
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
            {TOPICS.map((t) => (
              <li key={t.id}>
                <Link to={t.path} aria-current={t.id === active ? 'page' : undefined}>{t.title}</Link>
                {t.id === active ? (
                  <ul className={styles.sections}>
                    {t.sections.map((sec) => (
                      <li key={sec.href}><a href={sec.href}>{sec.label}</a></li>
                    ))}
                  </ul>
                ) : null}
              </li>
            ))}
          </ul>
        </nav>
        <main className={styles.article}>{children}</main>
      </div>
    </div>
  )
}

export default DocsLayout
