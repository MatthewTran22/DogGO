// Single fetch wrapper used by every endpoint function. Handles credentials,
// CSRF, JSON encode/decode, and uniform error throwing so React Query gets a
// real Error instance for the `error` field.

const CSRF_COOKIE = '__Host-csrf_token'
const CSRF_HEADER = 'X-CSRF-Token'

const MUTATING_METHODS = new Set(['POST', 'PUT', 'DELETE', 'PATCH'])

export class ApiError extends Error {
  readonly status: number
  readonly code?: string

  constructor(status: number, message: string, code?: string) {
    super(message)
    this.status = status
    this.code = code
    this.name = 'ApiError'
  }
}

export function apiErrorMessage(error: unknown, fallback: string): string | undefined {
  return error instanceof ApiError ? error.message : error ? fallback : undefined
}

// Custom event the router listens for to redirect on 401.
export const UNAUTHORIZED_EVENT = 'watchemgo:unauthorized'

function readCsrfToken(): string {
  const localHttp = window.location.protocol === 'http:' &&
    ['localhost', '127.0.0.1', '[::1]'].includes(window.location.hostname)
  const cookieName = localHttp && document.cookie.includes('doggo_mock_csrf_token=')
    ? 'doggo_mock_csrf_token' : CSRF_COOKIE
  const match = document.cookie.match(
    new RegExp(`(^| )${cookieName}=([^;]+)`),
  )
  return match ? decodeURIComponent(match[2]) : ''
}

export type ApiFetchOptions = Omit<RequestInit, 'body'> & {
  body?: unknown
  // When true, skip the global 401 redirect (useful for /api/me probe).
  skipUnauthorizedRedirect?: boolean
}

export async function apiFetch<T = unknown>(
  path: string,
  options: ApiFetchOptions = {},
): Promise<T> {
  const { body, skipUnauthorizedRedirect, headers, method, ...rest } = options
  const httpMethod = (method ?? 'GET').toUpperCase()

  const finalHeaders = new Headers(headers)
  let finalBody: BodyInit | undefined

  if (body !== undefined && body !== null) {
    finalHeaders.set('Content-Type', 'application/json')
    finalBody = JSON.stringify(body)
  }

  if (MUTATING_METHODS.has(httpMethod)) {
    const token = readCsrfToken()
    if (token) {
      finalHeaders.set(CSRF_HEADER, token)
    }
  }

  const response = await fetch(path, {
    ...rest,
    method: httpMethod,
    headers: finalHeaders,
    body: finalBody,
    credentials: 'include',
  })

  if (response.status === 401 && !skipUnauthorizedRedirect) {
    window.dispatchEvent(new CustomEvent(UNAUTHORIZED_EVENT))
  }

  if (response.status === 204) {
    return undefined as T
  }

  const contentType = response.headers.get('Content-Type') ?? ''
  const isJson = contentType.includes('application/json')

  if (!response.ok) {
    let message = response.statusText
    let code: string | undefined
    if (isJson) {
      try {
        const data = (await response.json()) as { error?: string; message?: string }
        if (data?.error) {
          code = data.error
          message = data.error
        } else if (data?.message) {
          message = data.message
        }
      } catch {
        // fall through to default message
      }
    } else {
      try {
        const text = await response.text()
        if (text) message = text.trim()
      } catch {
        // fall through to default message
      }
    }
    throw new ApiError(response.status, message, code)
  }

  if (!isJson) {
    return undefined as T
  }
  return (await response.json()) as T
}
