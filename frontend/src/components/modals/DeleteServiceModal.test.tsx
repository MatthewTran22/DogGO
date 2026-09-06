import { describe, expect, it, vi } from 'vitest'
import { fireEvent, render, waitFor } from '@testing-library/react'
import DeleteServiceModal from './DeleteServiceModal'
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

describe('DeleteServiceModal', () => {
  it('renders nothing when open is false', () => {
    const { wrapper: Wrapper } = createQueryWrapper()
    const { container } = render(
      <Wrapper>
        <DeleteServiceModal
          open={false}
          onClose={() => {}}
          service={monitor}
        />
      </Wrapper>,
    )
    expect(container).toBeEmptyDOMElement()
  })

  it('shows the service name in the warning text', () => {
    const { wrapper: Wrapper } = createQueryWrapper()
    const { getByText } = render(
      <Wrapper>
        <DeleteServiceModal
          open
          onClose={() => {}}
          service={monitor}
        />
      </Wrapper>,
    )
    expect(getByText('web')).toBeInTheDocument()
  })

  it('disables the Delete button until the typed name matches', () => {
    const { wrapper: Wrapper } = createQueryWrapper()
    const { getByRole, getByLabelText } = render(
      <Wrapper>
        <DeleteServiceModal
          open
          onClose={() => {}}
          service={monitor}
        />
      </Wrapper>,
    )
    const button = getByRole('button', { name: 'Delete' })
    expect(button).toBeDisabled()

    const input = getByLabelText(/Type the service name to confirm/i)
    fireEvent.change(input, { target: { value: 'wrong' } })
    expect(button).toBeDisabled()

    fireEvent.change(input, { target: { value: 'web' } })
    expect(button).toBeEnabled()
  })

  it('calls deleteServer with the monitor id and closes on success', async () => {
    const onClose = vi.fn()
    const spy = vi.spyOn(endpoints, 'deleteServer').mockResolvedValue(undefined)

    const { wrapper: Wrapper } = createQueryWrapper()
    const { getByRole, getByLabelText } = render(
      <Wrapper>
        <DeleteServiceModal open onClose={onClose} service={monitor} />
      </Wrapper>,
    )

    fireEvent.change(getByLabelText(/Type the service name to confirm/i), {
      target: { value: 'web' },
    })
    fireEvent.click(getByRole('button', { name: 'Delete' }))

    await waitFor(() => expect(spy).toHaveBeenCalledWith('m1'))
    await waitFor(() => expect(onClose).toHaveBeenCalled())
  })

  it('shows the API error message on failure', async () => {
    vi.spyOn(endpoints, 'deleteServer').mockRejectedValue(
      new ApiError(409, 'monitor in use'),
    )

    const { wrapper: Wrapper } = createQueryWrapper()
    const { getByRole, getByLabelText, findByText } = render(
      <Wrapper>
        <DeleteServiceModal open onClose={() => {}} service={monitor} />
      </Wrapper>,
    )

    fireEvent.change(getByLabelText(/Type the service name to confirm/i), {
      target: { value: 'web' },
    })
    fireEvent.click(getByRole('button', { name: 'Delete' }))

    expect(await findByText('monitor in use')).toBeInTheDocument()
  })
})
