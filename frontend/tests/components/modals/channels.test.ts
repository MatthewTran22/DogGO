import { describe, expect, it } from 'vitest'
import { CHANNELS, toNotifyChannels } from '@/components/modals/channels'

describe('toNotifyChannels', () => {
  it('lists only the checked channels', () => {
    expect(toNotifyChannels({ email: true, discord: false })).toEqual(['email'])
    expect(toNotifyChannels({ email: false, discord: true })).toEqual(['discord'])
    expect(toNotifyChannels({ email: false, discord: false })).toEqual([])
  })

  it('keeps the CHANNELS order regardless of how the object was built', () => {
    expect(toNotifyChannels({ discord: true, email: true })).toEqual(['email', 'discord'])
    expect(CHANNELS).toEqual(['email', 'discord'])
  })
})
