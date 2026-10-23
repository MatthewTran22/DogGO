import type { ServerRequest } from '../../types'
import { parseInterval } from './intervalUtils'
import type { Channels } from './ChannelCheckboxes'

export type ServiceForm = {
  name: string
  interval: string
  grace: string
  channels: Channels
  discordChannelId: string | null
  slackWorkspaceId: string | null
  slackChannelId: string | null
}

export function buildServerRequest(form: ServiceForm):
  | { request: ServerRequest; error?: never }
  | { request?: never; error: string } {
  if (!form.name.trim()) return { error: 'Service name is required' }
  const intervalSec = parseInterval(form.interval)
  if (intervalSec === null) {
    return { error: 'Interval must be in HH:MM:SS format' }
  }
  const gracePeriod = parseInt(form.grace, 10)
  if (!gracePeriod || gracePeriod < 1) {
    return { error: 'Grace period must be at least 1.' }
  }
  return {
    request: {
      name: form.name.trim(),
      interval_sec: intervalSec,
      grace_period: gracePeriod,
      notify_channels: (['email', 'discord', 'slack'] as const).filter((c) => form.channels[c]),
      discord_channel_id: form.channels.discord ? form.discordChannelId : null,
      slack_workspace_id: form.channels.slack ? form.slackWorkspaceId : null,
      slack_channel_id: form.channels.slack ? form.slackChannelId : null,
    },
  }
}
