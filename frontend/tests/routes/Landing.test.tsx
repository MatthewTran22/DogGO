import { describe, expect, it, vi } from 'vitest'
import { render, waitFor, within } from '@testing-library/react'
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { MemoryRouter, Route, Routes, useLocation } from 'react-router-dom'
import Landing from '@/routes/Landing'
import { GITHUB_URL } from '@/siteLinks'
import { LEGAL_PAGES } from '@/siteLinks'
import * as endpoints from '@/api/endpoints'
import { ApiError } from '@/api/client'
import type { SessionUser } from '@/types'

const ME: SessionUser = { user_id: 'u1', email: 'a@b.com', name: 'A', avatar_url: '', provider: 'google' }

// The dashboard route records where navigation landed, including router state.
function DashboardProbe() {
  const location = useLocation()
  return <p data-testid="dashboard">{JSON.stringify(location.state)}</p>
}

function renderAt(path: string) {
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } })
  return render(
    <MemoryRouter initialEntries={[path]}>
      <QueryClientProvider client={qc}>
        <Routes>
          <Route path="/" element={<Landing />} />
          <Route path="/dashboard" element={<DashboardProbe />} />
        </Routes>
      </QueryClientProvider>
    </MemoryRouter>,
  )
}

describe('Landing', () => {
  it('renders the page straight away, before the session check finishes', () => {
    // The page is prerendered at build time, so the first client render must
    // show the same content for hydration to match.
    vi.spyOn(endpoints, 'getMe').mockReturnValue(new Promise(() => {}))
    const { getByRole } = renderAt('/')
    expect(getByRole('heading', { level: 1, name: /services stop running/i })).toBeInTheDocument()
  })

  it('sends signed-in visitors to the dashboard', async () => {
    vi.spyOn(endpoints, 'getMe').mockResolvedValue(ME)
    const { findByTestId, queryByRole } = renderAt('/')
    expect(await findByTestId('dashboard')).toBeInTheDocument()
    expect(queryByRole('heading', { level: 1 })).not.toBeInTheDocument()
  })

  it('shows the page to signed-out visitors, with sign-in and self-host actions', async () => {
    vi.spyOn(endpoints, 'getMe').mockRejectedValue(new ApiError(401, 'unauthorized'))
    const { findByRole, getAllByRole, getByRole } = renderAt('/')
    expect(await findByRole('heading', { level: 1, name: /services stop running/i })).toBeInTheDocument()
    const started = getAllByRole('link', { name: 'Get started' })
    expect(started.length).toBeGreaterThan(0)
    for (const link of started) expect(link).toHaveAttribute('href', '/login')
    expect(getAllByRole('link', { name: 'Host it yourself' })[0]).toHaveAttribute('href', GITHUB_URL)
    // Returning users have a sign-in button in the top bar, not only in the footer.
    const signIn = getAllByRole('link', { name: 'Sign in' })
    expect(signIn.length).toBeGreaterThanOrEqual(2)
    for (const link of signIn) expect(link).toHaveAttribute('href', '/login')
    // Every policy is linked from the footer.
    const footer = within(getByRole('contentinfo'))
    for (const p of LEGAL_PAGES) expect(footer.getByRole('link', { name: p.title })).toHaveAttribute('href', p.path)
    // The mascot is adapted from the Go gopher (CC BY 4.0), which requires credit.
    expect(footer.getByText(/Renée French/)).toBeInTheDocument()
    expect(footer.getByRole('link', { name: 'CC BY 4.0' })).toHaveAttribute('href', 'https://creativecommons.org/licenses/by/4.0/')
    expect(footer.getByRole('link', { name: 'MIT License' })).toHaveAttribute('href', `${GITHUB_URL}/blob/main/LICENSE`)
  })

  it('still shows the page when the server cannot be reached', async () => {
    vi.spyOn(endpoints, 'getMe').mockRejectedValue(new ApiError(500, 'boom'))
    const { findByRole } = renderAt('/')
    // useMe retries a non-401 failure once (1 s delay) before giving up.
    expect(await findByRole('heading', { level: 1 }, { timeout: 4000 })).toBeInTheDocument()
  })

  it('forwards OAuth account-linking returns to the dashboard settings, as the sign-in page did', async () => {
    vi.spyOn(endpoints, 'getMe').mockResolvedValue(ME)
    const { findByTestId } = renderAt('/?linked=github')
    const dashboard = await findByTestId('dashboard')
    await waitFor(() => expect(JSON.parse(dashboard.textContent ?? 'null')).toMatchObject({ openSettings: 'accounts', linkError: null }))
  })

  it('carries an OAuth link error through to the dashboard', async () => {
    vi.spyOn(endpoints, 'getMe').mockRejectedValue(new ApiError(401, 'unauthorized'))
    const { findByTestId } = renderAt('/?link_error=provider_taken')
    const dashboard = await findByTestId('dashboard')
    expect(JSON.parse(dashboard.textContent ?? 'null')).toMatchObject({ linkError: 'provider_taken' })
  })
})
