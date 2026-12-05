import { useEffect, useState } from 'react'
import { Link, useNavigate, useParams } from 'react-router-dom'
import Skeleton from '../components/Skeleton'
import Header from '../components/Header'
import Button from '../components/Button'
import { FormError } from '../components/Field'
import CoverageGapNotice from '../components/CoverageGapNotice'
import StatusBadge from '../components/StatusBadge'
import MonitorEventLog from '../components/MonitorEventLog'
import UptimeStrip from '../components/UptimeStrip'
import DeadlineBar from '../components/DeadlineBar'
import { useNow } from '../hooks/useNow'
import type { MonitorPage } from '../types'
import SettingsModal from '../components/modals/SettingsModal'
import {
  useMonitorPage,
  usePublicAccess,
  useSetPublicAccess,
} from '../api/hooks/useMonitorPage'
import { useMe } from '../api/hooks/useSession'
import { ApiError } from '../api/client'
import { absolutePublicUrl } from './publicUrl'
import styles from './MonitorEvents.module.css'

function formatTimestamp(value: string | null) {
  if (!value) return 'No heartbeat received yet'
  const date = new Date(value)
  if (Number.isNaN(date.getTime())) return 'Unavailable'
  return new Intl.DateTimeFormat(undefined, {
    dateStyle: 'medium',
    timeStyle: 'short',
  }).format(date)
}

async function writeClipboard(text: string) {
  try {
    if (navigator.clipboard?.writeText) {
      await navigator.clipboard.writeText(text)
      return true
    }
  } catch {
    // Fall back for browsers that expose the async API but deny it.
  }

  const textarea = document.createElement('textarea')
  textarea.value = text
  textarea.setAttribute('readonly', '')
  textarea.style.position = 'fixed'
  textarea.style.opacity = '0'
  document.body.appendChild(textarea)
  textarea.select()
  try {
    return document.execCommand('copy')
  } finally {
    textarea.remove()
  }
}

function MonitorEvents() {
  const navigate = useNavigate()
  const { id } = useParams<{ id: string }>()
  const me = useMe()
  const monitor = useMonitorPage(id)
  const publicAccess = usePublicAccess(id, Boolean(monitor.data?.is_owner))
  const setPublicAccess = useSetPublicAccess(id)
  const [settingsOpen, setSettingsOpen] = useState(false)
  const [disableConfirm, setDisableConfirm] = useState(false)
  const [copied, setCopied] = useState(false)

  const notFound =
    !id || (monitor.error instanceof ApiError && monitor.error.status === 404)

  useEffect(() => {
    window.scrollTo({ top: 0, left: 0 })
  }, [id])

  useEffect(() => {
    if (!monitor.data) return
    const previousTitle = document.title
    document.title = `${monitor.data.name} · DogGO`
    return () => {
      document.title = previousTitle
    }
  }, [monitor.data])

  function handleSignOut() {
    if (me.data) window.location.href = `/auth/${me.data.provider}/logout`
  }

  async function copyPublicUrl(url: string) {
    if (await writeClipboard(absolutePublicUrl(url))) {
      setCopied(true)
      window.setTimeout(() => setCopied(false), 1500)
    } else {
      setCopied(false)
    }
  }

  function disable() {
    if (!monitor.data) return
    setPublicAccess.mutate(false, {
      onSuccess: () => setDisableConfirm(false),
    })
  }

  const accessError =
    setPublicAccess.error instanceof ApiError
      ? setPublicAccess.error.message
      : setPublicAccess.error
        ? 'Could not update public access.'
        : undefined

  return (
    <div className={styles.page}>
      <Header
        user={me.data}
        onOpenSettings={() => setSettingsOpen(true)}
        onSignOut={handleSignOut}
      />

      {monitor.isLoading ? (
        <Skeleton label="Loading monitor…" variant="page" count={2} />
      ) : notFound ? (
        <div className={styles.notFound} role="alert">
          <h1>Monitor not found</h1>
          <p>
            This monitor does not exist or its owner has not made it public.
          </p>
          {me.data ? <Link to="/dashboard">Back to dashboard</Link> : null}
        </div>
      ) : monitor.isError || !monitor.data ? (
        <div className={styles.notFound} role="alert">
          <h1>Monitor temporarily unavailable</h1>
          <p>We couldn&apos;t load this monitor. Try again in a moment.</p>
          <Button variant="secondary" onClick={() => void monitor.refetch()}>
            Try again
          </Button>
        </div>
      ) : (
        <>
          <div className={styles.monitorHeader}>
            <div className={styles.title}>
              <h1>{monitor.data.name}</h1>
              <StatusBadge status={monitor.data.status} />
            </div>
            {monitor.data.is_owner ? (
              <Link to="/dashboard" className={styles.backLink}>
                ← Back to dashboard
              </Link>
            ) : null}
          </div>

          <CoverageGapNotice monitor={{
            monitoring_gap_started_at: monitor.data.outage_started_at,
            monitoring_gap_ended_at: monitor.data.outage_ended_at,
          }} />

          <PageDeadline page={monitor.data} />

          <dl className={styles.summary}>
            <div className={styles.summaryItem}>
              <dt>Last heartbeat</dt>
              <dd>{formatTimestamp(monitor.data.last_heartbeat_at)}</dd>
            </div>
            <div className={styles.summaryItem}>
              <dt>Status checked</dt>
              <dd>{formatTimestamp(monitor.data.observed_at)}</dd>
            </div>
          </dl>

          {monitor.data.is_owner ? (
            <section className={styles.section}>
              <div className={styles.sectionHeading}>Public access</div>
              {publicAccess.isLoading ? (
                <p className={styles.muted}>Loading public access settings…</p>
              ) : publicAccess.isError || !publicAccess.data ? (
                <p className={styles.inlineError} role="alert">
                  Couldn&apos;t load public access settings.{' '}
                  <button type="button" onClick={() => void publicAccess.refetch()}>
                    Retry
                  </button>
                </p>
              ) : publicAccess.data.enabled && publicAccess.data.public_url ? (
                <>
                  <p className={styles.muted}>
                    Anyone with this link can view the current status and event
                    history. Your heartbeat key and notification settings stay private.
                  </p>
                  <div className={styles.urlRow}>
                    <a
                      href={absolutePublicUrl(publicAccess.data.public_url)}
                      target="_blank"
                      rel="noopener noreferrer"
                      title={absolutePublicUrl(publicAccess.data.public_url)}
                    >
                      {absolutePublicUrl(publicAccess.data.public_url)}
                    </a>
                    <Button
                      variant="copy"
                      onClick={() => void copyPublicUrl(publicAccess.data.public_url!)}
                      aria-label="Copy public monitor URL"
                    >
                      {copied ? 'Copied!' : 'Copy'}
                    </Button>
                  </div>

                  {disableConfirm ? (
                    <div className={styles.confirmBox}>
                      <p>
                        This shared URL will stop working until public access is
                        enabled again. Only you can turn sharing back on.
                      </p>
                      <FormError message={accessError} />
                      <div className={styles.inlineActions}>
                        <Button
                          variant="ghost"
                          disabled={setPublicAccess.isPending}
                          onClick={() => {
                            setDisableConfirm(false)
                            setPublicAccess.reset()
                          }}
                        >
                          Cancel
                        </Button>
                        <Button
                          variant="danger"
                          disabled={setPublicAccess.isPending}
                          onClick={disable}
                        >
                          {setPublicAccess.isPending ? 'Disabling…' : 'Disable'}
                        </Button>
                      </div>
                    </div>
                  ) : (
                    <div className={styles.inlineActions}>
                      <Button
                        variant="danger"
                        onClick={() => {
                          setPublicAccess.reset()
                          setDisableConfirm(true)
                        }}
                      >
                        Disable
                      </Button>
                    </div>
                  )}
                </>
              ) : (
                <>
                  <p className={styles.muted}>
                    This page is private. Enable public access to share this monitor
                    without requiring viewers to sign in.
                  </p>
                  <FormError message={accessError} />
                  <Button
                    onClick={() => setPublicAccess.mutate(true)}
                    disabled={setPublicAccess.isPending}
                  >
                    {setPublicAccess.isPending
                      ? 'Enabling…'
                      : 'Enable public access'}
                  </Button>
                </>
              )}
            </section>
          ) : null}

          <section className={styles.section}>
            <div className={styles.sectionHeading}>Uptime</div>
            <UptimeStrip monitorId={monitor.data.id} />
          </section>

          <section className={styles.section}>
            <div className={styles.sectionHeading}>Event log</div>
            <MonitorEventLog monitorId={monitor.data.id} />
          </section>

        </>
      )}

      {/* Mounted only while open, so its profile/provider queries don't run on every page view. */}
      {me.data && settingsOpen ? (
        <SettingsModal
          open
          onClose={() => setSettingsOpen(false)}
          onSignedOut={() => navigate('/', { replace: true })}
        />
      ) : null}
    </div>
  )
}

export default MonitorEvents

// The countdown to the next expected ping, ticking every second. Its own
// component so the tick re-renders only the bar, not the whole page.
function PageDeadline({ page }: { page: MonitorPage }) {
  const now = useNow(1000)
  return (
    <div className={styles.deadline}>
      <DeadlineBar
        now={now}
        service={{
          status: page.status,
          last_ping_at: page.last_heartbeat_at,
          interval_sec: page.interval_sec,
          grace_period: page.grace_period,
          monitoring_gap_started_at: page.monitoring_gap_started_at,
          monitoring_gap_ended_at: page.monitoring_gap_ended_at,
        }}
      />
    </div>
  )
}
