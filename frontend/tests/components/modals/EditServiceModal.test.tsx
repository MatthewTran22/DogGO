import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { fireEvent, render, waitFor } from '@testing-library/react'
import EditServiceModal from '@/components/modals/EditServiceModal'
import * as endpoints from '@/api/endpoints'
import { ApiError } from '@/api/client'
import { queryKeys } from '@/api/queryKeys'
import { createQueryWrapper } from '../../queryWrapper'
import type { LinkedProvider, Monitor } from '@/types'

const PENDING_KEY = 'wemgo_pending_monitor'

const monitor: Monitor = {
  id: 'm1',
  user_id: 'u1',
  name: 'web',
  interval_sec: 3723,
  grace_period: 4,
  status: 'active',
  last_ping_at: null,
  due_at: null,
  deadline_at: null,
  created_at: '2026-04-01T00:00:00Z',
  notify_email: true,
  notify_discord: false,
  discord_channel_id: null,
  notify_slack: false,
  slack_channel_id: null,
  slack_workspace_id: null,
  slack_workspace_name: null,
}

function renderModal({
  service = monitor as Monitor | null,
  linked = ['google'] as LinkedProvider['provider'][],
  onClose = vi.fn(),
  linkError,
  features = ['email', 'discord', 'slack'] as string[] | null,
}: {
  service?: Monitor | null
  linked?: LinkedProvider['provider'][]
  onClose?: () => void
  linkError?: string | null
  // null leaves the config unloaded.
  features?: string[] | null
} = {}) {
  const providers = linked.map((p) => ({ provider: p, provider_id: `${p}-1` }))
  vi.spyOn(endpoints, 'listProviders').mockResolvedValue(providers)
  const { wrapper: Wrapper, qc } = createQueryWrapper()
  qc.setQueryData(queryKeys.providers, providers)
  if (features) qc.setQueryData(queryKeys.config, { features })
  const utils = render(
    <Wrapper>
      <EditServiceModal
        open
        onClose={onClose}
        service={service}
        linkError={linkError}
      />
    </Wrapper>,
  )
  return {
    ...utils,
    onClose,
    nameInput: utils.getByLabelText('Service Name') as HTMLInputElement,
    intervalInput: utils.getByLabelText(
      'Heartbeat Interval',
    ) as HTMLInputElement,
    graceInput: utils.getByLabelText(
      'Grace Period (missed intervals)',
    ) as HTMLInputElement,
  }
}

function typeInterval(input: HTMLElement, digits: string) {
  fireEvent.keyDown(input, { key: 'Delete' })
  for (const d of digits) fireEvent.keyDown(input, { key: d })
}

function blockNavigation(e: Event) {
  e.preventDefault()
}

beforeEach(() => {
  sessionStorage.clear()
  window.addEventListener('click', blockNavigation)
})

afterEach(() => {
  window.removeEventListener('click', blockNavigation)
  sessionStorage.clear()
})

describe('EditServiceModal', () => {
  it('renders nothing when closed', () => {
    vi.spyOn(endpoints, 'listProviders').mockResolvedValue([])
    const { wrapper: Wrapper } = createQueryWrapper()
    const { queryByRole } = render(
      <Wrapper>
        <EditServiceModal open={false} onClose={() => {}} service={monitor} />
      </Wrapper>,
    )
    expect(queryByRole('dialog')).not.toBeInTheDocument()
  })

  it('prefills the form from the service', () => {
    const { getByRole, nameInput, intervalInput, graceInput } = renderModal()
    expect(getByRole('dialog', { name: 'Edit Service' })).toBeInTheDocument()
    expect(nameInput.value).toBe('web')
    expect(intervalInput.value).toBe('01:02:03')
    expect(graceInput.value).toBe('4')
    expect(getByRole('checkbox', { name: 'Email' })).toBeChecked()
    expect(getByRole('checkbox', { name: 'Discord' })).not.toBeChecked()
    expect(getByRole('checkbox', { name: 'Slack' })).not.toBeChecked()
  })

  it('saves the unchanged service with the same values', async () => {
    const spy = vi.spyOn(endpoints, 'updateServer').mockResolvedValue(monitor)
    const onClose = vi.fn()
    const { getByRole } = renderModal({ onClose })
    fireEvent.click(getByRole('button', { name: 'Save' }))
    await waitFor(() => expect(onClose).toHaveBeenCalledTimes(1))
    expect(spy).toHaveBeenCalledWith('m1', {
      name: 'web',
      interval_sec: 3723,
      grace_period: 4,
      notify_channels: ['email'],
      discord_channel_id: null,
      slack_workspace_id: null,
      slack_channel_id: null,
    })
  })

  it('sends edited, trimmed values', async () => {
    const spy = vi.spyOn(endpoints, 'updateServer').mockResolvedValue(monitor)
    const { getByRole, nameInput, intervalInput, graceInput } = renderModal()
    fireEvent.change(nameInput, { target: { value: '  web-2  ' } })
    typeInterval(intervalInput, '45')
    fireEvent.change(graceInput, { target: { value: '7' } })
    fireEvent.click(getByRole('checkbox', { name: 'Email' }))
    fireEvent.click(getByRole('button', { name: 'Save' }))
    await waitFor(() => expect(spy).toHaveBeenCalled())
    expect(spy.mock.calls[0]).toEqual([
      'm1',
      {
        name: 'web-2',
        interval_sec: 45,
        grace_period: 7,
        notify_channels: [],
        discord_channel_id: null,
        slack_workspace_id: null,
        slack_channel_id: null,
      },
    ])
  })

  it('keeps existing Discord and Slack targets when those channels stay on', async () => {
    vi.spyOn(endpoints, 'getConfig').mockResolvedValue({ features: ['email'] })
    vi.spyOn(endpoints, 'getDiscordChannels').mockResolvedValue([])
    vi.spyOn(endpoints, 'getSlackWorkspaces').mockResolvedValue([])
    const spy = vi.spyOn(endpoints, 'updateServer').mockResolvedValue(monitor)
    const { getByRole } = renderModal({
      service: {
        ...monitor,
        notify_email: false,
        notify_discord: true,
        discord_channel_id: '111',
        notify_slack: true,
        slack_workspace_id: 'T1',
        slack_channel_id: 'C0123456789',
      },
    })
    expect(getByRole('checkbox', { name: 'Email' })).not.toBeChecked()
    fireEvent.click(getByRole('button', { name: 'Save' }))
    await waitFor(() => expect(spy).toHaveBeenCalled())
    expect(spy.mock.calls[0][1]).toMatchObject({
      notify_channels: ['discord', 'slack'],
      discord_channel_id: '111',
      slack_workspace_id: 'T1',
      slack_channel_id: 'C0123456789',
    })
  })

  it('hides a channel that was turned off and drops it on save', async () => {
    const spy = vi.spyOn(endpoints, 'updateServer').mockResolvedValue(monitor)
    const { getByRole, queryByRole } = renderModal({
      features: ['email', 'discord'],
      service: {
        ...monitor,
        notify_email: true,
        notify_slack: true,
        slack_workspace_id: 'T1',
        slack_channel_id: 'C0123456789',
      },
    })
    expect(queryByRole('checkbox', { name: 'Slack' })).not.toBeInTheDocument()
    expect(getByRole('checkbox', { name: 'Discord' })).toBeInTheDocument()
    fireEvent.click(getByRole('button', { name: 'Save' }))
    await waitFor(() => expect(spy).toHaveBeenCalled())
    expect(spy.mock.calls[0][1]).toMatchObject({
      notify_channels: ['email'],
      slack_workspace_id: null,
      slack_channel_id: null,
    })
  })

  it('opens a Slack-only monitor with Email checked when Slack is off, and saves email', async () => {
    const spy = vi.spyOn(endpoints, 'updateServer').mockResolvedValue(monitor)
    const { getByRole } = renderModal({
      features: ['email', 'discord'],
      service: {
        ...monitor,
        notify_email: false,
        notify_discord: false,
        notify_slack: true,
        slack_workspace_id: 'T1',
        slack_channel_id: 'C0123456789',
      },
    })
    expect(getByRole('checkbox', { name: 'Email' })).toBeChecked()
    expect(getByRole('checkbox', { name: 'Discord' })).not.toBeChecked()
    fireEvent.click(getByRole('button', { name: 'Save' }))
    await waitFor(() => expect(spy).toHaveBeenCalled())
    expect(spy.mock.calls[0][1]).toMatchObject({
      notify_channels: ['email'],
      slack_workspace_id: null,
      slack_channel_id: null,
    })
  })

  it('opens an email-only monitor with Discord checked when email is off', async () => {
    const spy = vi.spyOn(endpoints, 'updateServer').mockResolvedValue(monitor)
    const { getByRole, queryByRole } = renderModal({
      features: ['discord'],
      service: { ...monitor, notify_email: true, notify_discord: false, notify_slack: false },
    })
    expect(queryByRole('checkbox', { name: 'Email' })).not.toBeInTheDocument()
    expect(getByRole('checkbox', { name: 'Discord' })).toBeChecked()
    fireEvent.click(getByRole('button', { name: 'Save' }))
    await waitFor(() => expect(spy).toHaveBeenCalled())
    expect(spy.mock.calls[0][1]).toMatchObject({ notify_channels: ['discord'] })
  })

  it('cannot save until the config loads', () => {
    vi.spyOn(endpoints, 'getConfig').mockReturnValue(new Promise(() => {}))
    const spy = vi.spyOn(endpoints, 'updateServer')
    const { getByRole, queryAllByRole } = renderModal({ features: null })
    expect(queryAllByRole('checkbox')).toEqual([])
    expect(getByRole('button', { name: 'Save' })).toBeDisabled()
    fireEvent.click(getByRole('button', { name: 'Save' }))
    expect(spy).not.toHaveBeenCalled()
  })

  it('clears Discord and Slack targets when those channels are unchecked', async () => {
    vi.spyOn(endpoints, 'getConfig').mockResolvedValue({ features: ['email'] })
    vi.spyOn(endpoints, 'getDiscordChannels').mockResolvedValue([])
    vi.spyOn(endpoints, 'getSlackWorkspaces').mockResolvedValue([])
    const spy = vi.spyOn(endpoints, 'updateServer').mockResolvedValue(monitor)
    const { getByRole } = renderModal({
      service: {
        ...monitor,
        notify_discord: true,
        discord_channel_id: '111',
        notify_slack: true,
        slack_workspace_id: 'T1',
        slack_channel_id: 'C0123456789',
      },
    })
    fireEvent.click(getByRole('checkbox', { name: 'Discord' }))
    fireEvent.click(getByRole('checkbox', { name: 'Slack' }))
    fireEvent.click(getByRole('button', { name: 'Save' }))
    await waitFor(() => expect(spy).toHaveBeenCalled())
    expect(spy.mock.calls[0][1]).toMatchObject({
      notify_channels: ['email'],
      discord_channel_id: null,
      slack_workspace_id: null,
      slack_channel_id: null,
    })
  })

  it('sends a newly picked Slack channel', async () => {
    vi.spyOn(endpoints, 'getSlackWorkspaces').mockResolvedValue([
      {
        id: 'w',
        team_id: 'T9',
        team_name: 'Acme',
        created_at: '2026-01-01T00:00:00Z',
      },
    ])
    vi.spyOn(endpoints, 'getSlackChannels').mockResolvedValue({
      installed: true,
      channels: [{ id: 'C9999999999', name: 'pager' }],
    })
    const spy = vi.spyOn(endpoints, 'updateServer').mockResolvedValue(monitor)
    const { getByRole, findByRole, getAllByRole } = renderModal()
    fireEvent.click(getByRole('checkbox', { name: 'Slack' }))
    await findByRole('option', { name: 'Acme' })
    fireEvent.change(getAllByRole('combobox')[0], { target: { value: 'T9' } })
    await findByRole('option', { name: '# pager' })
    fireEvent.change(getAllByRole('combobox')[1], {
      target: { value: 'C9999999999' },
    })
    fireEvent.click(getByRole('button', { name: 'Save' }))
    await waitFor(() => expect(spy).toHaveBeenCalled())
    expect(spy.mock.calls[0][1]).toMatchObject({
      notify_channels: ['email', 'slack'],
      slack_workspace_id: 'T9',
      slack_channel_id: 'C9999999999',
    })
  })

  it('sends a newly picked Discord channel', async () => {
    vi.spyOn(endpoints, 'getConfig').mockResolvedValue({ features: ['email'] })
    vi.spyOn(endpoints, 'getDiscordChannels').mockResolvedValue([
      {
        guild: { id: 'g1', name: 'Ops Guild', icon: '' },
        channels: [{ id: '222', name: 'alerts', type: 0, position: 0 }],
      },
    ])
    const spy = vi.spyOn(endpoints, 'updateServer').mockResolvedValue(monitor)
    const { getByRole, findByRole, getAllByRole } = renderModal()
    fireEvent.click(getByRole('checkbox', { name: 'Discord' }))
    await findByRole('option', { name: 'Ops Guild' })
    fireEvent.change(getAllByRole('combobox')[0], { target: { value: 'g1' } })
    fireEvent.change(getAllByRole('combobox')[1], { target: { value: '222' } })
    fireEvent.click(getByRole('button', { name: 'Save' }))
    await waitFor(() => expect(spy).toHaveBeenCalled())
    expect(spy.mock.calls[0][1]).toMatchObject({
      notify_channels: ['email', 'discord'],
      discord_channel_id: '222',
    })
  })

  it('requires a service name', () => {
    const spy = vi.spyOn(endpoints, 'updateServer')
    const { getByRole, getByText, nameInput } = renderModal()
    fireEvent.change(nameInput, { target: { value: '  ' } })
    fireEvent.click(getByRole('button', { name: 'Save' }))
    expect(getByText('Service name is required')).toBeInTheDocument()
    expect(spy).not.toHaveBeenCalled()
  })

  it('rejects an invalid interval', () => {
    const spy = vi.spyOn(endpoints, 'updateServer')
    const { getByRole, getByText, intervalInput } = renderModal()
    typeInterval(intervalInput, '99')
    expect(intervalInput.value).toBe('00:00:99')
    fireEvent.click(getByRole('button', { name: 'Save' }))
    expect(
      getByText('Interval must be in HH:MM:SS format'),
    ).toBeInTheDocument()
    expect(spy).not.toHaveBeenCalled()
  })

  it.each(['0', ''])('rejects grace period %j', (grace) => {
    const spy = vi.spyOn(endpoints, 'updateServer')
    const { getByRole, getByText, graceInput } = renderModal()
    fireEvent.change(graceInput, { target: { value: grace } })
    fireEvent.click(getByRole('button', { name: 'Save' }))
    expect(getByText('Grace period must be at least 1.')).toBeInTheDocument()
    expect(spy).not.toHaveBeenCalled()
  })

  it('shows the API error and stays open on failure', async () => {
    vi.spyOn(endpoints, 'updateServer').mockRejectedValue(
      new ApiError(400, 'interval too short'),
    )
    const onClose = vi.fn()
    const { getByRole, findByText } = renderModal({ onClose })
    fireEvent.click(getByRole('button', { name: 'Save' }))
    expect(await findByText('interval too short')).toBeInTheDocument()
    expect(onClose).not.toHaveBeenCalled()
  })

  it('shows a generic message for non-API errors', async () => {
    vi.spyOn(endpoints, 'updateServer').mockRejectedValue(new Error('boom'))
    const { getByRole, findByText } = renderModal()
    fireEvent.click(getByRole('button', { name: 'Save' }))
    expect(await findByText('Failed to save changes.')).toBeInTheDocument()
  })

  it('disables both buttons while saving', async () => {
    vi.spyOn(endpoints, 'updateServer').mockReturnValue(
      new Promise<Monitor>(() => {}),
    )
    const { getByRole, findByRole } = renderModal()
    fireEvent.click(getByRole('button', { name: 'Save' }))
    expect(await findByRole('button', { name: 'Saving…' })).toBeDisabled()
    expect(getByRole('button', { name: 'Cancel' })).toBeDisabled()
  })

  it('Cancel and Escape call onClose without saving', () => {
    const spy = vi.spyOn(endpoints, 'updateServer')
    const onClose = vi.fn()
    const { getByRole } = renderModal({ onClose })
    fireEvent.click(getByRole('button', { name: 'Cancel' }))
    fireEvent.keyDown(window, { key: 'Escape' })
    expect(onClose).toHaveBeenCalledTimes(2)
    expect(spy).not.toHaveBeenCalled()
  })

  it('shows a message when the OAuth link was taken by another user', () => {
    const { getByText } = renderModal({ linkError: 'provider_taken' })
    expect(
      getByText('That account is already linked to a different user.'),
    ).toBeInTheDocument()
  })

  it('ignores unknown link errors', () => {
    const { queryByText } = renderModal({ linkError: 'nope' })
    expect(queryByText(/already linked/)).toBeNull()
  })

  describe('without a service', () => {
    it('falls back to defaults and disables Save', () => {
      const spy = vi.spyOn(endpoints, 'updateServer')
      const { getByRole, nameInput, intervalInput, graceInput } = renderModal({
        service: null,
      })
      expect(nameInput.value).toBe('')
      expect(intervalInput.value).toBe('00:05:00')
      expect(graceInput.value).toBe('3')
      expect(getByRole('checkbox', { name: 'Email' })).toBeChecked()
      const save = getByRole('button', { name: 'Save' })
      expect(save).toBeDisabled()
      fireEvent.click(save)
      expect(spy).not.toHaveBeenCalled()
    })

    it('Connect Google does not stash anything', () => {
      const { getByRole } = renderModal({ service: null, linked: [] })
      fireEvent.click(getByRole('link', { name: /Connect Google/ }))
      expect(sessionStorage.getItem(PENDING_KEY)).toBeNull()
    })
  })

  describe('email channel', () => {
    it('offers Connect Google when Google is not linked and stashes the edit', () => {
      const { getByRole, nameInput } = renderModal({ linked: ['github'] })
      const link = getByRole('link', { name: /Connect Google/ })
      expect(link).toHaveAttribute('href', '/auth/google?return_to=monitors')
      fireEvent.change(nameInput, { target: { value: 'renamed' } })
      fireEvent.click(link)
      expect(JSON.parse(sessionStorage.getItem(PENDING_KEY)!)).toEqual({
        add: false,
        editId: 'm1',
        name: 'renamed',
        channel: 'google',
      })
    })

    it('hides Connect Google when Google is linked', () => {
      const { queryByRole } = renderModal({ linked: ['google'] })
      expect(queryByRole('link', { name: /Connect Google/ })).toBeNull()
    })

    it('hides Connect Google when email is off', () => {
      const { getByRole, queryByRole } = renderModal({ linked: [] })
      fireEvent.click(getByRole('checkbox', { name: 'Email' }))
      expect(queryByRole('link', { name: /Connect Google/ })).toBeNull()
    })
  })

  describe('resuming after an OAuth redirect', () => {
    const offService: Monitor = {
      ...monitor,
      notify_email: false,
      notify_discord: false,
      notify_slack: false,
    }

    it.each([
      ['discord', 'Discord'],
      ['slack', 'Slack'],
      ['google', 'Email'],
    ] as const)(
      'checks %s when the stash targets this service',
      (channel, label) => {
        vi.spyOn(endpoints, 'getConfig').mockResolvedValue({ features: ['email'] })
        vi.spyOn(endpoints, 'getDiscordChannels').mockResolvedValue([])
        vi.spyOn(endpoints, 'getSlackWorkspaces').mockResolvedValue([])
        sessionStorage.setItem(
          PENDING_KEY,
          JSON.stringify({ add: false, editId: 'm1', name: 'web', channel }),
        )
        const { getByRole } = renderModal({ service: offService })
        expect(getByRole('checkbox', { name: label })).toBeChecked()
        expect(sessionStorage.getItem(PENDING_KEY)).toBeNull()
      },
    )

    it('ignores a stash for a different service and leaves it in place', () => {
      const stash = JSON.stringify({
        add: false,
        editId: 'other',
        name: 'x',
        channel: 'discord',
      })
      sessionStorage.setItem(PENDING_KEY, stash)
      const { getByRole } = renderModal({ service: offService })
      expect(getByRole('checkbox', { name: 'Discord' })).not.toBeChecked()
      expect(sessionStorage.getItem(PENDING_KEY)).toBe(stash)
    })

    it('ignores an add-flow stash', () => {
      sessionStorage.setItem(
        PENDING_KEY,
        JSON.stringify({ add: true, editId: null, channel: 'slack' }),
      )
      const { getByRole } = renderModal({ service: offService })
      expect(getByRole('checkbox', { name: 'Slack' })).not.toBeChecked()
      expect(sessionStorage.getItem(PENDING_KEY)).not.toBeNull()
    })
  })
})
