import { useState } from 'react'
import Modal, { ModalActions } from '../Modal'
import Button from '../Button'
import CodeBlock from '../CodeBlock'
import MonitorForm from './MonitorForm'
import { useMonitorForm } from './useMonitorForm'
import { useCreateServer } from '../../api/hooks/useServers'
import { useMe } from '../../api/hooks/useSession'
import styles from './ResultModal.module.css'

type Props = {
  open: boolean
  onClose: () => void
  linkError?: string | null
}

// Add shell: starts the Monitor form blank (with the sign-up provider's
// channel), creates the Monitor, then shows its API key once.
function AddServiceModal({ open, onClose, linkError }: Props) {
  const me = useMe()
  const create = useCreateServer()
  const form = useMonitorForm(
    { mode: 'add', signInProvider: me.data?.provider },
    linkError,
  )
  // The new Monitor's API key, shown only once; null while on the form.
  const [apiKey, setApiKey] = useState<string | null>(null)

  function handleClose() {
    form.reset()
    setApiKey(null)
    create.reset()
    onClose()
  }

  return (
    <Modal
      open={open}
      onClose={handleClose}
      title={apiKey === null ? 'Add monitor' : undefined}
    >
      {apiKey !== null ? (
        <div className={styles.result}>
          <h3 className={styles.heading}>Service &quot;{form.name.trim()}&quot; created</h3>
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
      ) : (
        <MonitorForm
          form={form}
          idPrefix="srv"
          namePlaceholder="e.g. prod-api"
          isPending={create.isPending}
          error={create.error}
          errorFallback="Failed to create service."
          submitLabel="Create"
          pendingLabel="Creating…"
          onSubmit={(body) =>
            create.mutate(body, { onSuccess: (data) => setApiKey(data.api_key) })
          }
          onCancel={handleClose}
        />
      )}
    </Modal>
  )
}

export default AddServiceModal
