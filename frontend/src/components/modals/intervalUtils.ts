// Shared HH:MM:SS <-> seconds helpers used by Add/Edit modals.

export function formatInterval(seconds: number): string {
  const h = Math.floor(seconds / 3600)
  const m = Math.floor((seconds % 3600) / 60)
  const s = seconds % 60
  return [h, m, s].map((n) => String(n).padStart(2, '0')).join(':')
}

export function parseInterval(value: string): number | null {
  const match = value.trim().match(/^(\d{1,2}):(\d{2}):(\d{2})$/)
  if (!match) return null
  const h = Number(match[1])
  const m = Number(match[2])
  const s = Number(match[3])
  if (m >= 60 || s >= 60) return null
  const total = h * 3600 + m * 60 + s
  return total > 0 ? total : null
}
