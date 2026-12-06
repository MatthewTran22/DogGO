import { fireEvent, render } from '@testing-library/react'
import { describe, expect, it, vi } from 'vitest'
import QuickStartModal from '@/components/modals/QuickStartModal'
import { CURL_CRON_SAMPLE, SAMPLES, type Lang } from '@/components/modals/quickStartSamples'

const LANGUAGES: Lang[] = ['curl', 'python', 'node', 'go', 'java']
const AUTOMATION_MARKERS: Partial<Record<Lang, string>> = {
  python: 'time.sleep(INTERVAL_SECONDS)',
  node: 'setTimeout(run, INTERVAL_SECONDS * 1000)',
  go: 'time.Sleep(interval)',
  java: 'scheduleWithFixedDelay',
}
const AUTOMATED_LANGUAGES: Lang[] = ['python', 'node', 'go', 'java']

// The docs' retry policy (Errors → Retrying): up to 4 attempts, 1 → 2 → 4 s
// backoff, retry only temporary failures, honour a longer Retry-After. The
// samples are what people copy, so they must follow it.
describe('heartbeat samples follow the retry policy', () => {
  it.each(['python', 'node', 'go', 'java'] as Lang[])('%s retries temporary failures', (language) => {
    const code = SAMPLES[language].map(([text]) => text).join('')
    for (const status of ['408', '429', '500', '502', '503', '504']) expect(code).toContain(status)
    expect(code).toContain('Retry-After')
    expect(code).toMatch(/attempt < 4|range\(4\)/)
    expect(code).toContain('after 4 attempts')
  })

  it('the cURL command copies as a valid multi-line shell command', () => {
    const lines = SAMPLES.curl.map(([text]) => text).join('').split('\n')
    expect(lines.length).toBeGreaterThan(1)
    lines.slice(0, -1).forEach((line) => expect(line.endsWith(' \\')).toBe(true))
    lines.slice(1).forEach((line) => expect(line).toMatch(/^ {2}-/))
  })

  it('cURL samples use curl\'s own retries and timeout', () => {
    const oneOff = SAMPLES.curl.map(([text]) => text).join('')
    for (const command of [oneOff, CURL_CRON_SAMPLE]) {
      expect(command).toContain('--retry 3 --retry-max-time 30 --max-time 10')
      expect(command).toContain('-X POST')
    }
  })
})

describe('QuickStartModal', () => {
  it.each(LANGUAGES)('provides a heartbeat request for %s', (language) => {
    const request = SAMPLES[language].map(([text]) => text).join('')

    expect(request).toContain('https://doggo.ink/api/heartbeat')
    expect(request).toContain('YOUR_API_KEY')
  })

  it.each(Object.entries(AUTOMATION_MARKERS))(
    'automates repeated heartbeats for %s',
    (language, marker) => {
      const request = SAMPLES[language as Lang]
        .map(([text]) => text)
        .join('')

      expect(request).toContain(marker)
    },
  )

  it.each(AUTOMATED_LANGUAGES)('syntax-highlights the %s script', (language) => {
    const classes = new Set(SAMPLES[language].map(([, cls]) => cls))

    expect(classes.has('kw')).toBe(true)
    expect(classes.has('str')).toBe(true)
    expect(classes.has('fn')).toBe(true)
    expect(classes.has('key')).toBe(true)
  })

  it('keeps the original cron tip only on the cURL tab', () => {
    const { container, getAllByRole, getByRole, queryByText } = render(
      <QuickStartModal open onClose={() => {}} />,
    )

    expect(
      getByRole('heading', { name: 'Schedule with cron' }),
    ).toBeInTheDocument()
    expect(container.querySelectorAll('pre code')[1]?.textContent).toBe(
      CURL_CRON_SAMPLE,
    )
    expect(getAllByRole('button', { name: 'Copy' })).toHaveLength(2)

    fireEvent.click(getByRole('button', { name: 'Python' }))

    expect(container.querySelector('pre code')).toHaveTextContent(
      'time.sleep(INTERVAL_SECONDS)',
    )
    expect(queryByText('Schedule with cron')).not.toBeInTheDocument()
  })

  it('returns to the cURL tab when reopened', () => {
    const onClose = vi.fn()
    const { getByRole, rerender } = render(
      <QuickStartModal open onClose={onClose} />,
    )

    fireEvent.click(getByRole('button', { name: 'Java' }))
    fireEvent.click(getByRole('button', { name: 'Done' }))

    expect(onClose).toHaveBeenCalledTimes(1)
    rerender(<QuickStartModal open={false} onClose={onClose} />)
    rerender(<QuickStartModal open onClose={onClose} />)

    expect(
      getByRole('heading', { name: 'Schedule with cron' }),
    ).toBeInTheDocument()
  })
})
