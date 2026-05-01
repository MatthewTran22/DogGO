import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { listProviders, unlinkProvider } from '../endpoints'
import { queryKeys } from '../queryKeys'
import type { Provider } from '../../types'

export function useProviders() {
  return useQuery({
    queryKey: queryKeys.providers,
    queryFn: listProviders,
  })
}

export function useUnlinkProvider() {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: (provider: Provider) => unlinkProvider(provider),
    onSuccess: () => {
      qc.invalidateQueries({ queryKey: queryKeys.providers })
      qc.invalidateQueries({ queryKey: queryKeys.me })
      qc.invalidateQueries({ queryKey: queryKeys.discord.channels })
    },
  })
}
