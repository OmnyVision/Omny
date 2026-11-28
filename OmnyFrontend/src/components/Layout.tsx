import { NavLink, Outlet, useNavigate } from 'react-router-dom'
import { useTranslation } from 'react-i18next'
import { setToken } from '../api/client'

export default function Layout() {
  const navigate = useNavigate()
  const { t, i18n } = useTranslation()

  const nav = [
    { to: '/overview', label: t('nav.overview') },
    { to: '/vms', label: t('nav.vms') },
    { to: '/problems', label: t('nav.problems') },
    { to: '/templates', label: t('nav.templates') },
    { to: '/lld', label: t('nav.discovery') },
  ]

  const systemNav = [
    { to: '/actions', label: t('nav.actions') },
    { to: '/media-types', label: t('nav.mediaTypes') },
    { to: '/maintenance', label: t('nav.maintenance') },
    { to: '/alerts', label: t('nav.alerts') },
    { to: '/correlations', label: t('nav.correlations') },
    { to: '/time-periods', label: t('nav.timePeriods') },
  ]

  const logout = () => {
    setToken(null)
    navigate('/login')
  }

  return (
    <div className="flex h-screen bg-[#14161a] text-[#edf0ee]">
      <aside className="flex w-52 shrink-0 flex-col bg-[#1a1d21]">
        <div className="px-4 py-5 text-lg font-semibold tracking-tight text-[#24bd6b]">Omny</div>
        <div className="px-4 pb-1 text-[11px] uppercase tracking-wide text-[#68736f]">
          {t('nav.monitoring')}
        </div>
        <nav className="space-y-1 px-2">
          {nav.map((n) => (
            <NavLink
              key={n.to}
              to={n.to}
              className={({ isActive }) =>
                `block rounded px-3 py-2 text-sm transition ${
                  isActive
                    ? 'bg-[#24bd6b] font-medium text-[#14161a]'
                    : 'text-[#edf0ee] hover:bg-[#24272c]'
                }`
              }
            >
              {n.label}
            </NavLink>
          ))}
        </nav>
        <div className="mt-4 px-4 pb-1 text-[11px] uppercase tracking-wide text-[#68736f]">
          {t('nav.system')}
        </div>
        <nav className="flex-1 space-y-1 px-2">
          {systemNav.map((n) => (
            <NavLink
              key={n.to}
              to={n.to}
              className={({ isActive }) =>
                `block rounded px-3 py-2 text-sm transition ${
                  isActive
                    ? 'bg-[#24bd6b] font-medium text-[#14161a]'
                    : 'text-[#b5c0bb] hover:bg-[#24272c]'
                }`
              }
            >
              {n.label}
            </NavLink>
          ))}
        </nav>
        <div className="space-y-2 p-2">
          <select
            value={i18n.language}
            onChange={(e) => i18n.changeLanguage(e.target.value)}
            aria-label={t('language.switch')}
            className="w-full rounded bg-[#24272c] px-3 py-2 text-sm text-[#edf0ee] hover:bg-[#2e3238]"
          >
            <option value="ru">{t('language.ru')}</option>
            <option value="en">{t('language.en')}</option>
          </select>
          <button
            onClick={logout}
            className="w-full rounded bg-[#24272c] px-3 py-2 text-sm text-[#edf0ee] hover:bg-[#2e3238]"
          >
            {t('nav.logout')}
          </button>
        </div>
      </aside>
      <main className="flex-1 overflow-auto p-6">
        <Outlet />
      </main>
    </div>
  )
}
