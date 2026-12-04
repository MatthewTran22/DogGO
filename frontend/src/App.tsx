import { lazy, Suspense, useEffect } from 'react'
import {
  BrowserRouter,
  Navigate,
  Route,
  Routes,
  useNavigate,
  useLocation,
} from 'react-router-dom'
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import Landing from './routes/Landing'
import { UNAUTHORIZED_EVENT } from './api/client'
import { queryKeys } from './api/queryKeys'

// The landing page is in the main bundle (most first visits start there); every
// other page is a separate chunk, fetched only when someone opens it.
const Login = lazy(() => import('./routes/Login'))
const Docs = lazy(() => import('./routes/Docs'))
const Dashboard = lazy(() => import('./routes/Dashboard'))
const AuthReturn = lazy(() => import('./routes/AuthReturn'))
const MonitorEvents = lazy(() => import('./routes/MonitorEvents'))
const Terms = lazy(() => import('./routes/legal/Terms'))
const Privacy = lazy(() => import('./routes/legal/Privacy'))
const Refunds = lazy(() => import('./routes/legal/Refunds'))
const Accessibility = lazy(() => import('./routes/legal/Accessibility'))

const queryClient = new QueryClient({
  defaultOptions: {
    queries: {
      staleTime: 60_000,
      gcTime: 5 * 60_000,
      refetchOnWindowFocus: true,
      retry: 1,
    },
    mutations: {
      retry: 0,
    },
  },
})

// Listens for 401 events emitted by apiFetch (an expired session) and sends the
// user to sign in again. Mounted once inside the router so it can call navigate.
function UnauthorizedRedirect() {
  const navigate = useNavigate()

  useEffect(() => {
    function handle() {
      queryClient.removeQueries({ queryKey: queryKeys.me })
      navigate('/login', { replace: true })
    }
    window.addEventListener(UNAUTHORIZED_EVENT, handle)
    return () => window.removeEventListener(UNAUTHORIZED_EVENT, handle)
  }, [navigate])

  return null
}

function DocsRedirect({ section }: { section: string }) {
  const { hash } = useLocation()
  return <Navigate to={`/docs${hash || `#${section}`}`} replace />
}

function App() {
  return (
    <QueryClientProvider client={queryClient}>
      <BrowserRouter>
        <UnauthorizedRedirect />
        <Suspense fallback={null}>
          <Routes>
            <Route path="/" element={<Landing />} />
            <Route path="/login" element={<Login />} />
            <Route path="/docs" element={<Docs />} />
            <Route path="/terms" element={<Terms />} />
            <Route path="/privacy" element={<Privacy />} />
            <Route path="/refunds" element={<Refunds />} />
            <Route path="/accessibility" element={<Accessibility />} />
            <Route path="/docs/error-codes" element={<DocsRedirect section="error-codes" />} />
            <Route path="/docs/heartbeat-request" element={<DocsRedirect section="heartbeat-request" />} />
            <Route path="/dashboard" element={<Dashboard />} />
            <Route path="/monitor/:id" element={<MonitorEvents />} />
            <Route path="/auth/return" element={<AuthReturn />} />
            <Route path="*" element={<Navigate to="/" replace />} />
          </Routes>
        </Suspense>
      </BrowserRouter>
    </QueryClientProvider>
  )
}

export default App
