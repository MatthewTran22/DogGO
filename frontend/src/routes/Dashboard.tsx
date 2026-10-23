import { useEffect, useState } from 'react'
import { useLocation, useNavigate } from 'react-router-dom'
import Header from '../components/Header'
import SectionHeader from '../components/SectionHeader'
import ServiceCard from '../components/ServiceCard'
import { DashboardCoverageGapNotice } from '../components/CoverageGapNotice'
import EmptyState from '../components/EmptyState'
import AddServiceModal from '../components/modals/AddServiceModal'
import EditServiceModal from '../components/modals/EditServiceModal'
import DeleteServiceModal from '../components/modals/DeleteServiceModal'
import RotateKeyModal from '../components/modals/RotateKeyModal'
import QuickStartModal from '../components/modals/QuickStartModal'
import SettingsModal, { type Tab as SettingsTab } from '../components/modals/SettingsModal'
import { useMe } from '../api/hooks/useSession'
import { useServers } from '../api/hooks/useServers'
import {
  clearPendingMonitor,
  getPendingMonitor,
} from '../api/hooks/useOAuthReturn'
import { ApiError } from '../api/client'
import type { Monitor } from '../types'
import styles from './Dashboard.module.css'

type SortValue = 'created' | 'name' | 'status'

type ActiveModal =
  | { kind: 'add'; linkError?: string | null }
  | { kind: 'edit'; service: Monitor; linkError?: string | null }
  | { kind: 'pending-edit'; id: string; linkError?: string | null }
  | { kind: 'delete' | 'rotate'; service: Monitor }
  | { kind: 'quick' }
  | { kind: 'settings'; initialTab?: SettingsTab; linkError?: string | null }
  | null

function Dashboard() {
  const navigate = useNavigate()
  const location = useLocation()
  const me = useMe()

  const [search, setSearch] = useState('')
  const [sort, setSort] = useState<SortValue>('created')
  const [page, setPage] = useState(1)

  const servers = useServers({ page, sort, search })

  // Capture the OAuth destination before the router state is cleared.
  const [modal, setModal] = useState<ActiveModal>(() => {
    const state = location.state as {
      reopenMonitor?: boolean
      openSettings?: SettingsTab
      linkError?: string | null
    } | null
    if (state?.reopenMonitor) {
      const editId = getPendingMonitor()?.editId
      return editId
        ? { kind: 'pending-edit', id: editId, linkError: state.linkError }
        : { kind: 'add', linkError: state.linkError }
    }
    return state?.openSettings
      ? { kind: 'settings', initialTab: state.openSettings, linkError: state.linkError }
      : null
  })
  const closeModal = () => setModal(null)

  // Clear the router state so a hard refresh of /dashboard after an OAuth
  // return doesn't reopen the modal again.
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

  // Wait for the list before mounting Edit; hidden forms must not consume
  // its OAuth stash. Keep the existing Add fallback for a missing monitor.
  useEffect(() => {
    if (modal?.kind !== 'pending-edit' || !servers.data) return
    const match = servers.data.servers.find((s) => s.id === modal.id)
    if (!match) clearPendingMonitor()
    // eslint-disable-next-line react-hooks/set-state-in-effect
    setModal(match
      ? { kind: 'edit', service: match, linkError: modal.linkError }
      : { kind: 'add', linkError: modal.linkError })
  }, [modal, servers.data])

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
        onOpenSettings={() => setModal({ kind: 'settings' })}
        onSignOut={handleSignOut}
      />
      <SectionHeader
        title="Your Services"
        usage={usage}
        search={search}
        onSearchChange={setSearch}
        sort={sort}
        onSortChange={setSort}
        onQuickStart={() => setModal({ kind: 'quick' })}
        onAdd={() => setModal({ kind: 'add' })}
      />
      <DashboardCoverageGapNotice monitors={list} />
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
              onOpen={(selected) => navigate(`/monitor/${selected.id}`)}
              onEdit={(service) => setModal({ kind: 'edit', service })}
              onRotate={(service) => setModal({ kind: 'rotate', service })}
              onDelete={(service) => setModal({ kind: 'delete', service })}
            />
          ))}
        </div>
      )}

      {modal?.kind === 'add' && (
        <AddServiceModal open onClose={closeModal} linkError={modal.linkError} />
      )}
      {modal?.kind === 'edit' && (
        <EditServiceModal
          key={modal.service.id}
          open
          onClose={closeModal}
          service={modal.service}
          linkError={modal.linkError}
        />
      )}
      {modal?.kind === 'delete' && (
        <DeleteServiceModal key={modal.service.id} open onClose={closeModal} service={modal.service} />
      )}
      {modal?.kind === 'rotate' && (
        <RotateKeyModal key={modal.service.id} open onClose={closeModal} service={modal.service} />
      )}
      {modal?.kind === 'quick' && (
        <QuickStartModal open onClose={closeModal} />
      )}
      {modal?.kind === 'settings' && (
        <SettingsModal
          open
          initialTab={modal.initialTab}
          linkError={modal.linkError}
          onClose={closeModal}
          onSignedOut={() => navigate('/', { replace: true })}
        />
      )}
    </div>
  )
}

export default Dashboard
