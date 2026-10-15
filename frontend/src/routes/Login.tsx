import { useEffect } from 'react'
import { Link, useNavigate, useSearchParams } from 'react-router-dom'
import Logo from '../components/Logo'
import ProviderIcon from '../components/ProviderIcon'
import { useMe } from '../api/hooks/useSession'
import { useOAuthReturn } from '../api/hooks/useOAuthReturn'
import { ApiError } from '../api/client'
import styles from './Login.module.css'

function Login() {
  const navigate = useNavigate()
  const me = useMe()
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
        <p className={styles.note}><Link to="/docs/error-codes">Documentation &amp; error codes</Link></p>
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
