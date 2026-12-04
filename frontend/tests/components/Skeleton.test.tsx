import { describe, expect, it } from 'vitest'
import { render, screen } from '@testing-library/react'
import Skeleton from '@/components/Skeleton'

describe('Skeleton', () => {
  it('exposes its label and hides the shapes from assistive tech', () => {
    const { container } = render(<Skeleton label="Loading services…" variant="card" count={2} />)
    expect(screen.getByText('Loading services…')).toBeInTheDocument()
    expect(container.firstChild).toHaveAttribute('aria-busy', 'true')
    expect(screen.queryByRole('status')).not.toBeInTheDocument()
    const items = container.querySelectorAll('[aria-hidden="true"]')
    expect(items).toHaveLength(2)
  })
})
