import { describe, expect, it } from 'vitest'
import { absolutePublicUrl } from '@/routes/publicUrl'

describe('absolutePublicUrl', () => {
  it('resolves a relative path against the given origin', () => {
    expect(absolutePublicUrl('/monitor/m1', 'https://doggo.example')).toBe(
      'https://doggo.example/monitor/m1',
    )
  })

  it('defaults to the current window origin', () => {
    expect(absolutePublicUrl('/monitor/m1')).toBe(
      `${window.location.origin}/monitor/m1`,
    )
  })

  it('keeps an already-absolute URL', () => {
    expect(
      absolutePublicUrl('https://doggo.ink/monitor/m1', 'https://other.example'),
    ).toBe('https://doggo.ink/monitor/m1')
  })

  it('returns the input unchanged when it cannot be parsed', () => {
    expect(absolutePublicUrl('/monitor/m1', 'not a base')).toBe('/monitor/m1')
  })
})
