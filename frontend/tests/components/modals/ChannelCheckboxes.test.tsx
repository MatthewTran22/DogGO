import { describe, expect, it, vi } from 'vitest'
import { fireEvent, render } from '@testing-library/react'
import ChannelCheckboxes from '@/components/modals/ChannelCheckboxes'

const none = { email: false, discord: false }

describe('ChannelCheckboxes', () => {
  it('renders email and Discord checkboxes reflecting the value', () => {
    const { getAllByRole, getByRole, getByText } = render(
      <ChannelCheckboxes
        value={{ email: true, discord: false }}
        onChange={() => {}}
        idPrefix="x"
      />,
    )
    expect(getByText('Notification Channels')).toBeInTheDocument()
    expect(getByRole('checkbox', { name: 'Email' })).toBeChecked()
    expect(getByRole('checkbox', { name: 'Discord' })).not.toBeChecked()
    expect(getAllByRole('checkbox')).toHaveLength(2)
  })

  it('prefixes input ids so two forms on a page do not collide', () => {
    const { getByRole } = render(
      <ChannelCheckboxes value={none} onChange={() => {}} idPrefix="edit" />,
    )
    expect(getByRole('checkbox', { name: 'Email' })).toHaveAttribute(
      'id',
      'edit-ch-email',
    )
    expect(getByRole('checkbox', { name: 'Discord' })).toHaveAttribute(
      'id',
      'edit-ch-discord',
    )
  })

  it.each([
    ['Email', { email: true, discord: false }],
    ['Discord', { email: false, discord: true }],
  ] as const)('checking %s reports only that channel changed', (label, expected) => {
    const onChange = vi.fn()
    const { getByRole } = render(
      <ChannelCheckboxes value={none} onChange={onChange} idPrefix="srv" />,
    )
    fireEvent.click(getByRole('checkbox', { name: label }))
    expect(onChange).toHaveBeenCalledTimes(1)
    expect(onChange).toHaveBeenCalledWith(expected)
  })

  it('unchecking keeps the other channels as they were', () => {
    const onChange = vi.fn()
    const { getByRole } = render(
      <ChannelCheckboxes
        value={{ email: true, discord: true }}
        onChange={onChange}
        idPrefix="srv"
      />,
    )
    fireEvent.click(getByRole('checkbox', { name: 'Discord' }))
    expect(onChange).toHaveBeenCalledWith({
      email: true,
      discord: false,
    })
  })
})
