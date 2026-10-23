import { useState } from 'react'
import Modal, { ModalActions } from '../Modal'
import Button from '../Button'
import CodeBlock from '../CodeBlock'
import { FormError } from '../Field'
import ServiceFields from './ServiceFields'
import { buildServerRequest, type ServiceForm } from './serviceForm'
import { useCreateServer } from '../../api/hooks/useServers'
import { useMe } from '../../api/hooks/useSession'
import { apiErrorMessage } from '../../api/client'
import {
  clearPendingMonitor,
  getPendingMonitor,
} from '../../api/hooks/useOAuthReturn'
import styles from './ResultModal.module.css'

type Props = {
  open: boolean
  onClose: () => void
  linkError?: string | null
}

type Phase = 'form' | 'result'

// Slack is never default-checked because it is not a sign-in method.
function newServiceForm(provider: string | undefined): ServiceForm {
  return {
    name: '',
    interval: '00:05:00',
    grace: '3',
    channels: {
      email: provider === 'google',
      discord: provider === 'discord',
      slack: false,
    },
    discordChannelId: null,
    slackWorkspaceId: null,
    slackChannelId: null,
  }
}

function AddServiceModal({ open, onClose, linkError }: Props) {
  const me = useMe()
  const create = useCreateServer()
  // Hydrate from a pending OAuth-flow stash, if any. Read-and-clear runs
  // once at mount; Dashboard remounts this modal via a key prop on every
  // open, so consuming the stash here is safe.
  const [initialStash] = useState(() => {
    const stash = getPendingMonitor()
    if (stash) clearPendingMonitor()
    return stash
  })
  const [phase, setPhase] = useState<Phase>('form')
  const [form, setForm] = useState(() => {
    const value = newServiceForm(me.data?.provider)
    value.name = initialStash?.name ?? ''
    if (initialStash?.channel === 'discord') value.channels.discord = true
    if (initialStash?.channel === 'slack') value.channels.slack = true
    if (initialStash?.channel === 'email' || initialStash?.channel === 'google') {
      value.channels.email = true
    }
    return value
  })
  const [validationError, setValidationError] = useState<string | undefined>()
  const [apiKey, setApiKey] = useState('')

  function reset() {
    setPhase('form')
    setForm(newServiceForm(me.data?.provider))
    setValidationError(undefined)
    setApiKey('')
    create.reset()
  }

  function handleClose() {
    reset()
    onClose()
  }

  function handleSubmit() {
    const { request, error } = buildServerRequest(form)
    setValidationError(error)
    if (!request) return
    create.mutate(
      request,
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
    apiErrorMessage(create.error, 'Failed to create service.')

  return (
    <Modal
      open={open}
      onClose={handleClose}
      title={phase === 'form' ? 'Add Service' : undefined}
    >
      {phase === 'form' ? (
        <>
          <ServiceFields
            value={form}
            onChange={setForm}
            idPrefix="srv"
            namePlaceholder="e.g. prod-api"
          />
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
          <h3 className={styles.heading}>Service &quot;{form.name}&quot; created</h3>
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
