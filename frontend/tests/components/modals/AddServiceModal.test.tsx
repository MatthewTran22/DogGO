import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { fireEvent, render, waitFor, within } from '@testing-library/react'
import AddServiceModal from '@/components/modals/AddServiceModal'
import * as endpoints from '@/api/endpoints'
import { ApiError } from '@/api/client'
import { queryKeys } from '@/api/queryKeys'
import { createQueryWrapper } from '../../queryWrapper'
import type { LinkedProvider, MonitorWithKey, SessionUser } from '@/types'

// Add shell only: blank start from the sign-in provider, create, the
// one-time API key and Done. Shared form behaviour is in MonitorForm.test.

const created: MonitorWithKey = {
  id: 'm-new',
  user_id: 'u1',
  name: 'prod-api',
  interval_sec: 300,
  grace_period: 3,
  status: 'pending',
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
  api_key: 'secret-key-abc',
}

function meFor(provider: string): SessionUser {
  return {
    user_id: 'u1',
    email: 'a@example.com',
    name: 'Alice',
    avatar_url: '',
    provider,
  }
}

function renderModal({
  provider = 'github',
  linked = [] as LinkedProvider['provider'][],
  onClose = vi.fn(),
}: {
  provider?: string
  linked?: LinkedProvider['provider'][]
  onClose?: () => void
} = {}) {
  const me = meFor(provider)
  vi.spyOn(endpoints, 'getMe').mockResolvedValue(me)
  const providers = linked.map((p) => ({ provider: p, provider_id: `${p}-1` }))
  vi.spyOn(endpoints, 'listProviders').mockResolvedValue(providers)
  const { wrapper: Wrapper, qc } = createQueryWrapper()
  qc.setQueryData(queryKeys.me, me)
  qc.setQueryData(queryKeys.providers, providers)
  qc.setQueryData(queryKeys.config, { features: ['email', 'discord', 'slack'] })
  const utils = render(
    <Wrapper>
      <AddServiceModal open onClose={onClose} />
    </Wrapper>,
  )
  const nameInput = utils.getByLabelText('Service Name') as HTMLInputElement
  const intervalInput = utils.getByLabelText('Heartbeat Interval') as HTMLInputElement
  const graceInput = utils.getByLabelText('Grace Period (missed intervals)') as HTMLInputElement
  return { ...utils, onClose, nameInput, intervalInput, graceInput }
}

function typeInterval(input: HTMLElement, digits: string) {
  fireEvent.keyDown(input, { key: 'Delete' })
  for (const d of digits) fireEvent.keyDown(input, { key: d })
}

beforeEach(() => sessionStorage.clear())
afterEach(() => sessionStorage.clear())

describe('AddServiceModal', () => {
  it('renders nothing when closed', () => {
    vi.spyOn(endpoints, 'getMe').mockResolvedValue(meFor('github'))
    vi.spyOn(endpoints, 'listProviders').mockResolvedValue([])
    const { wrapper: Wrapper } = createQueryWrapper()
    const { queryByRole } = render(
      <Wrapper>
        <AddServiceModal open={false} onClose={() => {}} />
      </Wrapper>,
    )
    expect(queryByRole('dialog')).not.toBeInTheDocument()
  })

  it('shows the form with default values', () => {
    const { getByRole, nameInput, intervalInput, graceInput } = renderModal()
    expect(getByRole('dialog', { name: 'Add monitor' })).toBeInTheDocument()
    expect(nameInput).toHaveAttribute('id', 'srv-name')
    expect(nameInput).toHaveAttribute('placeholder', 'e.g. prod-api')
    expect(nameInput.value).toBe('')
    expect(intervalInput.value).toBe('00:05:00')
    expect(graceInput.value).toBe('3')
    expect(getByRole('button', { name: 'Create' })).toBeEnabled()
    expect(getByRole('button', { name: 'Cancel' })).toBeEnabled()
  })

  it.each([
    ['google', { email: true, discord: false, slack: false }],
    ['discord', { email: false, discord: true, slack: false }],
    ['github', { email: false, discord: false, slack: false }],
  ] as const)('pre-checks the channel matching the %s sign-in provider', (provider, expected) => {
    vi.spyOn(endpoints, 'getDiscordChannels').mockResolvedValue([])
    vi.spyOn(endpoints, 'getConfig').mockResolvedValue({ features: ['email'] })
    const { getByRole } = renderModal({ provider })
    const check = (name: string) => (getByRole('checkbox', { name }) as HTMLInputElement).checked
    expect({
      email: check('Email'),
      discord: check('Discord'),
      slack: check('Slack'),
    }).toEqual(expected)
  })

  it('creates the Monitor and shows the API key once', async () => {
    const spy = vi.spyOn(endpoints, 'createServer').mockResolvedValue(created)
    const onClose = vi.fn()
    const { getByRole, queryByRole, findByText, getByText, nameInput, intervalInput, graceInput } =
      renderModal({ provider: 'google', linked: ['google'], onClose })

    fireEvent.change(nameInput, { target: { value: '  prod-api  ' } })
    typeInterval(intervalInput, '13000')
    fireEvent.change(graceInput, { target: { value: '2' } })
    fireEvent.click(getByRole('button', { name: 'Create' }))

    await waitFor(() => expect(spy).toHaveBeenCalledTimes(1))
    expect(spy.mock.calls[0][0]).toEqual({
      name: 'prod-api',
      interval_sec: 5400,
      grace_period: 2,
      notify_channels: ['email'],
      discord_channel_id: null,
      slack_workspace_id: null,
      slack_channel_id: null,
    })

    expect(await findByText('secret-key-abc')).toBeInTheDocument()
    // The heading shows the name as saved (trimmed), not as typed.
    expect(getByText('Service "prod-api" created')).toBeInTheDocument()
    expect(getByRole('heading', { name: /Service "\s*prod-api\s*" created/ })).toBeInTheDocument()
    expect(getByText(/won.t be shown again/)).toBeInTheDocument()
    expect(queryByRole('dialog', { name: 'Add monitor' })).toBeNull()
    expect(queryByRole('button', { name: 'Create' })).toBeNull()

    fireEvent.click(getByRole('button', { name: 'Done' }))
    expect(onClose).toHaveBeenCalledTimes(1)
  })

  it('keeps the result phase inside the same dialog', async () => {
    vi.spyOn(endpoints, 'createServer').mockResolvedValue(created)
    const { getByRole, findByText, nameInput } = renderModal()
    fireEvent.change(nameInput, { target: { value: 'prod-api' } })
    fireEvent.click(getByRole('button', { name: 'Create' }))
    await findByText('secret-key-abc')
    const dialog = getByRole('dialog')
    expect(within(dialog).getByText('API Key')).toBeInTheDocument()
    expect(within(dialog).getByRole('button', { name: 'Copy' })).toBeVisible()
    expect(dialog.querySelector('code')).toHaveTextContent('secret-key-abc')
  })

  it('Done resets the modal back to an empty form', async () => {
    vi.spyOn(endpoints, 'createServer').mockResolvedValue(created)
    const { getByRole, findByRole, nameInput, queryByText } = renderModal()
    fireEvent.change(nameInput, { target: { value: 'prod-api' } })
    fireEvent.click(getByRole('button', { name: 'Create' }))
    fireEvent.click(await findByRole('button', { name: 'Done' }))

    expect(getByRole('dialog', { name: 'Add monitor' })).toBeInTheDocument()
    expect((getByRole('textbox', { name: 'Service Name' }) as HTMLInputElement).value).toBe('')
    expect(queryByText('secret-key-abc')).not.toBeInTheDocument()
  })

  it('shows the API error and stays on the form when create fails', async () => {
    vi.spyOn(endpoints, 'createServer').mockRejectedValue(new ApiError(403, 'monitor limit reached'))
    const { getByRole, findByText, nameInput } = renderModal()
    fireEvent.change(nameInput, { target: { value: 'api' } })
    fireEvent.click(getByRole('button', { name: 'Create' }))
    expect(await findByText('monitor limit reached')).toBeInTheDocument()
    expect(getByRole('dialog', { name: 'Add monitor' })).toBeInTheDocument()
  })

  it('shows a generic message for non-API errors', async () => {
    vi.spyOn(endpoints, 'createServer').mockRejectedValue(new TypeError('network down'))
    const { getByRole, findByText, nameInput } = renderModal()
    fireEvent.change(nameInput, { target: { value: 'api' } })
    fireEvent.click(getByRole('button', { name: 'Create' }))
    expect(await findByText('Failed to create service.')).toBeInTheDocument()
  })

  it('disables both buttons while the create is pending', async () => {
    vi.spyOn(endpoints, 'createServer').mockReturnValue(new Promise<MonitorWithKey>(() => {}))
    const { getByRole, findByRole, nameInput } = renderModal()
    fireEvent.change(nameInput, { target: { value: 'api' } })
    fireEvent.click(getByRole('button', { name: 'Create' }))
    expect(await findByRole('button', { name: 'Creating…' })).toBeDisabled()
    expect(getByRole('button', { name: 'Cancel' })).toBeDisabled()
  })

  it('Cancel closes and resets the form', () => {
    const onClose = vi.fn()
    const { getByRole, queryByText, nameInput, graceInput } = renderModal({ onClose })
    fireEvent.change(nameInput, { target: { value: 'half-typed' } })
    fireEvent.change(graceInput, { target: { value: '0' } })
    fireEvent.click(getByRole('button', { name: 'Create' }))
    expect(queryByText('Grace period must be at least 1.')).toBeInTheDocument()

    fireEvent.click(getByRole('button', { name: 'Cancel' }))
    expect(onClose).toHaveBeenCalledTimes(1)
    expect(nameInput.value).toBe('')
    expect(graceInput.value).toBe('3')
    expect(queryByText('Grace period must be at least 1.')).toBeNull()
  })

  it('Escape closes and resets the form', () => {
    const onClose = vi.fn()
    const { nameInput, intervalInput } = renderModal({ onClose })
    fireEvent.change(nameInput, { target: { value: 'half-typed' } })
    typeInterval(intervalInput, '30')
    fireEvent.keyDown(window, { key: 'Escape' })
    expect(onClose).toHaveBeenCalledTimes(1)
    expect(nameInput.value).toBe('')
    expect(intervalInput.value).toBe('00:05:00')
  })
})
