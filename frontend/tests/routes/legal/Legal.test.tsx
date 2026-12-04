import { afterEach, describe, expect, it } from 'vitest'
import { render, screen, within } from '@testing-library/react'
import { MemoryRouter, Route, Routes } from 'react-router-dom'
import Terms from '@/routes/legal/Terms'
import Privacy from '@/routes/legal/Privacy'
import Refunds from '@/routes/legal/Refunds'
import Accessibility from '@/routes/legal/Accessibility'
import { LAST_UPDATED } from '@/routes/legal/LegalLayout'
import { ISSUES_URL, LEGAL_PAGES, PRIVACY_EMAIL } from '@/siteLinks'

const pages = [
  { path: '/terms', title: 'Terms of Service', Page: Terms, basecamp: true },
  { path: '/privacy', title: 'Privacy Policy', Page: Privacy, basecamp: true },
  { path: '/refunds', title: 'Refund Policy', Page: Refunds, basecamp: true },
  { path: '/accessibility', title: 'Accessibility', Page: Accessibility, basecamp: false },
]

function renderAt(path: string) {
  return render(
    <MemoryRouter initialEntries={[path]}>
      <Routes>
        {pages.map(({ path: p, Page }) => (
          <Route key={p} path={p} element={<Page />} />
        ))}
      </Routes>
    </MemoryRouter>,
  )
}

describe('policy pages', () => {
  afterEach(() => {
    document.title = ''
  })

  it.each(pages)('$title has its title, last-updated date and links to every policy', ({ path, title }) => {
    renderAt(path)
    expect(screen.getByRole('heading', { level: 1, name: title })).toBeInTheDocument()
    expect(screen.getByText(`Last updated ${LAST_UPDATED}`)).toBeInTheDocument()
    const nav = within(screen.getByRole('navigation', { name: 'Policies' }))
    for (const p of LEGAL_PAGES) {
      expect(nav.getByRole('link', { name: p.title })).toHaveAttribute('href', p.path)
    }
    expect(document.title).toBe(`${title} · DogGO`)
  })

  it.each(pages)('$title credits its template source', ({ path, basecamp }) => {
    renderAt(path)
    if (basecamp) {
      // Required by the CC BY 4.0 license of Basecamp's policies.
      expect(screen.getByRole('link', { name: 'Basecamp open-source policies' })).toHaveAttribute(
        'href',
        'https://github.com/basecamp/policies',
      )
      expect(screen.getByRole('link', { name: 'CC BY 4.0' })).toHaveAttribute('href', 'https://creativecommons.org/licenses/by/4.0/')
    } else {
      expect(screen.getByRole('link', { name: /W3C WAI accessibility statement template/ })).toBeInTheDocument()
    }
  })

  it('restores the previous document title when leaving a policy page', () => {
    document.title = 'DogGO'
    const { unmount } = renderAt('/terms')
    expect(document.title).toBe('Terms of Service · DogGO')
    unmount()
    expect(document.title).toBe('DogGO')
  })

  it('privacy policy gives a private contact for data requests and names every processor', () => {
    renderAt('/privacy')
    const links = screen.getAllByRole('link', { name: PRIVACY_EMAIL })
    expect(links.length).toBeGreaterThan(0)
    for (const l of links) expect(l).toHaveAttribute('href', `mailto:${PRIVACY_EMAIL}`)
    for (const processor of ['Oracle Cloud Infrastructure', 'Google (Gmail)', 'Discord and Slack']) {
      expect(screen.getByText(processor)).toBeInTheDocument()
    }
    expect(screen.getByText(/don’t sell or share personal information/)).toBeInTheDocument()
    // Personal-data requests must not be sent to public GitHub issues.
    expect(screen.queryByRole('link', { name: 'GitHub' })).toBeNull()
  })

  it('terms set the minimum age and California law, and route general questions to GitHub issues', () => {
    renderAt('/terms')
    expect(screen.getByText(/at least 13 years old/)).toBeInTheDocument()
    expect(screen.getByText(/laws of the State of California/)).toBeInTheDocument()
    expect(screen.getByRole('link', { name: 'GitHub' })).toHaveAttribute('href', ISSUES_URL)
  })

  it('refund policy says the hosted service is free', () => {
    renderAt('/refunds')
    expect(screen.getByText(/there is nothing\s+to refund/)).toBeInTheDocument()
  })

  it('accessibility statement names its target standard and conformance', () => {
    renderAt('/accessibility')
    expect(screen.getByRole('link', { name: /WCAG\) 2\.1/ })).toBeInTheDocument()
    expect(screen.getByText('partially conformant')).toBeInTheDocument()
    expect(screen.getByRole('link', { name: 'GitHub' })).toHaveAttribute('href', ISSUES_URL)
  })
})
