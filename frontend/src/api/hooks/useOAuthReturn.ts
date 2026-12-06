import { useEffect } from 'react'
import { useNavigate, useSearchParams } from 'react-router-dom'
import { useQueryClient } from '@tanstack/react-query'
import { queryKeys } from '../queryKeys'

const PENDING_MONITOR_KEY = 'wemgo_pending_monitor'

// linkErrorMessage turns a ?link_error= code from the OAuth callback into
// the text shown to the user, or undefined for no (or an unknown) code.
export function linkErrorMessage(code: string | null | undefined): string | undefined {
  switch (code) {
    case 'provider_taken':
      return 'That account is already linked to a different user.'
    case 'already_linked':
      return 'You already have an account from that provider linked. Disconnect it first to link a different one.'
    default:
      return undefined
  }
}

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

    // return_to=monitors means the user kicked off the OAuth flow from inside
    // the Add/Edit Service modal — re-open that modal instead of Settings.
    // The originating modal stashed its state in sessionStorage; Dashboard
    // reads it on mount via getPendingMonitor().
    if (returnTo === 'monitors') {
      navigate('/dashboard', {
        replace: true,
        state: { reopenMonitor: true, linkError: linkError ?? null },
      })
      return
    }

    // Default: reopen the Settings modal on the Accounts tab.
    navigate('/dashboard', {
      replace: true,
      state: {
        openSettings: 'accounts' as const,
        linkError: linkError ?? null,
      },
    })
  }, [params, setParams, navigate, qc])
}

// PendingStash is the monitor form state saved before an OAuth or install
// redirect, so the form can reopen with the channel the user was enabling.
// Written by the Add/Edit modals (google) and the Discord/Slack pickers.
export type PendingStash = {
  add: boolean
  editId: string | null
  name: string
  channel: 'discord' | 'slack' | 'google'
}

// getPendingMonitor returns the saved stash. It comes back from
// sessionStorage unchecked, so every field may be missing.
export function getPendingMonitor(): Partial<PendingStash> | null {
  try {
    const raw = sessionStorage.getItem(PENDING_MONITOR_KEY)
    return raw ? (JSON.parse(raw) as Partial<PendingStash>) : null
  } catch {
    return null
  }
}

export function setPendingMonitor(value: PendingStash) {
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
