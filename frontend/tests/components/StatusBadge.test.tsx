import { describe, expect, it } from 'vitest'
import { render } from '@testing-library/react'
import StatusBadge from '@/components/StatusBadge'
import styles from '@/components/StatusBadge.module.css'

describe('StatusBadge', () => {
  it.each([
    ['active', 'Active'],
    ['down', 'Down'],
    ['pending', 'Pending'],
    ['paused', 'Paused'],
    ['unknown', 'Unknown'],
  ] as const)('renders %s as "%s"', (status, label) => {
    const { getByText } = render(<StatusBadge status={status} />)
    expect(getByText(label)).toHaveClass(styles[status])
  })
})
