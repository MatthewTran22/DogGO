import { useEffect, useRef, useState, type ReactNode } from 'react'
import { Link } from 'react-router-dom'
import Logo from '../components/Logo'
import styles from './Docs.module.css'

type Topic = {
  id: string
  title: string
  sections: { href: string; label: string }[]
}

const TOPICS: Topic[] = [
  {
    id: 'quickstart',
    title: 'Quickstart',
    sections: [
      { href: '#create-monitor', label: 'Create a monitor' },
      { href: '#copy-api-key', label: 'Copy the API key' },
      { href: '#send-first-heartbeat', label: 'Ping from your job' },
      { href: '#confirm-monitor', label: 'Confirm it’s working' },
      { href: '#next-steps', label: 'Next steps' },
    ],
  },
  {
    id: 'heartbeat-request',
    title: 'Heartbeat request',
    sections: [
      { href: '#send-heartbeat', label: 'Send a heartbeat' },
      { href: '#optional-fields', label: 'Optional fields' },
    ],
  },
  {
    id: 'error-codes',
    title: 'Error Handling',
    sections: [
      { href: '#client-errors', label: 'Client-Side Errors' },
      { href: '#server-errors', label: 'Service-Side Errors' },
    ],
  },
]

const SECTION_IDS = TOPICS.flatMap((topic) => [
  topic.id,
  ...topic.sections.map((section) => section.href.slice(1)),
])

type Props = {
  children: ReactNode
}

function DocsLayout({ children }: Props) {
  const articleRef = useRef<HTMLElement>(null)
  const [activeSection, setActiveSection] = useState(SECTION_IDS[0])
  const [mobileNavOpen, setMobileNavOpen] = useState(false)
  const [showBackToTop, setShowBackToTop] = useState(false)

  useEffect(() => {
    let frame = 0
    const updateActiveSection = () => {
      frame = 0
      setShowBackToTop(window.scrollY > 240)
      const sections = SECTION_IDS.map((id) => articleRef.current?.querySelector<HTMLElement>(`#${id}`))
        .filter((section): section is HTMLElement => !!section)
      let current = sections[0]?.id
      for (const section of sections) {
        if (section.getBoundingClientRect().top <= 80) current = section.id
      }
      // A short final section may never reach the top of the viewport.
      if (window.scrollY > 0 && window.scrollY + window.innerHeight >= document.documentElement.scrollHeight - 2) {
        current = sections.at(-1)?.id ?? current
      }
      if (current) setActiveSection(current)
    }
    const scheduleUpdate = () => {
      if (!frame) frame = window.requestAnimationFrame(updateActiveSection)
    }
    scheduleUpdate()
    window.addEventListener('scroll', scheduleUpdate, { passive: true })
    window.addEventListener('resize', scheduleUpdate)
    return () => {
      window.cancelAnimationFrame(frame)
      window.removeEventListener('scroll', scheduleUpdate)
      window.removeEventListener('resize', scheduleUpdate)
    }
  }, [])

  function backToTop() {
    setMobileNavOpen(false)
    setActiveSection(SECTION_IDS[0])
    window.scrollTo({ top: 0, behavior: 'smooth' })
  }

  return (
    <div className={styles.view}>
      <header className={styles.header}>
        <Link to="/" aria-label="DogGO home"><Logo /></Link>
        <Link to="/dashboard">Open dashboard</Link>
      </header>
      <div className={styles.layout}>
        <nav className={styles.contents} aria-label="Documentation sections" data-open={mobileNavOpen}>
          <p>Documentation</p>
          <button
            type="button"
            className={styles.mobileContentsToggle}
            aria-expanded={mobileNavOpen}
            aria-controls="docs-sections"
            onClick={() => setMobileNavOpen((open) => !open)}
          >
            On this page <span aria-hidden="true">▾</span>
          </button>
          <ul id="docs-sections" className={styles.topics}>
            {TOPICS.map((t) => (
              <li key={t.id}>
                <a href={`#${t.id}`} onClick={() => setMobileNavOpen(false)} aria-current={activeSection === t.id ? 'location' : undefined}>{t.title}</a>
                <ul className={styles.sections}>
                  {t.sections.map((sec) => (
                    <li key={sec.href}><a href={sec.href} onClick={() => setMobileNavOpen(false)} aria-current={activeSection === sec.href.slice(1) ? 'location' : undefined}>{sec.label}</a></li>
                  ))}
                </ul>
              </li>
            ))}
          </ul>
        </nav>
        <main ref={articleRef} className={styles.article}>{children}</main>
      </div>
      {showBackToTop ? (
        <Link to="/docs" className={styles.backToTop} onClick={backToTop} aria-label="Back to top of documentation">
          ↑ <span>Back to top</span>
        </Link>
      ) : null}
    </div>
  )
}

export default DocsLayout
