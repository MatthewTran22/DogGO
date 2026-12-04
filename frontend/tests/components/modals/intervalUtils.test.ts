import { describe, expect, it } from 'vitest'
import { formatInterval, parseInterval, validateSchedule } from '@/components/modals/intervalUtils'

describe('formatInterval', () => {
  it('formats zero as 00:00:00', () => {
    expect(formatInterval(0)).toBe('00:00:00')
  })

  it('pads single-digit parts', () => {
    expect(formatInterval(3723)).toBe('01:02:03')
  })

  it('handles exact hours', () => {
    expect(formatInterval(3600)).toBe('01:00:00')
  })

  it('handles large hour values', () => {
    expect(formatInterval(360000)).toBe('100:00:00')
  })

  it('handles max minutes and seconds', () => {
    expect(formatInterval(3599)).toBe('00:59:59')
  })
})

describe('parseInterval', () => {
  it('parses a valid HH:MM:SS string', () => {
    expect(parseInterval('01:30:00')).toBe(5400)
  })

  it('accepts single-digit hours', () => {
    expect(parseInterval('1:00:00')).toBe(3600)
  })

  it('trims surrounding whitespace', () => {
    expect(parseInterval('  00:01:00  ')).toBe(60)
  })

  it('returns null for zero total', () => {
    expect(parseInterval('00:00:00')).toBeNull()
  })

  it('returns null when minutes >= 60', () => {
    expect(parseInterval('00:60:00')).toBeNull()
  })

  it('returns null when seconds >= 60', () => {
    expect(parseInterval('00:00:60')).toBeNull()
  })

  it('returns null for wrong number of segments', () => {
    expect(parseInterval('01:00')).toBeNull()
  })

  it('returns null for non-numeric input', () => {
    expect(parseInterval('ab:cd:ef')).toBeNull()
  })

  it('accepts three-digit hours', () => {
    expect(parseInterval('100:00:01')).toBe(360001)
  })

  it('returns null when hours exceed three digits', () => {
    expect(parseInterval('1000:00:00')).toBeNull()
  })

  it('returns null for missing leading zero on minutes', () => {
    expect(parseInterval('00:1:00')).toBeNull()
  })
})

describe('validateSchedule', () => {
  it.each([
    ['00:00:10', '1', 10, 1],
    ['720:00:00', '3', 2_592_000, 3],
    ['00:05:00', '100', 300, 100],
  ])('accepts %s with grace %s (limits are inclusive)', (interval, grace, intervalSec, gracePeriod) => {
    expect(validateSchedule(interval, grace)).toEqual({ ok: true, intervalSec, gracePeriod })
  })

  it.each([
    ['bad format', '5m', '3', 'Interval must be in HH:MM:SS format'],
    ['zero', '00:00:00', '3', 'Interval must be in HH:MM:SS format'],
    ['under 10 seconds', '00:00:09', '3', 'Interval must be at least 10 seconds (00:00:10)'],
    ['over 30 days', '720:00:01', '3', 'Interval can be at most 30 days (720:00:00)'],
    ['zero grace', '00:05:00', '0', 'Grace period must be at least 1.'],
    ['empty grace', '00:05:00', '', 'Grace period must be at least 1.'],
    ['grace over 100', '00:05:00', '101', 'Grace period can be at most 100.'],
  ])('rejects %s', (_label, interval, grace, error) => {
    expect(validateSchedule(interval, grace)).toEqual({ ok: false, error })
  })
})
