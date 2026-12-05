import { describe, expect, it, vi } from 'vitest'
import { fireEvent, render } from '@testing-library/react'
import type { ComponentProps } from 'react'
import SectionHeader from '@/components/SectionHeader'
import styles from '@/components/SectionHeader.module.css'

type Props = ComponentProps<typeof SectionHeader>

function renderHeader(overrides: Partial<Props> = {}) {
  const props: Props = {
    title: 'Monitors',
    search: '',
    onSearchChange: vi.fn(),
    sort: 'created',
    onSortChange: vi.fn(),
    onQuickStart: vi.fn(),
    onAdd: vi.fn(),
    ...overrides,
  }
  return { ...render(<SectionHeader {...props} />), props }
}

describe('SectionHeader', () => {
  it('renders the title and no usage until usage is known', () => {
    const { getByRole, queryByText } = renderHeader()
    expect(getByRole('heading', { name: 'Monitors' })).toBeInTheDocument()
    expect(queryByText(/^\d+ (of \d+ monitors used|monitors?)$/)).not.toBeInTheDocument()
  })

  it('shows the controlled search value and reports edits', () => {
    const onSearchChange = vi.fn()
    const { getByRole } = renderHeader({ search: 'web', onSearchChange })
    const box = getByRole('textbox', { name: 'Search monitors' })
    expect(box).toHaveValue('web')
    fireEvent.change(box, { target: { value: 'web-1' } })
    expect(onSearchChange).toHaveBeenCalledWith('web-1')
  })

  it('shows the selected sort and reports changes', () => {
    const onSortChange = vi.fn()
    const { getByRole } = renderHeader({ sort: 'name', onSortChange })
    const select = getByRole('combobox', { name: 'Sort monitors' })
    expect(select).toHaveValue('name')
    expect(
      Array.from((select as HTMLSelectElement).options).map((o) => o.text),
    ).toEqual(['Newest first', 'Name (A-Z)', 'Status'])
    fireEvent.change(select, { target: { value: 'status' } })
    expect(onSortChange).toHaveBeenCalledWith('status')
  })

  it('fires Quick Start and Add Service callbacks', () => {
    const onQuickStart = vi.fn()
    const onAdd = vi.fn()
    const { getByRole } = renderHeader({ onQuickStart, onAdd })
    fireEvent.click(getByRole('button', { name: 'Quick start' }))
    expect(onQuickStart).toHaveBeenCalledOnce()
    expect(onAdd).not.toHaveBeenCalled()
    fireEvent.click(getByRole('button', { name: 'Add monitor' }))
    expect(onAdd).toHaveBeenCalledOnce()
  })

  it.each([
    [1, 5, 'normal'],
    [3, 5, 'normal'],
    [4, 5, 'warn'],
    [5, 5, 'full'],
    [6, 5, 'full'],
  ] as const)('shows %i / %i monitors with %s tone', (used, limit, tone) => {
    const { getByText } = renderHeader({ usage: { used, limit } })
    const usage = getByText(`${used} of ${limit} monitors used`)
    expect(usage).toHaveClass(styles.usage)
    if (tone === 'warn') expect(usage).toHaveClass(styles.warn)
    else expect(usage).not.toHaveClass(styles.warn)
    if (tone === 'full') expect(usage).toHaveClass(styles.full)
    else expect(usage).not.toHaveClass(styles.full)
  })

  it.each([
    [0, '0 monitors'],
    [1, '1 monitor'],
    [12, '12 monitors'],
  ])('shows only the count for unlimited plans (%i)', (used, text) => {
    const { getByText, queryByText } = renderHeader({
      usage: { used, limit: Infinity },
    })
    const usage = getByText(text)
    expect(usage).not.toHaveClass(styles.warn)
    expect(usage).not.toHaveClass(styles.full)
    expect(queryByText(/\//)).not.toBeInTheDocument()
  })
})
