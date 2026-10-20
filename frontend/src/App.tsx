import { useEffect } from 'react'
import {
  BrowserRouter,
  Navigate,
  Route,
  Routes,
  useNavigate,
  useLocation,
} from 'react-router-dom'
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import Login from './routes/Login'
import Docs from './routes/Docs'
import Dashboard from './routes/Dashboard'
import AuthReturn from './routes/AuthReturn'
import MonitorEvents from './routes/MonitorEvents'
import { UNAUTHORIZED_EVENT } from './api/client'
import { queryKeys } from './api/queryKeys'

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

// Listens for 401 events emitted by apiFetch and bounces back to /. Mounted
// once inside the router so it can call navigate.
function UnauthorizedRedirect() {
  const navigate = useNavigate()

  useEffect(() => {
    function handle() {
      queryClient.removeQueries({ queryKey: queryKeys.me })
      navigate('/', { replace: true })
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
        <Routes>
          <Route path="/" element={<Login />} />
          <Route path="/docs" element={<Docs />} />
          <Route path="/docs/error-codes" element={<DocsRedirect section="error-codes" />} />
          <Route path="/docs/heartbeat-request" element={<DocsRedirect section="heartbeat-request" />} />
          <Route path="/dashboard" element={<Dashboard />} />
          <Route path="/monitor/:id" element={<MonitorEvents />} />
          <Route path="/auth/return" element={<AuthReturn />} />
          <Route path="*" element={<Navigate to="/" replace />} />
        </Routes>
      </BrowserRouter>
    </QueryClientProvider>
  )
}

export default App
