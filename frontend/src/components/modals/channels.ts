import { useConfig } from '../../api/hooks/useSession'

// Alert channels, in display order. Each one can be turned on or off by the
// deployment; GET /api/config `features` lists the ones that are on.
export const CHANNELS = ['email', 'discord', 'slack'] as const

export type Channel = (typeof CHANNELS)[number]

export type Channels = Record<Channel, boolean>

export const CHANNEL_LABELS: Record<Channel, string> = {
  email: 'Email',
  discord: 'Discord',
  slack: 'Slack',
}

// availableChannels lists the channels the deployment turned on, in display
// order. Unknown feature names are ignored.
export function availableChannels(features: readonly string[]): Channel[] {
  return CHANNELS.filter((c) => features.includes(c))
}

// toNotifyChannels lists the checked channels that are available, in display
// order. A channel that is checked but turned off is dropped.
export function toNotifyChannels(channels: Channels, available: readonly Channel[]): Channel[] {
  return CHANNELS.filter((c) => channels[c] && available.includes(c))
}

// The Monitor form (useMonitorForm) keeps two values: `defaults` (the saved channels, or
// the sign-up provider's channel and any channel the user was enabling before
// an OAuth redirect) and `edited` (null until the user touches a checkbox).
// They show `edited ?? restrictChannels(defaults, available)`, so defaults
// are re-restricted when the config arrives, but never over the user's edits.
//
// restrictChannels unchecks channels that are turned off. If that leaves
// nothing checked, it checks the first available channel, like the backend's
// Restrict. Unlike Restrict, a selection that was already empty stays empty:
// Restrict only sees saved monitors, which always have a channel, while the
// Add form starts empty on purpose for sign-ups whose provider isn't a
// channel (GitHub).
export function restrictChannels(channels: Channels, available: readonly Channel[]): Channels {
  const next = Object.fromEntries(
    CHANNELS.map((c) => [c, channels[c] && available.includes(c)]),
  ) as Channels
  const hidSome = CHANNELS.some((c) => channels[c] && !next[c])
  if (hidSome && !CHANNELS.some((c) => next[c]) && available.length > 0) {
    next[available[0]] = true
  }
  return next
}

// useAvailableChannels reads the turned-on channels from the config, or null
// while it loads. Nothing is offered until then, so the form never shows (or
// sends) a channel that turns out to be off.
export function useAvailableChannels(): Channel[] | null {
  const features = useConfig().data?.features
  return features ? availableChannels(features) : null
}
