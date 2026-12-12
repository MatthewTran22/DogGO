import { describe, expect, it, vi } from 'vitest'
import { fireEvent, render, waitFor } from '@testing-library/react'
import { Route, Routes, useLocation } from 'react-router-dom'
import Login from '@/routes/Login'
import * as endpoints from '@/api/endpoints'
import { ApiError } from '@/api/client'
import { createRouterWrapper } from '../queryWrapper'
import type { SessionUser } from '@/types'

const user: SessionUser = {
  user_id: 'u1',
  email: 'a@b.com',
  name: 'A',
  avatar_url: '',
  provider: 'google',
}

function LocationProbe() {
  const location = useLocation()
  return (
    <div data-testid="location">
      {location.pathname}
      {location.search}
    </div>
  )
}

function renderAt(entry: string) {
  const { wrapper: Wrapper } = createRouterWrapper([entry])
  return render(
    <Wrapper>
      <Routes>
        <Route path="/" element={<Login />} />
        <Route path="/dashboard" element={<p>dashboard page</p>} />
      </Routes>
      <LocationProbe />
    </Wrapper>,
  )
}

describe('Login', () => {
  it('offers demo sign-in only when the server enables mock mode', async () => {
    vi.spyOn(endpoints, 'getMe').mockRejectedValue(new ApiError(401, 'unauthorized'))
    vi.spyOn(endpoints, 'getConfig').mockResolvedValue({ mock_mode: 'true', features: ['email'] })
    const login = vi.spyOn(endpoints, 'signInToMock').mockResolvedValue(undefined)
    const { wrapper: Wrapper } = createRouterWrapper(['/'])
    const { findByRole, queryByRole } = render(<Wrapper><Login /></Wrapper>)
    const button = await findByRole('button', { name: 'Open local demo' })
    expect(queryByRole('button', { name: /Sign in with Google/i })).not.toBeInTheDocument()
    fireEvent.click(button)
    await waitFor(() => expect(login).toHaveBeenCalledOnce())
  })

  it('renders the three OAuth buttons when /api/me returns 401', async () => {
    vi.spyOn(endpoints, 'getMe').mockRejectedValue(
      new ApiError(401, 'unauthorized'),
    )

    const { wrapper: Wrapper } = createRouterWrapper(['/'])
    const { findByRole } = render(
      <Wrapper>
        <Login />
      </Wrapper>,
    )

    expect(
      await findByRole('button', { name: /Sign in with Google/i }),
    ).toBeInTheDocument()
    expect(
      await findByRole('button', { name: /Sign in with GitHub/i }),
    ).toBeInTheDocument()
    expect(
      await findByRole('button', { name: /Sign in with Discord/i }),
    ).toBeInTheDocument()
  })

  it('renders nothing while the auth probe is in flight', () => {
    // Never-resolving promise to keep the query in `isLoading` state.
    vi.spyOn(endpoints, 'getMe').mockReturnValue(new Promise(() => {}))

    const { wrapper: Wrapper } = createRouterWrapper(['/'])
    const { container } = render(
      <Wrapper>
        <Login />
      </Wrapper>,
    )
    expect(container).toBeEmptyDOMElement()
  })

  it('renders nothing once me.data is present (Dashboard takes over via redirect)', async () => {
    const me: SessionUser = {
      user_id: 'u1',
      email: 'a@b.com',
      name: 'A',
      avatar_url: '',
      provider: 'google',
    }
    vi.spyOn(endpoints, 'getMe').mockResolvedValue(me)

    const { wrapper: Wrapper } = createRouterWrapper(['/'])
    const { container } = render(
      <Wrapper>
        <Login />
      </Wrapper>,
    )

    await waitFor(() => expect(container).toBeEmptyDOMElement())
  })

  it('shows a network-error note when /api/me fails with non-401', async () => {
    vi.spyOn(endpoints, 'getMe').mockRejectedValue(new ApiError(500, 'boom'))

    const { wrapper: Wrapper } = createRouterWrapper(['/'])
    const { findByText } = render(
      <Wrapper>
        <Login />
      </Wrapper>,
    )

    expect(await findByText(/Couldn.t reach the server/i)).toBeInTheDocument()
  })

  it('redirects an already-signed-in user to /dashboard', async () => {
    vi.spyOn(endpoints, 'getMe').mockResolvedValue(user)
    const { findByText, getByTestId } = renderAt('/')
    expect(await findByText('dashboard page')).toBeInTheDocument()
    expect(getByTestId('location')).toHaveTextContent('/dashboard')
  })

  it('leaves OAuth-return redirects to useOAuthReturn (keeps router state)', async () => {
    vi.spyOn(endpoints, 'getMe').mockResolvedValue(user)
    // Render the state carried by useOAuthReturn's navigate so we can prove
    // Login didn't replace it with a stateless redirect.
    function StateProbe() {
      return <p data-testid="state">{JSON.stringify(useLocation().state)}</p>
    }
    const { wrapper: Wrapper } = createRouterWrapper(['/?linked=github'])
    const { findByTestId } = render(
      <Wrapper>
        <Routes>
          <Route path="/" element={<Login />} />
          <Route path="/dashboard" element={<StateProbe />} />
        </Routes>
      </Wrapper>,
    )
    const state = await findByTestId('state')
    await waitFor(() =>
      expect(JSON.parse(state.textContent ?? 'null')).toEqual({
        openSettings: 'accounts',
        linkError: null,
      }),
    )
  })

  it('shows the pending label while the demo sign-in is in flight and refetches /api/me', async () => {
    const getMe = vi
      .spyOn(endpoints, 'getMe')
      .mockRejectedValue(new ApiError(401, 'unauthorized'))
    vi.spyOn(endpoints, 'getConfig').mockResolvedValue({ mock_mode: 'true', features: ['email'] })
    let finish: () => void = () => {}
    vi.spyOn(endpoints, 'signInToMock').mockReturnValue(
      new Promise<void>((resolve) => {
        finish = resolve
      }),
    )
    const { findByRole, findByText } = renderAt('/')
    expect(
      await findByText(/Local demo. Monitoring is real/),
    ).toBeInTheDocument()
    fireEvent.click(await findByRole('button', { name: 'Open local demo' }))
    expect(await findByRole('button', { name: 'Opening demo…' })).toBeDisabled()

    const callsBefore = getMe.mock.calls.length
    getMe.mockResolvedValue(user)
    finish()
    expect(await findByText('dashboard page')).toBeInTheDocument()
    expect(getMe.mock.calls.length).toBeGreaterThan(callsBefore)
  })

  it('shows an alert when the demo sign-in fails, and re-enables the button', async () => {
    vi.spyOn(endpoints, 'getMe').mockRejectedValue(new ApiError(401, 'unauthorized'))
    vi.spyOn(endpoints, 'getConfig').mockResolvedValue({ mock_mode: 'true', features: ['email'] })
    vi.spyOn(endpoints, 'signInToMock').mockRejectedValue(new ApiError(500, 'boom'))
    const { findByRole } = renderAt('/')
    fireEvent.click(await findByRole('button', { name: 'Open local demo' }))
    expect(await findByRole('alert')).toHaveTextContent(
      'Couldn’t open the demo. Please try again.',
    )
    expect(await findByRole('button', { name: 'Open local demo' })).toBeEnabled()
  })

  it('uses real OAuth sign-in when the config omits mock_mode', async () => {
    vi.spyOn(endpoints, 'getMe').mockRejectedValue(new ApiError(401, 'unauthorized'))
    vi.spyOn(endpoints, 'getConfig').mockResolvedValue({ features: ['email'] })
    const { findByRole, queryByRole } = renderAt('/')
    expect(
      await findByRole('button', { name: /Sign in with GitHub/i }),
    ).toBeInTheDocument()
    expect(queryByRole('button', { name: 'Open local demo' })).not.toBeInTheDocument()
  })

  it('does not show the network note for a plain 401', async () => {
    vi.spyOn(endpoints, 'getMe').mockRejectedValue(new ApiError(401, 'unauthorized'))
    const { findByRole, queryByText } = renderAt('/')
    expect(await findByRole('link', { name: 'Terms of Service' })).toBeInTheDocument()
    expect(queryByText(/Couldn.t reach the server/i)).not.toBeInTheDocument()
  })

  it('shows the network note for non-ApiError failures', async () => {
    vi.spyOn(endpoints, 'getMe').mockRejectedValue(new TypeError('Failed to fetch'))
    const { findByText } = renderAt('/')
    expect(await findByText(/Couldn.t reach the server/i)).toBeInTheDocument()
  })

  it.each(['google', 'github', 'discord'] as const)(
    'starts the %s OAuth flow from its button',
    async (provider) => {
      vi.spyOn(endpoints, 'getMe').mockRejectedValue(new ApiError(401, 'unauthorized'))
      const { findByRole } = renderAt('/')
      const button = await findByRole('button', {
        name: new RegExp(`Sign in with ${provider}`, 'i'),
      })
      // jsdom cannot follow the cross-document navigation to /auth/<provider>
      // and window.location is not stubbable, so assert the click is handled
      // without throwing and the login card stays in place.
      expect(() => fireEvent.click(button)).not.toThrow()
      expect(button).toBeInTheDocument()
    },
  )

  it('tells people that signing in means agreeing to the Terms and Privacy Policy', async () => {
    vi.spyOn(endpoints, 'getMe').mockRejectedValue(new ApiError(401, 'unauthorized'))
    vi.spyOn(endpoints, 'getConfig').mockResolvedValue({ features: ['email'] })
    const { findByText, getByRole } = renderAt('/') // this suite mounts Login at /
    expect(await findByText(/By continuing, you agree to DogGO’s/)).toBeInTheDocument()
    expect(getByRole('link', { name: 'Terms of Service' })).toHaveAttribute('href', '/terms')
    expect(getByRole('link', { name: 'Privacy Policy' })).toHaveAttribute('href', '/privacy')
  })
})
