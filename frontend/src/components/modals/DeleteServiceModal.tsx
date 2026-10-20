import { useState } from 'react'
import Modal, { ModalActions } from '../Modal'
import Button from '../Button'
import { Field, FormError, TextInput } from '../Field'
import { useDeleteServer } from '../../api/hooks/useServers'
import { ApiError } from '../../api/client'
import type { Monitor } from '../../types'
import styles from './ResultModal.module.css'

type Props = {
  open: boolean
  onClose: () => void
  service: Monitor | null
}

function DeleteServiceModal({ open, onClose, service }: Props) {
  const [typed, setTyped] = useState('')
  const del = useDeleteServer()

  const canDelete = service ? typed === service.name : false

  function handleDelete() {
    if (!service || !canDelete) return
    del.mutate(service.id, { onSuccess: () => onClose() })
  }

  const submitError =
    del.error instanceof ApiError
      ? del.error.message
      : del.error
        ? 'Failed to delete service.'
        : undefined

  return (
    <Modal open={open} onClose={onClose} title="Delete Service" titleTone="danger">
      <p className={styles.warning}>
        This will permanently delete{' '}
        <strong>{service?.name ?? 'this service'}</strong> and all its monitoring
        history. This action cannot be undone.
      </p>
      <Field label="Type the service name to confirm:" htmlFor="delete-confirm">
        <TextInput
          id="delete-confirm"
          autoComplete="off"
          value={typed}
          onChange={(e) => setTyped(e.target.value)}
        />
      </Field>
      <FormError message={submitError} />
      <ModalActions>
        <Button variant="ghost" onClick={onClose} disabled={del.isPending}>
          Cancel
        </Button>
        <Button
          variant="danger"
          disabled={!canDelete || del.isPending}
          onClick={handleDelete}
        >
          {del.isPending ? 'Deleting…' : 'Delete'}
        </Button>
      </ModalActions>
    </Modal>
  )
}

export default DeleteServiceModal
