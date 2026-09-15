import { useInfiniteQuery } from '@tanstack/react-query'
import {
  listMonitorEvents,
  type MonitorEventsCursor,
} from '../endpoints'
import { queryKeys } from '../queryKeys'

// Historical events don't change once written, so the default 60s staleTime
// from App.tsx is fine — no refetchInterval needed.
export function useMonitorEvents(id: string | undefined) {
  return useInfiniteQuery({
    queryKey: id
      ? queryKeys.monitorEvents.list(id) 
      : queryKeys.monitorEvents.list(''), 
    queryFn: ({ pageParam }) => listMonitorEvents(id as string, pageParam),
    initialPageParam: undefined as MonitorEventsCursor | undefined,
    getNextPageParam: (last) =>
      last.next_before && last.next_before_id
        ? { before: last.next_before, before_id: last.next_before_id }
        : undefined,
    enabled: Boolean(id),
  })
}
