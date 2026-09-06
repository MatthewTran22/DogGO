import { describe, expect, it, vi } from 'vitest'
import { fireEvent, render, waitFor } from '@testing-library/react'
import RotateKeyModal from './RotateKeyModal'
import * as endpoints from '../../api/endpoints'
import { ApiError } from '../../api/client'
import { createQueryWrapper } from '../../test/queryWrapper'
import type { Monitor } from '../../types'

const monitor: Monitor = {
  id: 'm1',
  user_id: 'u1',
  name: 'web',
  interval_sec: 300,
  grace_period: 2,
  status: 'active',
  last_ping_at: null,
  created_at: '2026-04-01T00:00:00Z',
  notify_email: true,
  notify_discord: false,
  discord_channel_id: null,
  notify_slack: false,
  slack_channel_id: null,
  slack_workspace_id: null,
  slack_workspace_name: null,
  error_message_last_pinged: null,
  error_message_suppressed_count: 0,
}

describe('RotateKeyModal', () => {
  it('renders nothing when open is false', () => {
    const { wrapper: Wrapper } = createQueryWrapper()
    const { container } = render(
      <Wrapper>
        <RotateKeyModal open={false} onClose={() => {}} service={monitor} />
      </Wrapper>,
    )
    expect(container).toBeEmptyDOMElement()
  })

  it('shows the confirmation phase with the service name', () => {
    const { wrapper: Wrapper } = createQueryWrapper()
    const { getByText, getByRole } = render(
      <Wrapper>
        <RotateKeyModal open onClose={() => {}} service={monitor} />
      </Wrapper>,
    )
    expect(getByText('web')).toBeInTheDocument()
    expect(getByRole('button', { name: 'Rotate' })).toBeInTheDocument()
    expect(getByRole('button', { name: /Cancel/i })).toBeInTheDocument()
  })

  it('calls onClose when Cancel is clicked', () => {
    const onClose = vi.fn()
    const { wrapper: Wrapper } = createQueryWrapper()
    const { getByRole } = render(
      <Wrapper>
        <RotateKeyModal open onClose={onClose} service={monitor} />
      </Wrapper>,
    )
    fireEvent.click(getByRole('button', { name: /Cancel/i }))
    expect(onClose).toHaveBeenCalledTimes(1)
  })

  it('shows the new API key after successful rotation', async () => {
    vi.spyOn(endpoints, 'rotateApiKey').mockResolvedValue({
      api_key: 'new-secret-key-123',
    })

    const { wrapper: Wrapper } = createQueryWrapper()
    const { getByRole, findByText } = render(
      <Wrapper>
        <RotateKeyModal open onClose={() => {}} service={monitor} />
      </Wrapper>,
    )

    fireEvent.click(getByRole('button', { name: 'Rotate' }))

    expect(await findByText('new-secret-key-123')).toBeInTheDocument()
    expect(await findByText(/New API Key/i)).toBeInTheDocument()
  })

  it('shows the API error message on failure', async () => {
    vi.spyOn(endpoints, 'rotateApiKey').mockRejectedValue(
      new ApiError(403, 'forbidden'),
    )

    const { wrapper: Wrapper } = createQueryWrapper()
    const { getByRole, findByText } = render(
      <Wrapper>
        <RotateKeyModal open onClose={() => {}} service={monitor} />
      </Wrapper>,
    )

    fireEvent.click(getByRole('button', { name: 'Rotate' }))
    expect(await findByText('forbidden')).toBeInTheDocument()
  })

  it('disables Rotate when service is null', () => {
    const { wrapper: Wrapper } = createQueryWrapper()
    const { getByRole } = render(
      <Wrapper>
        <RotateKeyModal open onClose={() => {}} service={null} />
      </Wrapper>,
    )
    expect(getByRole('button', { name: 'Rotate' })).toBeDisabled()
  })

  it('passes the monitor id to the rotate endpoint', async () => {
    const spy = vi
      .spyOn(endpoints, 'rotateApiKey')
      .mockResolvedValue({ api_key: 'k' })

    const { wrapper: Wrapper } = createQueryWrapper()
    const { getByRole } = render(
      <Wrapper>
        <RotateKeyModal open onClose={() => {}} service={monitor} />
      </Wrapper>,
    )

    fireEvent.click(getByRole('button', { name: 'Rotate' }))
    await waitFor(() => expect(spy).toHaveBeenCalledWith('m1'))
  })

  it('clarifies that a public URL remains active', () => {
    const { wrapper: Wrapper } = createQueryWrapper()
    const { getByText } = render(
      <Wrapper>
        <RotateKeyModal open onClose={() => {}} service={monitor} />
      </Wrapper>,
    )

    expect(
      getByText(/public monitor URL will remain active/i),
    ).toBeInTheDocument()
  })
})
