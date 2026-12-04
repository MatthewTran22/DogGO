import { describe, expect, it } from 'vitest'
import { useState } from 'react'
import { fireEvent, render } from '@testing-library/react'
import { useIntervalMask } from '@/components/modals/intervalUtils'

function MaskedInput({ initial = '00:00:00' }: { initial?: string }) {
  const [value, setValue] = useState(initial)
  const mask = useIntervalMask(value, setValue)
  return (
    <label>
      Interval
      <input value={value} onChange={() => {}} {...mask} />
    </label>
  )
}

function setup(initial?: string) {
  const utils = render(<MaskedInput initial={initial} />)
  const input = utils.getByLabelText('Interval') as HTMLInputElement
  return { ...utils, input }
}

describe('useIntervalMask', () => {
  it('shifts typed digits in from the right', () => {
    const { input } = setup()
    fireEvent.keyDown(input, { key: '1' })
    expect(input.value).toBe('00:00:01')
    fireEvent.keyDown(input, { key: '2' })
    fireEvent.keyDown(input, { key: '3' })
    expect(input.value).toBe('00:01:23')
  })

  it('drops the leftmost digit once all six are filled', () => {
    const { input } = setup('12:34:56')
    fireEvent.keyDown(input, { key: '7' })
    expect(input.value).toBe('23:45:67')
  })

  it('pins the caret to the end after typing', () => {
    const { input } = setup()
    input.setSelectionRange(0, 0)
    fireEvent.keyDown(input, { key: '5' })
    expect(input.selectionStart).toBe(8)
    expect(input.selectionEnd).toBe(8)
  })

  it('backspace shifts digits out to the right', () => {
    const { input } = setup('00:00:10')
    fireEvent.keyDown(input, { key: 'Backspace' })
    expect(input.value).toBe('00:00:01')
    fireEvent.keyDown(input, { key: 'Backspace' })
    expect(input.value).toBe('00:00:00')
  })

  it('backspace with the whole value selected clears to 00:00:00', () => {
    const { input } = setup('12:34:56')
    input.setSelectionRange(0, input.value.length)
    fireEvent.keyDown(input, { key: 'Backspace' })
    expect(input.value).toBe('00:00:00')
    expect(input.selectionStart).toBe(8)
  })

  it('backspace with a partial selection still shifts one digit', () => {
    const { input } = setup('12:34:56')
    input.setSelectionRange(0, 4)
    fireEvent.keyDown(input, { key: 'Backspace' })
    expect(input.value).toBe('01:23:45')
  })

  it('Delete clears the value', () => {
    const { input } = setup('12:34:56')
    fireEvent.keyDown(input, { key: 'Delete' })
    expect(input.value).toBe('00:00:00')
  })

  it('blocks non-digit keys without changing the value', () => {
    const { input } = setup('00:05:00')
    const notPrevented = fireEvent.keyDown(input, { key: 'x' })
    expect(notPrevented).toBe(false)
    expect(input.value).toBe('00:05:00')
  })

  it.each(['Tab', 'Escape', 'Enter'])('lets %s through untouched', (key) => {
    const { input } = setup('00:05:00')
    expect(fireEvent.keyDown(input, { key })).toBe(true)
    expect(input.value).toBe('00:05:00')
  })

  it.each([
    { key: 'a', ctrlKey: true },
    { key: 'c', ctrlKey: true },
    { key: 'v', metaKey: true },
  ])('lets clipboard/select-all shortcut %o through', (init) => {
    const { input } = setup('00:05:00')
    expect(fireEvent.keyDown(input, init)).toBe(true)
    expect(input.value).toBe('00:05:00')
  })

  it('blocks other modifier shortcuts such as Ctrl+X', () => {
    const { input } = setup('00:05:00')
    expect(fireEvent.keyDown(input, { key: 'x', ctrlKey: true })).toBe(false)
    expect(input.value).toBe('00:05:00')
  })

  it('treats a malformed current value as 00:00:00 when typing', () => {
    const { input } = setup('garbage')
    fireEvent.keyDown(input, { key: '5' })
    expect(input.value).toBe('00:00:05')
  })

  it('paste keeps only digits and right-aligns them', () => {
    const { input } = setup('12:34:56')
    const notPrevented = fireEvent.paste(input, {
      clipboardData: { getData: () => '1m 23s' },
    })
    expect(notPrevented).toBe(false)
    expect(input.value).toBe('00:01:23')
  })

  it('paste of more than six digits keeps the last six', () => {
    const { input } = setup()
    fireEvent.paste(input, {
      clipboardData: { getData: () => '9876543210' },
    })
    expect(input.value).toBe('54:32:10')
  })

  it('paste with no digits leaves the value unchanged', () => {
    const { input } = setup('00:05:00')
    const notPrevented = fireEvent.paste(input, {
      clipboardData: { getData: () => 'hello' },
    })
    expect(notPrevented).toBe(false)
    expect(input.value).toBe('00:05:00')
  })

  it('focus normalizes a malformed value and pins the caret', () => {
    const { input } = setup('5 minutes')
    fireEvent.focus(input)
    expect(input.value).toBe('00:00:00')
    expect(input.selectionStart).toBe(8)
  })

  it('focus keeps a well-formed value', () => {
    const { input } = setup('01:02:03')
    fireEvent.focus(input)
    expect(input.value).toBe('01:02:03')
  })

  it('click pins the caret to the end', () => {
    const { input } = setup('01:02:03')
    input.setSelectionRange(2, 2)
    fireEvent.click(input)
    expect(input.selectionStart).toBe(8)
  })

  it('drop is prevented', () => {
    const { input } = setup('01:02:03')
    expect(fireEvent.drop(input)).toBe(false)
    expect(input.value).toBe('01:02:03')
  })
})
