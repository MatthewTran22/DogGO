import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { fireEvent, render, waitFor } from '@testing-library/react'
import EditServiceModal from '@/components/modals/EditServiceModal'
import * as endpoints from '@/api/endpoints'
import { ApiError } from '@/api/client'
import { queryKeys } from '@/api/queryKeys'
import { createQueryWrapper } from '../../queryWrapper'
import type { Monitor } from '@/types'

// Edit shell only: prefill from the saved Monitor, update, close. Shared form
// behaviour is in MonitorForm.test.

const monitor: Monitor = {
  id: 'm1',
  user_id: 'u1',
  name: 'web',
  interval_sec: 3723,
  grace_period: 4,
  status: 'active',
  last_ping_at: null,
  due_at: null,
  deadline_at: null,
  created_at: '2026-04-01T00:00:00Z',
  notify_email: true,
  notify_discord: false,
  discord_channel_id: null,
  notify_slack: false,
  slack_channel_id: null,
  slack_workspace_id: null,
  slack_workspace_name: null,
}

function renderModal({
  service = monitor as Monitor | null,
  onClose = vi.fn(),
}: {
  service?: Monitor | null
  onClose?: () => void
} = {}) {
  const providers = [{ provider: 'google' as const, provider_id: 'google-1' }]
  vi.spyOn(endpoints, 'listProviders').mockResolvedValue(providers)
  const { wrapper: Wrapper, qc } = createQueryWrapper()
  qc.setQueryData(queryKeys.providers, providers)
  qc.setQueryData(queryKeys.config, { features: ['email', 'discord', 'slack'] })
  const utils = render(
    <Wrapper>
      <EditServiceModal open onClose={onClose} service={service} />
    </Wrapper>,
  )
  return {
    ...utils,
    onClose,
    nameInput: utils.getByLabelText('Service Name') as HTMLInputElement,
    intervalInput: utils.getByLabelText('Heartbeat Interval') as HTMLInputElement,
    graceInput: utils.getByLabelText('Grace Period (missed intervals)') as HTMLInputElement,
  }
}

beforeEach(() => sessionStorage.clear())
afterEach(() => sessionStorage.clear())

describe('EditServiceModal', () => {
  it('renders nothing when closed', () => {
    vi.spyOn(endpoints, 'listProviders').mockResolvedValue([])
    const { wrapper: Wrapper } = createQueryWrapper()
    const { queryByRole } = render(
      <Wrapper>
        <EditServiceModal open={false} onClose={() => {}} service={monitor} />
      </Wrapper>,
    )
    expect(queryByRole('dialog')).not.toBeInTheDocument()
  })

  it('prefills the form from the service', () => {
    const { getByRole, nameInput, intervalInput, graceInput } = renderModal()
    expect(getByRole('dialog', { name: 'Edit Service' })).toBeInTheDocument()
    expect(nameInput).toHaveAttribute('id', 'edit-name')
    expect(nameInput).not.toHaveAttribute('placeholder')
    expect(nameInput.value).toBe('web')
    expect(intervalInput.value).toBe('01:02:03')
    expect(graceInput.value).toBe('4')
    expect(getByRole('checkbox', { name: 'Email' })).toBeChecked()
    expect(getByRole('checkbox', { name: 'Discord' })).not.toBeChecked()
    expect(getByRole('checkbox', { name: 'Slack' })).not.toBeChecked()
  })

  it('saves the service and closes', async () => {
    const spy = vi.spyOn(endpoints, 'updateServer').mockResolvedValue(monitor)
    const onClose = vi.fn()
    const { getByRole } = renderModal({ onClose })
    fireEvent.click(getByRole('button', { name: 'Save' }))
    await waitFor(() => expect(onClose).toHaveBeenCalledTimes(1))
    expect(spy).toHaveBeenCalledWith('m1', {
      name: 'web',
      interval_sec: 3723,
      grace_period: 4,
      notify_channels: ['email'],
      discord_channel_id: null,
      slack_workspace_id: null,
      slack_channel_id: null,
    })
  })

  it('shows the API error and stays open on failure', async () => {
    vi.spyOn(endpoints, 'updateServer').mockRejectedValue(new ApiError(400, 'interval too short'))
    const onClose = vi.fn()
    const { getByRole, findByText } = renderModal({ onClose })
    fireEvent.click(getByRole('button', { name: 'Save' }))
    expect(await findByText('interval too short')).toBeInTheDocument()
    expect(onClose).not.toHaveBeenCalled()
  })

  it('shows a generic message for non-API errors', async () => {
    vi.spyOn(endpoints, 'updateServer').mockRejectedValue(new Error('boom'))
    const { getByRole, findByText } = renderModal()
    fireEvent.click(getByRole('button', { name: 'Save' }))
    expect(await findByText('Failed to save changes.')).toBeInTheDocument()
  })

  it('disables both buttons while saving', async () => {
    vi.spyOn(endpoints, 'updateServer').mockReturnValue(new Promise<Monitor>(() => {}))
    const { getByRole, findByRole } = renderModal()
    fireEvent.click(getByRole('button', { name: 'Save' }))
    expect(await findByRole('button', { name: 'Saving…' })).toBeDisabled()
    expect(getByRole('button', { name: 'Cancel' })).toBeDisabled()
  })

  it('Cancel and Escape call onClose without saving', () => {
    const spy = vi.spyOn(endpoints, 'updateServer')
    const onClose = vi.fn()
    const { getByRole } = renderModal({ onClose })
    fireEvent.click(getByRole('button', { name: 'Cancel' }))
    fireEvent.keyDown(window, { key: 'Escape' })
    expect(onClose).toHaveBeenCalledTimes(2)
    expect(spy).not.toHaveBeenCalled()
  })

  it('without a service, falls back to defaults and disables Save', () => {
    const spy = vi.spyOn(endpoints, 'updateServer')
    const { getByRole, nameInput, intervalInput, graceInput } = renderModal({ service: null })
    expect(nameInput.value).toBe('')
    expect(intervalInput.value).toBe('00:05:00')
    expect(graceInput.value).toBe('3')
    expect(getByRole('checkbox', { name: 'Email' })).toBeChecked()
    const save = getByRole('button', { name: 'Save' })
    expect(save).toBeDisabled()
    fireEvent.click(save)
    expect(spy).not.toHaveBeenCalled()
  })
})
