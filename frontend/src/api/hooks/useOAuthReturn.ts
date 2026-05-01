import { useEffect } from 'react'
import { useNavigate, useSearchParams } from 'react-router-dom'
import { useQueryClient } from '@tanstack/react-query'
import { queryKeys } from '../queryKeys'

const PENDING_MONITOR_KEY = 'wemgo_pending_monitor'

// Mirrors the OAuth-return handling in the static app (app.js).
// Handles ?linked=<provider>, ?link_error=<reason>, ?return_to=<route>
// query params produced by the backend OAuth callback redirects:
// invalidates the relevant React Query caches and navigates to the right
// page. Pending-monitor state stashed before redirect is left in
// sessionStorage for the destination page to consume.
export function useOAuthReturn() {
  const [params, setParams] = useSearchParams()
  const navigate = useNavigate()
  const qc = useQueryClient()

  useEffect(() => {
    const linked = params.get('linked')
    const linkError = params.get('link_error')
    const returnTo = params.get('return_to')
    if (!linked && !linkError) return

    if (linked) {
      qc.invalidateQueries({ queryKey: queryKeys.providers })
      qc.invalidateQueries({ queryKey: queryKeys.me })
      if (linked === 'discord') {
        qc.invalidateQueries({ queryKey: queryKeys.discord.channels })
      }
      if (linked === 'slack') {
        qc.invalidateQueries({ queryKey: queryKeys.slack.workspaces })
      }
    }

    // Strip the OAuth params so a refresh doesn't re-trigger this effect.
    const next = new URLSearchParams(params)
    next.delete('linked')
    next.delete('link_error')
    next.delete('return_to')
    setParams(next, { replace: true })

    const dest = returnTo === 'monitors' ? '/dashboard' : '/dashboard'
    navigate(dest, { replace: true })
  }, [params, setParams, navigate, qc])
}

export function getPendingMonitor<T = unknown>(): T | null {
  try {
    const raw = sessionStorage.getItem(PENDING_MONITOR_KEY)
    return raw ? (JSON.parse(raw) as T) : null
  } catch {
    return null
  }
}

export function setPendingMonitor(value: unknown) {
  try {
    sessionStorage.setItem(PENDING_MONITOR_KEY, JSON.stringify(value))
  } catch {
    // sessionStorage can throw in private mode — non-fatal
  }
}

export function clearPendingMonitor() {
  try {
    sessionStorage.removeItem(PENDING_MONITOR_KEY)
  } catch {
    // non-fatal
  }
}
