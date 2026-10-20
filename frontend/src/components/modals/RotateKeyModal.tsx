import { useState } from 'react'
import Modal, { ModalActions } from '../Modal'
import Button from '../Button'
import CodeBlock from '../CodeBlock'
import { Field, FormError } from '../Field'
import { useRotateApiKey } from '../../api/hooks/useServers'
import { ApiError } from '../../api/client'
import type { Monitor } from '../../types'
import styles from './ResultModal.module.css'

type Props = {
  open: boolean
  onClose: () => void
  service: Monitor | null
}

type Phase = 'confirm' | 'result'

function RotateKeyModal({ open, onClose, service }: Props) {
  const [phase, setPhase] = useState<Phase>('confirm')
  const [newKey, setNewKey] = useState('')
  const rotate = useRotateApiKey()

  function handleClose() {
    rotate.reset()
    onClose()
  }

  function handleRotate() {
    if (!service) return
    rotate.mutate(service.id, {
      onSuccess: (data) => {
        setNewKey(data.api_key)
        setPhase('result')
      },
    })
  }

  const submitError =
    rotate.error instanceof ApiError
      ? rotate.error.message
      : rotate.error
        ? 'Failed to rotate key.'
        : undefined

  return (
    <Modal
      open={open}
      onClose={handleClose}
      title="Rotate API Key"
      titleTone={phase === 'confirm' ? 'danger' : 'default'}
    >
      {phase === 'confirm' ? (
        <>
          <p className={styles.warning}>
            Rotating this API key is irreversible. This will generate a new API
            key for{' '}
            <strong>{service?.name ?? 'this service'}</strong>. The current key
            will stop working immediately and any heartbeat agents using it will
            fail.
            {' '}Any public monitor URL will remain active and is not affected.
          </p>
          <Field label=" ">
            <FormError message={submitError} />
          </Field>
          <ModalActions>
            <Button
              variant="ghost"
              onClick={handleClose}
              disabled={rotate.isPending}
            >
              Cancel
            </Button>
            <Button
              variant="danger"
              onClick={handleRotate}
              disabled={rotate.isPending || !service}
            >
              {rotate.isPending ? 'Rotating…' : 'Rotate'}
            </Button>
          </ModalActions>
        </>
      ) : (
        <div className={styles.result}>
          <h3 className={styles.heading}>New API Key</h3>
          <CodeBlock value={newKey} />
          <p className={styles.note}>
            Save this key now — it won&apos;t be shown again. The old key is now
            invalid.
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

export default RotateKeyModal
