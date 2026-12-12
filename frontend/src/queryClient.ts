import { QueryClient } from '@tanstack/react-query'

// One factory for the browser app and the build-time prerenderer, so both use
// the same defaults (and the prerenderer gets a fresh client per page).
export function createQueryClient() {
  return new QueryClient({
    defaultOptions: {
      queries: {
        staleTime: 60_000,
        gcTime: 5 * 60_000,
        refetchOnWindowFocus: true,
        retry: 1,
      },
      mutations: {
        retry: 0,
      },
    },
  })
}
