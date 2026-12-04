import { describe, expect, it } from 'vitest'
import { render } from '@testing-library/react'
import AuthReturn from '@/routes/AuthReturn'
import { createRouterWrapper } from '../queryWrapper'

describe('AuthReturn', () => {
  it('renders the signing-in message', () => {
    const { wrapper: Wrapper } = createRouterWrapper(['/auth/return'])
    const { getByText } = render(
      <Wrapper>
        <AuthReturn />
      </Wrapper>,
    )
    expect(getByText(/Signing you in/i)).toBeInTheDocument()
  })
})
