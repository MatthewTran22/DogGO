import { describe, expect, it, vi } from 'vitest'
import { fireEvent, render } from '@testing-library/react'
import Header from '@/components/Header'
import * as endpoints from '@/api/endpoints'
import { createRouterWrapper } from '../queryWrapper'
import type { SessionUser } from '@/types'

const user: SessionUser = {
  user_id: 'u1',
  email: 'ada@example.com',
  name: 'Ada Lovelace',
  avatar_url: 'https://example.com/ada.png',
  provider: 'google',
}

function renderHeader(props: Parameters<typeof Header>[0] = {}) {
  const { wrapper: Wrapper } = createRouterWrapper()
  return render(
    <Wrapper>
      <Header {...props} />
    </Wrapper>,
  )
}

describe('Header', () => {
  it('renders brand and docs links without an account pill when signed out', () => {
    vi.spyOn(endpoints, 'getConfig').mockResolvedValue({ features: ['email'] })
    const { getByRole, queryByRole } = renderHeader()
    expect(getByRole('link', { name: 'Docs' })).toHaveAttribute('href', '/docs')
    expect(
      getByRole('link', { name: (_n, el) => el.getAttribute('href') === '/dashboard' }),
    ).toBeInTheDocument()
    expect(queryByRole('button', { name: /Ada/ })).toBeNull()
  })

  it('shows the local demo label when /api/config reports mock mode', async () => {
    vi.spyOn(endpoints, 'getConfig').mockResolvedValue({ mock_mode: 'true', features: ['email'] })
    const { findByText } = renderHeader()
    expect(await findByText('Local demo: alerts go to the logs')).toBeInTheDocument()
  })

  it('hides the demo label when mock mode is off', async () => {
    const spy = vi.spyOn(endpoints, 'getConfig').mockResolvedValue({ features: ['email'] })
    const { queryByText } = renderHeader({ user })
    await vi.waitFor(() => expect(spy).toHaveBeenCalled())
    expect(queryByText(/Local demo/)).toBeNull()
  })

  it('toggles the account menu from the pill button', () => {
    vi.spyOn(endpoints, 'getConfig').mockResolvedValue({ features: ['email'] })
    const { getByRole, queryByRole } = renderHeader({ user })
    const pill = getByRole('button', { name: 'Ada Lovelace' })
    expect(pill).toHaveAttribute('aria-expanded', 'false')
    expect(pill.querySelector('img')).toHaveAttribute(
      'src',
      'https://example.com/ada.png',
    )
    expect(queryByRole('button', { name: 'Settings' })).toBeNull()

    fireEvent.click(pill)
    expect(pill).toHaveAttribute('aria-expanded', 'true')
    // Disclosure pattern: the button points at the list it shows.
    const menu = document.getElementById(pill.getAttribute('aria-controls') ?? '')
    expect(menu).toContainElement(getByRole('button', { name: 'Settings' }))
    expect(getByRole('button', { name: 'Settings' })).toBeInTheDocument()
    expect(getByRole('button', { name: 'Sign out' })).toBeInTheDocument()

    fireEvent.click(pill)
    expect(pill).toHaveAttribute('aria-expanded', 'false')
    expect(queryByRole('button', { name: 'Settings' })).toBeNull()
  })

  it('omits the avatar image when the user has none', () => {
    vi.spyOn(endpoints, 'getConfig').mockResolvedValue({ features: ['email'] })
    const { getByRole } = renderHeader({ user: { ...user, avatar_url: '' } })
    expect(
      getByRole('button', { name: 'Ada Lovelace' }).querySelector('img'),
    ).toBeNull()
  })

  it('Settings item calls onOpenSettings and closes the menu', () => {
    vi.spyOn(endpoints, 'getConfig').mockResolvedValue({ features: ['email'] })
    const onOpenSettings = vi.fn()
    const onSignOut = vi.fn()
    const { getByRole, queryByRole } = renderHeader({
      user,
      onOpenSettings,
      onSignOut,
    })
    fireEvent.click(getByRole('button', { name: 'Ada Lovelace' }))
    fireEvent.click(getByRole('button', { name: 'Settings' }))
    expect(onOpenSettings).toHaveBeenCalledTimes(1)
    expect(onSignOut).not.toHaveBeenCalled()
    expect(queryByRole('button', { name: 'Settings' })).toBeNull()
    expect(getByRole('button', { name: 'Ada Lovelace' })).toHaveAttribute(
      'aria-expanded',
      'false',
    )
  })

  it('Sign out item calls onSignOut and closes the menu', () => {
    vi.spyOn(endpoints, 'getConfig').mockResolvedValue({ features: ['email'] })
    const onOpenSettings = vi.fn()
    const onSignOut = vi.fn()
    const { getByRole, queryByRole } = renderHeader({
      user,
      onOpenSettings,
      onSignOut,
    })
    fireEvent.click(getByRole('button', { name: 'Ada Lovelace' }))
    fireEvent.click(getByRole('button', { name: 'Sign out' }))
    expect(onSignOut).toHaveBeenCalledTimes(1)
    expect(onOpenSettings).not.toHaveBeenCalled()
    expect(queryByRole('button', { name: 'Sign out' })).toBeNull()
  })

  it('menu items are safe without callbacks', () => {
    vi.spyOn(endpoints, 'getConfig').mockResolvedValue({ features: ['email'] })
    const { getByRole, queryByRole } = renderHeader({ user })
    fireEvent.click(getByRole('button', { name: 'Ada Lovelace' }))
    fireEvent.click(getByRole('button', { name: 'Settings' }))
    fireEvent.click(getByRole('button', { name: 'Ada Lovelace' }))
    fireEvent.click(getByRole('button', { name: 'Sign out' }))
    expect(queryByRole('button', { name: 'Sign out' })).toBeNull()
  })

  it('closes the menu on an outside mousedown', () => {
    vi.spyOn(endpoints, 'getConfig').mockResolvedValue({ features: ['email'] })
    const { getByRole, queryByRole } = renderHeader({ user })
    fireEvent.click(getByRole('button', { name: 'Ada Lovelace' }))
    fireEvent.mouseDown(document.body)
    expect(queryByRole('button', { name: 'Settings' })).toBeNull()
  })
})
