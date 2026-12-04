import { describe, expect, it, vi } from 'vitest'
import { fireEvent, render, screen } from '@testing-library/react'
import Modal from '@/components/Modal'

describe('Modal', () => {
  it('renders nothing when open is false', () => {
    const { container } = render(
      <Modal open={false} onClose={() => {}}>
        <p>hidden</p>
      </Modal>,
    )
    expect(container).toBeEmptyDOMElement()
  })

  it('renders title and children when open', () => {
    const { getByText } = render(
      <Modal open onClose={() => {}} title="Hello">
        <p>body</p>
      </Modal>,
    )
    expect(getByText('Hello')).toBeInTheDocument()
    expect(getByText('body')).toBeInTheDocument()
  })

  it('closes on Escape key', () => {
    const onClose = vi.fn()
    render(
      <Modal open onClose={onClose}>
        <p>body</p>
      </Modal>,
    )
    fireEvent.keyDown(window, { key: 'Escape' })
    expect(onClose).toHaveBeenCalledTimes(1)
  })

  it('does not close on other keys', () => {
    const onClose = vi.fn()
    render(
      <Modal open onClose={onClose}>
        <p>body</p>
      </Modal>,
    )
    fireEvent.keyDown(window, { key: 'Enter' })
    expect(onClose).not.toHaveBeenCalled()
  })

  it('closes on overlay click', () => {
    const onClose = vi.fn()
    const { container } = render(
      <Modal open onClose={onClose}>
        <p>body</p>
      </Modal>,
    )
    const overlay = container.firstChild as HTMLElement
    fireEvent.click(overlay)
    expect(onClose).toHaveBeenCalledTimes(1)
  })

  it('does not close when clicking inside modal content', () => {
    const onClose = vi.fn()
    const { getByText } = render(
      <Modal open onClose={onClose}>
        <p>body</p>
      </Modal>,
    )
    fireEvent.click(getByText('body'))
    expect(onClose).not.toHaveBeenCalled()
  })

  it('removes the keydown listener when closed', () => {
    const onClose = vi.fn()
    const { rerender } = render(
      <Modal open onClose={onClose}>
        <p>body</p>
      </Modal>,
    )
    rerender(
      <Modal open={false} onClose={onClose}>
        <p>body</p>
      </Modal>,
    )
    fireEvent.keyDown(window, { key: 'Escape' })
    expect(onClose).not.toHaveBeenCalled()
  })

  it('is announced as a modal dialog named by its title', () => {
    render(<Modal open onClose={() => {}} title="Delete Service"><p>body</p></Modal>)
    const dialog = screen.getByRole('dialog', { name: 'Delete Service' })
    expect(dialog).toHaveAttribute('aria-modal', 'true')
  })
})
