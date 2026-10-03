import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import {
  getMonitorPage,
  getPublicAccess,
  setPublicAccess,
} from '../endpoints'
import { queryKeys } from '../queryKeys'

const MONITOR_PAGE_POLL_MS = 20_000

export function useMonitorPage(id: string | undefined) {
  return useQuery({
    queryKey: queryKeys.monitorPage.detail(id ?? ''),
    queryFn: () => getMonitorPage(id as string),
    enabled: Boolean(id),
    refetchInterval: MONITOR_PAGE_POLL_MS,
    retry: (failureCount, error) => {
      if (
        typeof error === 'object' &&
        error !== null &&
        'status' in error &&
        error.status === 404
      ) {
        return false
      }
      return failureCount < 1
    },
  })
}

export function usePublicAccess(id: string | undefined, isOwner: boolean) {
  return useQuery({
    queryKey: queryKeys.monitorPage.publicAccess(id ?? ''),
    queryFn: () => getPublicAccess(id as string),
    enabled: Boolean(id) && isOwner,
  })
}

export function useSetPublicAccess(id: string | undefined) {
  const queryClient = useQueryClient()
  return useMutation({
    mutationFn: (enabled: boolean) => setPublicAccess(id as string, enabled),
    onSuccess: (data) => {
      if (!id) return
      queryClient.setQueryData(queryKeys.monitorPage.publicAccess(id), data)
    },
  })
}
