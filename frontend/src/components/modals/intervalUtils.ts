// Shared HH:MM:SS <-> seconds helpers used by Add/Edit modals.
import { useRef } from 'react'
import type {
  ClipboardEvent,
  DragEvent,
  FocusEvent,
  KeyboardEvent,
  MouseEvent,
  RefObject,
} from 'react'

export function formatInterval(seconds: number): string {
  const h = Math.floor(seconds / 3600)
  const m = Math.floor((seconds % 3600) / 60)
  const s = seconds % 60
  return [h, m, s].map((n) => String(n).padStart(2, '0')).join(':')
}

export function parseInterval(value: string): number | null {
  const match = value.trim().match(/^(\d{1,3}):(\d{2}):(\d{2})$/)
  if (!match) return null
  const h = Number(match[1])
  const m = Number(match[2])
  const s = Number(match[3])
  if (m >= 60 || s >= 60) return null
  const total = h * 3600 + m * 60 + s
  return total > 0 ? total : null
}

// Same limits as the API (handlers/servers.go): DogGO checks for missed pings
// every 10 seconds, the grace window is capped at one hour, and the upper
// bounds keep deadline math in range.
export const MIN_INTERVAL_SEC = 10
export const MAX_INTERVAL_SEC = 30 * 24 * 60 * 60
export const MAX_GRACE_PERIOD = 100

export type Schedule =
  | { ok: true; intervalSec: number; gracePeriod: number }
  | { ok: false; error: string }

// Validates the Add/Edit form's interval (HH:MM:SS) and grace fields.
export function validateSchedule(interval: string, grace: string): Schedule {
  const intervalSec = parseInterval(interval)
  if (intervalSec === null) {
    return { ok: false, error: 'Interval must be in HH:MM:SS format' }
  }
  if (intervalSec < MIN_INTERVAL_SEC) {
    return { ok: false, error: 'Interval must be at least 10 seconds (00:00:10)' }
  }
  if (intervalSec > MAX_INTERVAL_SEC) {
    return { ok: false, error: 'Interval can be at most 30 days (720:00:00)' }
  }
  const gracePeriod = parseInt(grace, 10)
  if (!gracePeriod || gracePeriod < 1) {
    return { ok: false, error: 'Grace period must be at least 1.' }
  }
  if (gracePeriod > MAX_GRACE_PERIOD) {
    return { ok: false, error: `Grace period can be at most ${MAX_GRACE_PERIOD}.` }
  }
  return { ok: true, intervalSec, gracePeriod }
}

// Port of the legacy `setupIntervalMask` from backend_go/static/app.js. Keeps
// the input pinned to `HH:MM:SS` and shifts digits in/out on type or backspace,
// matching the original behavior (e.g. backspace on "00:00:10" -> "00:00:01").
function getDigits(val: string): string[] {
  return [val[0], val[1], val[3], val[4], val[6], val[7]]
}

function digitsToFormatted(d: string[]): string {
  return `${d[0]}${d[1]}:${d[2]}${d[3]}:${d[4]}${d[5]}`
}

function ensureFormat(val: string): string {
  return /^\d{2}:\d{2}:\d{2}$/.test(val) ? val : '00:00:00'
}

type MaskHandlers = {
  ref: RefObject<HTMLInputElement | null>
  onKeyDown: (e: KeyboardEvent<HTMLInputElement>) => void
  onPaste: (e: ClipboardEvent<HTMLInputElement>) => void
  onFocus: (e: FocusEvent<HTMLInputElement>) => void
  onClick: (e: MouseEvent<HTMLInputElement>) => void
  onDrop: (e: DragEvent<HTMLInputElement>) => void
}

export function useIntervalMask(
  value: string,
  setValue: (next: string) => void,
): MaskHandlers {
  const ref = useRef<HTMLInputElement>(null)
  const pinCaret = () => ref.current?.setSelectionRange(8, 8)

  return {
    ref,
    onKeyDown(e) {
      if (e.key === 'Tab' || e.key === 'Escape' || e.key === 'Enter') return
      if (
        (e.ctrlKey || e.metaKey) &&
        (e.key === 'a' || e.key === 'c' || e.key === 'v')
      ) {
        return
      }
      e.preventDefault()
      const current = ensureFormat(value)
      const el = ref.current

      if (e.key >= '0' && e.key <= '9') {
        const digits = getDigits(current)
        digits.shift()
        digits.push(e.key)
        setValue(digitsToFormatted(digits))
        pinCaret()
      } else if (e.key === 'Backspace') {
        if (
          el &&
          el.selectionStart === 0 &&
          el.selectionEnd === el.value.length
        ) {
          setValue('00:00:00')
          pinCaret()
          return
        }
        const digits = getDigits(current)
        digits.pop()
        digits.unshift('0')
        setValue(digitsToFormatted(digits))
        pinCaret()
      } else if (e.key === 'Delete') {
        setValue('00:00:00')
        pinCaret()
      }
    },
    onPaste(e) {
      e.preventDefault()
      const rawDigits = e.clipboardData.getData('text').replace(/[^0-9]/g, '')
      if (!rawDigits.length) return
      const digits = ('000000' + rawDigits.slice(-6)).slice(-6).split('')
      setValue(digitsToFormatted(digits))
      pinCaret()
    },
    onFocus() {
      setValue(ensureFormat(value))
      pinCaret()
    },
    onClick() {
      pinCaret()
    },
    onDrop(e) {
      e.preventDefault()
    },
  }
}
