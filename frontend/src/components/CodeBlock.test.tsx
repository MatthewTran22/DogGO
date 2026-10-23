import { describe, expect, it, vi } from 'vitest'
import { act, fireEvent, render } from '@testing-library/react'
import CodeBlock from './CodeBlock'

describe('CodeBlock copy', () => {
  it.each(['available', 'denied', 'missing'])('copies with clipboard %s', async (mode) => {
    const writeText = vi.fn().mockImplementation(() => mode === 'denied'
      ? Promise.reject(new Error('denied')) : Promise.resolve())
    Object.defineProperty(navigator, 'clipboard', { configurable: true,
      value: mode === 'missing' ? undefined : { writeText } })
    const execCommand = vi.fn(() => true)
    Object.defineProperty(document, 'execCommand', { configurable: true, value: execCommand })
    const { getByRole, findByRole } = render(<CodeBlock value="sample-key" />)
    fireEvent.click(getByRole('button', { name: 'Copy' }))
    expect(await findByRole('button', { name: 'Copied' })).toBeInTheDocument()
    if (mode === 'available') expect(writeText).toHaveBeenCalledWith('sample-key')
    else expect(execCommand).toHaveBeenCalledWith('copy')
    expect(document.querySelector('textarea')).toBeNull()
  })

  it('does not report success when both copy methods fail', async () => {
    Object.defineProperty(navigator, 'clipboard', { configurable: true, value: undefined })
    Object.defineProperty(document, 'execCommand', { configurable: true,
      value: () => { throw new Error('unsupported') } })
    const { getByRole, queryByRole } = render(<CodeBlock value="sample-key" />)
    await act(async () => {
      fireEvent.click(getByRole('button', { name: 'Copy' }))
    })
    expect(getByRole('button', { name: 'Copy' })).toBeInTheDocument()
    expect(queryByRole('button', { name: 'Copied' })).not.toBeInTheDocument()
    expect(document.querySelector('textarea')).toBeNull()
  })
})
