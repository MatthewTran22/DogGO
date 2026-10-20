import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import {
  getSlackChannels,
  getSlackWorkspaces,
  uninstallSlackWorkspace,
} from '../endpoints'
import { queryKeys } from '../queryKeys'

export function useSlackWorkspaces(enabled = true) {
  return useQuery({
    queryKey: queryKeys.slack.workspaces,
    queryFn: getSlackWorkspaces,
    enabled,
    // Force a fresh fetch on every modal mount so a workspace just installed
    // via OAuth isn't masked by a cached empty list.
    staleTime: 0,
  })
}

export function useSlackChannels(workspaceId: string | undefined) {
  return useQuery({
    queryKey: workspaceId
      ? queryKeys.slack.channels(workspaceId)
      : queryKeys.slack.channels(''),
    queryFn: () => getSlackChannels(workspaceId as string),
    enabled: Boolean(workspaceId),
  })
}

export function useUninstallSlackWorkspace() {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: (workspaceId: string) => uninstallSlackWorkspace(workspaceId),
    onSuccess: () => {
      qc.invalidateQueries({ queryKey: queryKeys.slack.workspaces })
      qc.invalidateQueries({ queryKey: queryKeys.servers.all })
    },
  })
}
