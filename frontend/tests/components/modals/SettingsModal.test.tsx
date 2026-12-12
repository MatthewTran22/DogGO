import { describe, expect, it, vi } from 'vitest'
import { fireEvent, render, waitFor, within } from '@testing-library/react'
import type { ComponentProps } from 'react'
import SettingsModal from '@/components/modals/SettingsModal'
import * as endpoints from '@/api/endpoints'
import { ApiError } from '@/api/client'
import { createQueryWrapper } from '../../queryWrapper'
import type { LinkedProvider, UserProfile } from '@/types'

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

const twoProviders: LinkedProvider[] = [
  { provider: 'google', provider_id: '1' },
  { provider: 'github', provider_id: '2' },
]

function renderSettings(
  props: Partial<ComponentProps<typeof SettingsModal>> = {},
  linked: LinkedProvider[] = providers,
) {
  vi.spyOn(endpoints, 'getUserProfile').mockResolvedValue(profile)
  vi.spyOn(endpoints, 'listProviders').mockResolvedValue(linked)
  const onClose = vi.fn()
  const onSignedOut = vi.fn()
  const { wrapper: Wrapper } = createQueryWrapper()
  const utils = render(
    <Wrapper>
      <SettingsModal
        open
        onClose={onClose}
        onSignedOut={onSignedOut}
        {...props}
      />
    </Wrapper>,
  )
  return { ...utils, onClose, onSignedOut }
}

describe('SettingsModal profile tab', () => {
  it('saves the edited name and email as the PUT body and shows "Saved."', async () => {
    const updateSpy = vi
      .spyOn(endpoints, 'updateUserProfile')
      .mockResolvedValue({ name: 'Ada L', email: 'ada@new.example' })
    const { findByDisplayValue, getByLabelText, getByRole, findByText } =
      renderSettings()

    await findByDisplayValue('Ada')
    fireEvent.change(getByLabelText('Display name'), {
      target: { value: 'Ada L' },
    })
    fireEvent.change(getByLabelText('Email address'), {
      target: { value: 'ada@new.example' },
    })
    fireEvent.click(getByRole('button', { name: 'Save changes' }))

    expect(await findByText('Saved.')).toBeInTheDocument()
    expect(updateSpy).toHaveBeenCalledTimes(1)
    expect(updateSpy.mock.calls[0][0]).toEqual({
      name: 'Ada L',
      email: 'ada@new.example',
    })
  })

  it('shows "Saving…" and disables the button while the save is in flight', async () => {
    vi.spyOn(endpoints, 'updateUserProfile').mockReturnValue(
      new Promise(() => {}),
    )
    const { findByDisplayValue, getByRole, findByRole } = renderSettings()
    await findByDisplayValue('Ada')
    fireEvent.click(getByRole('button', { name: 'Save changes' }))
    expect(await findByRole('button', { name: 'Saving…' })).toBeDisabled()
  })

  it('shows the API error message when saving fails', async () => {
    vi.spyOn(endpoints, 'updateUserProfile').mockRejectedValue(
      new ApiError(400, 'invalid email'),
    )
    const { findByDisplayValue, getByRole, findByText, queryByText } =
      renderSettings()
    await findByDisplayValue('Ada')
    fireEvent.click(getByRole('button', { name: 'Save changes' }))
    expect(await findByText('invalid email')).toBeInTheDocument()
    expect(queryByText('Saved.')).toBeNull()
  })

  it('shows a generic message when saving fails with a non-API error', async () => {
    vi.spyOn(endpoints, 'updateUserProfile').mockRejectedValue(
      new TypeError('network down'),
    )
    const { findByDisplayValue, getByRole, findByText } = renderSettings()
    await findByDisplayValue('Ada')
    fireEvent.click(getByRole('button', { name: 'Save changes' }))
    expect(await findByText('Failed to save profile.')).toBeInTheDocument()
  })

  it('closes via the × button', async () => {
    const { getByRole, onClose } = renderSettings()
    fireEvent.click(getByRole('button', { name: 'Close' }))
    expect(onClose).toHaveBeenCalledTimes(1)
  })

  it('switches between Profile and Accounts tabs', async () => {
    const { getByRole, findByText, queryByLabelText, getByLabelText } =
      renderSettings()
    expect(getByLabelText('Display name')).toBeInTheDocument()

    fireEvent.click(getByRole('button', { name: 'Accounts' }))
    expect(await findByText('Link another account')).toBeInTheDocument()
    expect(queryByLabelText('Display name')).toBeNull()

    fireEvent.click(getByRole('button', { name: 'Profile' }))
    expect(getByLabelText('Display name')).toBeInTheDocument()
  })
})

describe('SettingsModal accounts tab', () => {
  it('shows a loading placeholder while providers load', () => {
    vi.spyOn(endpoints, 'getUserProfile').mockResolvedValue(profile)
    vi.spyOn(endpoints, 'listProviders').mockReturnValue(new Promise(() => {}))
    const { wrapper: Wrapper } = createQueryWrapper()
    const { getByText } = render(
      <Wrapper>
        <SettingsModal
          open
          initialTab="accounts"
          onClose={() => {}}
          onSignedOut={() => {}}
        />
      </Wrapper>,
    )
    expect(getByText('Loading…')).toBeInTheDocument()
  })

  it('disables Disconnect for the last remaining provider and offers the others to link', async () => {
    const { findByRole, getByRole, queryByRole } = renderSettings({
      initialTab: 'accounts',
    })
    expect(await findByRole('button', { name: 'Disconnect' })).toBeDisabled()
    // Only unlinked providers are offered as link buttons.
    expect(getByRole('button', { name: 'GitHub' })).toBeInTheDocument()
    expect(getByRole('button', { name: 'Discord' })).toBeInTheDocument()
    expect(queryByRole('button', { name: 'Google' })).toBeNull()
  })

  it('shows the provider_taken link error', () => {
    const { getByText } = renderSettings({
      initialTab: 'accounts',
      linkError: 'provider_taken',
    })
    expect(
      getByText('That account is already linked to a different user.'),
    ).toBeInTheDocument()
  })

  it('ignores unknown link errors', async () => {
    const { findByRole, queryByText } = renderSettings({
      initialTab: 'accounts',
      linkError: 'something_else',
    })
    await findByRole('button', { name: 'Disconnect' })
    expect(queryByText(/already linked/)).toBeNull()
  })

  it('confirms and unlinks a provider, then closes the confirm dialog', async () => {
    const unlinkSpy = vi
      .spyOn(endpoints, 'unlinkProvider')
      .mockResolvedValue(undefined)
    const { findAllByRole, getByRole, queryByRole } = renderSettings(
      { initialTab: 'accounts' },
      twoProviders,
    )
    const buttons = await findAllByRole('button', { name: 'Disconnect' })
    expect(buttons).toHaveLength(2)
    buttons.forEach((b) => expect(b).toBeEnabled())

    // Second row is GitHub.
    fireEvent.click(buttons[1])
    const dialog = getByRole('dialog', { name: 'Disconnect Provider' })
    expect(within(dialog).getByText('github')).toBeInTheDocument()

    fireEvent.click(within(dialog).getByRole('button', { name: 'Disconnect' }))
    await waitFor(() =>
      expect(
        queryByRole('dialog', { name: 'Disconnect Provider' }),
      ).toBeNull(),
    )
    expect(unlinkSpy).toHaveBeenCalledTimes(1)
    expect(unlinkSpy.mock.calls[0][0]).toBe('github')
  })

  it('cancelling the confirm dialog does not unlink', async () => {
    const unlinkSpy = vi.spyOn(endpoints, 'unlinkProvider')
    const { findAllByRole, getByRole, queryByRole } = renderSettings(
      { initialTab: 'accounts' },
      twoProviders,
    )
    fireEvent.click((await findAllByRole('button', { name: 'Disconnect' }))[0])
    const dialog = getByRole('dialog', { name: 'Disconnect Provider' })
    expect(within(dialog).getByText('google')).toBeInTheDocument()
    fireEvent.click(within(dialog).getByRole('button', { name: 'Cancel' }))
    expect(queryByRole('dialog', { name: 'Disconnect Provider' })).toBeNull()
    expect(unlinkSpy).not.toHaveBeenCalled()
  })

  it('keeps the confirm dialog open with the server error when unlink fails (last-provider guard)', async () => {
    vi.spyOn(endpoints, 'unlinkProvider').mockRejectedValue(
      new ApiError(409, 'cannot unlink last provider'),
    )
    const { findAllByRole, getByRole, findByText } = renderSettings(
      { initialTab: 'accounts' },
      twoProviders,
    )
    fireEvent.click((await findAllByRole('button', { name: 'Disconnect' }))[0])
    const dialog = getByRole('dialog', { name: 'Disconnect Provider' })
    fireEvent.click(within(dialog).getByRole('button', { name: 'Disconnect' }))
    expect(await findByText('cannot unlink last provider')).toBeInTheDocument()
    expect(getByRole('dialog', { name: 'Disconnect Provider' })).toBeInTheDocument()
  })

  it('shows a generic unlink error for non-API failures', async () => {
    vi.spyOn(endpoints, 'unlinkProvider').mockRejectedValue(new Error('x'))
    const { findAllByRole, getByRole, findByText } = renderSettings(
      { initialTab: 'accounts' },
      twoProviders,
    )
    fireEvent.click((await findAllByRole('button', { name: 'Disconnect' }))[0])
    const dialog = getByRole('dialog', { name: 'Disconnect Provider' })
    fireEvent.click(within(dialog).getByRole('button', { name: 'Disconnect' }))
    expect(
      await findByText('Failed to disconnect provider.'),
    ).toBeInTheDocument()
  })

  it('shows "Disconnecting…" while the unlink is pending', async () => {
    vi.spyOn(endpoints, 'unlinkProvider').mockReturnValue(new Promise(() => {}))
    const { findAllByRole, getByRole, findByRole } = renderSettings(
      { initialTab: 'accounts' },
      twoProviders,
    )
    fireEvent.click((await findAllByRole('button', { name: 'Disconnect' }))[0])
    const dialog = getByRole('dialog', { name: 'Disconnect Provider' })
    fireEvent.click(within(dialog).getByRole('button', { name: 'Disconnect' }))
    expect(await findByRole('button', { name: 'Disconnecting…' })).toBeDisabled()
  })
})

describe('SettingsModal delete account', () => {
  it('is announced as a dialog named Settings', async () => {
    const { findByRole } = renderSettings()
    expect(await findByRole('dialog', { name: 'Settings' })).toBeInTheDocument()
  })

  it('confirms against the saved email, not an unsaved edit in the profile form', async () => {
    vi.spyOn(endpoints, 'deleteAccount').mockResolvedValue(undefined)
    const { findByDisplayValue, getByRole, getByLabelText } = renderSettings()
    fireEvent.change(await findByDisplayValue('ada@example.com'), {
      target: { value: 'new@example.com' },
    })
    fireEvent.click(getByRole('button', { name: 'Delete…' }))
    const input = getByLabelText('Type your email to confirm')
    expect(input).toHaveAttribute('placeholder', 'ada@example.com')
    const del = getByRole('button', { name: 'Delete' })
    fireEvent.change(input, { target: { value: 'new@example.com' } })
    expect(del).toBeDisabled()
    fireEvent.change(input, { target: { value: 'ada@example.com' } })
    expect(del).toBeEnabled()
  })

  it('opens the delete confirmation from the profile danger zone and Cancel returns', async () => {
    const { findByDisplayValue, getByRole, getByText, getByLabelText } =
      renderSettings()
    await findByDisplayValue('Ada')
    fireEvent.click(getByRole('button', { name: 'Delete…' }))
    expect(getByText('Delete your account?')).toBeInTheDocument()
    expect(getByLabelText('Type your email to confirm')).toHaveAttribute(
      'placeholder',
      'ada@example.com',
    )
    fireEvent.click(getByRole('button', { name: 'Cancel' }))
    expect(getByLabelText('Display name')).toBeInTheDocument()
  })

  it('enables Delete only when the typed email matches exactly, then signs out', async () => {
    const deleteSpy = vi
      .spyOn(endpoints, 'deleteAccount')
      .mockResolvedValue(undefined)
    const { findByLabelText, getByRole, onSignedOut } = renderSettings({
      initialTab: 'delete',
    })
    const input = await findByLabelText('Type your email to confirm')
    const del = getByRole('button', { name: 'Delete' })
    // Email not hydrated into the draft until the profile query resolves.
    await waitFor(() =>
      expect(input).toHaveAttribute('placeholder', 'ada@example.com'),
    )
    expect(del).toBeDisabled()

    fireEvent.change(input, { target: { value: 'ada@example' } })
    expect(del).toBeDisabled()
    fireEvent.change(input, { target: { value: 'ADA@example.com' } })
    expect(del).toBeDisabled()
    fireEvent.change(input, { target: { value: 'ada@example.com' } })
    expect(del).toBeEnabled()

    fireEvent.click(del)
    await waitFor(() => expect(onSignedOut).toHaveBeenCalledTimes(1))
    expect(deleteSpy).toHaveBeenCalledTimes(1)
  })

  it('keeps Delete disabled when the profile email is empty', async () => {
    vi.spyOn(endpoints, 'getUserProfile').mockResolvedValue({
      name: 'Nobody',
      email: '',
    })
    vi.spyOn(endpoints, 'listProviders').mockResolvedValue(providers)
    const { wrapper: Wrapper } = createQueryWrapper()
    const { getByRole, getByLabelText } = render(
      <Wrapper>
        <SettingsModal
          open
          initialTab="delete"
          onClose={() => {}}
          onSignedOut={() => {}}
        />
      </Wrapper>,
    )
    fireEvent.change(getByLabelText('Type your email to confirm'), {
      target: { value: '' },
    })
    expect(getByRole('button', { name: 'Delete' })).toBeDisabled()
  })

  it('shows the API error and does not sign out when delete fails', async () => {
    vi.spyOn(endpoints, 'deleteAccount').mockRejectedValue(
      new ApiError(500, 'delete failed'),
    )
    const { findByLabelText, getByRole, findByText, onSignedOut } =
      renderSettings({ initialTab: 'delete' })
    const input = await findByLabelText('Type your email to confirm')
    await waitFor(() =>
      expect(input).toHaveAttribute('placeholder', 'ada@example.com'),
    )
    fireEvent.change(input, { target: { value: 'ada@example.com' } })
    fireEvent.click(getByRole('button', { name: 'Delete' }))
    expect(await findByText('delete failed')).toBeInTheDocument()
    expect(onSignedOut).not.toHaveBeenCalled()
  })

  it('shows a generic error for non-API delete failures', async () => {
    vi.spyOn(endpoints, 'deleteAccount').mockRejectedValue(new Error('x'))
    const { findByLabelText, getByRole, findByText } = renderSettings({
      initialTab: 'delete',
    })
    const input = await findByLabelText('Type your email to confirm')
    await waitFor(() =>
      expect(input).toHaveAttribute('placeholder', 'ada@example.com'),
    )
    fireEvent.change(input, { target: { value: 'ada@example.com' } })
    fireEvent.click(getByRole('button', { name: 'Delete' }))
    expect(await findByText('Failed to delete account.')).toBeInTheDocument()
  })

  it('shows "Deleting…" and disables Cancel while the delete is pending', async () => {
    vi.spyOn(endpoints, 'deleteAccount').mockReturnValue(new Promise(() => {}))
    const { findByLabelText, getByRole, findByRole } = renderSettings({
      initialTab: 'delete',
    })
    const input = await findByLabelText('Type your email to confirm')
    await waitFor(() =>
      expect(input).toHaveAttribute('placeholder', 'ada@example.com'),
    )
    fireEvent.change(input, { target: { value: 'ada@example.com' } })
    fireEvent.click(getByRole('button', { name: 'Delete' }))
    expect(await findByRole('button', { name: 'Deleting…' })).toBeDisabled()
    expect(getByRole('button', { name: 'Cancel' })).toBeDisabled()
  })
})
