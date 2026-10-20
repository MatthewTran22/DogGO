import { useOAuthReturn } from '../api/hooks/useOAuthReturn'

// Mounted at /auth/return. The hook handles the query params and navigates
// the user to the right page; this component just renders a brief loading
// state in the meantime.
function AuthReturn() {
  useOAuthReturn()
  return <p style={{ padding: '2rem', textAlign: 'center' }}>Signing you in…</p>
}

export default AuthReturn
