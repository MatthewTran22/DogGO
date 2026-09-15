import { useEffect, useState } from 'react'
import { useQueryClient } from '@tanstack/react-query'
import Modal, { ModalActions } from '../Modal'
import Button from '../Button'
import ProviderIcon from '../ProviderIcon'
import { Field, FormError, TextInput } from '../Field'
import ChannelCheckboxes from './ChannelCheckboxes'
import DiscordPicker from './DiscordPicker'
import SlackPicker from './SlackPicker'
import { useUpdateServer } from '../../api/hooks/useServers'
import { useProviders } from '../../api/hooks/useProviders'
import { queryKeys } from '../../api/queryKeys'
import { ApiError } from '../../api/client'
import {
  clearPendingMonitor,
  getPendingMonitor,
  setPendingMonitor,
} from '../../api/hooks/useOAuthReturn'
import { formatInterval, parseInterval, useIntervalMask } from './intervalUtils'
import type { Monitor } from '../../types'
import pickerStyles from './ChannelPicker.module.css'

type Props = {
  open: boolean
  onClose: () => void
  service: Monitor | null
  linkError?: string | null
}

type PendingStash = {
  add?: boolean
  editId?: string | null
  name?: string
  channel?: 'email' | 'discord' | 'slack' | 'google'
}

function EditServiceModal({ open, onClose, service, linkError }: Props) {
  const providersQuery = useProviders()
  const qc = useQueryClient()

  // Mirror legacy `discordGuilds = null` reset on modal open: drop any cached
  // 403 / empty workspace list so a freshly opened modal reflects the latest
  // OAuth/install state, not a snapshot from before the user linked.
  useEffect(() => {
    qc.invalidateQueries({ queryKey: queryKeys.discord.channels })
    qc.invalidateQueries({ queryKey: queryKeys.slack.workspaces })
  }, [qc])

  // If we're returning from an OAuth flow that targeted this monitor, the
  // stash will contain editId === service.id. Use it to pre-check the
  // channel the user was enabling.
  const [initialStash] = useState<PendingStash | null>(() => {
    const stash = getPendingMonitor<PendingStash>()
    if (stash && stash.editId && service && stash.editId === service.id) {
      clearPendingMonitor()
      return stash
    }
    return null
  })

  const [name, setName] = useState(() => service?.name ?? '')
  const [interval, setInterval] = useState(() =>
    service ? formatInterval(service.interval_sec) : '00:05:00',
  )
  const intervalMask = useIntervalMask(interval, setInterval)
  const [grace, setGrace] = useState(() => String(service?.grace_period ?? 3))
  const [channels, setChannels] = useState(() => ({
    email:
      initialStash?.channel === 'email' || initialStash?.channel === 'google'
        ? true
        : (service?.notify_email ?? true),
    discord:
      initialStash?.channel === 'discord'
        ? true
        : (service?.notify_discord ?? false),
    slack:
      initialStash?.channel === 'slack'
        ? true
        : (service?.notify_slack ?? false),
  }))
  const [discordChannelId, setDiscordChannelId] = useState<string | null>(
    () => service?.discord_channel_id ?? null,
  )
  const [slackWorkspaceId, setSlackWorkspaceId] = useState<string | null>(
    () => service?.slack_workspace_id ?? null,
  )
  const [slackChannelId, setSlackChannelId] = useState<string | null>(
    () => service?.slack_channel_id ?? null,
  )
  const [validationError, setValidationError] = useState<string | undefined>()

  const update = useUpdateServer(service?.id ?? '')

  const linkedSet = new Set(
    (providersQuery.data ?? []).map((p) => p.provider),
  )
  const googleLinked = linkedSet.has('google')

  function handleConnectGoogle() {
    if (!service) return
    setPendingMonitor({
      add: false,
      editId: service.id,
      name,
      channel: 'google',
    })
  }

  function handleSubmit() {
    if (!service) return
    if (!name.trim()) {
      setValidationError('Service name is required')
      return
    }
    const intervalSec = parseInterval(interval)
    if (intervalSec === null) {
      setValidationError('Interval must be in HH:MM:SS format')
      return
    }
    const gracePeriod = parseInt(grace, 10)
    if (!gracePeriod || gracePeriod < 1) {
      setValidationError('Grace period must be at least 1.')
      return
    }
    setValidationError(undefined)

    const notifyChannels = (
      ['email', 'discord', 'slack'] as const
    ).filter((c) => channels[c])

    update.mutate(
      {
        name: name.trim(),
        interval_sec: intervalSec,
        grace_period: gracePeriod,
        notify_channels: notifyChannels,
        discord_channel_id: channels.discord ? discordChannelId : null,
        slack_workspace_id: channels.slack ? slackWorkspaceId : null,
        slack_channel_id: channels.slack ? slackChannelId : null,
      },
      { onSuccess: () => onClose() },
    )
  }

  const linkErrorMessage =
    linkError === 'provider_taken'
      ? 'That account is already linked to a different user.'
      : undefined

  const submitError =
    validationError ??
    linkErrorMessage ??
    (update.error instanceof ApiError
      ? update.error.message
      : update.error
        ? 'Failed to save changes.'
        : undefined)

  return (
    <Modal open={open} onClose={onClose} title="Edit Service">
      <Field label="Service Name" htmlFor="edit-name">
        <TextInput
          id="edit-name"
          value={name}
          onChange={(e) => setName(e.target.value)}
          required
        />
      </Field>
      <Field
        label="Heartbeat Interval"
        htmlFor="edit-interval"
        hint="Format: HH:MM:SS (minimum 10s)"
      >
        <TextInput
          id="edit-interval"
          value={interval}
          onChange={() => {}}
          {...intervalMask}
          required
        />
      </Field>
      <Field
        label="Grace Period (missed intervals)"
        htmlFor="edit-grace"
        hint="Number of missed heartbeats before alerting"
      >
        <TextInput
          id="edit-grace"
          type="number"
          min={1}
          value={grace}
          onChange={(e) => setGrace(e.target.value)}
          required
        />
      </Field>
      <Field label=" ">
        <ChannelCheckboxes
          value={channels}
          onChange={setChannels}
          idPrefix="edit"
        />
        {channels.email && !googleLinked ? (
          <div className={pickerStyles.picker}>
            <div className={pickerStyles.hint}>
              Connect your Google account to send email alerts.
            </div>
            <a
              className={pickerStyles.connect}
              href="/auth/google?return_to=monitors"
              onClick={handleConnectGoogle}
            >
              <ProviderIcon
                provider="google"
                className={pickerStyles.connectIcon}
              />
              Connect Google
            </a>
          </div>
        ) : null}
        {channels.discord ? (
          <DiscordPicker
            channelId={discordChannelId}
            onChange={setDiscordChannelId}
            pendingMonitorName={name}
            pendingMonitorEditId={service?.id}
          />
        ) : null}
        {channels.slack ? (
          <SlackPicker
            workspaceId={slackWorkspaceId}
            channelId={slackChannelId}
            onChange={({ workspaceId, channelId }) => {
              setSlackWorkspaceId(workspaceId)
              setSlackChannelId(channelId)
            }}
            pendingMonitorName={name}
            pendingMonitorEditId={service?.id}
          />
        ) : null}
      </Field>
      <FormError message={submitError} />
      <ModalActions>
        <Button variant="ghost" onClick={onClose} disabled={update.isPending}>
          Cancel
        </Button>
        <Button
          variant="primary"
          onClick={handleSubmit}
          disabled={update.isPending || !service}
        >
          {update.isPending ? 'Saving…' : 'Save'}
        </Button>
      </ModalActions>
    </Modal>
  )
}

export default EditServiceModal
