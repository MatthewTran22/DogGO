import { useState } from 'react'
import Modal, { ModalActions } from '../Modal'
import Button from '../Button'
import { FormError } from '../Field'
import ServiceFields from './ServiceFields'
import { buildServerRequest, type ServiceForm } from './serviceForm'
import { useUpdateServer } from '../../api/hooks/useServers'
import { apiErrorMessage } from '../../api/client'
import {
  clearPendingMonitor,
  getPendingMonitor,
} from '../../api/hooks/useOAuthReturn'
import { formatInterval } from './intervalUtils'
import type { Monitor } from '../../types'

type Props = {
  open: boolean
  onClose: () => void
  service: Monitor | null
  linkError?: string | null
}

function EditServiceModal({ open, onClose, service, linkError }: Props) {
  // If we're returning from an OAuth flow that targeted this monitor, the
  // stash will contain editId === service.id. Use it to pre-check the
  // channel the user was enabling.
  const [initialStash] = useState(() => {
    const stash = getPendingMonitor()
    if (stash && stash.editId && service && stash.editId === service.id) {
      clearPendingMonitor()
      return stash
    }
    return null
  })

  const [form, setForm] = useState<ServiceForm>(() => ({
    name: service?.name ?? '',
    interval: service ? formatInterval(service.interval_sec) : '00:05:00',
    grace: String(service?.grace_period ?? 3),
    channels: {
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
    },
    discordChannelId: service?.discord_channel_id ?? null,
    slackWorkspaceId: service?.slack_workspace_id ?? null,
    slackChannelId: service?.slack_channel_id ?? null,
  }))
  const [validationError, setValidationError] = useState<string | undefined>()

  const update = useUpdateServer(service?.id ?? '')

  function handleSubmit() {
    if (!service) return
    const { request, error } = buildServerRequest(form)
    setValidationError(error)
    if (!request) return
    update.mutate(request, { onSuccess: () => onClose() })
  }

  const linkErrorMessage =
    linkError === 'provider_taken'
      ? 'That account is already linked to a different user.'
      : undefined

  const submitError =
    validationError ??
    linkErrorMessage ??
    apiErrorMessage(update.error, 'Failed to save changes.')

  return (
    <Modal open={open} onClose={onClose} title="Edit Service">
      <ServiceFields
        value={form}
        onChange={setForm}
        idPrefix="edit"
        editId={service?.id ?? null}
      />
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
