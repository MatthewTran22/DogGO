import { useQuery } from '@tanstack/react-query'
import { getConfig, getMe } from '../endpoints'
import { queryKeys } from '../queryKeys'
import { ApiError } from '../client'

export function useMe() {
  return useQuery({
    queryKey: queryKeys.me,
    queryFn: getMe,
    retry: (failureCount, error) => {
      if (error instanceof ApiError && error.status === 401) return false
      return failureCount < 1
    },
  })
}

export function useConfig() {
  return useQuery({
    queryKey: queryKeys.config,
    queryFn: getConfig,
    staleTime: Infinity,
  })
}
