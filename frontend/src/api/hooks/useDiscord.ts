import { useQuery } from '@tanstack/react-query'
import { getDiscordChannels } from '../endpoints'
import { queryKeys } from '../queryKeys'
import { ApiError } from '../client'

export function useDiscordChannels(enabled = true) {
  return useQuery({
    queryKey: queryKeys.discord.channels,
    queryFn: getDiscordChannels,
    enabled,
    // Force a fresh fetch every time a modal mounts the picker. Mirrors the
    // legacy `discordGuilds = null` reset on modal open — guarantees the
    // post-OAuth state isn't masked by a stale 403.
    staleTime: 0,
    // 403 means the user needs to (re)link Discord — don't retry, the UI
    // shows a "Connect Discord" CTA.
    retry: (failureCount, error) => {
      if (error instanceof ApiError && error.status === 403) return false
      return failureCount < 1
    },
  })
}
