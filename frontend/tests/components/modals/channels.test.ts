import { describe, expect, it } from 'vitest'
import { availableChannels, CHANNELS, restrictChannels, toNotifyChannels } from '@/components/modals/channels'

describe('availableChannels', () => {
  it('lists exactly the turned-on channels, in display order', () => {
    expect(availableChannels([])).toEqual([])
    expect(availableChannels(['email'])).toEqual(['email'])
    expect(availableChannels(['discord'])).toEqual(['discord'])
    expect(availableChannels(['slack', 'discord', 'email'])).toEqual(['email', 'discord', 'slack'])
  })

  it('ignores unknown feature names', () => {
    expect(availableChannels(['sms', 'discord'])).toEqual(['discord'])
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

  const slackOnly = { email: false, discord: false, slack: true }
  const emailOnly = { email: true, discord: false, slack: false }
  it.each([
    ['Slack-only, Slack off', slackOnly, ['email', 'discord'], { email: true, discord: false, slack: false }],
    ['email-only, email off', emailOnly, ['discord', 'slack'], { email: false, discord: true, slack: false }],
    ['email-only, only Slack on', emailOnly, ['slack'], { email: false, discord: false, slack: true }],
  ] as const)('checks the first available channel when hiding leaves nothing: %s', (_, from, available, want) => {
    expect(restrictChannels(from, available)).toEqual(want)
  })

  it('leaves an already empty selection empty', () => {
    const none = { email: false, discord: false, slack: false }
    expect(restrictChannels(none, ['email'])).toEqual(none)
  })

  it('checks nothing while no channel is available', () => {
    expect(restrictChannels({ email: true, discord: false, slack: false }, [])).toEqual({
      email: false,
      discord: false,
      slack: false,
    })
  })
})
