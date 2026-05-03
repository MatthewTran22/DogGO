import { useEffect, useState } from 'react'
import { useLocation, useNavigate } from 'react-router-dom'
import Header from '../components/Header'
import SectionHeader from '../components/SectionHeader'
import ServiceCard from '../components/ServiceCard'
import EmptyState from '../components/EmptyState'
import AddServiceModal from '../components/modals/AddServiceModal'
import EditServiceModal from '../components/modals/EditServiceModal'
import DeleteServiceModal from '../components/modals/DeleteServiceModal'
import RotateKeyModal from '../components/modals/RotateKeyModal'
import QuickStartModal from '../components/modals/QuickStartModal'
import SettingsModal, { type Tab as SettingsTab } from '../components/modals/SettingsModal'
import { useMe } from '../api/hooks/useSession'
import { useServers } from '../api/hooks/useServers'
import { ApiError } from '../api/client'
import type { Monitor } from '../types'
import styles from './Dashboard.module.css'

type SortValue = 'created' | 'name' | 'status'

function Dashboard() {
  const navigate = useNavigate()
  const location = useLocation()
  const me = useMe()

  const [search, setSearch] = useState('')
  const [sort, setSort] = useState<SortValue>('created')
  const [page, setPage] = useState(1)

  const servers = useServers({ page, sort, search })

  // OAuth-return: useOAuthReturn navigates here with state.openSettings set
  // to the tab the modal should open on. Captured once at mount via lazy
  // useState so it survives the state-clearing effect below.
  const [oauthInitialTab, setOauthInitialTab] = useState<SettingsTab | null>(
    () => {
      const s = location.state as { openSettings?: SettingsTab } | null
      return s?.openSettings ?? null
    },
  )
  const [addOpen, setAddOpen] = useState(false)
  const [quickOpen, setQuickOpen] = useState(false)
  const [settingsOpen, setSettingsOpen] = useState(oauthInitialTab !== null)
  const [editTarget, setEditTarget] = useState<Monitor | null>(null)
  const [deleteTarget, setDeleteTarget] = useState<Monitor | null>(null)
  const [rotateTarget, setRotateTarget] = useState<Monitor | null>(null)

  // Clear the router state so a hard refresh of /dashboard after an OAuth
  // return doesn't reopen the Settings modal again.
  useEffect(() => {
    if (location.state) {
      navigate(location.pathname, { replace: true, state: null })
    }
    // Run once on mount.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [])

  // Reset page when search/sort change so we don't request page 5 of a
  // freshly-narrowed list.
  useEffect(() => {
    // eslint-disable-next-line react-hooks/set-state-in-effect
    setPage(1)
  }, [search, sort])

  // If /api/me returns 401, the global handler in App.tsx redirects to /.
  // Render nothing in the meantime to avoid a flash of the dashboard chrome.
  if (me.isError && me.error instanceof ApiError && me.error.status === 401) {
    return null
  }

  if (!me.data) {
    return <p className={styles.statusMessage}>Loading…</p>
  }

  const list = servers.data?.servers ?? []
  const usage = servers.data
    ? {
        used: servers.data.monitor_count,
        limit: servers.data.monitor_limit ?? Infinity,
      }
    : undefined

  function handleSignOut() {
    if (me.data) {
      window.location.href = `/auth/${me.data.provider}/logout`
    }
  }

  return (
    <div className={styles.view}>
      <Header
        user={me.data}
        onOpenSettings={() => setSettingsOpen(true)}
        onSignOut={handleSignOut}
      />
      <SectionHeader
        title="Your Services"
        usage={usage}
        search={search}
        onSearchChange={setSearch}
        sort={sort}
        onSortChange={setSort}
        onQuickStart={() => setQuickOpen(true)}
        onAdd={() => setAddOpen(true)}
      />
      {servers.isLoading ? (
        <p className={styles.statusMessage}>Loading services…</p>
      ) : servers.isError ? (
        <p className={styles.statusMessage} role="alert">
          Couldn’t load services.{' '}
          <button
            type="button"
            className={styles.retry}
            onClick={() => {
              void servers.refetch()
            }}
          >
            Retry
          </button>
        </p>
      ) : list.length === 0 ? (
        <EmptyState>
          {search ? (
            <p>No services match your search.</p>
          ) : (
            <>
              <p>No services yet.</p>
              <p>Add one to get started monitoring.</p>
            </>
          )}
        </EmptyState>
      ) : (
        <div className={styles.list}>
          {list.map((service) => (
            <ServiceCard
              key={service.id}
              service={service}
              onEdit={setEditTarget}
              onRotate={setRotateTarget}
              onDelete={setDeleteTarget}
            />
          ))}
        </div>
      )}

      <AddServiceModal
        key={`add-${addOpen}`}
        open={addOpen}
        onClose={() => setAddOpen(false)}
      />
      <EditServiceModal
        key={`edit-${editTarget?.id ?? 'closed'}`}
        open={editTarget !== null}
        onClose={() => setEditTarget(null)}
        service={editTarget}
      />
      <DeleteServiceModal
        key={`delete-${deleteTarget?.id ?? 'closed'}`}
        open={deleteTarget !== null}
        onClose={() => setDeleteTarget(null)}
        service={deleteTarget}
      />
      <RotateKeyModal
        key={`rotate-${rotateTarget?.id ?? 'closed'}`}
        open={rotateTarget !== null}
        onClose={() => setRotateTarget(null)}
        service={rotateTarget}
      />
      <QuickStartModal open={quickOpen} onClose={() => setQuickOpen(false)} />
      <SettingsModal
        key={`settings-${settingsOpen}`}
        open={settingsOpen}
        initialTab={oauthInitialTab ?? undefined}
        onClose={() => {
          setSettingsOpen(false)
          setOauthInitialTab(null)
        }}
        onSignedOut={() => navigate('/', { replace: true })}
      />
    </div>
  )
}

export default Dashboard
