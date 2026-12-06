import { describe, expect, it } from 'vitest'
import { fireEvent, render, screen, within } from '@testing-library/react'
import { MemoryRouter } from 'react-router-dom'
import MonitorQuickstart from '@/routes/MonitorQuickstart'
import { CURL_CRON_SAMPLE } from '@/components/modals/quickStartSamples'

function renderQuickstart() {
  return render(
    <MemoryRouter>
      <MonitorQuickstart />
    </MemoryRouter>,
  )
}

describe('docs quickstart', () => {
  it('walks through the four setup steps in order', () => {
    renderQuickstart()
    const steps = screen.getAllByRole('heading', { level: 3 }).map((h) => h.textContent)
    expect(steps).toEqual([
      '1. Create a monitor',
      '2. Copy the API key',
      '3. Ping DogGO from your job',
      '4. Confirm it’s working',
      'Next steps',
    ])
  })

  it('links to sign-in and the dashboard', () => {
    renderQuickstart()
    expect(screen.getByRole('link', { name: 'Sign in' })).toHaveAttribute('href', '/login')
    expect(screen.getByRole('link', { name: 'dashboard' })).toHaveAttribute('href', '/dashboard')
  })

  it('explains every field of the Add Service form, with the real limits', () => {
    renderQuickstart()
    const table = within(screen.getByRole('table', { name: 'Monitor settings' }))
    for (const field of ['Service Name', 'Heartbeat Interval', 'Grace Period', 'Notification Channels']) {
      expect(table.getByRole('rowheader', { name: field })).toBeInTheDocument()
    }
    // Same limits the API enforces (10 s to 24 hours; grace 1 to 100).
    expect(table.getByText('00:00:10')).toBeInTheDocument()
    expect(table.getByText('24:00:00')).toBeInTheDocument()
    expect(table.getByText(/1 to 100/)).toBeInTheDocument()
  })

  it('gives deadline examples that match the backend rule (interval + min(interval × grace, 1 h))', () => {
    renderQuickstart()
    const note = screen.getByRole('heading', { name: 'When is a job marked down?' }).parentElement!
    // 5 min + min(15 min, 60 min) = 20 min; 60 min + min(120 min, 60 min) = 2 h.
    expect(within(note).getByText('20 minutes')).toBeInTheDocument()
    expect(within(note).getByText('2 hours')).toBeInTheDocument()
  })

  it('shows the shared heartbeat samples with docs headings, and switches language', () => {
    renderQuickstart()
    expect(screen.getByRole('heading', { level: 4, name: 'cURL request' })).toBeInTheDocument()
    expect(screen.getByRole('heading', { level: 4, name: 'Schedule with cron' })).toBeInTheDocument()
    // Never duplicates the docs page's own "Heartbeat request" section title.
    expect(screen.queryByRole('heading', { name: 'Heartbeat request' })).toBeNull()

    fireEvent.click(screen.getByRole('button', { name: 'Python' }))
    expect(screen.getByRole('button', { name: 'Python' })).toHaveAttribute('aria-pressed', 'true')
    expect(screen.getByRole('heading', { level: 4, name: 'Heartbeat loop' })).toBeInTheDocument()
    expect(screen.queryByRole('heading', { name: 'Schedule with cron' })).toBeNull()
  })

  it('uses the DogGO key name in the cron sample', () => {
    expect(CURL_CRON_SAMPLE).toContain('DOGGO_API_KEY')
    expect(CURL_CRON_SAMPLE).not.toContain('WATCH_EM_GO')
  })
})
