import { useEffect, useState } from 'react'
import { useQueryClient } from '@tanstack/react-query'
import { ModalActions } from '../Modal'
import Button from '../Button'
import ProviderIcon from '../ProviderIcon'
import { Field, FormError, TextInput } from '../Field'
import ChannelCheckboxes from './ChannelCheckboxes'
import DiscordPicker from './DiscordPicker'
import SlackPicker from './SlackPicker'
import {
  restrictChannels,
  toNotifyChannels,
  useAvailableChannels,
  type Channel,
  type Channels,
} from './channels'
import {
  formatInterval,
  MAX_GRACE_PERIOD,
  useIntervalMask,
  validateSchedule,
} from './intervalUtils'
import { useProviders } from '../../api/hooks/useProviders'
import { queryKeys } from '../../api/queryKeys'
import { ApiError } from '../../api/client'
import {
  clearPendingMonitor,
  getPendingMonitor,
  linkErrorMessage,
  setPendingMonitor,
  type PendingStash,
} from '../../api/hooks/useOAuthReturn'
import type { Monitor, ServerRequest } from '../../types'
import pickerStyles from './ChannelPicker.module.css'

// MonitorFormStart says what the form starts from: a blank Monitor for the
// Add form, or a saved one for the Edit form.
export type MonitorFormStart =
  | { mode: 'add'; signInProvider: string | undefined }
  | { mode: 'edit'; monitor: Monitor }

// Per-mode ids and copy. The ids and button text are used by the e2e suite.
const MODES = {
  add: {
    idPrefix: 'srv',
    namePlaceholder: 'e.g. prod-api',
    submitLabel: 'Create',
    pendingLabel: 'Creating…',
    errorFallback: 'Failed to create service.',
  },
  edit: {
    idPrefix: 'edit',
    namePlaceholder: undefined,
    submitLabel: 'Save',
    pendingLabel: 'Saving…',
    errorFallback: 'Failed to save changes.',
  },
} as const

// Schedule a blank Monitor starts with.
const BLANK = { interval: '00:05:00', grace: '3' }

type StartingValues = {
  name: string
  interval: string
  grace: string
  // defaults + edited: see restrictChannels in ./channels.
  defaults: Channels
  discordChannelId: string | null
  slackWorkspaceId: string | null
  slackChannelId: string | null
}

// channelForProvider maps an account provider to the alert channel it
// delivers to: a Google account sends email.
function channelForProvider(provider: string | undefined): Channel | null {
  switch (provider) {
    case 'google':
      return 'email'
    case 'discord':
      return 'discord'
    case 'slack':
      return 'slack'
    default:
      return null
  }
}

// takeStash reads and clears the pending OAuth stash if it belongs to this
// form: Add takes any stash, Edit only one whose editId is this Monitor.
// A stash for another form stays in place.
function takeStash(start: MonitorFormStart): Partial<PendingStash> | null {
  const stash = getPendingMonitor()
  if (!stash) return null
  if (start.mode === 'edit' && stash.editId !== start.monitor.id) return null
  clearPendingMonitor()
  return stash
}

// startingValues builds the form's first values. The Add form starts with
// the sign-in provider's channel checked and restores the stashed name;
// the Edit form starts from the saved Monitor. Either way the channel the
// user was enabling before an OAuth redirect is checked.
function startingValues(
  start: MonitorFormStart,
  stash: Partial<PendingStash> | null,
): StartingValues {
  let values: StartingValues
  if (start.mode === 'add') {
    const defaults: Channels = { email: false, discord: false, slack: false }
    const signIn = channelForProvider(start.signInProvider)
    if (signIn) defaults[signIn] = true
    values = {
      name: stash?.name ?? '',
      ...BLANK,
      defaults,
      discordChannelId: null,
      slackWorkspaceId: null,
      slackChannelId: null,
    }
  } else {
    const m = start.monitor
    values = {
      name: m.name,
      interval: formatInterval(m.interval_sec),
      grace: String(m.grace_period),
      defaults: { email: m.notify_email, discord: m.notify_discord, slack: m.notify_slack },
      discordChannelId: m.discord_channel_id,
      slackWorkspaceId: m.slack_workspace_id,
      slackChannelId: m.slack_channel_id,
    }
  }
  const stashed = channelForProvider(stash?.channel)
  if (stashed) values.defaults[stashed] = true
  return values
}

// useMonitorForm holds the form's state: schedule fields, channel selection
// (gated by the deployment's turned-on channels), picker targets and the
// pending OAuth stash.
function useMonitorForm(start: MonitorFormStart) {
  const qc = useQueryClient()
  const providersQuery = useProviders()
  // null while the config loads: no channels are offered and submit is off.
  const loaded = useAvailableChannels()
  const available = loaded ?? []

  // Drop cached channel and workspace lists on open, so the form reflects an
  // account linked since they were fetched.
  useEffect(() => {
    qc.invalidateQueries({ queryKey: queryKeys.discord.channels })
    qc.invalidateQueries({ queryKey: queryKeys.slack.workspaces })
  }, [qc])

  // Read-and-clear the stash once at mount; Dashboard mounts the modal fresh
  // on every open, so consuming it here is safe.
  const [initial] = useState(() => startingValues(start, takeStash(start)))
  const [name, setName] = useState(initial.name)
  const [interval, setInterval] = useState(initial.interval)
  const intervalMask = useIntervalMask(interval, setInterval)
  const [grace, setGrace] = useState(initial.grace)
  const [edited, setEdited] = useState<Channels | null>(null)
  const channels = edited ?? restrictChannels(initial.defaults, available)
  const [discordChannelId, setDiscordChannelId] = useState(initial.discordChannelId)
  const [slackWorkspaceId, setSlackWorkspaceId] = useState(initial.slackWorkspaceId)
  const [slackChannelId, setSlackChannelId] = useState(initial.slackChannelId)
  const [validationError, setValidationError] = useState<string | undefined>()

  const googleLinked = (providersQuery.data ?? []).some((p) => p.provider === 'google')
  // The saved Monitor's id, for pickers and stashes; undefined in Add.
  const editId = start.mode === 'edit' ? start.monitor.id : undefined

  // Stashes the form before the Connect Google redirect.
  function stashForGoogle() {
    setPendingMonitor({
      add: start.mode === 'add',
      editId: editId ?? null,
      name,
      channel: 'google',
    })
  }

  // requestBody validates the form and returns the body to send, or null
  // (showing the validation error) if it can't be sent. Channels that are
  // turned off, including ones saved before they were, are dropped, and
  // picker targets are sent only for channels that stay checked.
  function requestBody(): ServerRequest | null {
    if (!loaded) return null
    if (!name.trim()) {
      setValidationError('Service name is required')
      return null
    }
    const schedule = validateSchedule(interval, grace)
    if (!schedule.ok) {
      setValidationError(schedule.error)
      return null
    }
    setValidationError(undefined)
    const notifyChannels = toNotifyChannels(channels, loaded)
    return {
      name: name.trim(),
      interval_sec: schedule.intervalSec,
      grace_period: schedule.gracePeriod,
      notify_channels: notifyChannels,
      discord_channel_id: notifyChannels.includes('discord') ? discordChannelId : null,
      slack_workspace_id: notifyChannels.includes('slack') ? slackWorkspaceId : null,
      slack_channel_id: notifyChannels.includes('slack') ? slackChannelId : null,
    }
  }

  return {
    loaded: loaded !== null,
    available,
    name,
    setName,
    interval,
    intervalMask,
    grace,
    setGrace,
    channels,
    setChannels: setEdited,
    discordChannelId,
    setDiscordChannelId,
    slackWorkspaceId,
    slackChannelId,
    setSlackTarget: ({ workspaceId, channelId }: { workspaceId: string | null; channelId: string | null }) => {
      setSlackWorkspaceId(workspaceId)
      setSlackChannelId(channelId)
    },
    showConnectGoogle: channels.email && !googleLinked,
    stashForGoogle,
    editId,
    validationError,
    requestBody,
  }
}

type Props = {
  start: MonitorFormStart
  // ?link_error= code from an OAuth redirect back to this form.
  linkError?: string | null
  // The shell's create or update mutation.
  mutation: { isPending: boolean; error: unknown }
  // Called with a validated body; the shell sends it.
  onSubmit: (body: ServerRequest) => void
  onCancel: () => void
}

// MonitorForm is the Add/Edit Monitor form: fields, channel pickers, error
// and Cancel/submit buttons. The shells choose the start, the mutation and
// what happens on success.
function MonitorForm({ start, linkError, mutation, onSubmit, onCancel }: Props) {
  const form = useMonitorForm(start)
  const mode = MODES[start.mode]
  const { idPrefix } = mode

  function handleSubmit() {
    const body = form.requestBody()
    if (body) onSubmit(body)
  }

  // A validation error, then an OAuth link error, then the mutation's error
  // (an API message, or the mode's fallback for anything else).
  const errorText =
    form.validationError ??
    linkErrorMessage(linkError) ??
    (mutation.error instanceof ApiError
      ? mutation.error.message
      : mutation.error
        ? mode.errorFallback
        : undefined)

  return (
    <>
      <Field label="Service Name" htmlFor={`${idPrefix}-name`}>
        <TextInput
          id={`${idPrefix}-name`}
          placeholder={mode.namePlaceholder}
          value={form.name}
          onChange={(e) => form.setName(e.target.value)}
          required
        />
      </Field>
      <Field
        label="Heartbeat Interval"
        htmlFor={`${idPrefix}-interval`}
        hint="Format: HH:MM:SS (minimum 10s)"
      >
        <TextInput
          id={`${idPrefix}-interval`}
          value={form.interval}
          onChange={() => {}}
          {...form.intervalMask}
          required
        />
      </Field>
      <Field
        label="Grace Period (missed intervals)"
        htmlFor={`${idPrefix}-grace`}
        hint="Number of missed heartbeats before alerting"
      >
        <TextInput
          id={`${idPrefix}-grace`}
          type="number"
          min={1}
          max={MAX_GRACE_PERIOD}
          value={form.grace}
          onChange={(e) => form.setGrace(e.target.value)}
          required
        />
      </Field>
      <Field label=" ">
        <ChannelCheckboxes
          value={form.channels}
          onChange={form.setChannels}
          idPrefix={idPrefix}
          available={form.available}
        />
        {form.showConnectGoogle ? (
          <div className={pickerStyles.picker}>
            <div className={pickerStyles.hint}>
              Connect your Google account to send email alerts.
            </div>
            <a
              className={pickerStyles.connect}
              href="/auth/google?return_to=monitors"
              onClick={form.stashForGoogle}
            >
              <ProviderIcon
                provider="google"
                className={pickerStyles.connectIcon}
              />
              Connect Google
            </a>
          </div>
        ) : null}
        {form.channels.discord ? (
          <DiscordPicker
            channelId={form.discordChannelId}
            onChange={form.setDiscordChannelId}
            pendingMonitorName={form.name}
            pendingMonitorEditId={form.editId}
          />
        ) : null}
        {form.channels.slack ? (
          <SlackPicker
            workspaceId={form.slackWorkspaceId}
            channelId={form.slackChannelId}
            onChange={form.setSlackTarget}
            pendingMonitorName={form.name}
            pendingMonitorEditId={form.editId}
          />
        ) : null}
      </Field>
      <FormError message={errorText} />
      <ModalActions>
        <Button variant="ghost" onClick={onCancel} disabled={mutation.isPending}>
          Cancel
        </Button>
        <Button
          variant="primary"
          onClick={handleSubmit}
          disabled={mutation.isPending || !form.loaded}
        >
          {mutation.isPending ? mode.pendingLabel : mode.submitLabel}
        </Button>
      </ModalActions>
    </>
  )
}

export default MonitorForm
