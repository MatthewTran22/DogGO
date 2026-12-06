import type { Monitor } from '../types'

// The fields the countdown needs. Due time and deadline are computed by the
// API (docs/adr/0001); this file only measures now against them. The monitor
// page calls its last heartbeat last_heartbeat_at.
export type Schedule = Pick<Monitor, 'status' | 'last_ping_at' | 'due_at' | 'deadline_at'>

export type DeadlineState = 'on-time' | 'grace' | 'overdue'

export type Deadline = {
  state: DeadlineState
  // Elapsed share of the window from the last heartbeat to the deadline, 0–1.
  fraction: number
  // Where the due time falls in that window, 0–1.
  dueAt: number
  // Seconds until the next ping is due (on-time), or until the monitor is
  // marked down (grace). 0 once overdue.
  secondsLeft: number
}

// How far an active monitor is through its check-in window. Null when there
// is nothing to count down: not active (down and unknown say so already) or
// no heartbeat yet.
export function deadlineFor(monitor: Schedule, nowMs: number): Deadline | null {
  if (monitor.status !== 'active' || !monitor.last_ping_at || !monitor.due_at || !monitor.deadline_at) return null

  const start = Date.parse(monitor.last_ping_at)
  const due = Date.parse(monitor.due_at)
  const deadline = Date.parse(monitor.deadline_at)
  const window = deadline - start
  if (window <= 0) return null

  const fraction = Math.min(1, Math.max(0, nowMs - start) / window)
  const dueAt = (due - start) / window

  if (nowMs < due) {
    return { state: 'on-time', fraction, dueAt, secondsLeft: Math.ceil((due - nowMs) / 1000) }
  }
  if (nowMs < deadline) {
    return { state: 'grace', fraction, dueAt, secondsLeft: Math.ceil((deadline - nowMs) / 1000) }
  }
  // Past the deadline, but the stale checker hasn't marked it down yet.
  return { state: 'overdue', fraction: 1, dueAt, secondsLeft: 0 }
}

// "45 s", "4 min", "2 h", "3 d": the coarse units the landing page uses.
export function formatDuration(seconds: number): string {
  const s = Math.max(0, Math.floor(seconds))
  if (s < 60) return `${s} s`
  if (s < 3600) return `${Math.floor(s / 60)} min`
  if (s < 86400) return `${Math.floor(s / 3600)} h`
  return `${Math.floor(s / 86400)} d`
}

// How often a monitor expects a ping, in words: "every hour", "every 15 min",
// "every 1 h 30 min". Exact, unlike formatDuration, since it is configuration.
export function formatEvery(seconds: number): string {
  if (seconds === 60) return 'every minute'
  if (seconds === 3600) return 'every hour'
  if (seconds === 86400) return 'every day'
  const parts: string[] = []
  const d = Math.floor(seconds / 86400)
  const h = Math.floor((seconds % 86400) / 3600)
  const m = Math.floor((seconds % 3600) / 60)
  const s = seconds % 60
  if (d) parts.push(`${d} d`)
  if (h) parts.push(`${h} h`)
  if (m) parts.push(`${m} min`)
  if (s) parts.push(`${s} s`)
  return `every ${parts.join(' ') || '0 s'}`
}

// One plain sentence per monitor, in the landing page's words.
export function statusLine(monitor: Monitor, nowMs: number): string {
  const every = formatEvery(monitor.interval_sec)
  const ago = monitor.last_ping_at
    ? formatDuration((nowMs - Date.parse(monitor.last_ping_at)) / 1000)
    : null
  switch (monitor.status) {
    case 'pending':
      return 'Waiting for its first ping'
    case 'paused':
      return 'Paused'
    case 'down':
      return ago ? `No ping for ${ago}, expected ${every}` : `No ping yet, expected ${every}`
    case 'unknown':
      return 'DogGO wasn’t monitoring for a while. Waiting for the next ping'
    case 'active':
      return ago ? `Checked in ${ago} ago, ${every}` : `Expected ${every}`
  }
}

export function deadlineText(d: Deadline): string {
  switch (d.state) {
    case 'on-time':
      return `Next ping due in ${formatDuration(d.secondsLeft)}`
    case 'grace':
      return `Late. Marked down in ${formatDuration(d.secondsLeft)} without a ping`
    case 'overdue':
      return 'Missed its deadline. Marking down'
  }
}
