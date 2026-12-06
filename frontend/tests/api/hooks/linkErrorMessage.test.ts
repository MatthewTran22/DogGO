import { describe, expect, it } from 'vitest'
import { linkErrorMessage } from '@/api/hooks/useOAuthReturn'

describe('linkErrorMessage', () => {
  it('explains an account linked to someone else', () => {
    expect(linkErrorMessage('provider_taken')).toBe('That account is already linked to a different user.')
  })

  it('explains a second account at the same provider', () => {
    expect(linkErrorMessage('already_linked')).toMatch(/Disconnect it first/)
  })

  it('shows nothing for no code or an unknown one', () => {
    expect(linkErrorMessage(null)).toBeUndefined()
    expect(linkErrorMessage(undefined)).toBeUndefined()
    expect(linkErrorMessage('something_else')).toBeUndefined()
  })
})
