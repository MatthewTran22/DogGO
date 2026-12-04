import { beforeEach, describe, expect, it, vi } from 'vitest'
import { fireEvent, render, waitFor } from '@testing-library/react'
import { useState } from 'react'
import SlackPicker from './SlackPicker'
import * as endpoints from '../../api/endpoints'
import { ApiError } from '../../api/client'
import { getPendingMonitor } from '../../api/hooks/useOAuthReturn'
import { createQueryWrapper } from '../../test/queryWrapper'
import type { SlackWorkspace } from '../../types'

const workspaces: SlackWorkspace[] = [
  { id: 'w1', team_id: 'T111', team_name: 'Acme', created_at: '2026-01-01T00:00:00Z' },
  { id: 'w2', team_id: 'T222', team_name: '', created_at: '2026-01-01T00:00:00Z' },
]

type Selection = { workspaceId: string | null; channelId: string | null }

// Stateful harness so the controlled picker behaves as it does inside the
// Add/Edit modals: onChange feeds back into the props.
function Harness({
  initial,
  onChange,
  editId,
}: {
  initial: Selection
  onChange: (next: Selection) => void
  editId?: string
}) {
  const [sel, setSel] = useState(initial)
  return (
    <SlackPicker
      workspaceId={sel.workspaceId}
      channelId={sel.channelId}
      pendingMonitorName="web"
      pendingMonitorEditId={editId}
      onChange={(next) => {
        onChange(next)
        setSel(next)
      }}
    />
  )
}

function renderPicker(
  initial: Selection = { workspaceId: null, channelId: null },
  editId?: string,
) {
  const { wrapper: Wrapper } = createQueryWrapper()
  const onChange = vi.fn<(next: Selection) => void>()
  const utils = render(
    <Wrapper>
      <Harness initial={initial} onChange={onChange} editId={editId} />
    </Wrapper>,
  )
  return { ...utils, onChange }
}

function preventNav(el: HTMLElement) {
  el.addEventListener('click', (e) => e.preventDefault())
  return el
}

beforeEach(() => {
  sessionStorage.clear()
})

describe('SlackPicker', () => {
  it('shows a loading hint while workspaces load', () => {
    vi.spyOn(endpoints, 'getSlackWorkspaces').mockReturnValue(
      new Promise(() => {}),
    )
    const { getByText } = renderPicker()
    expect(getByText('Loading workspaces…')).toBeInTheDocument()
  })

  it('shows an error when workspaces fail to load', async () => {
    vi.spyOn(endpoints, 'getSlackWorkspaces').mockRejectedValue(
      new ApiError(500, 'boom'),
    )
    const { findByText, queryByRole } = renderPicker()
    expect(
      await findByText('Failed to load Slack workspaces.'),
    ).toBeInTheDocument()
    expect(queryByRole('combobox')).toBeNull()
  })

  it('shows the install CTA when no workspaces are installed', async () => {
    vi.spyOn(endpoints, 'getSlackWorkspaces').mockResolvedValue([])
    const { findByRole, getByText } = renderPicker()
    const add = await findByRole('link', { name: /Add to Slack/ })
    expect(add).toHaveAttribute('href', '/api/slack/install?return_to=monitors')
    expect(
      getByText(/Install the bot to a Slack workspace first/),
    ).toBeInTheDocument()

    fireEvent.click(preventNav(add))
    expect(getPendingMonitor()).toEqual({
      add: true,
      editId: null,
      name: 'web',
      channel: 'slack',
    })
  })

  it('"Install" with an empty workspace name does nothing', async () => {
    vi.spyOn(endpoints, 'getSlackWorkspaces').mockResolvedValue([])
    const { findByRole } = renderPicker()
    const install = await findByRole('link', { name: 'Install' })
    fireEvent.click(install)
    expect(getPendingMonitor()).toBeNull()
  })

  it('"Install" normalizes the typed workspace and starts OAuth for that team', async () => {
    vi.spyOn(endpoints, 'getSlackWorkspaces').mockResolvedValue([])
    // jsdom cannot perform the resulting cross-document navigation (and
    // window.location is not stubbable), so the redirect URL itself is not
    // asserted; the stashed pending-monitor proves the non-empty-team path ran.
    const { findByRole, findByPlaceholderText } = renderPicker(
      { workspaceId: null, channelId: null },
      'm9',
    )
    fireEvent.change(await findByPlaceholderText('workspace-name.slack.com'), {
      target: { value: '  HTTPS://My-Team.slack.com/ ' },
    })
    fireEvent.click(await findByRole('link', { name: 'Install' }))

    expect(getPendingMonitor()).toEqual({
      add: false,
      editId: 'm9',
      name: 'web',
      channel: 'slack',
    })
  })

  it('lists workspaces (falling back to team_id) with no channel select until one is picked', async () => {
    vi.spyOn(endpoints, 'getSlackWorkspaces').mockResolvedValue(workspaces)
    const channelsSpy = vi.spyOn(endpoints, 'getSlackChannels')
    const { findByRole, getAllByRole, getByRole } = renderPicker()

    const wsSelect = (await findByRole('combobox')) as HTMLSelectElement
    expect(Array.from(wsSelect.options).map((o) => o.text)).toEqual([
      'Select a workspace',
      'Acme',
      'T222',
    ])
    expect(getAllByRole('combobox')).toHaveLength(1)
    expect(channelsSpy).not.toHaveBeenCalled()
    expect(
      getByRole('link', { name: /Add to another workspace/ }),
    ).toBeInTheDocument()
  })

  it('loads channels for the chosen workspace and reports selections via onChange', async () => {
    vi.spyOn(endpoints, 'getSlackWorkspaces').mockResolvedValue(workspaces)
    const channelsSpy = vi
      .spyOn(endpoints, 'getSlackChannels')
      .mockImplementation(async (id) =>
        id === 'T111'
          ? {
              installed: true,
              channels: [
                { id: 'C1', name: 'alerts' },
                { id: 'C2', name: 'ops' },
              ],
            }
          : { installed: true, channels: [{ id: 'C9', name: 'other' }] },
      )
    const { findByRole, findByText, getAllByRole, onChange } = renderPicker()

    const wsSelect = await findByRole('combobox')
    fireEvent.change(wsSelect, { target: { value: 'T111' } })
    expect(onChange).toHaveBeenLastCalledWith({
      workspaceId: 'T111',
      channelId: null,
    })
    await findByText('# alerts')
    expect(channelsSpy).toHaveBeenCalledWith('T111')

    const channelSelect = getAllByRole('combobox')[1]
    fireEvent.change(channelSelect, { target: { value: 'C2' } })
    expect(onChange).toHaveBeenLastCalledWith({
      workspaceId: 'T111',
      channelId: 'C2',
    })
    expect(channelSelect).toHaveValue('C2')

    fireEvent.change(channelSelect, { target: { value: '' } })
    expect(onChange).toHaveBeenLastCalledWith({
      workspaceId: 'T111',
      channelId: null,
    })

    // Switching workspace clears the channel and fetches that workspace's list.
    fireEvent.change(getAllByRole('combobox')[0], { target: { value: 'T222' } })
    expect(onChange).toHaveBeenLastCalledWith({
      workspaceId: 'T222',
      channelId: null,
    })
    await findByText('# other')
    expect(channelsSpy).toHaveBeenCalledWith('T222')

    // Back to no workspace hides the channel select.
    fireEvent.change(getAllByRole('combobox')[0], { target: { value: '' } })
    expect(onChange).toHaveBeenLastCalledWith({
      workspaceId: null,
      channelId: null,
    })
    await waitFor(() => expect(getAllByRole('combobox')).toHaveLength(1))
  })

  it('shows a loading hint while channels load', async () => {
    vi.spyOn(endpoints, 'getSlackWorkspaces').mockResolvedValue(workspaces)
    vi.spyOn(endpoints, 'getSlackChannels').mockReturnValue(
      new Promise(() => {}),
    )
    const { findByText } = renderPicker({ workspaceId: 'T111', channelId: null })
    expect(await findByText('Loading channels…')).toBeInTheDocument()
  })

  it('shows an error when channels fail to load', async () => {
    vi.spyOn(endpoints, 'getSlackWorkspaces').mockResolvedValue(workspaces)
    vi.spyOn(endpoints, 'getSlackChannels').mockRejectedValue(
      new ApiError(500, 'boom'),
    )
    const { findByText } = renderPicker({ workspaceId: 'T111', channelId: null })
    expect(await findByText('Failed to load channels.')).toBeInTheDocument()
  })

  it('shows "No channels found." for an empty channel list', async () => {
    vi.spyOn(endpoints, 'getSlackWorkspaces').mockResolvedValue(workspaces)
    vi.spyOn(endpoints, 'getSlackChannels').mockResolvedValue({
      installed: true,
      channels: [],
    })
    const { findByText } = renderPicker({ workspaceId: 'T111', channelId: null })
    expect(await findByText('No channels found.')).toBeInTheDocument()
  })

  it('pre-selects a saved workspace and channel', async () => {
    vi.spyOn(endpoints, 'getSlackWorkspaces').mockResolvedValue(workspaces)
    vi.spyOn(endpoints, 'getSlackChannels').mockResolvedValue({
      installed: true,
      channels: [{ id: 'C1', name: 'alerts' }],
    })
    const { findByText, getAllByRole } = renderPicker({
      workspaceId: 'T111',
      channelId: 'C1',
    })
    await findByText('# alerts')
    const [ws, ch] = getAllByRole('combobox')
    expect(ws).toHaveValue('T111')
    expect(ch).toHaveValue('C1')
  })
})
