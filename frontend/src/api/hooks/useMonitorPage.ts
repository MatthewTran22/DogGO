import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import {
  getMonitorPage,
  getMonitorUptime,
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

// The viewer's IANA time zone, so the strip's days start at local midnight.
export function viewerTimeZone(): string {
  return Intl.DateTimeFormat().resolvedOptions().timeZone || 'UTC'
}

// Uptime moves slowly (a day is one bar), so a minute between refreshes is
// plenty.
const UPTIME_POLL_MS = 60_000

export function useMonitorUptime(id: string | undefined) {
  const timeZone = viewerTimeZone()
  return useQuery({
    queryKey: queryKeys.monitorPage.uptime(id ?? '', timeZone),
    queryFn: () => getMonitorUptime(id as string, timeZone),
    enabled: Boolean(id),
    refetchInterval: UPTIME_POLL_MS,
  })
}
