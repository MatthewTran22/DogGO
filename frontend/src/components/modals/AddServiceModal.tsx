import Modal, { ModalActions } from '../Modal'
import Button from '../Button'
import CodeBlock from '../CodeBlock'
import MonitorForm from './MonitorForm'
import { useCreateServer } from '../../api/hooks/useServers'
import { useMe } from '../../api/hooks/useSession'
import styles from './ResultModal.module.css'

type Props = {
  onClose: () => void
  linkError?: string | null
}

// Add shell: starts the Monitor form blank (with the sign-in provider's
// channel), creates the Monitor, then shows its API key once. Dashboard
// unmounts it on close, which discards the form and the result.
function AddServiceModal({ onClose, linkError }: Props) {
  const me = useMe()
  const create = useCreateServer()

  return (
    <Modal
      open
      onClose={onClose}
      title={create.data ? undefined : 'Add monitor'}
    >
      {create.data ? (
        <div className={styles.result}>
          <h3 className={styles.heading}>Service &quot;{create.variables?.name}&quot; created</h3>
          <div className={styles.label}>API Key</div>
          <CodeBlock value={create.data.api_key} />
          <p className={styles.note}>
            Save this key now — it won&apos;t be shown again. You can rotate it
            from your server list if needed.
          </p>
          <ModalActions>
            <Button variant="primary" onClick={onClose}>
              Done
            </Button>
          </ModalActions>
        </div>
      ) : (
        <MonitorForm
          start={{ mode: 'add', signInProvider: me.data?.provider }}
          linkError={linkError}
          mutation={create}
          onSubmit={(body) => create.mutate(body)}
          onCancel={onClose}
        />
      )}
    </Modal>
  )
}

export default AddServiceModal
