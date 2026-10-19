import { afterEach, describe, expect, it } from 'vitest'
import { render, screen } from '@testing-library/react'
import App from './App'

describe('App', () => {
  afterEach(() => window.history.replaceState({}, '', '/'))

  it('serves docs directly without authentication or any API request', () => {
    window.history.replaceState({}, '', '/docs/error-codes')
    render(<App />)

    expect(screen.getByRole('heading', { name: 'Error handling' })).toBeInTheDocument()
    expect(screen.getByRole('table', { name: 'Client-Side Errors' })).toBeInTheDocument()
    expect(screen.getByRole('table', { name: 'Service-Side Errors' })).toBeInTheDocument()
    expect(globalThis.fetch).not.toHaveBeenCalled()
  })

  it('serves the heartbeat request page with the standard ping and the optional fields', () => {
    window.history.replaceState({}, '', '/docs/heartbeat-request')
    render(<App />)

    expect(screen.getByRole('heading', { name: 'Heartbeat request' })).toBeInTheDocument()
    expect(screen.getByText('Standard ping')).toBeInTheDocument()
    expect(screen.getByText('Ping with status and message')).toBeInTheDocument()
    expect(screen.getByRole('table', { name: 'Optional fields' })).toHaveTextContent(/status.*Optional.*message.*Optional/s)
    expect(screen.getAllByText(/"monitor_id"/).length).toBeGreaterThan(0)
    expect(screen.queryByRole('table', { name: 'Client-Side Errors' })).not.toBeInTheDocument()
    expect(globalThis.fetch).not.toHaveBeenCalled()
  })

  it('links both docs pages and marks only the current one', () => {
    window.history.replaceState({}, '', '/docs/heartbeat-request')
    render(<App />)

    expect(screen.getByRole('link', { name: 'Heartbeat request' })).toHaveAttribute('aria-current', 'page')
    expect(screen.getByRole('link', { name: 'Error Handling' })).not.toHaveAttribute('aria-current')
    expect(screen.queryByRole('link', { name: 'Client-Side Errors' })).not.toBeInTheDocument()
  })

  it('redirects /docs to the heartbeat request page', () => {
    window.history.replaceState({}, '', '/docs')
    render(<App />)

    expect(screen.getByRole('heading', { name: 'Heartbeat request' })).toBeInTheDocument()
  })

  it('renders the login screen at / when /api/me returns 401', async () => {
    // Default fetch mock in src/test/setup.ts returns 401, which is what we
    // want here — Login mounts, useMe rejects with 401, the login UI renders.
    render(<App />)

    expect(
      await screen.findByText(/Sign in to continue/i),
    ).toBeInTheDocument()
    expect(
      screen.getByRole('button', { name: /Sign in with Google/i }),
    ).toBeInTheDocument()
  })
})
