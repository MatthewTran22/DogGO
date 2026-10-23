import { describe, expect, it, vi } from 'vitest'
import { fireEvent, render, waitFor } from '@testing-library/react'
import Login from './Login'
import * as endpoints from '../api/endpoints'
import { ApiError } from '../api/client'
import { createRouterWrapper } from '../test/queryWrapper'
import type { SessionUser } from '../types'

describe('Login', () => {
  it('offers demo sign-in only when the server enables mock mode', async () => {
    vi.spyOn(endpoints, 'getMe').mockRejectedValue(new ApiError(401, 'unauthorized'))
    vi.spyOn(endpoints, 'getConfig').mockResolvedValue({ mock_mode: 'true' })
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
})
