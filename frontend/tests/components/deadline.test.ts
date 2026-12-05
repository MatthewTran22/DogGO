import { describe, expect, it } from 'vitest'
import { deadlineFor, deadlineText, formatDuration, formatEvery, statusLine } from '@/components/deadline'
import type { Monitor } from '@/types'

const NOW = Date.parse('2026-05-10T12:00:00Z')
const ago = (s: number) => new Date(NOW - s * 1000).toISOString()

const monitor = (over: Partial<Monitor> = {}): Monitor => ({
  id: 'm1',
  user_id: 'u1',
  name: 'web',
  interval_sec: 300,
  grace_period: 2,
  status: 'active',
  last_ping_at: ago(30),
  created_at: ago(86400),
  notify_email: true,
  notify_discord: false,
  discord_channel_id: null,
  notify_slack: false,
  slack_channel_id: null,
  slack_workspace_id: null,
  slack_workspace_name: null,
  ...over,
})

describe('deadlineFor', () => {
  it('counts down the interval while on time', () => {
    // 300 s interval + min(600, 3600) s grace = 900 s window.
    expect(deadlineFor(monitor(), NOW)).toEqual({ state: 'on-time', fraction: 30 / 900, dueAt: 300 / 900, secondsLeft: 270 })
  })

  it('counts down to being marked down during grace', () => {
    expect(deadlineFor(monitor({ last_ping_at: ago(400) }), NOW)).toMatchObject({ state: 'grace', secondsLeft: 500 })
  })

  it('caps grace at one hour, like the backend', () => {
    // 24 h interval × grace 3 would be 72 h; capped to 1 h.
    const d = deadlineFor(monitor({ interval_sec: 86400, grace_period: 3, last_ping_at: ago(86400 + 60) }), NOW)
    expect(d).toMatchObject({ state: 'grace', secondsLeft: 3540 })
  })

  it('is overdue past the window until the checker marks it down', () => {
    expect(deadlineFor(monitor({ last_ping_at: ago(1000) }), NOW)).toMatchObject({ state: 'overdue', fraction: 1, secondsLeft: 0 })
  })

  it.each([
    ['pending, no ping yet', { status: 'pending' as const, last_ping_at: null }],
    ['down', { status: 'down' as const }],
    ['unknown', { status: 'unknown' as const }],
    ['paused', { status: 'paused' as const }],
    ['coverage gap still open', { monitoring_gap_started_at: ago(60), monitoring_gap_ended_at: null }],
  ])('has no countdown when %s', (_, over) => {
    expect(deadlineFor(monitor(over), NOW)).toBeNull()
  })

  it('treats a future ping time (clock skew) as just pinged', () => {
    expect(deadlineFor(monitor({ last_ping_at: ago(-30) }), NOW)).toMatchObject({ state: 'on-time', fraction: 0, secondsLeft: 300 })
  })
})

describe('wording', () => {
  it.each([
    [0, '0 s'],
    [59, '59 s'],
    [60, '1 min'],
    [3599, '59 min'],
    [7200, '2 h'],
    [172800, '2 d'],
    [-5, '0 s'],
  ])('formatDuration(%i) is "%s"', (s, text) => expect(formatDuration(s)).toBe(text))

  it.each([
    [10, 'every 10 s'],
    [60, 'every minute'],
    [900, 'every 15 min'],
    [3600, 'every hour'],
    [5400, 'every 1 h 30 min'],
    [86400, 'every day'],
    [3723, 'every 1 h 2 min 3 s'],
  ])('formatEvery(%i) is "%s"', (s, text) => expect(formatEvery(s)).toBe(text))

  it.each([
    [{}, 'Checked in 30 s ago, every 5 min'],
    [{ status: 'down' as const, last_ping_at: ago(7200) }, 'No ping for 2 h, expected every 5 min'],
    [{ status: 'down' as const, last_ping_at: null }, 'No ping yet, expected every 5 min'],
    [{ status: 'pending' as const, last_ping_at: null }, 'Waiting for its first ping'],
    [{ status: 'paused' as const }, 'Paused'],
    [{ status: 'unknown' as const }, 'DogGO wasn’t monitoring for a while. Waiting for the next ping'],
  ])('statusLine %#', (over, text) => expect(statusLine(monitor(over), NOW)).toBe(text))

  it('describes each deadline state', () => {
    expect(deadlineText({ state: 'on-time', fraction: 0, dueAt: 0.5, secondsLeft: 90 })).toBe('Next ping due in 1 min')
    expect(deadlineText({ state: 'grace', fraction: 0.6, dueAt: 0.5, secondsLeft: 45 })).toBe('Late. Marked down in 45 s without a ping')
    expect(deadlineText({ state: 'overdue', fraction: 1, dueAt: 0.5, secondsLeft: 0 })).toBe('Missed its deadline. Marking down')
  })
})
