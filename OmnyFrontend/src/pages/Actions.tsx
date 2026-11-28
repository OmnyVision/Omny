import { useEffect, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { api } from '../api/client'
import { EmptyState, ErrorState, LoadingState } from '../components/States'
import type { Action } from '../types'
import { toast } from '../utils/toast'

export default function Actions() {
  const { t } = useTranslation()
  const [items, setItems] = useState<Action[]>([])
  const [loading, setLoading] = useState(true)
  const [error, setError] = useState('')
  const [name, setName] = useState('')
  const [escPeriod, setEscPeriod] = useState('1h')

  const load = () => {
    setError('')
    api
      .listActions()
      .then(setItems)
      .catch((e) => setError((e as Error).message))
      .finally(() => setLoading(false))
  }

  useEffect(() => {
    load()
  }, [])

  const create = () => {
    if (!name) return
    api
      .createAction({ name, status: 0, esc_period: escPeriod })
      .then(() => {
        toast.success(t('actions.created'))
        setName('')
        load()
      })
      .catch((e) => toast.error((e as Error).message))
  }

  const remove = (id: number) => {
    api
      .deleteAction(id)
      .then(() => {
        toast.success(t('actions.deleted'))
        load()
      })
      .catch((e) => toast.error((e as Error).message))
  }

  return (
    <div>
      <h1 className="mb-1 text-2xl font-bold text-[#edf0ee]">{t('actions.title')}</h1>
      <div className="mb-4 text-sm text-[#77827e]">{t('actions.subtitle')}</div>

      <div className="mb-4 flex flex-wrap items-end gap-2 rounded-xl border border-[#2a3235] bg-[#1b2024] p-4">
        <div>
          <div className="mb-1 text-xs text-[#68736f]">{t('actions.name')}</div>
          <input
            value={name}
            onChange={(e) => setName(e.target.value)}
            placeholder={t('actions.namePlaceholder')}
            className="rounded-lg border border-[#30383a] bg-[#14161a] px-3 py-2 text-sm text-[#edf0ee] placeholder-[#68736f] focus:border-[#24bd6b] focus:outline-none"
          />
        </div>
        <div>
          <div className="mb-1 text-xs text-[#68736f]">{t('actions.escalationPeriod')}</div>
          <input
            value={escPeriod}
            onChange={(e) => setEscPeriod(e.target.value)}
            className="rounded-lg border border-[#30383a] bg-[#14161a] px-3 py-2 text-sm text-[#edf0ee] focus:border-[#24bd6b] focus:outline-none"
          />
        </div>
        <button
          onClick={create}
          className="rounded-lg bg-[#24bd6b] px-4 py-2 text-sm font-medium text-[#14161a] hover:bg-[#1fa35c]"
        >
          {t('actions.create')}
        </button>
      </div>

      {loading ? (
        <LoadingState label={t('actions.loading')} />
      ) : error ? (
        <ErrorState message={error} onRetry={load} />
      ) : items.length === 0 ? (
        <EmptyState title={t('actions.noActions')} description={t('actions.noActionsDescription')} />
      ) : (
        <div className="overflow-hidden rounded-xl border border-[#2a3235] bg-[#1b2024]">
          <table className="w-full text-sm">
            <thead>
              <tr className="border-b border-[#2a3235] text-left text-[11px] text-[#68736f]">
                <th className="px-4 py-3 font-medium">{t('actions.colName')}</th>
                <th className="px-4 py-3 font-medium">{t('actions.colEscalation')}</th>
                <th className="px-4 py-3 font-medium">{t('actions.colStatus')}</th>
                <th className="px-4 py-3 font-medium"></th>
              </tr>
            </thead>
            <tbody>
              {items.map((a) => (
                <tr key={a.actionid} className="border-b border-[#252c2f] last:border-0 hover:bg-[#1a1d21]">
                  <td className="px-4 py-3 text-[#edf0ee]">{a.name}</td>
                  <td className="px-4 py-3 text-[#a8b4af]">{a.esc_period}</td>
                  <td className="px-4 py-3">
                    <span className={a.status === 0 ? 'text-[#24bd6b]' : 'text-[#68736f]'}>
                      {a.status === 0 ? t('common.enabled') : t('common.disabled')}
                    </span>
                  </td>
                  <td className="px-4 py-3 text-right">
                    <button onClick={() => remove(a.actionid)} className="text-xs text-[#ff6b6b] hover:underline">
                      {t('actions.delete')}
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
