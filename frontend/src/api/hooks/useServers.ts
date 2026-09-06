import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import {
  createServer,
  deleteServer,
  getServer,
  listServers,
  rotateApiKey,
  updateServer,
} from '../endpoints'
import { queryKeys, type ServersListParams } from '../queryKeys'
import type { ServerRequest } from '../../types'

const POLL_MS = 10_000

export function useServers(params: ServersListParams) {
  return useQuery({
    queryKey: queryKeys.servers.list(params),
    queryFn: () => listServers(params),
    refetchInterval: POLL_MS,
    placeholderData: (prev) => prev,
  })
}

export function useServer(id: string | undefined) {
  return useQuery({
    queryKey: id ? queryKeys.servers.detail(id) : queryKeys.servers.detail(''),
    queryFn: () => getServer(id as string),
    enabled: Boolean(id),
    // Same cadence as the dashboard list: the monitor page shows live state
    // (status, and the suppressed-report count that climbs while a service is
    // inside its report cooldown), which would otherwise sit stale on screen.
    refetchInterval: POLL_MS,
  })
}

export function useCreateServer() {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: (body: ServerRequest) => createServer(body),
    onSuccess: () => {
      qc.invalidateQueries({ queryKey: queryKeys.servers.all })
    },
  })
}

export function useUpdateServer(id: string) {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: (body: ServerRequest) => updateServer(id, body),
    onSuccess: () => {
      qc.invalidateQueries({ queryKey: queryKeys.servers.all })
      qc.invalidateQueries({ queryKey: queryKeys.servers.detail(id) })
    },
  })
}

export function useDeleteServer() {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: (id: string) => deleteServer(id),
    onSuccess: () => {
      qc.invalidateQueries({ queryKey: queryKeys.servers.all })
    },
  })
}

export function useRotateApiKey() {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: (id: string) => rotateApiKey(id),
    onSuccess: () => {
      qc.invalidateQueries({ queryKey: queryKeys.servers.all })
    },
  })
}
