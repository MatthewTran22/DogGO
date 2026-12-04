import { describe, expect, it } from 'vitest'
import { render } from '@testing-library/react'
import StatusBadge, { StatusDot } from '@/components/StatusBadge'

describe('StatusBadge', () => {
  it.each([
    ['active', 'Active'],
    ['down', 'Down'],
    ['pending', 'Pending'],
    ['paused', 'Paused'],
  ] as const)('renders the label "%s" → "%s"', (status, label) => {
    const { getByText } = render(<StatusBadge status={status} />)
    expect(getByText(label)).toBeInTheDocument()
  })

  it('omits the dot by default', () => {
    const { container } = render(<StatusBadge status="active" />)
    expect(container.querySelector('[aria-hidden="true"]')).toBeNull()
  })

  it('renders a dot when withDot is true', () => {
    const { container } = render(<StatusBadge status="active" withDot />)
    expect(container.querySelector('[aria-hidden="true"]')).not.toBeNull()
  })
})

describe('StatusDot', () => {
  it('renders an aria-hidden span', () => {
    const { container } = render(<StatusDot status="down" />)
    const dot = container.querySelector('span')
    expect(dot).not.toBeNull()
    expect(dot).toHaveAttribute('aria-hidden')
  })
})
