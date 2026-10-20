import { useState } from 'react'
import {
  useSlackChannels,
  useSlackWorkspaces,
} from '../../api/hooks/useSlack'
import { setPendingMonitor } from '../../api/hooks/useOAuthReturn'
import styles from './ChannelPicker.module.css'

const SLACK_ICON = (
  <svg
    className={styles.connectIcon}
    viewBox="0 0 24 24"
    aria-hidden
  >
    <path
      fill="currentColor"
      d="M5.042 15.165a2.528 2.528 0 0 1-2.52 2.523A2.528 2.528 0 0 1 0 15.165a2.527 2.527 0 0 1 2.522-2.52h2.52v2.52zm1.271 0a2.527 2.527 0 0 1 2.521-2.52 2.527 2.527 0 0 1 2.521 2.52v6.313A2.528 2.528 0 0 1 8.834 24a2.528 2.528 0 0 1-2.521-2.522v-6.313zM8.834 5.042a2.528 2.528 0 0 1-2.521-2.52A2.528 2.528 0 0 1 8.834 0a2.528 2.528 0 0 1 2.521 2.522v2.52H8.834zm0 1.271a2.528 2.528 0 0 1 2.521 2.521 2.528 2.528 0 0 1-2.521 2.521H2.522A2.528 2.528 0 0 1 0 8.834a2.528 2.528 0 0 1 2.522-2.521h6.312zm10.122 2.521a2.528 2.528 0 0 1 2.522-2.521A2.528 2.528 0 0 1 24 8.834a2.528 2.528 0 0 1-2.522 2.521h-2.522V8.834zm-1.268 0a2.528 2.528 0 0 1-2.523 2.521 2.527 2.527 0 0 1-2.52-2.521V2.522A2.527 2.527 0 0 1 15.165 0a2.528 2.528 0 0 1 2.523 2.522v6.312zm-2.523 10.122a2.528 2.528 0 0 1 2.523 2.522A2.528 2.528 0 0 1 15.165 24a2.527 2.527 0 0 1-2.52-2.522v-2.522h2.52zm0-1.268a2.527 2.527 0 0 1-2.52-2.523 2.526 2.526 0 0 1 2.52-2.52h6.313A2.527 2.527 0 0 1 24 15.165a2.528 2.528 0 0 1-2.522 2.523h-6.313z"
    />
  </svg>
)

type Props = {
  workspaceId: string | null
  channelId: string | null
  onChange: (next: { workspaceId: string | null; channelId: string | null }) => void
  pendingMonitorName: string
  pendingMonitorEditId?: string
}

// Renders the Slack workspace + channel pickers. Mirrors legacy app.js
// loadSlackWorkspaces / renderSlackPicker / onSlackWorkspaceChange.
function SlackPicker({
  workspaceId,
  channelId,
  onChange,
  pendingMonitorName,
  pendingMonitorEditId,
}: Props) {
  const workspaces = useSlackWorkspaces(true)
  const channels = useSlackChannels(workspaceId ?? undefined)
  const [teamInput, setTeamInput] = useState('')

  function handleConnectClick() {
    setPendingMonitor({
      add: !pendingMonitorEditId,
      editId: pendingMonitorEditId ?? null,
      name: pendingMonitorName,
      channel: 'slack',
    })
  }

  function handleInstallWithTeam(e: React.MouseEvent<HTMLAnchorElement>) {
    e.preventDefault()
    const val = teamInput.trim().toLowerCase()
    const team = val.replace(/\.slack\.com\/?$/, '').replace(/^https?:\/\//, '')
    if (!team) return
    handleConnectClick()
    window.location.href =
      '/api/slack/install?return_to=monitors&team=' + encodeURIComponent(team)
  }

  const installButton = (
    <>
      <a
        className={styles.slackConnect}
        href="/api/slack/install?return_to=monitors"
        onClick={handleConnectClick}
      >
        {SLACK_ICON}
        Add to Slack
      </a>
      <details className={styles.workspaceDetails}>
        <summary>Wrong workspace?</summary>
        <div className={styles.workspaceInputRow}>
          <input
            type="text"
            className={styles.workspaceInput}
            placeholder="workspace-name.slack.com"
            value={teamInput}
            onChange={(e) => setTeamInput(e.target.value)}
          />
          <a
            className={styles.slackConnect}
            href="#"
            onClick={handleInstallWithTeam}
          >
            {SLACK_ICON}
            Install
          </a>
        </div>
      </details>
    </>
  )

  const introHint = (
    <div className={styles.hint}>
      Select a Slack channel to send alerts to.
    </div>
  )

  if (workspaces.isLoading) {
    return (
      <div className={styles.picker}>
        {introHint}
        <div className={styles.hint}>Loading workspaces…</div>
      </div>
    )
  }

  if (workspaces.isError) {
    return (
      <div className={styles.picker}>
        {introHint}
        <div className={styles.error}>Failed to load Slack workspaces.</div>
      </div>
    )
  }

  const workspaceList = workspaces.data ?? []

  if (workspaceList.length === 0) {
    return (
      <div className={styles.picker}>
        {introHint}
        {installButton}
        <div className={styles.hint}>
          Install the bot to a Slack workspace first, then re-open this dialog.
        </div>
      </div>
    )
  }

  function handleWorkspaceChange(nextWorkspaceId: string) {
    onChange({
      workspaceId: nextWorkspaceId || null,
      channelId: null,
    })
  }

  function handleChannelChange(nextChannelId: string) {
    onChange({ workspaceId, channelId: nextChannelId || null })
  }

  const channelList = channels.data?.channels ?? []

  return (
    <div className={styles.picker}>
      {introHint}
      <select
        className={styles.select}
        value={workspaceId ?? ''}
        onChange={(e) => handleWorkspaceChange(e.target.value)}
      >
        <option value="">Select a workspace</option>
        {workspaceList.map((ws) => (
          <option key={ws.team_id} value={ws.team_id}>
            {ws.team_name || ws.team_id}
          </option>
        ))}
      </select>
      {workspaceId ? (
        <>
          {channels.isLoading ? (
            <div className={styles.hint}>Loading channels…</div>
          ) : channels.isError ? (
            <div className={styles.error}>Failed to load channels.</div>
          ) : channelList.length === 0 ? (
            <div className={styles.hint}>No channels found.</div>
          ) : (
            <select
              className={styles.select}
              value={channelId ?? ''}
              onChange={(e) => handleChannelChange(e.target.value)}
            >
              <option value="">Select a channel</option>
              {channelList.map((ch) => (
                <option key={ch.id} value={ch.id}>
                  # {ch.name}
                </option>
              ))}
            </select>
          )}
        </>
      ) : null}
      <a
        className={styles.slackConnect}
        href="/api/slack/install?return_to=monitors"
        onClick={handleConnectClick}
      >
        {SLACK_ICON}
        Add to another workspace
      </a>
    </div>
  )
}

export default SlackPicker
