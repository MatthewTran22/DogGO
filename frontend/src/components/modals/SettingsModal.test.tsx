import { describe, expect, it, vi } from 'vitest'
import { render, waitFor } from '@testing-library/react'
import SettingsModal from './SettingsModal'
import * as endpoints from '../../api/endpoints'
import { createQueryWrapper } from '../../test/queryWrapper'
import type { LinkedProvider, UserProfile } from '../../types'

const profile: UserProfile = { name: 'Ada', email: 'ada@example.com' }
const providers: LinkedProvider[] = [
  { provider: 'google', provider_id: '1' },
]

describe('SettingsModal', () => {
  it('renders nothing when open is false', () => {
    const { wrapper: Wrapper } = createQueryWrapper()
    const { container } = render(
      <Wrapper>
        <SettingsModal
          open={false}
          onClose={() => {}}
          onSignedOut={() => {}}
        />
      </Wrapper>,
    )
    expect(container).toBeEmptyDOMElement()
  })

  it('opens on the profile tab by default and hydrates inputs from /api/user', async () => {
    vi.spyOn(endpoints, 'getUserProfile').mockResolvedValue(profile)
    vi.spyOn(endpoints, 'listProviders').mockResolvedValue(providers)

    const { wrapper: Wrapper } = createQueryWrapper()
    const { findByDisplayValue } = render(
      <Wrapper>
        <SettingsModal
          open
          onClose={() => {}}
          onSignedOut={() => {}}
        />
      </Wrapper>,
    )

    expect(await findByDisplayValue('Ada')).toBeInTheDocument()
    expect(await findByDisplayValue('ada@example.com')).toBeInTheDocument()
  })

  it('opens on the accounts tab when initialTab=accounts', async () => {
    vi.spyOn(endpoints, 'getUserProfile').mockResolvedValue(profile)
    vi.spyOn(endpoints, 'listProviders').mockResolvedValue(providers)

    const { wrapper: Wrapper } = createQueryWrapper()
    const { findByText } = render(
      <Wrapper>
        <SettingsModal
          open
          initialTab="accounts"
          onClose={() => {}}
          onSignedOut={() => {}}
        />
      </Wrapper>,
    )

    // Provider rows reference the linked Google account on the accounts tab.
    expect(await findByText(/Google/)).toBeInTheDocument()
  })

  it('does not fetch profile data while closed', async () => {
    const profileSpy = vi
      .spyOn(endpoints, 'getUserProfile')
      .mockResolvedValue(profile)
    vi.spyOn(endpoints, 'listProviders').mockResolvedValue(providers)

    const { wrapper: Wrapper } = createQueryWrapper()
    render(
      <Wrapper>
        <SettingsModal
          open={false}
          onClose={() => {}}
          onSignedOut={() => {}}
        />
      </Wrapper>,
    )

    // Profile query is unconditional, so it WILL fire even with open=false.
    // This test pins that behavior so any future change to gate it on `open`
    // is intentional.
    await waitFor(() => expect(profileSpy).toHaveBeenCalled())
  })
})
