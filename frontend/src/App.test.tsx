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
