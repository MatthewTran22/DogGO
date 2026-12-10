import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { fireEvent, render, waitFor } from '@testing-library/react'
import MonitorForm from '@/components/modals/MonitorForm'
import {
  startingValues,
  useMonitorForm,
  type MonitorFormStart,
} from '@/components/modals/useMonitorForm'
import * as endpoints from '@/api/endpoints'
import { ApiError } from '@/api/client'
import { queryKeys } from '@/api/queryKeys'
import { createQueryWrapper } from '../../queryWrapper'
import type { LinkedProvider, Monitor, ServerRequest } from '@/types'

// Shared Add/Edit Monitor form behaviour, tested through a bare harness that
// stands in for a shell: it reports the validated body instead of sending it.
// Shell wiring (mutations, success steps) lives in the Add/Edit suites.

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

const addStart = (signInProvider = 'github'): MonitorFormStart => ({ mode: 'add', signInProvider })
const editStart = (m: Monitor | null = monitor): MonitorFormStart => ({ mode: 'edit', monitor: m })

type HarnessProps = {
  start: MonitorFormStart
  linkError?: string | null
  error?: unknown
  isPending?: boolean
  onSubmit: (body: ServerRequest) => void
}

function Harness({ start, linkError, error = null, isPending = false, onSubmit }: HarnessProps) {
  const form = useMonitorForm(start, linkError)
  return (
    <MonitorForm
      form={form}
      idPrefix="srv"
      isPending={isPending}
      error={error}
      errorFallback="Failed generically."
      submitLabel="Submit"
      pendingLabel="Submitting…"
      onSubmit={onSubmit}
      onCancel={() => {}}
    />
  )
}

function renderForm({
  start = addStart(),
  linked = [] as LinkedProvider['provider'][],
  linkError,
  error,
  isPending,
  features = ['email', 'discord', 'slack'] as string[] | null,
}: {
  start?: MonitorFormStart
  linked?: LinkedProvider['provider'][]
  linkError?: string | null
  error?: unknown
  isPending?: boolean
  // null leaves the config unloaded, so it arrives from getConfig later.
  features?: string[] | null
} = {}) {
  const onSubmit = vi.fn<(body: ServerRequest) => void>()
  const providers = linked.map((p) => ({ provider: p, provider_id: `${p}-1` }))
  vi.spyOn(endpoints, 'listProviders').mockResolvedValue(providers)
  const { wrapper: Wrapper, qc } = createQueryWrapper()
  qc.setQueryData(queryKeys.providers, providers)
  if (features) qc.setQueryData(queryKeys.config, { features })
  const utils = render(
    <Wrapper>
      <Harness
        start={start}
        linkError={linkError}
        error={error}
        isPending={isPending}
        onSubmit={onSubmit}
      />
    </Wrapper>,
  )
  const submit = () => fireEvent.click(utils.getByRole('button', { name: 'Submit' }))
  return {
    ...utils,
    onSubmit,
    submit,
    nameInput: utils.getByLabelText('Service Name') as HTMLInputElement,
    intervalInput: utils.getByLabelText('Heartbeat Interval') as HTMLInputElement,
    graceInput: utils.getByLabelText('Grace Period (missed intervals)') as HTMLInputElement,
  }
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

describe('MonitorForm validation', () => {
  it('requires a name', () => {
    const { submit, getByText, onSubmit } = renderForm()
    submit()
    expect(getByText('Service name is required')).toBeInTheDocument()
    expect(onSubmit).not.toHaveBeenCalled()
  })

  it('treats a whitespace-only name as empty', () => {
    const { submit, getByText, nameInput, onSubmit } = renderForm({ start: editStart() })
    fireEvent.change(nameInput, { target: { value: '   ' } })
    submit()
    expect(getByText('Service name is required')).toBeInTheDocument()
    expect(onSubmit).not.toHaveBeenCalled()
  })

  it('rejects a zero interval', () => {
    const { submit, getByText, nameInput, intervalInput, onSubmit } = renderForm()
    fireEvent.change(nameInput, { target: { value: 'api' } })
    fireEvent.keyDown(intervalInput, { key: 'Delete' })
    expect(intervalInput.value).toBe('00:00:00')
    submit()
    expect(getByText('Interval must be in HH:MM:SS format')).toBeInTheDocument()
    expect(onSubmit).not.toHaveBeenCalled()
  })

  it.each([
    ['9000', '00:90:00'],
    ['99', '00:00:99'],
  ])('rejects out-of-range interval digits %s', (digits, shown) => {
    const { submit, getByText, nameInput, intervalInput, onSubmit } = renderForm()
    fireEvent.change(nameInput, { target: { value: 'api' } })
    typeInterval(intervalInput, digits)
    expect(intervalInput.value).toBe(shown)
    submit()
    expect(getByText('Interval must be in HH:MM:SS format')).toBeInTheDocument()
    expect(onSubmit).not.toHaveBeenCalled()
  })

  it.each(['0', '', '-2'])('rejects grace period %j', (grace) => {
    const { submit, getByText, nameInput, graceInput, onSubmit } = renderForm()
    fireEvent.change(nameInput, { target: { value: 'api' } })
    fireEvent.change(graceInput, { target: { value: grace } })
    submit()
    expect(getByText('Grace period must be at least 1.')).toBeInTheDocument()
    expect(onSubmit).not.toHaveBeenCalled()
  })

  it('clears a validation error once the form is valid', () => {
    const { submit, queryByText, nameInput, onSubmit } = renderForm()
    submit()
    expect(queryByText('Service name is required')).toBeInTheDocument()
    fireEvent.change(nameInput, { target: { value: 'api' } })
    submit()
    expect(onSubmit).toHaveBeenCalledTimes(1)
    expect(queryByText('Service name is required')).not.toBeInTheDocument()
  })
})

describe('MonitorForm request body', () => {
  it('sends the trimmed form with the parsed schedule', () => {
    const { submit, nameInput, intervalInput, graceInput, onSubmit } = renderForm({
      start: addStart('google'),
      linked: ['google'],
    })
    fireEvent.change(nameInput, { target: { value: '  prod-api  ' } })
    typeInterval(intervalInput, '13000')
    expect(intervalInput.value).toBe('01:30:00')
    fireEvent.change(graceInput, { target: { value: '2' } })
    submit()
    expect(onSubmit).toHaveBeenCalledWith({
      name: 'prod-api',
      interval_sec: 5400,
      grace_period: 2,
      notify_channels: ['email'],
      discord_channel_id: null,
      slack_workspace_id: null,
      slack_channel_id: null,
    })
  })

  it('sends an unchanged saved Monitor with the same values', () => {
    const { submit, onSubmit } = renderForm({ start: editStart() })
    submit()
    expect(onSubmit).toHaveBeenCalledWith({
      name: 'web',
      interval_sec: 3723,
      grace_period: 4,
      notify_channels: ['email'],
      discord_channel_id: null,
      slack_workspace_id: null,
      slack_channel_id: null,
    })
  })

  it('sends edited, trimmed values over a saved Monitor', () => {
    const { submit, getByRole, nameInput, intervalInput, graceInput, onSubmit } = renderForm({
      start: editStart(),
    })
    fireEvent.change(nameInput, { target: { value: '  web-2  ' } })
    typeInterval(intervalInput, '45')
    fireEvent.change(graceInput, { target: { value: '7' } })
    fireEvent.click(getByRole('checkbox', { name: 'Email' }))
    submit()
    expect(onSubmit).toHaveBeenCalledWith({
      name: 'web-2',
      interval_sec: 45,
      grace_period: 7,
      notify_channels: [],
      discord_channel_id: null,
      slack_workspace_id: null,
      slack_channel_id: null,
    })
  })

  it('sends no channels when none are selected', () => {
    const { submit, nameInput, onSubmit } = renderForm({ start: addStart('github') })
    fireEvent.change(nameInput, { target: { value: 'api' } })
    submit()
    expect(onSubmit.mock.calls[0][0].notify_channels).toEqual([])
  })

  it('sends every checked channel in a stable order', () => {
    vi.spyOn(endpoints, 'getConfig').mockResolvedValue({ features: ['email'] })
    vi.spyOn(endpoints, 'getDiscordChannels').mockResolvedValue([])
    vi.spyOn(endpoints, 'getSlackWorkspaces').mockResolvedValue([])
    const { submit, getByRole, nameInput, onSubmit } = renderForm({
      start: addStart('google'),
      linked: ['google'],
    })
    fireEvent.change(nameInput, { target: { value: 'api' } })
    fireEvent.click(getByRole('checkbox', { name: 'Slack' }))
    fireEvent.click(getByRole('checkbox', { name: 'Discord' }))
    submit()
    expect(onSubmit.mock.calls[0][0].notify_channels).toEqual(['email', 'discord', 'slack'])
  })
})

describe('MonitorForm errors and pending state', () => {
  it('shows the API error message', () => {
    const { getByText } = renderForm({ error: new ApiError(403, 'monitor limit reached') })
    expect(getByText('monitor limit reached')).toBeInTheDocument()
  })

  it('shows the fallback message for non-API errors', () => {
    const { getByText } = renderForm({ error: new TypeError('network down') })
    expect(getByText('Failed generically.')).toBeInTheDocument()
  })

  it('disables both buttons while pending', () => {
    const { getByRole } = renderForm({ isPending: true })
    expect(getByRole('button', { name: 'Submitting…' })).toBeDisabled()
    expect(getByRole('button', { name: 'Cancel' })).toBeDisabled()
  })

  it('shows a message when the OAuth link was taken by another user', () => {
    const { getByText } = renderForm({ linkError: 'provider_taken' })
    expect(getByText('That account is already linked to a different user.')).toBeInTheDocument()
  })

  it('ignores unknown link errors', () => {
    const { queryByText } = renderForm({ linkError: 'something_else' })
    expect(queryByText(/already linked/)).toBeNull()
  })
})

describe('MonitorForm channel gating', () => {
  it.each([
    [['email'], ['Email']],
    [['discord'], ['Discord']],
    [['email', 'discord'], ['Email', 'Discord']],
    [['email', 'discord', 'slack'], ['Email', 'Discord', 'Slack']],
  ])('offers exactly the turned-on channels (features %j)', (features, labels) => {
    const { getAllByRole } = renderForm({ features })
    expect(getAllByRole('checkbox').map((c) => c.closest('label')?.textContent)).toEqual(labels)
  })

  it('offers no channels and cannot submit until the config loads', async () => {
    let resolve: (v: { features: string[] }) => void = () => {}
    vi.spyOn(endpoints, 'getConfig').mockReturnValue(new Promise((r) => (resolve = r)))
    const { getByRole, queryAllByRole, findByRole, nameInput, submit, onSubmit } = renderForm({
      start: addStart('discord'),
      features: null,
    })
    expect(queryAllByRole('checkbox')).toEqual([])
    fireEvent.change(nameInput, { target: { value: 'api' } })
    expect(getByRole('button', { name: 'Submit' })).toBeDisabled()
    submit()
    expect(onSubmit).not.toHaveBeenCalled()

    resolve({ features: ['email', 'discord'] })
    expect(await findByRole('checkbox', { name: 'Discord' })).toBeChecked()
    expect(getByRole('checkbox', { name: 'Email' })).not.toBeChecked()
    expect(getByRole('button', { name: 'Submit' })).toBeEnabled()
  })

  it('checks Email instead of a default channel that is turned off', () => {
    const { getByRole, nameInput, submit, onSubmit } = renderForm({
      start: addStart('discord'),
      features: ['email'],
    })
    expect(getByRole('checkbox', { name: 'Email' })).toBeChecked()
    fireEvent.change(nameInput, { target: { value: 'api' } })
    submit()
    expect(onSubmit.mock.calls[0][0]).toMatchObject({
      notify_channels: ['email'],
      discord_channel_id: null,
    })
  })

  it('falls back to Discord when email is turned off', () => {
    const { getByRole, queryByRole } = renderForm({
      start: addStart('google'),
      features: ['discord'],
    })
    expect(queryByRole('checkbox', { name: 'Email' })).not.toBeInTheDocument()
    expect(getByRole('checkbox', { name: 'Discord' })).toBeChecked()
  })

  it('hides a saved channel that was turned off and drops it', () => {
    const { getByRole, queryByRole, submit, onSubmit } = renderForm({
      start: editStart({
        ...monitor,
        notify_email: true,
        notify_slack: true,
        slack_workspace_id: 'T1',
        slack_channel_id: 'C0123456789',
      }),
      features: ['email', 'discord'],
    })
    expect(queryByRole('checkbox', { name: 'Slack' })).not.toBeInTheDocument()
    expect(getByRole('checkbox', { name: 'Discord' })).toBeInTheDocument()
    submit()
    expect(onSubmit.mock.calls[0][0]).toMatchObject({
      notify_channels: ['email'],
      slack_workspace_id: null,
      slack_channel_id: null,
    })
  })

  it('opens a Slack-only Monitor with Email checked when Slack is off, and sends email', () => {
    const { getByRole, submit, onSubmit } = renderForm({
      start: editStart({
        ...monitor,
        notify_email: false,
        notify_discord: false,
        notify_slack: true,
        slack_workspace_id: 'T1',
        slack_channel_id: 'C0123456789',
      }),
      features: ['email', 'discord'],
    })
    expect(getByRole('checkbox', { name: 'Email' })).toBeChecked()
    expect(getByRole('checkbox', { name: 'Discord' })).not.toBeChecked()
    submit()
    expect(onSubmit.mock.calls[0][0]).toMatchObject({
      notify_channels: ['email'],
      slack_workspace_id: null,
      slack_channel_id: null,
    })
  })

  it('opens an email-only Monitor with Discord checked when email is off', () => {
    const { getByRole, queryByRole, submit, onSubmit } = renderForm({
      start: editStart({ ...monitor, notify_email: true, notify_discord: false, notify_slack: false }),
      features: ['discord'],
    })
    expect(queryByRole('checkbox', { name: 'Email' })).not.toBeInTheDocument()
    expect(getByRole('checkbox', { name: 'Discord' })).toBeChecked()
    submit()
    expect(onSubmit.mock.calls[0][0]).toMatchObject({ notify_channels: ['discord'] })
  })
})

describe('MonitorForm pickers', () => {
  const discordGuilds = [
    {
      guild: { id: 'g1', name: 'Ops Guild', icon: '' },
      channels: [
        { id: 'c1', name: 'alerts', type: 0, position: 0 },
        { id: 'c2', name: 'general', type: 0, position: 1 },
      ],
    },
  ]

  it('sends the picked Discord channel', async () => {
    vi.spyOn(endpoints, 'getConfig').mockResolvedValue({ features: ['email'] })
    vi.spyOn(endpoints, 'getDiscordChannels').mockResolvedValue(discordGuilds)
    const { findByRole, getAllByRole, nameInput, submit, onSubmit } = renderForm({
      start: addStart('discord'),
    })
    fireEvent.change(nameInput, { target: { value: 'api' } })
    await findByRole('option', { name: 'Ops Guild' })
    fireEvent.change(getAllByRole('combobox')[0], { target: { value: 'g1' } })
    fireEvent.change(getAllByRole('combobox')[1], { target: { value: 'c1' } })
    submit()
    expect(onSubmit.mock.calls[0][0]).toMatchObject({
      notify_channels: ['discord'],
      discord_channel_id: 'c1',
      slack_workspace_id: null,
      slack_channel_id: null,
    })
  })

  it('sends the picked Slack workspace and channel', async () => {
    vi.spyOn(endpoints, 'getSlackWorkspaces').mockResolvedValue([
      { id: 'w-row', team_id: 'T123', team_name: 'Acme', created_at: '2026-01-01T00:00:00Z' },
    ])
    vi.spyOn(endpoints, 'getSlackChannels').mockResolvedValue({
      installed: true,
      channels: [{ id: 'C0123456789', name: 'ops' }],
    })
    const { getByRole, findByRole, getAllByRole, nameInput, submit, onSubmit } = renderForm()
    fireEvent.change(nameInput, { target: { value: 'api' } })
    fireEvent.click(getByRole('checkbox', { name: 'Slack' }))
    await findByRole('option', { name: 'Acme' })
    fireEvent.change(getAllByRole('combobox')[0], { target: { value: 'T123' } })
    await findByRole('option', { name: '# ops' })
    fireEvent.change(getAllByRole('combobox')[1], { target: { value: 'C0123456789' } })
    submit()
    await waitFor(() => expect(onSubmit).toHaveBeenCalled())
    expect(onSubmit.mock.calls[0][0]).toMatchObject({
      notify_channels: ['slack'],
      discord_channel_id: null,
      slack_workspace_id: 'T123',
      slack_channel_id: 'C0123456789',
    })
  })

  const savedTargets: Monitor = {
    ...monitor,
    notify_discord: true,
    discord_channel_id: '111',
    notify_slack: true,
    slack_workspace_id: 'T1',
    slack_channel_id: 'C0123456789',
  }

  it('keeps saved Discord and Slack targets while those channels stay on', () => {
    vi.spyOn(endpoints, 'getConfig').mockResolvedValue({ features: ['email'] })
    vi.spyOn(endpoints, 'getDiscordChannels').mockResolvedValue([])
    vi.spyOn(endpoints, 'getSlackWorkspaces').mockResolvedValue([])
    const { getByRole, submit, onSubmit } = renderForm({
      start: editStart({ ...savedTargets, notify_email: false }),
    })
    expect(getByRole('checkbox', { name: 'Email' })).not.toBeChecked()
    submit()
    expect(onSubmit.mock.calls[0][0]).toMatchObject({
      notify_channels: ['discord', 'slack'],
      discord_channel_id: '111',
      slack_workspace_id: 'T1',
      slack_channel_id: 'C0123456789',
    })
  })

  it('drops Discord and Slack targets when those channels are unchecked', () => {
    vi.spyOn(endpoints, 'getConfig').mockResolvedValue({ features: ['email'] })
    vi.spyOn(endpoints, 'getDiscordChannels').mockResolvedValue([])
    vi.spyOn(endpoints, 'getSlackWorkspaces').mockResolvedValue([])
    const { getByRole, submit, onSubmit } = renderForm({ start: editStart(savedTargets) })
    fireEvent.click(getByRole('checkbox', { name: 'Discord' }))
    fireEvent.click(getByRole('checkbox', { name: 'Slack' }))
    submit()
    expect(onSubmit.mock.calls[0][0]).toMatchObject({
      notify_channels: ['email'],
      discord_channel_id: null,
      slack_workspace_id: null,
      slack_channel_id: null,
    })
  })
})

describe('MonitorForm Connect Google prompt', () => {
  it('stashes the Add form when Google is not linked', () => {
    const { getByRole, nameInput } = renderForm({ start: addStart('github') })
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

  it('stashes the Edit form when Google is not linked', () => {
    const { getByRole, nameInput } = renderForm({ start: editStart(), linked: ['github'] })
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

  it('stashes nothing for an Edit form without a Monitor', () => {
    const { getByRole } = renderForm({ start: editStart(null) })
    fireEvent.click(getByRole('link', { name: /Connect Google/ }))
    expect(sessionStorage.getItem(PENDING_KEY)).toBeNull()
  })

  it('is hidden once Google is linked', () => {
    const { queryByRole } = renderForm({ start: addStart('google'), linked: ['google'] })
    expect(queryByRole('link', { name: /Connect Google/ })).toBeNull()
  })

  it('is hidden when email is off', () => {
    const { getByRole, queryByRole } = renderForm({ start: editStart() })
    fireEvent.click(getByRole('checkbox', { name: 'Email' }))
    expect(queryByRole('link', { name: /Connect Google/ })).toBeNull()
  })
})

describe('MonitorForm resuming after an OAuth redirect', () => {
  const offMonitor: Monitor = {
    ...monitor,
    notify_email: false,
    notify_discord: false,
    notify_slack: false,
  }

  function mockPickers() {
    vi.spyOn(endpoints, 'getConfig').mockResolvedValue({ features: ['email'] })
    vi.spyOn(endpoints, 'getDiscordChannels').mockResolvedValue([])
    vi.spyOn(endpoints, 'getSlackWorkspaces').mockResolvedValue([])
  }

  it.each([
    ['discord', 'Discord'],
    ['slack', 'Slack'],
    ['google', 'Email'],
  ] as const)('Add restores the name and checks %s from the stash', (channel, label) => {
    mockPickers()
    sessionStorage.setItem(PENDING_KEY, JSON.stringify({ add: true, name: 'from-oauth', channel }))
    const { getByRole, nameInput } = renderForm({ start: addStart('github') })
    expect(nameInput.value).toBe('from-oauth')
    expect(getByRole('checkbox', { name: label })).toBeChecked()
    expect(sessionStorage.getItem(PENDING_KEY)).toBeNull()
  })

  it.each([
    ['discord', 'Discord'],
    ['slack', 'Slack'],
    ['google', 'Email'],
  ] as const)('Edit checks %s when the stash targets this Monitor', (channel, label) => {
    mockPickers()
    sessionStorage.setItem(
      PENDING_KEY,
      JSON.stringify({ add: false, editId: 'm1', name: 'web', channel }),
    )
    const { getByRole } = renderForm({ start: editStart(offMonitor) })
    expect(getByRole('checkbox', { name: label })).toBeChecked()
    expect(sessionStorage.getItem(PENDING_KEY)).toBeNull()
  })

  it('Edit ignores a stash for a different Monitor and leaves it in place', () => {
    const stash = JSON.stringify({ add: false, editId: 'other', name: 'x', channel: 'discord' })
    sessionStorage.setItem(PENDING_KEY, stash)
    const { getByRole } = renderForm({ start: editStart(offMonitor) })
    expect(getByRole('checkbox', { name: 'Discord' })).not.toBeChecked()
    expect(sessionStorage.getItem(PENDING_KEY)).toBe(stash)
  })

  it('Edit ignores an add-flow stash', () => {
    sessionStorage.setItem(PENDING_KEY, JSON.stringify({ add: true, editId: null, channel: 'slack' }))
    const { getByRole } = renderForm({ start: editStart(offMonitor) })
    expect(getByRole('checkbox', { name: 'Slack' })).not.toBeChecked()
    expect(sessionStorage.getItem(PENDING_KEY)).not.toBeNull()
  })
})

describe('startingValues', () => {
  it('never pre-checks Slack for the sign-in provider', () => {
    expect(startingValues(addStart('slack'), null).defaults).toEqual({
      email: false,
      discord: false,
      slack: false,
    })
  })

  it('starts an Edit form without a Monitor from defaults', () => {
    expect(startingValues(editStart(null), null)).toEqual({
      name: '',
      interval: '00:05:00',
      grace: '3',
      defaults: { email: true, discord: false, slack: false },
      discordChannelId: null,
      slackWorkspaceId: null,
      slackChannelId: null,
    })
  })
})
