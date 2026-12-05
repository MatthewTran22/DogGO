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
import { useDebouncedValue } from '../hooks/useDebouncedValue'
import {
  clearPendingMonitor,
  getPendingMonitor,
} from '../api/hooks/useOAuthReturn'
import { ApiError } from '../api/client'
import Button from '../components/Button'
import Skeleton from '../components/Skeleton'
import type { Monitor } from '../types'
import styles from './Dashboard.module.css'

type PendingStash = {
  add?: boolean
  editId?: string | null
  name?: string
  channel?: 'email' | 'discord' | 'slack' | 'google'
}

type SortValue = 'created' | 'name' | 'status'

// Wait this long after the last keystroke before searching, so typing a word
// sends one request instead of one per letter.
const SEARCH_DEBOUNCE_MS = 300

function Dashboard() {
  const navigate = useNavigate()
  const location = useLocation()
  const me = useMe()

  const [search, setSearch] = useState('')
  const [sort, setSort] = useState<SortValue>('created')
  const [page, setPage] = useState(1)
  const debouncedSearch = useDebouncedValue(search, SEARCH_DEBOUNCE_MS)

  const servers = useServers({ page, sort, search: debouncedSearch })

  // OAuth-return: useOAuthReturn navigates here with state.openSettings set
  // to the tab the modal should open on, OR with state.reopenMonitor when
  // the user kicked off the OAuth flow from inside the Add/Edit Service
  // modal. Both are captured once at mount via lazy useState so they survive
  // the state-clearing effect below.
  const [oauthInitialTab, setOauthInitialTab] = useState<SettingsTab | null>(
    () => {
      const s = location.state as { openSettings?: SettingsTab } | null
      return s?.openSettings ?? null
    },
  )
  const [reopenMonitor] = useState<boolean>(() => {
    const s = location.state as { reopenMonitor?: boolean } | null
    return Boolean(s?.reopenMonitor)
  })
  // Scope link errors to the originating flow so the message doesn't leak
  // across modals (e.g. Settings showing an error from a monitors-flow attempt).
  const [linkErrorForMonitor, setLinkErrorForMonitor] = useState<string | null>(
    () => {
      const s = location.state as {
        reopenMonitor?: boolean
        linkError?: string | null
      } | null
      return s?.reopenMonitor ? (s.linkError ?? null) : null
    },
  )
  const [linkErrorForSettings, setLinkErrorForSettings] = useState<
    string | null
  >(() => {
    const s = location.state as {
      openSettings?: SettingsTab
      linkError?: string | null
    } | null
    return s?.openSettings ? (s.linkError ?? null) : null
  })
  const [pendingEditId, setPendingEditId] = useState<string | null>(() => {
    if (!reopenMonitor) return null
    const stash = getPendingMonitor<PendingStash>()
    return stash?.editId ?? null
  })

  const [addOpen, setAddOpen] = useState(
    () => reopenMonitor && pendingEditId === null,
  )
  const [quickOpen, setQuickOpen] = useState(false)
  const [settingsOpen, setSettingsOpen] = useState(oauthInitialTab !== null)
  const [editTarget, setEditTarget] = useState<Monitor | null>(null)
  const [deleteTarget, setDeleteTarget] = useState<Monitor | null>(null)
  const [rotateTarget, setRotateTarget] = useState<Monitor | null>(null)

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
  }, [debouncedSearch, sort])

  // If the last item on the last page is deleted, the current page no longer
  // exists; step back instead of showing an empty list.
  const totalPages = servers.data
    ? Math.max(1, Math.ceil(servers.data.total / servers.data.per_page))
    : 1
  useEffect(() => {
    if (servers.data && page > totalPages) {
      // eslint-disable-next-line react-hooks/set-state-in-effect
      setPage(totalPages)
    }
  }, [servers.data, page, totalPages])

  // Resolve the pending edit target once servers load. If the monitor isn't
  // found, fall back to opening the Add modal so the user isn't stranded.
  useEffect(() => {
    if (!pendingEditId || !servers.data) return
    const match = servers.data.servers.find((s) => s.id === pendingEditId)
    if (!match) clearPendingMonitor()
    // eslint-disable-next-line react-hooks/set-state-in-effect
    setEditTarget(match ?? null)
    setAddOpen(match ? false : true)
    setPendingEditId(null)
  }, [pendingEditId, servers.data])

  // If /api/me returns 401, the global handler in App.tsx redirects to /.
  // Render nothing in the meantime to avoid a flash of the dashboard chrome.
  if (me.isError && me.error instanceof ApiError && me.error.status === 401) {
    return null
  }

  if (!me.data) {
    return (
      <div className={styles.view}>
        <Skeleton label="Loading…" variant="card" />
      </div>
    )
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
        title="Monitors"
        usage={usage}
        search={search}
        onSearchChange={setSearch}
        sort={sort}
        onSortChange={setSort}
        onQuickStart={() => setQuickOpen(true)}
        onAdd={() => setAddOpen(true)}
      />
      <DashboardCoverageGapNotice monitors={list} />
      {servers.isLoading ? (
        <Skeleton label="Loading monitors…" variant="card" />
      ) : servers.isError ? (
        <p className={styles.statusMessage} role="alert">
          Couldn’t load your monitors.{' '}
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
          {debouncedSearch ? (
            <p>No monitors match your search.</p>
          ) : (
            <>
              <p>No monitors yet.</p>
              <p>Add one for each job you want DogGO to watch.</p>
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
              onEdit={setEditTarget}
              onRotate={setRotateTarget}
              onDelete={setDeleteTarget}
            />
          ))}
        </div>
      )}
      {totalPages > 1 && (
        <nav className={styles.pagination} aria-label="Monitors pagination">
          <Button
            variant="secondary"
            size="sm"
            disabled={page <= 1}
            onClick={() => setPage((p) => p - 1)}
          >
            Previous
          </Button>
          <span className={styles.pageLabel}>
            Page {page} of {totalPages}
          </span>
          <Button
            variant="secondary"
            size="sm"
            disabled={page >= totalPages}
            onClick={() => setPage((p) => p + 1)}
          >
            Next
          </Button>
        </nav>
      )}

      {/* Modals mount only while open, so their queries (profile, linked
          providers, channels) run when someone opens one, not on every
          dashboard load. Unmounting also resets each form on close. */}
      {addOpen && (
        <AddServiceModal
          open
          onClose={() => {
            setAddOpen(false)
            setLinkErrorForMonitor(null)
          }}
          linkError={linkErrorForMonitor}
        />
      )}
      {editTarget !== null && (
        <EditServiceModal
          key={editTarget.id}
          open
          onClose={() => {
            setEditTarget(null)
            setLinkErrorForMonitor(null)
          }}
          service={editTarget}
          linkError={linkErrorForMonitor}
        />
      )}
      {deleteTarget !== null && (
        <DeleteServiceModal
          key={deleteTarget.id}
          open
          onClose={() => setDeleteTarget(null)}
          service={deleteTarget}
        />
      )}
      {rotateTarget !== null && (
        <RotateKeyModal
          key={rotateTarget.id}
          open
          onClose={() => setRotateTarget(null)}
          service={rotateTarget}
        />
      )}
      {quickOpen && <QuickStartModal open onClose={() => setQuickOpen(false)} />}
      {settingsOpen && (
        <SettingsModal
          open
          initialTab={oauthInitialTab ?? undefined}
          linkError={linkErrorForSettings}
          onClose={() => {
            setSettingsOpen(false)
            setOauthInitialTab(null)
            setLinkErrorForSettings(null)
          }}
          onSignedOut={() => navigate('/', { replace: true })}
        />
      )}
    </div>
  )
}

export default Dashboard
