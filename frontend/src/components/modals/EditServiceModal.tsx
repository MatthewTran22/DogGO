import Modal from '../Modal'
import MonitorForm from './MonitorForm'
import { useMonitorForm } from './useMonitorForm'
import { useUpdateServer } from '../../api/hooks/useServers'
import type { Monitor } from '../../types'

type Props = {
  open: boolean
  onClose: () => void
  service: Monitor | null
  linkError?: string | null
}

// Edit shell: starts the Monitor form from the saved Monitor, updates it,
// then closes.
function EditServiceModal({ open, onClose, service, linkError }: Props) {
  const update = useUpdateServer(service?.id ?? '')
  const form = useMonitorForm({ mode: 'edit', monitor: service }, linkError)

  return (
    <Modal open={open} onClose={onClose} title="Edit Service">
      <MonitorForm
        form={form}
        idPrefix="edit"
        isPending={update.isPending}
        error={update.error}
        errorFallback="Failed to save changes."
        submitLabel="Save"
        pendingLabel="Saving…"
        canSubmit={service !== null}
        onSubmit={(body) => update.mutate(body, { onSuccess: () => onClose() })}
        onCancel={onClose}
      />
    </Modal>
  )
}

export default EditServiceModal
