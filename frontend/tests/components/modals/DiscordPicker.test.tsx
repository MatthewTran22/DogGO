import { beforeEach, describe, expect, it, vi } from 'vitest'
import { fireEvent, render, waitFor } from '@testing-library/react'
import DiscordPicker from '@/components/modals/DiscordPicker'
import * as endpoints from '@/api/endpoints'
import { ApiError } from '@/api/client'
import { getPendingMonitor } from '@/api/hooks/useOAuthReturn'
import { createQueryWrapper } from '../../queryWrapper'
import type { DiscordGuildChannels } from '@/types'

const guilds: DiscordGuildChannels[] = [
  {
    guild: { id: '111', name: 'Ops Guild', icon: '' },
    channels: [
      { id: '1001', name: 'alerts', type: 0, position: 0 },
      { id: '1002', name: 'general', type: 0, position: 1 },
    ],
  },
  {
    guild: { id: '222', name: 'Side Project', icon: '' },
    channels: [{ id: '2001', name: 'pager', type: 0, position: 0 }],
  },
]

type Props = Partial<Parameters<typeof DiscordPicker>[0]>

function renderPicker(props: Props = {}) {
  const { wrapper: Wrapper } = createQueryWrapper()
  const onChange = props.onChange ?? vi.fn()
  const utils = render(
    <Wrapper>
      <DiscordPicker
        channelId={null}
        pendingMonitorName="web"
        {...props}
        onChange={onChange}
      />
    </Wrapper>,
  )
  return { ...utils, onChange }
}

beforeEach(() => {
  sessionStorage.clear()
})

describe('DiscordPicker', () => {
  it('shows a loading hint while servers are being fetched', () => {
    vi.spyOn(endpoints, 'getConfig').mockResolvedValue({ features: ['email'] })
    vi.spyOn(endpoints, 'getDiscordChannels').mockReturnValue(
      new Promise(() => {}),
    )
    const { getByText } = renderPicker()
    expect(getByText('Loading servers…')).toBeInTheDocument()
    expect(getByText(/DMs you by default/)).toBeInTheDocument()
  })

  it('shows the Connect Discord CTA on 403 discord_reauth_required and stashes the pending add', async () => {
    vi.spyOn(endpoints, 'getConfig').mockResolvedValue({ features: ['email'] })
    const spy = vi
      .spyOn(endpoints, 'getDiscordChannels')
      .mockRejectedValue(
        new ApiError(403, 'discord_reauth_required', 'discord_reauth_required'),
      )
    const { findByRole, getByText } = renderPicker({ pendingMonitorName: 'api' })

    const link = await findByRole('link', { name: /Connect Discord/ })
    expect(link).toHaveAttribute('href', '/auth/discord?return_to=monitors')
    expect(
      getByText('Connect your Discord account to enable notifications.'),
    ).toBeInTheDocument()
    // 403 is not retried.
    expect(spy).toHaveBeenCalledTimes(1)

    link.addEventListener('click', (e) => e.preventDefault())
    fireEvent.click(link)
    expect(getPendingMonitor()).toEqual({
      add: true,
      editId: null,
      name: 'api',
      channel: 'discord',
    })
  })

  it('stashes the edit id when connecting from the edit modal', async () => {
    vi.spyOn(endpoints, 'getConfig').mockResolvedValue({ features: ['email'] })
    vi.spyOn(endpoints, 'getDiscordChannels').mockRejectedValue(
      new ApiError(403, 'forbidden'),
    )
    const { findByRole } = renderPicker({
      pendingMonitorName: 'web',
      pendingMonitorEditId: 'm1',
    })
    const link = await findByRole('link', { name: /Connect Discord/ })
    link.addEventListener('click', (e) => e.preventDefault())
    fireEvent.click(link)
    expect(getPendingMonitor()).toEqual({
      add: false,
      editId: 'm1',
      name: 'web',
      channel: 'discord',
    })
  })

  it('shows a generic error for non-403 failures (after one retry)', async () => {
    vi.spyOn(endpoints, 'getConfig').mockResolvedValue({ features: ['email'] })
    const spy = vi
      .spyOn(endpoints, 'getDiscordChannels')
      .mockRejectedValue(new ApiError(500, 'boom'))
    const { findByText, queryByRole } = renderPicker()
    expect(
      await findByText('Failed to load Discord servers.'),
    ).toBeInTheDocument()
    expect(spy).toHaveBeenCalledTimes(2)
    expect(queryByRole('link', { name: /Connect Discord/ })).toBeNull()
  })

  it('shows an empty-state hint and invite link when the bot is in no servers', async () => {
    vi.spyOn(endpoints, 'getConfig').mockResolvedValue({
      features: ['email'],
      discord_client_id: 'abc 123',
    })
    vi.spyOn(endpoints, 'getDiscordChannels').mockResolvedValue([])
    const { findByText, findByRole } = renderPicker()
    expect(
      await findByText(/The bot is not in any servers yet/),
    ).toBeInTheDocument()
    const invite = await findByRole('link', { name: /Add Bot to Server/ })
    expect(invite).toHaveAttribute(
      'href',
      'https://discord.com/oauth2/authorize?client_id=abc%20123&permissions=2048&integration_type=0&scope=bot',
    )
    expect(invite).toHaveAttribute('target', '_blank')
  })

  it('omits the invite link when no discord_client_id is configured', async () => {
    vi.spyOn(endpoints, 'getConfig').mockResolvedValue({ features: ['email'] })
    vi.spyOn(endpoints, 'getDiscordChannels').mockResolvedValue([])
    const { findByText, queryByRole } = renderPicker()
    await findByText(/The bot is not in any servers yet/)
    expect(queryByRole('link', { name: /Add Bot to Server/ })).toBeNull()
  })

  it('lists guilds; picking one clears the channel and reveals its channels', async () => {
    vi.spyOn(endpoints, 'getConfig').mockResolvedValue({
      features: ['email'],
      discord_client_id: 'cid',
    })
    vi.spyOn(endpoints, 'getDiscordChannels').mockResolvedValue(guilds)
    const { findByRole, getAllByRole, getByRole, onChange } = renderPicker()

    const guildSelect = await findByRole('combobox')
    expect(guildSelect).toHaveValue('')
    expect(
      Array.from((guildSelect as HTMLSelectElement).options).map((o) => o.text),
    ).toEqual(['DM me (no channel)', 'Ops Guild', 'Side Project'])
    expect(getAllByRole('combobox')).toHaveLength(1)
    expect(getByRole('link', { name: /Add Bot to Server/ })).toBeInTheDocument()

    fireEvent.change(guildSelect, { target: { value: '111' } })
    expect(onChange).toHaveBeenLastCalledWith(null)

    const selects = getAllByRole('combobox')
    expect(selects).toHaveLength(2)
    const channelSelect = selects[1] as HTMLSelectElement
    expect(Array.from(channelSelect.options).map((o) => o.text)).toEqual([
      'Select a channel',
      '# alerts',
      '# general',
    ])

    fireEvent.change(channelSelect, { target: { value: '1002' } })
    expect(onChange).toHaveBeenLastCalledWith('1002')

    fireEvent.change(channelSelect, { target: { value: '' } })
    expect(onChange).toHaveBeenLastCalledWith(null)
  })

  it('pre-selects the guild that owns the saved channelId', async () => {
    vi.spyOn(endpoints, 'getConfig').mockResolvedValue({ features: ['email'] })
    vi.spyOn(endpoints, 'getDiscordChannels').mockResolvedValue(guilds)
    const { getAllByRole } = renderPicker({ channelId: '2001' })

    await waitFor(() => expect(getAllByRole('combobox')).toHaveLength(2))
    const selects = getAllByRole('combobox')
    expect(selects[0]).toHaveValue('222')
    expect(selects[1]).toHaveValue('2001')
  })

  it('leaves the guild unselected when the saved channel is not in any guild', async () => {
    vi.spyOn(endpoints, 'getConfig').mockResolvedValue({ features: ['email'] })
    vi.spyOn(endpoints, 'getDiscordChannels').mockResolvedValue(guilds)
    const { findAllByRole } = renderPicker({ channelId: '9999' })
    const selects = await findAllByRole('combobox')
    expect(selects).toHaveLength(1)
    expect(selects[0]).toHaveValue('')
  })

  it('switching back to "DM me" hides the channel select and clears the channel', async () => {
    vi.spyOn(endpoints, 'getConfig').mockResolvedValue({ features: ['email'] })
    vi.spyOn(endpoints, 'getDiscordChannels').mockResolvedValue(guilds)
    const { getAllByRole, onChange } = renderPicker({
      channelId: '1001',
    })
    await waitFor(() => expect(getAllByRole('combobox')).toHaveLength(2))
    const selects = getAllByRole('combobox')
    fireEvent.change(selects[0], { target: { value: '' } })
    expect(onChange).toHaveBeenLastCalledWith(null)
    expect(getAllByRole('combobox')).toHaveLength(1)
  })
})
