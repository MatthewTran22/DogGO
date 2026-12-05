import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { act } from 'react'
import App from '@/App'
import { UNAUTHORIZED_EVENT } from '@/api/client'

describe('App', () => {
  beforeEach(() => {
    Object.defineProperty(Element.prototype, 'scrollIntoView', { configurable: true, value: vi.fn() })
  })
  afterEach(() => window.history.replaceState({}, '', '/'))

  it('serves all docs on one public page without any API request', async () => {
    window.history.replaceState({}, '', '/docs')
    render(<App />)
    await screen.findByRole('heading', { name: 'Heartbeat request' })  // docs load as their own chunk

    expect(screen.getByRole('heading', { name: 'Heartbeat request' })).toBeInTheDocument()
    expect(screen.getByRole('heading', { name: 'Error handling' })).toBeInTheDocument()
    expect(screen.getByText('Standard ping')).toBeInTheDocument()
    expect(screen.getByText('Ping with status and message')).toBeInTheDocument()
    expect(screen.getByRole('table', { name: 'Optional fields' })).toHaveTextContent(/status.*Optional.*message.*Optional/s)
    expect(screen.getByRole('table', { name: 'Client-Side Errors' })).toBeInTheDocument()
    expect(screen.getByRole('table', { name: 'Service-Side Errors' })).toBeInTheDocument()
    expect(globalThis.fetch).not.toHaveBeenCalled()
  })

  it('lists the monitor quickstart first in the docs navigation', async () => {
    window.history.replaceState({}, '', '/docs')
    render(<App />)
    const nav = within(await screen.findByRole('navigation', { name: 'Documentation sections' }))
    const topLevel = nav.getAllByRole('link').map((l) => l.getAttribute('href'))
    expect(topLevel[0]).toBe('#quickstart')
    for (const href of ['#create-monitor', '#copy-api-key', '#send-first-heartbeat', '#confirm-monitor', '#next-steps']) {
      expect(nav.getAllByRole('link').some((l) => l.getAttribute('href') === href)).toBe(true)
    }
    expect(screen.getByRole('heading', { level: 2, name: 'Quickstart: set up a monitor' })).toBeInTheDocument()
    expect(globalThis.fetch).not.toHaveBeenCalled()
  })

  it('keeps every subsection visible even when linking to the later topic', async () => {
    window.history.replaceState({}, '', '/docs#error-codes')
    render(<App />)
    await screen.findByRole('navigation', { name: 'Documentation sections' })
    const nav = within(screen.getByRole('navigation', { name: 'Documentation sections' }))
    const links = [
      ['Heartbeat request', '#heartbeat-request'],
      ['Send a heartbeat', '#send-heartbeat'],
      ['Optional fields', '#optional-fields'],
      ['Error Handling', '#error-codes'],
      ['Client-Side Errors', '#client-errors'],
      ['Service-Side Errors', '#server-errors'],
    ]
    for (const [name, href] of links) {
      expect(nav.getByRole('link', { name })).toHaveAttribute('href', href)
      expect(document.getElementById(href.slice(1))).toBeInTheDocument()
    }
    for (const [name] of links) expect(nav.getByRole('link', { name })).toBeVisible()
    expect(screen.getByRole('table', { name: 'Optional fields' })).toBeVisible()
    expect(screen.getByRole('table', { name: 'Client-Side Errors' })).toBeVisible()
  })

  it('opens and closes the compact section navigation', () => {
    window.history.replaceState({}, '', '/docs')
    render(<App />)

    // jsdom does not apply mobile media queries. Exercise the control's
    // behavior directly; responsive visibility belongs to browser checks.
    const toggle = screen.getByText('On this page', { selector: 'button' })
    expect(toggle).toHaveAttribute('aria-expanded', 'false')
    fireEvent.click(toggle)
    expect(toggle).toHaveAttribute('aria-expanded', 'true')
    const sectionLink = within(screen.getByRole('navigation', { name: 'Documentation sections' })).getByRole('link', { name: 'Error Handling' })
    sectionLink.addEventListener('click', (event) => event.preventDefault(), { once: true })
    fireEvent.click(sectionLink)
    expect(toggle).toHaveAttribute('aria-expanded', 'false')
  })

  it('returns to the top-level docs URL from a section', async () => {
    window.history.replaceState({}, '', '/docs#error-codes')
    const scrollTo = vi.spyOn(window, 'scrollTo').mockImplementation(() => {})
    Object.defineProperty(window, 'scrollY', { configurable: true, value: 500 })
    render(<App />)
    fireEvent.scroll(window)

    const backToTop = await screen.findByRole('link', { name: 'Back to top of documentation' })
    fireEvent.click(backToTop)
    await waitFor(() => expect(window.location.href).toMatch(/\/docs$/))
    expect(scrollTo).toHaveBeenCalledWith({ top: 0, behavior: 'smooth' })
    Object.defineProperty(window, 'scrollY', { configurable: true, value: 0 })
  })

  it.each([
    ['/docs/heartbeat-request', '#heartbeat-request'],
    ['/docs/error-codes', '#error-codes'],
    ['/docs/error-codes#server-errors', '#server-errors'],
    ['/docs/heartbeat-request#optional-fields', '#optional-fields'],
  ])('preserves the destination of the old URL %s', async (path, hash) => {
    window.history.replaceState({}, '', path)
    render(<App />)
    await screen.findByRole('heading', { name: 'Heartbeat request' })
    expect(window.location.pathname).toBe('/docs')
    expect(window.location.hash).toBe(hash)
    expect(screen.getByRole('heading', { name: 'Heartbeat request' })).toBeInTheDocument()
    expect(screen.getByRole('heading', { name: 'Error handling' })).toBeInTheDocument()
    expect(document.getElementById(hash.slice(1))?.scrollIntoView).toHaveBeenCalled()
    expect(globalThis.fetch).not.toHaveBeenCalled()
  })

  it('renders the landing page at / when /api/me returns 401', async () => {
    render(<App />)
    expect(await screen.findByRole('heading', { level: 1, name: /services stop running/i })).toBeInTheDocument()
    expect(screen.queryByText(/Sign in to continue/i)).not.toBeInTheDocument()
  })

  it('sends an expired session to the sign-in screen, not the landing page', async () => {
    window.history.replaceState({}, '', '/docs')
    render(<App />)
    act(() => { window.dispatchEvent(new CustomEvent(UNAUTHORIZED_EVENT)) })
    expect(await screen.findByText(/Sign in to continue/i)).toBeInTheDocument()
    expect(window.location.pathname).toBe('/login')
  })

  it('renders the login screen at /login when /api/me returns 401', async () => {
    window.history.replaceState({}, '', '/login')
    render(<App />)
    expect(await screen.findByText(/Sign in to continue/i)).toBeInTheDocument()
    expect(screen.getByRole('button', { name: /Sign in with Google/i })).toBeInTheDocument()
  })
})
