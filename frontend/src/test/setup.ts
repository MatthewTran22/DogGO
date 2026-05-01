import '@testing-library/jest-dom/vitest'
import { afterEach, beforeEach, vi } from 'vitest'

// Default global fetch mock — every test gets 401 unless it overrides.
// Tests that need different behavior call (globalThis.fetch as Mock).mockImplementation(...).
beforeEach(() => {
  globalThis.fetch = vi.fn(async () => unauthorized()) as typeof fetch
  document.cookie = ''
})

afterEach(() => {
  vi.restoreAllMocks()
})

export function unauthorized() {
  return new Response('not authenticated', { status: 401 })
}

export function jsonResponse(body: unknown, status = 200) {
  return new Response(JSON.stringify(body), {
    status,
    headers: { 'Content-Type': 'application/json' },
  })
}

export function noContent() {
  return new Response(null, { status: 204 })
}
