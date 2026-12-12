import { describe, expect, it, vi } from 'vitest'
import { fireEvent, render } from '@testing-library/react'
import ChannelCheckboxes from '@/components/modals/ChannelCheckboxes'
import { CHANNELS } from '@/components/modals/channels'

const none = { email: false, discord: false, slack: false }

describe('ChannelCheckboxes', () => {
  it('renders a checkbox per channel reflecting the value', () => {
    const { getByRole, getByText } = render(
      <ChannelCheckboxes
        value={{ email: true, discord: false, slack: true }}
        onChange={() => {}}
        idPrefix="x"
        available={CHANNELS}
      />,
    )
    expect(getByText('Notification Channels')).toBeInTheDocument()
    expect(getByRole('checkbox', { name: 'Email' })).toBeChecked()
    expect(getByRole('checkbox', { name: 'Discord' })).not.toBeChecked()
    expect(getByRole('checkbox', { name: 'Slack' })).toBeChecked()
  })

  it('prefixes input ids so two forms on a page do not collide', () => {
    const { getByRole } = render(
      <ChannelCheckboxes value={none} onChange={() => {}} idPrefix="edit"
        available={CHANNELS} />,
    )
    expect(getByRole('checkbox', { name: 'Email' })).toHaveAttribute(
      'id',
      'edit-ch-email',
    )
    expect(getByRole('checkbox', { name: 'Discord' })).toHaveAttribute(
      'id',
      'edit-ch-discord',
    )
    expect(getByRole('checkbox', { name: 'Slack' })).toHaveAttribute(
      'id',
      'edit-ch-slack',
    )
  })

  it.each([
    ['Email', { email: true, discord: false, slack: false }],
    ['Discord', { email: false, discord: true, slack: false }],
    ['Slack', { email: false, discord: false, slack: true }],
  ] as const)('checking %s reports only that channel changed', (label, expected) => {
    const onChange = vi.fn()
    const { getByRole } = render(
      <ChannelCheckboxes value={none} onChange={onChange} idPrefix="srv"
        available={CHANNELS} />,
    )
    fireEvent.click(getByRole('checkbox', { name: label }))
    expect(onChange).toHaveBeenCalledTimes(1)
    expect(onChange).toHaveBeenCalledWith(expected)
  })

  it('unchecking keeps the other channels as they were', () => {
    const onChange = vi.fn()
    const { getByRole } = render(
      <ChannelCheckboxes
        value={{ email: true, discord: true, slack: true }}
        onChange={onChange}
        idPrefix="srv"
        available={CHANNELS}
      />,
    )
    fireEvent.click(getByRole('checkbox', { name: 'Discord' }))
    expect(onChange).toHaveBeenCalledWith({
      email: true,
      discord: false,
      slack: true,
    })
  })

  it.each([
    [['email'], ['Email']],
    [['email', 'discord'], ['Email', 'Discord']],
    [['email', 'slack'], ['Email', 'Slack']],
  ] as const)('renders only the available channels %j', (available, labels) => {
    const { getAllByRole } = render(
      <ChannelCheckboxes value={none} onChange={() => {}} idPrefix="srv" available={available} />,
    )
    expect(getAllByRole('checkbox').map((c) => c.closest('label')?.textContent)).toEqual(labels)
  })
})
