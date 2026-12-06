import { useConfig } from '../../api/hooks/useSession'

// Alert channels, in display order. Email is always available; the others
// are optional features the deployment turns on (GET /api/config `features`).
export const CHANNELS = ['email', 'discord', 'slack'] as const

export type Channel = (typeof CHANNELS)[number]

export type Channels = Record<Channel, boolean>

export const CHANNEL_LABELS: Record<Channel, string> = {
  email: 'Email',
  discord: 'Discord',
  slack: 'Slack',
}

// availableChannels is email plus every channel the deployment turned on.
// Unknown feature names are ignored.
export function availableChannels(features: readonly string[] | undefined): Channel[] {
  return CHANNELS.filter((c) => c === 'email' || (features ?? []).includes(c))
}

// toNotifyChannels lists the checked channels that are available, in display
// order. A channel that is checked but turned off is dropped.
export function toNotifyChannels(channels: Channels, available: readonly Channel[]): Channel[] {
  return CHANNELS.filter((c) => channels[c] && available.includes(c))
}

// restrictChannels unchecks channels that are turned off. If that leaves
// nothing checked it checks email, like the backend, which falls back to email
// for a monitor left with no channel. A selection that was already empty
// stays empty.
export function restrictChannels(channels: Channels, available: readonly Channel[]): Channels {
  const next: Channels = { email: false, discord: false, slack: false }
  for (const c of CHANNELS) next[c] = channels[c] && available.includes(c)
  const hidSome = CHANNELS.some((c) => channels[c] && !next[c])
  if (hidSome && !CHANNELS.some((c) => next[c])) next.email = true
  return next
}

// useAvailableChannels reads the turned-on channels from the config. Until
// the config loads only email is offered, so Slack never flashes in.
export function useAvailableChannels(): Channel[] {
  return availableChannels(useConfig().data?.features)
}
