import Modal from '../Modal'
import MonitorForm from './MonitorForm'
import { useUpdateServer } from '../../api/hooks/useServers'
import type { Monitor } from '../../types'

type Props = {
  onClose: () => void
  service: Monitor
  linkError?: string | null
}

// Edit shell: starts the Monitor form from the saved Monitor, updates it,
// then closes.
function EditServiceModal({ onClose, service, linkError }: Props) {
  const update = useUpdateServer(service.id)

  return (
    <Modal open onClose={onClose} title="Edit Service">
      <MonitorForm
        start={{ mode: 'edit', monitor: service }}
        linkError={linkError}
        mutation={update}
        onSubmit={(body) => update.mutate(body, { onSuccess: () => onClose() })}
        onCancel={onClose}
      />
    </Modal>
  )
}

export default EditServiceModal
