import '@testing-library/jest-dom/vitest'
import { afterEach, beforeEach, vi } from 'vitest'
import { cleanup } from '@testing-library/react'

// Default global fetch mock — every test gets 401 unless it overrides.
// Tests that need different behavior call vi.mocked(globalThis.fetch).mockImplementation(...).
beforeEach(() => {
  globalThis.fetch = vi.fn(async () => unauthorized()) as typeof fetch
  document.cookie = ''
})

// vite.config.ts does not enable `globals: true`, so @testing-library/react's
// auto-cleanup (which keys off the global afterEach) doesn't fire. Without
// this, rendered DOM accumulates across tests in the same file.
afterEach(() => {
  cleanup()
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
