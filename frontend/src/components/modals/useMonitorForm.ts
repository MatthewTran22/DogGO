import { useEffect, useState } from 'react'
import { useQueryClient } from '@tanstack/react-query'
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
import {
  restrictChannels,
  toNotifyChannels,
  useAvailableChannels,
  type Channel,
  type Channels,
} from './channels'
import { formatInterval, useIntervalMask, validateSchedule } from './intervalUtils'
import type { Monitor, ServerRequest } from '../../types'

// MonitorFormStart says what the form starts from: a blank Monitor for the
// Add form, or a saved one for the Edit form. Edit's monitor may be null
// (nothing to save); the form then shows defaults and never submits.
export type MonitorFormStart =
  | { mode: 'add'; signInProvider: string | undefined }
  | { mode: 'edit'; monitor: Monitor | null }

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
export function channelForProvider(provider: string | undefined): Channel | null {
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
  if (start.mode === 'edit' && !(stash.editId && start.monitor && stash.editId === start.monitor.id)) {
    return null
  }
  clearPendingMonitor()
  return stash
}

// startingValues builds the form's first values. The Add form starts with
// the sign-up provider's channel checked (Slack is never a sign-in method,
// so only Google and Discord sign-ups get one) and restores the stashed name;
// the Edit form starts from the saved Monitor. Either way the channel the
// user was enabling before an OAuth redirect is checked.
export function startingValues(
  start: MonitorFormStart,
  stash: Partial<PendingStash> | null,
): StartingValues {
  let values: StartingValues
  if (start.mode === 'add') {
    const defaults: Channels = { email: false, discord: false, slack: false }
    const signIn = start.signInProvider === 'slack' ? null : channelForProvider(start.signInProvider)
    if (signIn) defaults[signIn] = true
    values = {
      name: stash?.name ?? '',
      interval: '00:05:00',
      grace: '3',
      defaults,
      discordChannelId: null,
      slackWorkspaceId: null,
      slackChannelId: null,
    }
  } else {
    const m = start.monitor
    values = {
      name: m?.name ?? '',
      interval: m ? formatInterval(m.interval_sec) : '00:05:00',
      grace: String(m?.grace_period ?? 3),
      defaults: {
        email: m?.notify_email ?? true,
        discord: m?.notify_discord ?? false,
        slack: m?.notify_slack ?? false,
      },
      discordChannelId: m?.discord_channel_id ?? null,
      slackWorkspaceId: m?.slack_workspace_id ?? null,
      slackChannelId: m?.slack_channel_id ?? null,
    }
  }
  const stashed = channelForProvider(stash?.channel)
  if (stashed) values.defaults[stashed] = true
  return values
}

// useMonitorForm owns the Add/Edit Monitor form: schedule fields, channel
// selection (gated by the deployment's turned-on channels), picker targets,
// the pending OAuth stash, the request body and the error text. The shells
// choose the start, the mutation and what happens on success.
export function useMonitorForm(start: MonitorFormStart, linkError?: string | null) {
  const qc = useQueryClient()
  const providersQuery = useProviders()
  // null while the config loads: no channels are offered and submit is off.
  const loaded = useAvailableChannels()
  const available = loaded ?? []

  // Mirror legacy `discordGuilds = null` reset on modal open: drop any cached
  // 403 / empty workspace list so a freshly opened modal reflects the latest
  // OAuth/install state, not a snapshot from before the user linked.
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
  const [defaults, setDefaults] = useState(initial.defaults)
  const [edited, setEdited] = useState<Channels | null>(null)
  const channels = edited ?? restrictChannels(defaults, available)
  const [discordChannelId, setDiscordChannelId] = useState(initial.discordChannelId)
  const [slackWorkspaceId, setSlackWorkspaceId] = useState(initial.slackWorkspaceId)
  const [slackChannelId, setSlackChannelId] = useState(initial.slackChannelId)
  const [validationError, setValidationError] = useState<string | undefined>()

  const googleLinked = (providersQuery.data ?? []).some((p) => p.provider === 'google')
  // The saved Monitor's id, for pickers and stashes; undefined in Add.
  const editId = start.mode === 'edit' ? start.monitor?.id : undefined

  // reset puts the form back to its starting values, without the stash
  // (which was consumed at mount).
  function reset() {
    const v = startingValues(start, null)
    setName(v.name)
    setInterval(v.interval)
    setGrace(v.grace)
    setDefaults(v.defaults)
    setEdited(null)
    setDiscordChannelId(v.discordChannelId)
    setSlackWorkspaceId(v.slackWorkspaceId)
    setSlackChannelId(v.slackChannelId)
    setValidationError(undefined)
  }

  // Stashes the form before the Connect Google redirect. An Edit form with
  // no Monitor has nothing to come back to, so it stashes nothing.
  function stashForGoogle() {
    if (start.mode === 'edit' && !editId) return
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

  // errorText is the message under the form: a validation error, then an
  // OAuth link error, then the mutation's error (an API message, or
  // `fallback` for anything else).
  function errorText(mutationError: unknown, fallback: string): string | undefined {
    return (
      validationError ??
      linkErrorMessage(linkError) ??
      (mutationError instanceof ApiError
        ? mutationError.message
        : mutationError
          ? fallback
          : undefined)
    )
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
    reset,
    requestBody,
    errorText,
  }
}

export type MonitorFormState = ReturnType<typeof useMonitorForm>
