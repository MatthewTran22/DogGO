import { useEffect } from 'react'
import { useMutation, useQueryClient } from '@tanstack/react-query'
import { Link, useNavigate, useSearchParams } from 'react-router-dom'
import Logo from '../components/Logo'
import ProviderIcon from '../components/ProviderIcon'
import { useConfig, useMe } from '../api/hooks/useSession'
import { signInToMock } from '../api/endpoints'
import { queryKeys } from '../api/queryKeys'
import { useOAuthReturn } from '../api/hooks/useOAuthReturn'
import { ApiError } from '../api/client'
import styles from './Login.module.css'

function Login() {
  const navigate = useNavigate()
  const me = useMe()
  const config = useConfig()
  const queryClient = useQueryClient()
  const mockLogin = useMutation({
    mutationFn: signInToMock,
    onSuccess: () => queryClient.invalidateQueries({ queryKey: queryKeys.me }),
  })
  const isMock = config.data?.mock_mode === 'true'
  const [params] = useSearchParams()

  // Backend OAuth callbacks redirect to /?linked=<provider> (or ?link_error=).
  // This hook reads those params, invalidates relevant caches, and forwards
  // the user to /dashboard.
  useOAuthReturn()

  useEffect(() => {
    // When OAuth params are present, useOAuthReturn owns the redirect (it
    // forwards with router state for reopenMonitor / openSettings). A second
    // navigate from here would land on /dashboard without that state.
    if (params.has('linked') || params.has('link_error')) return
    if (me.data) {
      navigate('/dashboard', { replace: true })
    }
  }, [me.data, navigate, params])

  function signIn(provider: 'google' | 'github' | 'discord') {
    window.location.href = `/auth/${provider}`
  }

  // While the /api/me probe is in flight, render nothing to avoid a flash of
  // the login UI for users who are already authed.
  const probing = me.isLoading
  const reallyUnauthed =
    me.isError && me.error instanceof ApiError && me.error.status === 401

  if (probing || me.data) return null

  return (
    <div className={styles.view}>
      <div className={styles.card}>
        <Logo size="lg" />
        <p className={styles.subtitle}>Sign in to continue</p>
        {isMock ? <>
          <p className={styles.note}>Local demo. Monitoring is real; alerts appear in local logs.</p>
          <button type="button" className={styles.oauth} disabled={mockLogin.isPending} onClick={() => mockLogin.mutate()}>
            {mockLogin.isPending ? 'Opening demo…' : 'Open local demo'}
          </button>
          {mockLogin.isError ? <p role="alert" className={styles.note}>Couldn’t open the demo. Please try again.</p> : null}
        </> : <>
        <button
          type="button"
          className={`${styles.oauth} ${styles.google}`}
          onClick={() => signIn('google')}
        >
          <ProviderIcon provider="google" />
          Sign in with Google
        </button>
        <button
          type="button"
          className={`${styles.oauth} ${styles.github}`}
          onClick={() => signIn('github')}
        >
          <ProviderIcon provider="github" />
          Sign in with GitHub
        </button>
        <button
          type="button"
          className={`${styles.oauth} ${styles.discord}`}
          onClick={() => signIn('discord')}
        >
          <ProviderIcon provider="discord" />
          Sign in with Discord
        </button>
        </>}
        <p className={styles.consent}>
          By continuing, you agree to DogGO’s <Link to="/terms">Terms of Service</Link> and{' '}
          <Link to="/privacy">Privacy Policy</Link>.
        </p>
        <p className={styles.note}><Link to="/docs">Documentation</Link></p>
        {!reallyUnauthed && me.isError ? (
          <p className={styles.note}>
            Couldn’t reach the server. Try again in a moment.
          </p>
        ) : null}
      </div>
    </div>
  )
}

export default Login
