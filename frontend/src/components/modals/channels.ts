// The alert channels a monitor can enable, in display and request order.
export const CHANNELS = ['email', 'discord'] as const

export type Channel = (typeof CHANNELS)[number]

export type Channels = Record<Channel, boolean>

export const CHANNEL_LABELS: Record<Channel, string> = {
  email: 'Email',
  discord: 'Discord',
}

// The checked channels, as the API's notify_channels list.
export function toNotifyChannels(channels: Channels): Channel[] {
  return CHANNELS.filter((c) => channels[c])
}
