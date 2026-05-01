import { useQuery } from '@tanstack/react-query'
import { getDiscordChannels } from '../endpoints'
import { queryKeys } from '../queryKeys'
import { ApiError } from '../client'

export function useDiscordChannels(enabled = true) {
  return useQuery({
    queryKey: queryKeys.discord.channels,
    queryFn: getDiscordChannels,
    enabled,
    // 403 means the user needs to (re)link Discord — don't retry, the UI
    // shows a "Connect Discord" CTA.
    retry: (failureCount, error) => {
      if (error instanceof ApiError && error.status === 403) return false
      return failureCount < 1
    },
  })
}
