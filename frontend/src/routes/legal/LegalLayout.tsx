import { useEffect, type ReactNode } from 'react'
import { Link, NavLink } from 'react-router-dom'
import Logo from '../../components/Logo'
import { LEGAL_PAGES } from '../../siteLinks'
import styles from './Legal.module.css'

export const LAST_UPDATED = 'December 4, 2026'

// Credit required by CC BY 4.0 for pages adapted from Basecamp's policies.
export function BasecampAttribution() {
  return (
    <p className={styles.attribution}>
      Adapted from the{' '}
      <a href="https://github.com/basecamp/policies">Basecamp open-source policies</a>, used under{' '}
      <a href="https://creativecommons.org/licenses/by/4.0/">CC BY 4.0</a>. Modified for DogGO.
    </p>
  )
}

type Props = { title: string; children: ReactNode; footnote?: ReactNode }

// Shared layout for the policy pages: site header, links between the
// policies, the title and last-updated date, then the content.
function LegalLayout({ title, children, footnote }: Props) {
  useEffect(() => {
    const previous = document.title
    document.title = `${title} · DogGO`
    return () => {
      document.title = previous
    }
  }, [title])

  return (
    <div className={styles.page}>
      <header className={styles.header}>
        <Link to="/" className={styles.home}>
          <Logo />
        </Link>
        <nav aria-label="Policies" className={styles.policies}>
          {LEGAL_PAGES.map((p) => (
            <NavLink key={p.path} to={p.path} className={({ isActive }) => (isActive ? styles.active : undefined)}>
              {p.title}
            </NavLink>
          ))}
        </nav>
      </header>
      <main className={styles.content}>
        <h1>{title}</h1>
        <p className={styles.updated}>Last updated {LAST_UPDATED}</p>
        {children}
        {footnote}
      </main>
    </div>
  )
}

export default LegalLayout
