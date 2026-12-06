import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { fireEvent, render, waitFor, within } from '@testing-library/react'
import AddServiceModal from '@/components/modals/AddServiceModal'
import * as endpoints from '@/api/endpoints'
import { ApiError } from '@/api/client'
import { queryKeys } from '@/api/queryKeys'
import { createQueryWrapper } from '../../queryWrapper'
import type {
  LinkedProvider,
  MonitorWithKey,
  SessionUser,
} from '@/types'

const PENDING_KEY = 'wemgo_pending_monitor'

const created: MonitorWithKey = {
  id: 'm-new',
  user_id: 'u1',
  name: 'prod-api',
  interval_sec: 300,
  grace_period: 3,
  status: 'pending',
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
  api_key: 'secret-key-abc',
}

function meFor(provider: string): SessionUser {
  return {
    user_id: 'u1',
    email: 'a@example.com',
    name: 'Alice',
    avatar_url: '',
    provider,
  }
}

function renderModal({
  provider = 'github',
  linked = [] as LinkedProvider['provider'][],
  onClose = vi.fn(),
  linkError,
  features = ['email', 'discord', 'slack'] as string[] | null,
}: {
  provider?: string
  linked?: LinkedProvider['provider'][]
  onClose?: () => void
  linkError?: string | null
  // null leaves the config unloaded, so it arrives from getConfig later.
  features?: string[] | null
} = {}) {
  const me = meFor(provider)
  vi.spyOn(endpoints, 'getMe').mockResolvedValue(me)
  const providers = linked.map((p) => ({ provider: p, provider_id: `${p}-1` }))
  vi.spyOn(endpoints, 'listProviders').mockResolvedValue(providers)
  const { wrapper: Wrapper, qc } = createQueryWrapper()
  qc.setQueryData(queryKeys.me, me)
  qc.setQueryData(queryKeys.providers, providers)
  if (features) qc.setQueryData(queryKeys.config, { features })
  const utils = render(
    <Wrapper>
      <AddServiceModal open onClose={onClose} linkError={linkError} />
    </Wrapper>,
  )
  const nameInput = utils.getByLabelText('Service Name') as HTMLInputElement
  const intervalInput = utils.getByLabelText(
    'Heartbeat Interval',
  ) as HTMLInputElement
  const graceInput = utils.getByLabelText(
    'Grace Period (missed intervals)',
  ) as HTMLInputElement
  return { ...utils, onClose, nameInput, intervalInput, graceInput, qc }
}

function typeInterval(input: HTMLElement, digits: string) {
  fireEvent.keyDown(input, { key: 'Delete' })
  for (const d of digits) fireEvent.keyDown(input, { key: d })
}

// jsdom logs "Not implemented: navigation" for real anchor clicks; stop the
// default action after React's handlers have run.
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

describe('AddServiceModal', () => {
  it('renders nothing when closed', () => {
    vi.spyOn(endpoints, 'getMe').mockResolvedValue(meFor('github'))
    vi.spyOn(endpoints, 'listProviders').mockResolvedValue([])
    const { wrapper: Wrapper } = createQueryWrapper()
    const { queryByRole } = render(
      <Wrapper>
        <AddServiceModal open={false} onClose={() => {}} />
      </Wrapper>,
    )
    expect(queryByRole('dialog')).not.toBeInTheDocument()
  })

  it('shows the form with default values', () => {
    const { getByRole, nameInput, intervalInput, graceInput } = renderModal()
    expect(getByRole('dialog', { name: 'Add monitor' })).toBeInTheDocument()
    expect(nameInput.value).toBe('')
    expect(intervalInput.value).toBe('00:05:00')
    expect(graceInput.value).toBe('3')
    expect(getByRole('button', { name: 'Create' })).toBeEnabled()
    expect(getByRole('button', { name: 'Cancel' })).toBeEnabled()
  })

  it.each([
    ['google', { email: true, discord: false, slack: false }],
    ['discord', { email: false, discord: true, slack: false }],
    ['github', { email: false, discord: false, slack: false }],
  ] as const)(
    'pre-checks the channel matching the %s sign-in provider',
    (provider, expected) => {
      vi.spyOn(endpoints, 'getDiscordChannels').mockResolvedValue([])
      vi.spyOn(endpoints, 'getConfig').mockResolvedValue({ features: ['email'] })
      const { getByRole } = renderModal({ provider })
      const check = (name: string) =>
        (getByRole('checkbox', { name }) as HTMLInputElement).checked
      expect({
        email: check('Email'),
        discord: check('Discord'),
        slack: check('Slack'),
      }).toEqual(expected)
    },
  )

  it('requires a service name', () => {
    const spy = vi.spyOn(endpoints, 'createServer')
    const { getByRole, getByText } = renderModal()
    fireEvent.click(getByRole('button', { name: 'Create' }))
    expect(getByText('Service name is required')).toBeInTheDocument()
    expect(spy).not.toHaveBeenCalled()
  })

  it.each([
    [['email'], ['Email']],
    [['discord'], ['Discord']],
    [['email', 'discord'], ['Email', 'Discord']],
    [['email', 'discord', 'slack'], ['Email', 'Discord', 'Slack']],
  ])('offers exactly the turned-on channels (features %j)', (features, labels) => {
    const { getAllByRole } = renderModal({ features })
    expect(getAllByRole('checkbox').map((c) => c.closest('label')?.textContent)).toEqual(labels)
  })

  it('checks Email instead of a default channel that is turned off', async () => {
    const spy = vi.spyOn(endpoints, 'createServer').mockResolvedValue(created)
    const { getByRole, nameInput } = renderModal({ provider: 'discord', features: ['email'] })
    expect(getByRole('checkbox', { name: 'Email' })).toBeChecked()
    fireEvent.change(nameInput, { target: { value: 'api' } })
    fireEvent.click(getByRole('button', { name: 'Create' }))
    await waitFor(() => expect(spy).toHaveBeenCalledTimes(1))
    expect(spy.mock.calls[0][0]).toMatchObject({
      notify_channels: ['email'],
      discord_channel_id: null,
    })
  })

  it('falls back to Discord when email is turned off', () => {
    const { getByRole, queryByRole } = renderModal({ provider: 'google', features: ['discord'] })
    expect(queryByRole('checkbox', { name: 'Email' })).not.toBeInTheDocument()
    expect(getByRole('checkbox', { name: 'Discord' })).toBeChecked()
  })

  it('pre-checks Discord for a Discord sign-up when Discord is on', () => {
    const { getByRole } = renderModal({ provider: 'discord', features: ['email', 'discord'] })
    expect(getByRole('checkbox', { name: 'Discord' })).toBeChecked()
    expect(getByRole('checkbox', { name: 'Email' })).not.toBeChecked()
  })

  it('offers no channels and cannot create until the config loads', async () => {
    let resolve: (v: { features: string[] }) => void = () => {}
    vi.spyOn(endpoints, 'getConfig').mockReturnValue(new Promise((r) => (resolve = r)))
    const spy = vi.spyOn(endpoints, 'createServer').mockResolvedValue(created)
    const { getByRole, queryAllByRole, findByRole, nameInput } = renderModal({
      provider: 'discord',
      features: null,
    })
    expect(queryAllByRole('checkbox')).toEqual([])
    fireEvent.change(nameInput, { target: { value: 'api' } })
    expect(getByRole('button', { name: 'Create' })).toBeDisabled()
    fireEvent.click(getByRole('button', { name: 'Create' }))
    expect(spy).not.toHaveBeenCalled()

    resolve({ features: ['email', 'discord'] })
    expect(await findByRole('checkbox', { name: 'Discord' })).toBeChecked()
    expect(getByRole('checkbox', { name: 'Email' })).not.toBeChecked()
    expect(getByRole('button', { name: 'Create' })).toBeEnabled()
  })

  it('treats a whitespace-only name as empty', () => {
    const spy = vi.spyOn(endpoints, 'createServer')
    const { getByRole, getByText, nameInput } = renderModal()
    fireEvent.change(nameInput, { target: { value: '   ' } })
    fireEvent.click(getByRole('button', { name: 'Create' }))
    expect(getByText('Service name is required')).toBeInTheDocument()
    expect(spy).not.toHaveBeenCalled()
  })

  it('rejects a zero interval', () => {
    const spy = vi.spyOn(endpoints, 'createServer')
    const { getByRole, getByText, nameInput, intervalInput } = renderModal()
    fireEvent.change(nameInput, { target: { value: 'api' } })
    fireEvent.keyDown(intervalInput, { key: 'Delete' })
    expect(intervalInput.value).toBe('00:00:00')
    fireEvent.click(getByRole('button', { name: 'Create' }))
    expect(
      getByText('Interval must be in HH:MM:SS format'),
    ).toBeInTheDocument()
    expect(spy).not.toHaveBeenCalled()
  })

  it('rejects an interval with minutes >= 60', () => {
    const spy = vi.spyOn(endpoints, 'createServer')
    const { getByRole, getByText, nameInput, intervalInput } = renderModal()
    fireEvent.change(nameInput, { target: { value: 'api' } })
    typeInterval(intervalInput, '9000')
    expect(intervalInput.value).toBe('00:90:00')
    fireEvent.click(getByRole('button', { name: 'Create' }))
    expect(
      getByText('Interval must be in HH:MM:SS format'),
    ).toBeInTheDocument()
    expect(spy).not.toHaveBeenCalled()
  })

  it.each(['0', '', '-2'])('rejects grace period %j', (grace) => {
    const spy = vi.spyOn(endpoints, 'createServer')
    const { getByRole, getByText, nameInput, graceInput } = renderModal()
    fireEvent.change(nameInput, { target: { value: 'api' } })
    fireEvent.change(graceInput, { target: { value: grace } })
    fireEvent.click(getByRole('button', { name: 'Create' }))
    expect(getByText('Grace period must be at least 1.')).toBeInTheDocument()
    expect(spy).not.toHaveBeenCalled()
  })

  it('clears a validation error once the form is valid', async () => {
    vi.spyOn(endpoints, 'createServer').mockResolvedValue(created)
    const { getByRole, queryByText, findByText, nameInput } = renderModal()
    fireEvent.click(getByRole('button', { name: 'Create' }))
    expect(queryByText('Service name is required')).toBeInTheDocument()
    fireEvent.change(nameInput, { target: { value: 'api' } })
    fireEvent.click(getByRole('button', { name: 'Create' }))
    await findByText('secret-key-abc')
    expect(queryByText('Service name is required')).not.toBeInTheDocument()
  })

  it('sends the trimmed form and shows the API key once', async () => {
    const spy = vi
      .spyOn(endpoints, 'createServer')
      .mockResolvedValue(created)
    const onClose = vi.fn()
    const {
      getByRole,
      queryByRole,
      findByText,
      getByText,
      nameInput,
      intervalInput,
      graceInput,
    } = renderModal({ provider: 'google', linked: ['google'], onClose })

    fireEvent.change(nameInput, { target: { value: '  prod-api  ' } })
    typeInterval(intervalInput, '13000')
    expect(intervalInput.value).toBe('01:30:00')
    fireEvent.change(graceInput, { target: { value: '2' } })
    fireEvent.click(getByRole('button', { name: 'Create' }))

    await waitFor(() => expect(spy).toHaveBeenCalledTimes(1))
    expect(spy.mock.calls[0][0]).toEqual({
      name: 'prod-api',
      interval_sec: 5400,
      grace_period: 2,
      notify_channels: ['email'],
      discord_channel_id: null,
      slack_workspace_id: null,
      slack_channel_id: null,
    })

    expect(await findByText('secret-key-abc')).toBeInTheDocument()
    // The heading shows the name as saved (trimmed), not as typed.
    expect(getByText('Service "prod-api" created')).toBeInTheDocument()
    expect(
      getByRole('heading', { name: /Service "\s*prod-api\s*" created/ }),
    ).toBeInTheDocument()
    expect(getByText(/won.t be shown again/)).toBeInTheDocument()
    expect(queryByRole('dialog', { name: 'Add monitor' })).toBeNull()
    expect(queryByRole('button', { name: 'Create' })).toBeNull()

    fireEvent.click(getByRole('button', { name: 'Done' }))
    expect(onClose).toHaveBeenCalledTimes(1)
  })

  it('Done resets the modal back to an empty form', async () => {
    vi.spyOn(endpoints, 'createServer').mockResolvedValue(created)
    const { getByRole, findByRole, nameInput, queryByText } = renderModal()
    fireEvent.change(nameInput, { target: { value: 'prod-api' } })
    fireEvent.click(getByRole('button', { name: 'Create' }))
    fireEvent.click(await findByRole('button', { name: 'Done' }))

    expect(getByRole('dialog', { name: 'Add monitor' })).toBeInTheDocument()
    expect(
      (getByRole('textbox', { name: 'Service Name' }) as HTMLInputElement)
        .value,
    ).toBe('')
    expect(queryByText('secret-key-abc')).not.toBeInTheDocument()
  })

  it('sends no channels when none are selected', async () => {
    const spy = vi
      .spyOn(endpoints, 'createServer')
      .mockResolvedValue(created)
    const { getByRole, nameInput } = renderModal({ provider: 'github' })
    fireEvent.change(nameInput, { target: { value: 'api' } })
    fireEvent.click(getByRole('button', { name: 'Create' }))
    await waitFor(() => expect(spy).toHaveBeenCalled())
    expect(spy.mock.calls[0][0].notify_channels).toEqual([])
  })

  it('shows the API error message when create fails', async () => {
    vi.spyOn(endpoints, 'createServer').mockRejectedValue(
      new ApiError(403, 'monitor limit reached'),
    )
    const { getByRole, findByText, nameInput } = renderModal()
    fireEvent.change(nameInput, { target: { value: 'api' } })
    fireEvent.click(getByRole('button', { name: 'Create' }))
    expect(await findByText('monitor limit reached')).toBeInTheDocument()
    expect(getByRole('dialog', { name: 'Add monitor' })).toBeInTheDocument()
  })

  it('shows a generic message for non-API errors', async () => {
    vi.spyOn(endpoints, 'createServer').mockRejectedValue(
      new TypeError('network down'),
    )
    const { getByRole, findByText, nameInput } = renderModal()
    fireEvent.change(nameInput, { target: { value: 'api' } })
    fireEvent.click(getByRole('button', { name: 'Create' }))
    expect(await findByText('Failed to create service.')).toBeInTheDocument()
  })

  it('disables both buttons while the create is pending', async () => {
    vi.spyOn(endpoints, 'createServer').mockReturnValue(
      new Promise<MonitorWithKey>(() => {}),
    )
    const { getByRole, findByRole, nameInput } = renderModal()
    fireEvent.change(nameInput, { target: { value: 'api' } })
    fireEvent.click(getByRole('button', { name: 'Create' }))
    expect(await findByRole('button', { name: 'Creating…' })).toBeDisabled()
    expect(getByRole('button', { name: 'Cancel' })).toBeDisabled()
  })

  it('Cancel closes and resets the form', () => {
    const onClose = vi.fn()
    const { getByRole, queryByText, nameInput, graceInput } = renderModal({
      onClose,
    })
    fireEvent.change(nameInput, { target: { value: 'half-typed' } })
    fireEvent.change(graceInput, { target: { value: '0' } })
    fireEvent.click(getByRole('button', { name: 'Create' }))
    expect(queryByText('Grace period must be at least 1.')).toBeInTheDocument()

    fireEvent.click(getByRole('button', { name: 'Cancel' }))
    expect(onClose).toHaveBeenCalledTimes(1)
    expect(nameInput.value).toBe('')
    expect(graceInput.value).toBe('3')
    expect(queryByText('Grace period must be at least 1.')).toBeNull()
  })

  it('Escape closes and resets the form', () => {
    const onClose = vi.fn()
    const { nameInput, intervalInput } = renderModal({ onClose })
    fireEvent.change(nameInput, { target: { value: 'half-typed' } })
    typeInterval(intervalInput, '30')
    fireEvent.keyDown(window, { key: 'Escape' })
    expect(onClose).toHaveBeenCalledTimes(1)
    expect(nameInput.value).toBe('')
    expect(intervalInput.value).toBe('00:05:00')
  })

  it('shows a message when the OAuth link was taken by another user', () => {
    const { getByText } = renderModal({ linkError: 'provider_taken' })
    expect(
      getByText('That account is already linked to a different user.'),
    ).toBeInTheDocument()
  })

  it('ignores unknown link errors', () => {
    const { queryByText } = renderModal({ linkError: 'something_else' })
    expect(queryByText(/already linked/)).toBeNull()
  })

  describe('email channel', () => {
    it('offers Connect Google when Google is not linked and stashes the form', () => {
      const { getByRole, nameInput } = renderModal({ provider: 'github' })
      fireEvent.click(getByRole('checkbox', { name: 'Email' }))
      const link = getByRole('link', { name: /Connect Google/ })
      expect(link).toHaveAttribute('href', '/auth/google?return_to=monitors')

      fireEvent.change(nameInput, { target: { value: 'db' } })
      fireEvent.click(link)
      expect(JSON.parse(sessionStorage.getItem(PENDING_KEY)!)).toEqual({
        add: true,
        editId: null,
        name: 'db',
        channel: 'google',
      })
    })

    it('hides Connect Google once Google is linked', () => {
      const { queryByRole } = renderModal({
        provider: 'google',
        linked: ['google'],
      })
      expect(queryByRole('link', { name: /Connect Google/ })).toBeNull()
    })
  })

  describe('resuming after an OAuth redirect', () => {
    it.each([
      ['discord', 'Discord'],
      ['slack', 'Slack'],
      ['google', 'Email'],
    ] as const)(
      'restores the name and checks %s from the stash',
      (channel, label) => {
        vi.spyOn(endpoints, 'getDiscordChannels').mockResolvedValue([])
        vi.spyOn(endpoints, 'getSlackWorkspaces').mockResolvedValue([])
        vi.spyOn(endpoints, 'getConfig').mockResolvedValue({ features: ['email'] })
        sessionStorage.setItem(
          PENDING_KEY,
          JSON.stringify({ add: true, name: 'from-oauth', channel }),
        )
        const { getByRole, nameInput } = renderModal({ provider: 'github' })
        expect(nameInput.value).toBe('from-oauth')
        expect(getByRole('checkbox', { name: label })).toBeChecked()
        expect(sessionStorage.getItem(PENDING_KEY)).toBeNull()
      },
    )
  })

  describe('discord channel', () => {
    beforeEach(() => {
      vi.spyOn(endpoints, 'getConfig').mockResolvedValue({ features: ['email'] })
      vi.spyOn(endpoints, 'getDiscordChannels').mockResolvedValue([
        {
          guild: { id: 'g1', name: 'Ops Guild', icon: '' },
          channels: [
            { id: 'c1', name: 'alerts', type: 0, position: 0 },
            { id: 'c2', name: 'general', type: 0, position: 1 },
          ],
        },
      ])
    })

    it('sends the picked Discord channel', async () => {
      const spy = vi
        .spyOn(endpoints, 'createServer')
        .mockResolvedValue(created)
      const { getByRole, findByRole, getAllByRole, nameInput } = renderModal({
        provider: 'discord',
      })
      fireEvent.change(nameInput, { target: { value: 'api' } })
      await findByRole('option', { name: 'Ops Guild' })
      fireEvent.change(getAllByRole('combobox')[0], {
        target: { value: 'g1' },
      })
      fireEvent.change(getAllByRole('combobox')[1], {
        target: { value: 'c1' },
      })
      fireEvent.click(getByRole('button', { name: 'Create' }))

      await waitFor(() => expect(spy).toHaveBeenCalled())
      expect(spy.mock.calls[0][0]).toMatchObject({
        notify_channels: ['discord'],
        discord_channel_id: 'c1',
        slack_workspace_id: null,
        slack_channel_id: null,
      })
    })

    it('drops the Discord channel when Discord is unchecked', async () => {
      const spy = vi
        .spyOn(endpoints, 'createServer')
        .mockResolvedValue(created)
      const { getByRole, findByRole, getAllByRole, nameInput } = renderModal({
        provider: 'discord',
      })
      fireEvent.change(nameInput, { target: { value: 'api' } })
      await findByRole('option', { name: 'Ops Guild' })
      fireEvent.change(getAllByRole('combobox')[0], {
        target: { value: 'g1' },
      })
      fireEvent.change(getAllByRole('combobox')[1], {
        target: { value: 'c2' },
      })
      fireEvent.click(getByRole('checkbox', { name: 'Discord' }))
      fireEvent.click(getByRole('button', { name: 'Create' }))

      await waitFor(() => expect(spy).toHaveBeenCalled())
      expect(spy.mock.calls[0][0]).toMatchObject({
        notify_channels: [],
        discord_channel_id: null,
      })
    })
  })

  describe('slack channel', () => {
    beforeEach(() => {
      vi.spyOn(endpoints, 'getSlackWorkspaces').mockResolvedValue([
        {
          id: 'w-row',
          team_id: 'T123',
          team_name: 'Acme',
          created_at: '2026-01-01T00:00:00Z',
        },
      ])
      vi.spyOn(endpoints, 'getSlackChannels').mockResolvedValue({
        installed: true,
        channels: [{ id: 'C0123456789', name: 'ops' }],
      })
    })

    it('sends the picked Slack workspace and channel', async () => {
      const spy = vi
        .spyOn(endpoints, 'createServer')
        .mockResolvedValue(created)
      const { getByRole, findByRole, getAllByRole, nameInput } = renderModal()
      fireEvent.change(nameInput, { target: { value: 'api' } })
      fireEvent.click(getByRole('checkbox', { name: 'Slack' }))

      await findByRole('option', { name: 'Acme' })
      fireEvent.change(getAllByRole('combobox')[0], {
        target: { value: 'T123' },
      })
      await findByRole('option', { name: '# ops' })
      fireEvent.change(getAllByRole('combobox')[1], {
        target: { value: 'C0123456789' },
      })
      fireEvent.click(getByRole('button', { name: 'Create' }))

      await waitFor(() => expect(spy).toHaveBeenCalled())
      expect(spy.mock.calls[0][0]).toMatchObject({
        notify_channels: ['slack'],
        discord_channel_id: null,
        slack_workspace_id: 'T123',
        slack_channel_id: 'C0123456789',
      })
    })

    it('sends every checked channel in a stable order', async () => {
      vi.spyOn(endpoints, 'getConfig').mockResolvedValue({ features: ['email'] })
      vi.spyOn(endpoints, 'getDiscordChannels').mockResolvedValue([])
      const spy = vi
        .spyOn(endpoints, 'createServer')
        .mockResolvedValue(created)
      const { getByRole, nameInput } = renderModal({
        provider: 'google',
        linked: ['google'],
      })
      fireEvent.change(nameInput, { target: { value: 'api' } })
      fireEvent.click(getByRole('checkbox', { name: 'Slack' }))
      fireEvent.click(getByRole('checkbox', { name: 'Discord' }))
      fireEvent.click(getByRole('button', { name: 'Create' }))

      await waitFor(() => expect(spy).toHaveBeenCalled())
      expect(spy.mock.calls[0][0].notify_channels).toEqual([
        'email',
        'discord',
        'slack',
      ])
    })
  })

  it('keeps the result phase inside the same dialog', async () => {
    vi.spyOn(endpoints, 'createServer').mockResolvedValue(created)
    const { getByRole, findByText, nameInput } = renderModal()
    fireEvent.change(nameInput, { target: { value: 'prod-api' } })
    fireEvent.click(getByRole('button', { name: 'Create' }))
    await findByText('secret-key-abc')
    const dialog = getByRole('dialog')
    expect(within(dialog).getByText('API Key')).toBeInTheDocument()
    expect(within(dialog).getByRole('button', { name: 'Copy' })).toBeVisible()
  })
})
