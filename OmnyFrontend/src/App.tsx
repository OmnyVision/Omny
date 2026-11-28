import { useEffect } from 'react'
import { useTranslation } from 'react-i18next'
import { Navigate, Route, Routes, useNavigate } from 'react-router-dom'
import { getToken, setOnUnauthorized } from './api/client'
import Layout from './components/Layout'
import ToastContainer from './components/Toast'
import Actions from './pages/Actions'
import Alerts from './pages/Alerts'
import Correlations from './pages/Correlations'
import HostDetail from './pages/HostDetail'
import Hosts from './pages/Hosts'
import LLD from './pages/LLD'
import Login from './pages/Login'
import Maintenance from './pages/Maintenance'
import MediaTypes from './pages/MediaTypes'
import Overview from './pages/Overview'
import Problems from './pages/Problems'
import Templates from './pages/Templates'
import TimePeriods from './pages/TimePeriods'
import { toast } from './utils/toast'

function RequireAuth({ children }: { children: JSX.Element }) {
  return getToken() ? children : <Navigate to="/login" replace />
}

export default function App() {
  const navigate = useNavigate()
  const { t } = useTranslation()

  useEffect(() => {
    setOnUnauthorized(() => {
      toast.warning(t('login.sessionExpired'))
      navigate('/login', { replace: true })
    })
  }, [navigate, t])

  return (
    <>
      <Routes>
        <Route path="/login" element={<Login />} />
        <Route
          element={
            <RequireAuth>
              <Layout />
            </RequireAuth>
          }
        >
          <Route path="/" element={<Navigate to="/overview" replace />} />
          <Route path="/overview" element={<Overview />} />
          <Route path="/vms" element={<Hosts />} />
          <Route path="/vms/:id" element={<HostDetail />} />
          <Route path="/problems" element={<Problems />} />
          <Route path="/templates" element={<Templates />} />
          <Route path="/lld" element={<LLD />} />
          <Route path="/actions" element={<Actions />} />
          <Route path="/media-types" element={<MediaTypes />} />
          <Route path="/maintenance" element={<Maintenance />} />
          <Route path="/alerts" element={<Alerts />} />
          <Route path="/correlations" element={<Correlations />} />
          <Route path="/time-periods" element={<TimePeriods />} />
          {/* Редиректы для обратной совместимости. */}
          <Route path="/hosts" element={<Navigate to="/vms" replace />} />
          <Route path="/hosts/:id" element={<Navigate to="/vms/:id" replace />} />
        </Route>
      </Routes>
      <ToastContainer />
    </>
  )
}
