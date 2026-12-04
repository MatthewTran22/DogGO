import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { act, fireEvent, render } from '@testing-library/react'
import CodeBlock from '@/components/CodeBlock'

const writeText = vi.fn<(text: string) => Promise<void>>()

beforeEach(() => {
  writeText.mockReset()
  Object.defineProperty(navigator, 'clipboard', {
    configurable: true,
    value: { writeText },
  })
})

afterEach(() => {
  vi.useRealTimers()
})

describe('CodeBlock', () => {
  it('renders an inline code value with a Copy button', () => {
    const { getByText, getByRole, container } = render(
      <CodeBlock value="abc-123" />,
    )
    expect(getByText('abc-123').tagName).toBe('CODE')
    expect(container.querySelector('pre')).toBeNull()
    expect(getByRole('button', { name: 'Copy' })).toBeInTheDocument()
  })

  it('renders multiline content inside a <pre>', () => {
    const { getByText, container } = render(
      <CodeBlock multiline scrollable>
        {'line1\nline2'}
      </CodeBlock>,
    )
    expect(container.querySelector('pre')).not.toBeNull()
    expect(getByText(/line1/).closest('pre')).not.toBeNull()
  })

  it('copies the value, shows "Copied", then reverts to "Copy" after 1.5s', async () => {
    vi.useFakeTimers()
    writeText.mockResolvedValue(undefined)
    const { getByRole } = render(<CodeBlock value="secret-key" />)

    await act(async () => {
      fireEvent.click(getByRole('button', { name: 'Copy' }))
    })

    expect(writeText).toHaveBeenCalledWith('secret-key')
    expect(getByRole('button', { name: 'Copied' })).toBeInTheDocument()

    act(() => {
      vi.advanceTimersByTime(1499)
    })
    expect(getByRole('button', { name: 'Copied' })).toBeInTheDocument()

    act(() => {
      vi.advanceTimersByTime(1)
    })
    expect(getByRole('button', { name: 'Copy' })).toBeInTheDocument()
  })

  it('copies string children when no value prop is given', async () => {
    writeText.mockResolvedValue(undefined)
    const { getByRole, findByRole } = render(
      <CodeBlock multiline>{'curl -X POST'}</CodeBlock>,
    )
    fireEvent.click(getByRole('button', { name: 'Copy' }))
    expect(await findByRole('button', { name: 'Copied' })).toBeInTheDocument()
    expect(writeText).toHaveBeenCalledWith('curl -X POST')
  })

  it('copies an empty string when children are not a string', async () => {
    writeText.mockResolvedValue(undefined)
    const { getByRole, findByRole } = render(
      <CodeBlock>
        <span>rich</span>
      </CodeBlock>,
    )
    fireEvent.click(getByRole('button', { name: 'Copy' }))
    expect(await findByRole('button', { name: 'Copied' })).toBeInTheDocument()
    expect(writeText).toHaveBeenCalledWith('')
  })

  it('stays on "Copy" when the clipboard write fails', async () => {
    writeText.mockRejectedValue(new Error('denied'))
    const { getByRole } = render(<CodeBlock value="x" />)

    await act(async () => {
      fireEvent.click(getByRole('button', { name: 'Copy' }))
    })

    expect(writeText).toHaveBeenCalledWith('x')
    expect(getByRole('button', { name: 'Copy' })).toBeInTheDocument()
  })
})
