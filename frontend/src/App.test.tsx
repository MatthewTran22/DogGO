import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { render, screen, within } from '@testing-library/react'
import App from './App'

describe('App', () => {
  beforeEach(() => {
    Object.defineProperty(Element.prototype, 'scrollIntoView', { configurable: true, value: vi.fn() })
  })
  afterEach(() => window.history.replaceState({}, '', '/'))

  it('serves all docs on one public page without any API request', () => {
    window.history.replaceState({}, '', '/docs')
    render(<App />)

    expect(screen.getByRole('heading', { name: 'Heartbeat request' })).toBeInTheDocument()
    expect(screen.getByRole('heading', { name: 'Error handling' })).toBeInTheDocument()
    expect(screen.getByText('Standard ping')).toBeInTheDocument()
    expect(screen.getByText('Ping with status and message')).toBeInTheDocument()
    expect(screen.getByRole('table', { name: 'Optional fields' })).toHaveTextContent(/status.*Optional.*message.*Optional/s)
    expect(screen.getByRole('table', { name: 'Client-Side Errors' })).toBeInTheDocument()
    expect(screen.getByRole('table', { name: 'Service-Side Errors' })).toBeInTheDocument()
    expect(globalThis.fetch).not.toHaveBeenCalled()
  })

  it('keeps every subsection visible even when linking to the later topic', () => {
    window.history.replaceState({}, '', '/docs#error-codes')
    render(<App />)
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

  it.each([
    ['/docs/heartbeat-request', '#heartbeat-request'],
    ['/docs/error-codes', '#error-codes'],
    ['/docs/error-codes#server-errors', '#server-errors'],
    ['/docs/heartbeat-request#optional-fields', '#optional-fields'],
  ])('preserves the destination of the old URL %s', (path, hash) => {
    window.history.replaceState({}, '', path)
    render(<App />)
    expect(window.location.pathname).toBe('/docs')
    expect(window.location.hash).toBe(hash)
    expect(screen.getByRole('heading', { name: 'Heartbeat request' })).toBeInTheDocument()
    expect(screen.getByRole('heading', { name: 'Error handling' })).toBeInTheDocument()
    expect(document.getElementById(hash.slice(1))?.scrollIntoView).toHaveBeenCalled()
    expect(globalThis.fetch).not.toHaveBeenCalled()
  })

  it('renders the login screen at / when /api/me returns 401', async () => {
    render(<App />)
    expect(await screen.findByText(/Sign in to continue/i)).toBeInTheDocument()
    expect(screen.getByRole('button', { name: /Sign in with Google/i })).toBeInTheDocument()
  })
})
