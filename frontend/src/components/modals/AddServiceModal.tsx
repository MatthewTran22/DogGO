import { useState } from 'react'
import Modal, { ModalActions } from '../Modal'
import Button from '../Button'
import CodeBlock from '../CodeBlock'
import { Field, FormError, TextInput } from '../Field'
import ChannelCheckboxes from './ChannelCheckboxes'
import { useCreateServer } from '../../api/hooks/useServers'
import { ApiError } from '../../api/client'
import { parseInterval } from './intervalUtils'
import styles from './ResultModal.module.css'

type Props = {
  open: boolean
  onClose: () => void
}

type Phase = 'form' | 'result'

function AddServiceModal({ open, onClose }: Props) {
  const create = useCreateServer()
  const [phase, setPhase] = useState<Phase>('form')
  const [name, setName] = useState('')
  const [interval, setInterval] = useState('00:05:00')
  const [grace, setGrace] = useState(3)
  const [channels, setChannels] = useState({
    email: true,
    discord: false,
    slack: false,
  })
  const [validationError, setValidationError] = useState<string | undefined>()
  const [apiKey, setApiKey] = useState('')

  function reset() {
    setPhase('form')
    setName('')
    setInterval('00:05:00')
    setGrace(3)
    setChannels({ email: true, discord: false, slack: false })
    setValidationError(undefined)
    setApiKey('')
    create.reset()
  }

  function handleClose() {
    reset()
    onClose()
  }

  function handleSubmit() {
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

    create.mutate(
      {
        name: name.trim(),
        interval_sec: intervalSec,
        grace_period: grace,
        notify_channels: notifyChannels,
      },
      {
        onSuccess: (data) => {
          setApiKey(data.api_key)
          setPhase('result')
        },
      },
    )
  }

  const submitError =
    validationError ??
    (create.error instanceof ApiError
      ? create.error.message
      : create.error
        ? 'Failed to create service.'
        : undefined)

  return (
    <Modal
      open={open}
      onClose={handleClose}
      title={phase === 'form' ? 'Add Service' : undefined}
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
              onChange={(e) => setInterval(e.target.value)}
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
              value={grace}
              onChange={(e) => setGrace(Number(e.target.value))}
              required
            />
          </Field>
          <Field label=" ">
            <ChannelCheckboxes
              value={channels}
              onChange={setChannels}
              idPrefix="srv"
            />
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
          <h3 className={styles.heading}>Service created: {name}</h3>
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
