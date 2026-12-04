import { useEffect, useState } from 'react'

// Returns `value` once it has stopped changing for `delayMs`. Used to keep a
// text input instant while only querying the API after the user pauses.
export function useDebouncedValue<T>(value: T, delayMs: number): T {
  const [debounced, setDebounced] = useState(value)

  useEffect(() => {
    const timer = setTimeout(() => setDebounced(value), delayMs)
    return () => clearTimeout(timer)
  }, [value, delayMs])

  return debounced
}
