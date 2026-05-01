import { useState } from 'react'
import Modal, { ModalActions } from '../Modal'
import Button from '../Button'
import { Field, FormError, TextInput } from '../Field'
import ChannelCheckboxes from './ChannelCheckboxes'
import { useUpdateServer } from '../../api/hooks/useServers'
import { ApiError } from '../../api/client'
import { formatInterval, parseInterval } from './intervalUtils'
import type { Monitor } from '../../types'

type Props = {
  open: boolean
  onClose: () => void
  service: Monitor | null
}

function EditServiceModal({ open, onClose, service }: Props) {
  // Local draft state — copies the prop on mount so a background poll
  // refreshing the server list won't overwrite anything the user has typed.
  const [name, setName] = useState(() => service?.name ?? '')
  const [interval, setInterval] = useState(() =>
    service ? formatInterval(service.interval_sec) : '00:05:00',
  )
  const [grace, setGrace] = useState(() => service?.grace_period ?? 3)
  const [channels, setChannels] = useState(() => ({
    email: service?.notify_email ?? true,
    discord: service?.notify_discord ?? false,
    slack: service?.notify_slack ?? false,
  }))
  const [validationError, setValidationError] = useState<string | undefined>()

  const update = useUpdateServer(service?.id ?? '')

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
    setValidationError(undefined)

    const notifyChannels = (
      ['email', 'discord', 'slack'] as const
    ).filter((c) => channels[c])

    update.mutate(
      {
        name: name.trim(),
        interval_sec: intervalSec,
        grace_period: grace,
        notify_channels: notifyChannels,
        discord_channel_id: service.discord_channel_id,
        slack_channel_id: service.slack_channel_id,
        slack_workspace_id: service.slack_workspace_id,
      },
      { onSuccess: () => onClose() },
    )
  }

  const submitError =
    validationError ??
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
          onChange={(e) => setInterval(e.target.value)}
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
          onChange={(e) => setGrace(Number(e.target.value))}
          required
        />
      </Field>
      <Field label=" ">
        <ChannelCheckboxes
          value={channels}
          onChange={setChannels}
          idPrefix="edit"
        />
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
