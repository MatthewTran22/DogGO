import { afterEach, describe, expect, it, vi } from 'vitest'
import { act, renderHook } from '@testing-library/react'
import { useDebouncedValue } from '@/hooks/useDebouncedValue'

describe('useDebouncedValue', () => {
  afterEach(() => vi.useRealTimers())

  it('returns the initial value immediately', () => {
    const { result } = renderHook(() => useDebouncedValue('a', 300))
    expect(result.current).toBe('a')
  })

  it('only updates once the value has been stable for the delay', () => {
    vi.useFakeTimers()
    const { result, rerender } = renderHook(({ v }) => useDebouncedValue(v, 300), {
      initialProps: { v: '' },
    })
    rerender({ v: 'b' })
    act(() => { vi.advanceTimersByTime(200) })
    rerender({ v: 'ba' })
    act(() => { vi.advanceTimersByTime(200) })
    // 400 ms since the first change, but only 200 ms since the last one.
    expect(result.current).toBe('')
    act(() => { vi.advanceTimersByTime(100) })
    expect(result.current).toBe('ba')
  })
})
