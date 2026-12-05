import Modal, { ModalActions } from '../Modal'
import Button from '../Button'
import HeartbeatSamples from '../HeartbeatSamples'

type Props = {
  open: boolean
  onClose: () => void
}

// The samples reset to cURL on reopen because Modal unmounts its content
// while closed.
function QuickStartModal({ open, onClose }: Props) {
  return (
    <Modal open={open} onClose={onClose} title="Quick start" size="lg">
      <HeartbeatSamples />
      <ModalActions>
        <Button variant="primary" onClick={onClose}>
          Done
        </Button>
      </ModalActions>
    </Modal>
  )
}

export default QuickStartModal
