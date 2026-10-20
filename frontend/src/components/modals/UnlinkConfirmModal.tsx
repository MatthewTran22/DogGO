import Modal, { ModalActions } from '../Modal'
import Button from '../Button'
import { FormError } from '../Field'
import type { Provider } from '../../types'
import styles from './ResultModal.module.css'

type Props = {
  open: boolean
  onClose: () => void
  provider: Provider | null
  onConfirm: () => void
  isPending?: boolean
  errorMessage?: string
}

function UnlinkConfirmModal({
  open,
  onClose,
  provider,
  onConfirm,
  isPending,
  errorMessage,
}: Props) {
  return (
    <Modal
      open={open}
      onClose={onClose}
      title="Disconnect Provider"
      titleTone="danger"
    >
      <p className={styles.warning}>
        Are you sure you want to disconnect{' '}
        <strong>{provider ?? 'this provider'}</strong> from your account?
      </p>
      <FormError message={errorMessage} />
      <ModalActions>
        <Button variant="ghost" onClick={onClose} disabled={isPending}>
          Cancel
        </Button>
        <Button variant="danger" onClick={onConfirm} disabled={isPending}>
          {isPending ? 'Disconnecting…' : 'Disconnect'}
        </Button>
      </ModalActions>
    </Modal>
  )
}

export default UnlinkConfirmModal
