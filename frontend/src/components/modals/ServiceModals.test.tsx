import { beforeEach, describe, expect, it, vi } from 'vitest'
import { fireEvent, render, waitFor } from '@testing-library/react'
import AddServiceModal from './AddServiceModal'
import EditServiceModal from './EditServiceModal'
import * as endpoints from '../../api/endpoints'
import { getPendingMonitor, setPendingMonitor } from '../../api/hooks/useOAuthReturn'
import { createQueryWrapper } from '../../test/queryWrapper'
import { queryKeys } from '../../api/queryKeys'
import type { Monitor } from '../../types'

const monitor: Monitor = {
  id: 'm1', user_id: 'u1', name: 'web', interval_sec: 120, grace_period: 2,
  status: 'active', last_ping_at: null, created_at: '2026-04-01T00:00:00Z',
  notify_email: true, notify_discord: false, discord_channel_id: '123456789012345678',
  notify_slack: false, slack_channel_id: 'C123', slack_workspace_id: 'T123',
}

beforeEach(() => {
  sessionStorage.clear()
  vi.spyOn(endpoints, 'listProviders').mockResolvedValue([])
})

function renderForm(edit: boolean) {
  const { wrapper: Wrapper, qc } = createQueryWrapper()
  qc.setQueryData(queryKeys.me, {
    user_id: 'u1', email: 'dev@example.com', name: 'Dev', avatar_url: '', provider: 'google',
  })
  const onClose = vi.fn()
  return { onClose, ...render(<Wrapper>{edit
    ? <EditServiceModal open onClose={onClose} service={monitor} />
    : <AddServiceModal open onClose={onClose} />}</Wrapper>) }
}

describe.each([false, true])('monitor form (edit=%s)', (edit) => {
  it('submits trimmed values and clears disabled channel IDs', async () => {
    const create = vi.spyOn(endpoints, 'createServer').mockResolvedValue({ ...monitor, api_key: 'new-key' })
    const update = vi.spyOn(endpoints, 'updateServer').mockResolvedValue(monitor)
    const { getByLabelText, getByRole, findByText, onClose } = renderForm(edit)
    expect(getByLabelText('Heartbeat Interval')).toHaveValue(edit ? '00:02:00' : '00:05:00')
    fireEvent.change(getByLabelText('Service Name'), { target: { value: '  prod  ' } })
    fireEvent.click(getByRole('button', { name: edit ? 'Save' : 'Create' }))
    const payload = { name: 'prod', interval_sec: edit ? 120 : 300, grace_period: edit ? 2 : 3,
      notify_channels: ['email'], discord_channel_id: null, slack_channel_id: null, slack_workspace_id: null }
    if (edit) {
      await waitFor(() => expect(update).toHaveBeenCalledWith('m1', payload))
      await waitFor(() => expect(onClose).toHaveBeenCalledOnce())
    } else {
      expect(await findByText('new-key')).toBeInTheDocument()
      expect(create).toHaveBeenCalledWith(payload)
      expect(onClose).not.toHaveBeenCalled()
    }
  })

  it.each([
    ['Service Name', ' ', 'Service name is required'],
    ['Grace Period (missed intervals)', '0', 'Grace period must be at least 1.'],
  ])('rejects invalid %s before submitting', (label, value, message) => {
    const create = vi.spyOn(endpoints, 'createServer')
    const update = vi.spyOn(endpoints, 'updateServer')
    const { getByLabelText, getByRole, getByText } = renderForm(edit)
    fireEvent.change(getByLabelText('Service Name'), { target: { value: 'web' } })
    fireEvent.change(getByLabelText(label), { target: { value } })
    fireEvent.click(getByRole('button', { name: edit ? 'Save' : 'Create' }))
    expect(getByText(message)).toBeInTheDocument()
    expect(create).not.toHaveBeenCalled()
    expect(update).not.toHaveBeenCalled()
  })

  it('rejects a cleared interval', () => {
    const { getByLabelText, getByRole, getByText } = renderForm(edit)
    fireEvent.change(getByLabelText('Service Name'), { target: { value: 'web' } })
    fireEvent.keyDown(getByLabelText('Heartbeat Interval'), { key: 'Delete' })
    fireEvent.click(getByRole('button', { name: edit ? 'Save' : 'Create' }))
    expect(getByText('Interval must be in HH:MM:SS format')).toBeInTheDocument()
  })

  it('stashes the correct target before connecting Google', async () => {
    const { getByLabelText, findByRole } = renderForm(edit)
    fireEvent.change(getByLabelText('Service Name'), { target: { value: 'renamed' } })
    const link = await findByRole('link', { name: 'Connect Google' })
    link.addEventListener('click', (event) => event.preventDefault())
    fireEvent.click(link)
    expect(getPendingMonitor()).toEqual({ add: !edit, editId: edit ? 'm1' : null, name: 'renamed', channel: 'google' })
  })
})

it('leaves another monitor’s OAuth stash untouched when editing', () => {
  setPendingMonitor({ editId: 'other', channel: 'discord' })
  const { getByLabelText } = renderForm(true)
  expect(getByLabelText('Discord')).not.toBeChecked()
  expect(getPendingMonitor()).toEqual({ editId: 'other', channel: 'discord' })
})

it('retains existing channel IDs when they are enabled in edit', async () => {
  const update = vi.spyOn(endpoints, 'updateServer').mockResolvedValue(monitor)
  const { getByLabelText, getByRole } = renderForm(true)
  fireEvent.click(getByLabelText('Discord'))
  fireEvent.click(getByLabelText('Slack'))
  fireEvent.click(getByRole('button', { name: 'Save' }))
  await waitFor(() => expect(update).toHaveBeenCalledWith('m1', {
    name: 'web', interval_sec: 120, grace_period: 2,
    notify_channels: ['email', 'discord', 'slack'],
    discord_channel_id: '123456789012345678', slack_workspace_id: 'T123', slack_channel_id: 'C123',
  }))
})
