import { describe, expect, it } from 'vitest'
import { render } from '@testing-library/react'
import { Field, TextInput, FormError } from '@/components/Field'

describe('Field', () => {
  it('renders the label text and children', () => {
    const { getByText, getByRole } = render(
      <Field label="Name" htmlFor="name">
        <input id="name" />
      </Field>,
    )
    expect(getByText('Name')).toBeInTheDocument()
    expect(getByRole('textbox')).toBeInTheDocument()
  })

  it('renders the hint when provided', () => {
    const { getByText } = render(
      <Field label="Name" hint="Use 3-20 characters">
        <input />
      </Field>,
    )
    expect(getByText('Use 3-20 characters')).toBeInTheDocument()
  })

  it('omits the hint when not provided', () => {
    const { container } = render(
      <Field label="Name">
        <input />
      </Field>,
    )
    // Only the label and input should render — no hint div
    expect(container.querySelectorAll('div').length).toBe(1)
  })
})

describe('TextInput', () => {
  it('passes props through to the input', () => {
    const { getByRole } = render(
      <TextInput placeholder="email" type="email" />,
    )
    const input = getByRole('textbox') as HTMLInputElement
    expect(input.placeholder).toBe('email')
    expect(input.type).toBe('email')
  })
})

describe('FormError', () => {
  it('renders the message when provided', () => {
    const { getByText } = render(<FormError message="bad input" />)
    expect(getByText('bad input')).toBeInTheDocument()
  })

  it('renders nothing when message is undefined', () => {
    const { container } = render(<FormError />)
    expect(container).toBeEmptyDOMElement()
  })

  it('renders nothing when message is empty string', () => {
    const { container } = render(<FormError message="" />)
    expect(container).toBeEmptyDOMElement()
  })
})
