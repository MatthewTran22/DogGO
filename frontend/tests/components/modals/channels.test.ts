import { describe, expect, it } from 'vitest'
import { availableChannels, CHANNELS, restrictChannels, toNotifyChannels } from '@/components/modals/channels'

describe('availableChannels', () => {
  it('always offers email, plus the turned-on features in display order', () => {
    expect(availableChannels(undefined)).toEqual(['email'])
    expect(availableChannels([])).toEqual(['email'])
    expect(availableChannels(['slack', 'discord'])).toEqual(['email', 'discord', 'slack'])
    expect(availableChannels(['discord'])).toEqual(['email', 'discord'])
  })

  it('ignores unknown feature names', () => {
    expect(availableChannels(['sms', 'email'])).toEqual(['email'])
  })
})

describe('toNotifyChannels', () => {
  it('lists checked channels in display order', () => {
    expect(toNotifyChannels({ slack: true, email: true, discord: false }, CHANNELS)).toEqual([
      'email',
      'slack',
    ])
  })

  it('drops a checked channel that is turned off', () => {
    expect(toNotifyChannels({ email: true, discord: true, slack: true }, ['email', 'discord'])).toEqual([
      'email',
      'discord',
    ])
  })

  it('returns nothing when nothing is checked', () => {
    expect(toNotifyChannels({ email: false, discord: false, slack: false }, CHANNELS)).toEqual([])
  })
})

describe('restrictChannels', () => {
  it('unchecks channels that are turned off', () => {
    expect(restrictChannels({ email: true, discord: true, slack: true }, ['email', 'discord'])).toEqual({
      email: true,
      discord: true,
      slack: false,
    })
  })

  it('checks email when hiding a channel leaves nothing checked', () => {
    expect(restrictChannels({ email: false, discord: false, slack: true }, ['email'])).toEqual({
      email: true,
      discord: false,
      slack: false,
    })
  })

  it('leaves an already empty selection empty', () => {
    expect(restrictChannels({ email: false, discord: false, slack: false }, ['email'])).toEqual({
      email: false,
      discord: false,
      slack: false,
    })
  })
})
