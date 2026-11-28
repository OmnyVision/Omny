import { useEffect, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { api } from '../api/client'
import { EmptyState, ErrorState, LoadingState } from '../components/States'
import type { MaintenanceWindow } from '../types'
import { formatRelativeTime } from '../utils/formatters'
import { toast } from '../utils/toast'

export default function Maintenance() {
  const { t } = useTranslation()
  const [items, setItems] = useState<MaintenanceWindow[]>([])
  const [loading, setLoading] = useState(true)
  const [error, setError] = useState('')
  const [name, setName] = useState('')
  const [since, setSince] = useState('')
  const [till, setTill] = useState('')

  const load = () => {
    setError('')
    api
      .listMaintenance()
      .then(setItems)
      .catch((e) => setError((e as Error).message))
      .finally(() => setLoading(false))
  }

  useEffect(() => {
    load()
  }, [])

  const create = () => {
    if (!name) return
    const activeSince = since ? Math.floor(new Date(since).getTime() / 1000) : 0
    const activeTill = till ? Math.floor(new Date(till).getTime() / 1000) : 0
    api
      .createMaintenance({ name, active_since: activeSince, active_till: activeTill, status: 0 })
      .then(() => {
        toast.success(t('maintenance.created'))
        setName('')
        setSince('')
        setTill('')
        load()
      })
      .catch((e) => toast.error((e as Error).message))
  }

  const remove = (id: number) => {
    api
      .deleteMaintenance(id)
      .then(() => {
        toast.success(t('maintenance.deleted'))
        load()
      })
      .catch((e) => toast.error((e as Error).message))
  }

  return (
    <div>
      <h1 className="mb-1 text-2xl font-bold text-[#edf0ee]">{t('maintenance.title')}</h1>
      <div className="mb-4 text-sm text-[#77827e]">{t('maintenance.subtitle')}</div>

      <div className="mb-4 flex flex-wrap items-end gap-2 rounded-xl border border-[#2a3235] bg-[#1b2024] p-4">
        <div>
          <div className="mb-1 text-xs text-[#68736f]">{t('maintenance.name')}</div>
          <input
            value={name}
            onChange={(e) => setName(e.target.value)}
            placeholder={t('maintenance.namePlaceholder')}
            className="rounded-lg border border-[#30383a] bg-[#14161a] px-3 py-2 text-sm text-[#edf0ee] placeholder-[#68736f] focus:border-[#24bd6b] focus:outline-none"
          />
        </div>
        <div>
          <div className="mb-1 text-xs text-[#68736f]">{t('maintenance.activeSince')}</div>
          <input
            type="datetime-local"
            value={since}
            onChange={(e) => setSince(e.target.value)}
            className="rounded-lg border border-[#30383a] bg-[#14161a] px-3 py-2 text-sm text-[#edf0ee] focus:border-[#24bd6b] focus:outline-none"
          />
        </div>
        <div>
          <div className="mb-1 text-xs text-[#68736f]">{t('maintenance.activeTill')}</div>
          <input
            type="datetime-local"
            value={till}
            onChange={(e) => setTill(e.target.value)}
            className="rounded-lg border border-[#30383a] bg-[#14161a] px-3 py-2 text-sm text-[#edf0ee] focus:border-[#24bd6b] focus:outline-none"
          />
        </div>
        <button
          onClick={create}
          className="rounded-lg bg-[#24bd6b] px-4 py-2 text-sm font-medium text-[#14161a] hover:bg-[#1fa35c]"
        >
          {t('maintenance.create')}
        </button>
      </div>

      {loading ? (
        <LoadingState label={t('maintenance.loading')} />
      ) : error ? (
        <ErrorState message={error} onRetry={load} />
      ) : items.length === 0 ? (
        <EmptyState title={t('maintenance.noWindows')} description={t('maintenance.noWindowsDescription')} />
      ) : (
        <div className="overflow-hidden rounded-xl border border-[#2a3235] bg-[#1b2024]">
          <table className="w-full text-sm">
            <thead>
              <tr className="border-b border-[#2a3235] text-left text-[11px] text-[#68736f]">
                <th className="px-4 py-3 font-medium">{t('maintenance.colName')}</th>
                <th className="px-4 py-3 font-medium">{t('maintenance.colActiveSince')}</th>
                <th className="px-4 py-3 font-medium">{t('maintenance.colActiveTill')}</th>
                <th className="px-4 py-3 font-medium"></th>
              </tr>
            </thead>
            <tbody>
              {items.map((m) => (
                <tr key={m.maintenanceid} className="border-b border-[#252c2f] last:border-0 hover:bg-[#1a1d21]">
                  <td className="px-4 py-3 text-[#edf0ee]">{m.name}</td>
                  <td className="px-4 py-3 text-[#a8b4af]">
                    {m.active_since > 0 ? formatRelativeTime(m.active_since) : '—'}
                  </td>
                  <td className="px-4 py-3 text-[#a8b4af]">
                    {m.active_till > 0 ? formatRelativeTime(m.active_till) : '—'}
                  </td>
                  <td className="px-4 py-3 text-right">
                    <button onClick={() => remove(m.maintenanceid)} className="text-xs text-[#ff6b6b] hover:underline">
                      {t('maintenance.delete')}
                    </button>
                  </td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      )}
    </div>
  )
}
