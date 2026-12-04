import { describe, expect, it, vi } from 'vitest'
import { fireEvent, render } from '@testing-library/react'
import { DropdownMenu, MenuItem } from '@/components/DropdownMenu'

describe('DropdownMenu', () => {
  it('renders nothing when open is false', () => {
    const { container } = render(
      <DropdownMenu open={false} onClose={() => {}}>
        <MenuItem>One</MenuItem>
      </DropdownMenu>,
    )
    expect(container).toBeEmptyDOMElement()
  })

  it('renders children when open', () => {
    const { getByText } = render(
      <DropdownMenu open onClose={() => {}}>
        <MenuItem>One</MenuItem>
      </DropdownMenu>,
    )
    expect(getByText('One')).toBeInTheDocument()
  })

  it('closes when mousedown fires outside the menu', () => {
    const onClose = vi.fn()
    render(
      <div>
        <button data-testid="outside">outside</button>
        <DropdownMenu open onClose={onClose}>
          <MenuItem>One</MenuItem>
        </DropdownMenu>
      </div>,
    )
    fireEvent.mouseDown(document.body)
    expect(onClose).toHaveBeenCalledTimes(1)
  })

  it('does not close when mousedown fires inside the menu', () => {
    const onClose = vi.fn()
    const { getByText } = render(
      <DropdownMenu open onClose={onClose}>
        <MenuItem>Inside</MenuItem>
      </DropdownMenu>,
    )
    fireEvent.mouseDown(getByText('Inside'))
    expect(onClose).not.toHaveBeenCalled()
  })
})

describe('MenuItem', () => {
  it('invokes onClick when clicked', () => {
    const onClick = vi.fn()
    const { getByRole } = render(<MenuItem onClick={onClick}>Go</MenuItem>)
    fireEvent.click(getByRole('button', { name: 'Go' }))
    expect(onClick).toHaveBeenCalledTimes(1)
  })

  it('renders without onClick handler', () => {
    const { getByText } = render(<MenuItem>Plain</MenuItem>)
    expect(getByText('Plain')).toBeInTheDocument()
  })
})
