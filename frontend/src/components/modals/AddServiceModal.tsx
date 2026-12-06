import { useEffect, useState } from 'react'
import { useQueryClient } from '@tanstack/react-query'
import Modal, { ModalActions } from '../Modal'
import Button from '../Button'
import CodeBlock from '../CodeBlock'
import ProviderIcon from '../ProviderIcon'
import { Field, FormError, TextInput } from '../Field'
import ChannelCheckboxes from './ChannelCheckboxes'
import { restrictChannels, toNotifyChannels, useAvailableChannels, type Channels } from './channels'
import DiscordPicker from './DiscordPicker'
import SlackPicker from './SlackPicker'
import { useCreateServer } from '../../api/hooks/useServers'
import { useMe } from '../../api/hooks/useSession'
import { useProviders } from '../../api/hooks/useProviders'
import { queryKeys } from '../../api/queryKeys'
import { ApiError } from '../../api/client'
import {
  clearPendingMonitor,
  getPendingMonitor,
  setPendingMonitor,
} from '../../api/hooks/useOAuthReturn'
import { MAX_GRACE_PERIOD, useIntervalMask, validateSchedule } from './intervalUtils'
import pickerStyles from './ChannelPicker.module.css'
import styles from './ResultModal.module.css'

type Props = {
  open: boolean
  onClose: () => void
  linkError?: string | null
}

type Phase = 'form' | 'result'

// Maps the user's signup provider to the channel that should be checked by
// default. Slack is never default-checked because it's not a sign-in method.
function defaultChannelsForProvider(provider: string | undefined): Channels {
  switch (provider) {
    case 'google':
      return { email: true, discord: false, slack: false }
    case 'discord':
      return { email: false, discord: true, slack: false }
    default:
      return { email: false, discord: false, slack: false }
  }
}

function AddServiceModal({ open, onClose, linkError }: Props) {
  const me = useMe()
  const providersQuery = useProviders()
  const create = useCreateServer()
  const qc = useQueryClient()
  const available = useAvailableChannels()

  // Mirror legacy `discordGuilds = null` reset on modal open: drop any cached
  // 403 / empty workspace list so a freshly opened modal reflects the latest
  // OAuth/install state, not a snapshot from before the user linked.
  useEffect(() => {
    qc.invalidateQueries({ queryKey: queryKeys.discord.channels })
    qc.invalidateQueries({ queryKey: queryKeys.slack.workspaces })
  }, [qc])

  // Hydrate from a pending OAuth-flow stash, if any. Read-and-clear runs
  // once at mount; Dashboard remounts this modal via a key prop on every
  // open, so consuming the stash here is safe.
  const [initialStash] = useState(() => {
    const stash = getPendingMonitor()
    if (stash) clearPendingMonitor()
    return stash
  })
  const [phase, setPhase] = useState<Phase>('form')
  const [name, setName] = useState(initialStash?.name ?? '')
  const [interval, setInterval] = useState('00:05:00')
  const intervalMask = useIntervalMask(interval, setInterval)
  const [grace, setGrace] = useState('3')
  // The defaults (sign-up provider, or the channel the user was enabling
  // before an OAuth redirect) are shown restricted to the channels turned on,
  // until the user edits them. Config that loads later updates them only if
  // the user hasn't touched the checkboxes.
  const [defaults, setDefaults] = useState<Channels>(() => {
    const base = defaultChannelsForProvider(me.data?.provider)
    if (initialStash?.channel === 'discord') base.discord = true
    if (initialStash?.channel === 'slack') base.slack = true
    if (initialStash?.channel === 'google') base.email = true
    return base
  })
  const [edited, setEdited] = useState<Channels | null>(null)
  const channels = edited ?? restrictChannels(defaults, available)
  const [discordChannelId, setDiscordChannelId] = useState<string | null>(null)
  const [slackWorkspaceId, setSlackWorkspaceId] = useState<string | null>(null)
  const [slackChannelId, setSlackChannelId] = useState<string | null>(null)
  const [validationError, setValidationError] = useState<string | undefined>()
  const [apiKey, setApiKey] = useState('')

  const linkedSet = new Set(
    (providersQuery.data ?? []).map((p) => p.provider),
  )
  const googleLinked = linkedSet.has('google')

  function reset() {
    setPhase('form')
    setName('')
    setInterval('00:05:00')
    setGrace('3')
    setDefaults(defaultChannelsForProvider(me.data?.provider))
    setEdited(null)
    setDiscordChannelId(null)
    setSlackWorkspaceId(null)
    setSlackChannelId(null)
    setValidationError(undefined)
    setApiKey('')
    create.reset()
  }

  function handleClose() {
    reset()
    onClose()
  }

  function handleConnectGoogle() {
    setPendingMonitor({
      add: true,
      editId: null,
      name,
      channel: 'google',
    })
  }

  function handleSubmit() {
    if (!name.trim()) {
      setValidationError('Service name is required')
      return
    }
    const schedule = validateSchedule(interval, grace)
    if (!schedule.ok) {
      setValidationError(schedule.error)
      return
    }
    const { intervalSec, gracePeriod } = schedule
    setValidationError(undefined)

    const notifyChannels = toNotifyChannels(channels, available)

    create.mutate(
      {
        name: name.trim(),
        interval_sec: intervalSec,
        grace_period: gracePeriod,
        notify_channels: notifyChannels,
        discord_channel_id: notifyChannels.includes('discord') ? discordChannelId : null,
        slack_workspace_id: notifyChannels.includes('slack') ? slackWorkspaceId : null,
        slack_channel_id: notifyChannels.includes('slack') ? slackChannelId : null,
      },
      {
        onSuccess: (data) => {
          setApiKey(data.api_key)
          setPhase('result')
        },
      },
    )
  }

  const linkErrorMessage =
    linkError === 'provider_taken'
      ? 'That account is already linked to a different user.'
      : undefined

  const submitError =
    validationError ??
    linkErrorMessage ??
    (create.error instanceof ApiError
      ? create.error.message
      : create.error
        ? 'Failed to create service.'
        : undefined)

  return (
    <Modal
      open={open}
      onClose={handleClose}
      title={phase === 'form' ? 'Add monitor' : undefined}
    >
      {phase === 'form' ? (
        <>
          <Field label="Service Name" htmlFor="srv-name">
            <TextInput
              id="srv-name"
              placeholder="e.g. prod-api"
              value={name}
              onChange={(e) => setName(e.target.value)}
              required
            />
          </Field>
          <Field
            label="Heartbeat Interval"
            htmlFor="srv-interval"
            hint="Format: HH:MM:SS (minimum 10s)"
          >
            <TextInput
              id="srv-interval"
              value={interval}
              onChange={() => {}}
              {...intervalMask}
              required
            />
          </Field>
          <Field
            label="Grace Period (missed intervals)"
            htmlFor="srv-grace"
            hint="Number of missed heartbeats before alerting"
          >
            <TextInput
              id="srv-grace"
              type="number"
              min={1}
              max={MAX_GRACE_PERIOD}
              value={grace}
              onChange={(e) => setGrace(e.target.value)}
              required
            />
          </Field>
          <Field label=" ">
            <ChannelCheckboxes
              value={channels}
              onChange={setEdited}
              idPrefix="srv"
              available={available}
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
            {channels.discord && available.includes('discord') ? (
              <DiscordPicker
                channelId={discordChannelId}
                onChange={setDiscordChannelId}
                pendingMonitorName={name}
              />
            ) : null}
            {channels.slack && available.includes('slack') ? (
              <SlackPicker
                workspaceId={slackWorkspaceId}
                channelId={slackChannelId}
                onChange={({ workspaceId, channelId }) => {
                  setSlackWorkspaceId(workspaceId)
                  setSlackChannelId(channelId)
                }}
                pendingMonitorName={name}
              />
            ) : null}
          </Field>
          <FormError message={submitError} />
          <ModalActions>
            <Button
              variant="ghost"
              onClick={handleClose}
              disabled={create.isPending}
            >
              Cancel
            </Button>
            <Button
              variant="primary"
              onClick={handleSubmit}
              disabled={create.isPending}
            >
              {create.isPending ? 'Creating…' : 'Create'}
            </Button>
          </ModalActions>
        </>
      ) : (
        <div className={styles.result}>
          <h3 className={styles.heading}>Service &quot;{name.trim()}&quot; created</h3>
          <div className={styles.label}>API Key</div>
          <CodeBlock value={apiKey} />
          <p className={styles.note}>
            Save this key now — it won&apos;t be shown again. You can rotate it
            from your server list if needed.
          </p>
          <ModalActions>
            <Button variant="primary" onClick={handleClose}>
              Done
            </Button>
          </ModalActions>
        </div>
      )}
    </Modal>
  )
}

export default AddServiceModal
