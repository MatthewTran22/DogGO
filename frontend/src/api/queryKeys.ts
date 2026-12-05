// Central key factory. Hooks reference these so cache invalidation stays
// consistent — never hand-build a key inline.

export type ServersListParams = {
  page: number
  sort: 'created' | 'name' | 'status'
  search: string
}

export const queryKeys = {
  me: ['me'] as const,
  config: ['config'] as const,
  userProfile: ['user', 'profile'] as const,
  providers: ['providers'] as const,
  servers: {
    all: ['servers'] as const,
    list: (params: ServersListParams) => ['servers', 'list', params] as const,
    detail: (id: string) => ['servers', 'detail', id] as const,
  },
  monitorEvents: {
    list: (id: string) => ['monitor-events', id] as const,
  },
  monitorPage: {
    detail: (id: string) => ['monitor-page', id] as const,
    uptime: (id: string, timeZone: string) => ['monitor-page', id, 'uptime', timeZone] as const,
    publicAccess: (id: string) => ['monitor-page', id, 'public-access'] as const,
  },
  discord: {
    channels: ['discord', 'channels'] as const,
  },
  slack: {
    workspaces: ['slack', 'workspaces'] as const,
    channels: (workspaceId: string) =>
      ['slack', 'channels', workspaceId] as const,
  },
}
