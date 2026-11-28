import { useEffect, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { api } from '../api/client'
import { EmptyState, ErrorState, LoadingState } from '../components/States'
import type { EventCorrelation } from '../types'
import { toast } from '../utils/toast'

export default function Correlations() {
  const { t } = useTranslation()
  const [items, setItems] = useState<EventCorrelation[]>([])
  const [loading, setLoading] = useState(true)
  const [error, setError] = useState('')
  const [name, setName] = useState('')
  const [groupBy, setGroupBy] = useState('tag')
  const [groupKey, setGroupKey] = useState('')
  const [action, setAction] = useState('link')

  const load = () => {
    setError('')
    api
      .listCorrelations()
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
      .createCorrelation({ name, group_by: groupBy, group_key: groupKey, action, status: 0 })
      .then(() => {
        toast.success(t('correlations.created'))
        setName('')
        setGroupKey('')
        load()
      })
      .catch((e) => toast.error((e as Error).message))
  }

  const remove = (id: number) => {
    api
      .deleteCorrelation(id)
      .then(() => {
        toast.success(t('correlations.deleted'))
        load()
      })
      .catch((e) => toast.error((e as Error).message))
  }

  return (
    <div>
      <h1 className="mb-1 text-2xl font-bold text-[#edf0ee]">{t('correlations.title')}</h1>
      <div className="mb-4 text-sm text-[#77827e]">{t('correlations.subtitle')}</div>

      <div className="mb-4 flex flex-wrap items-end gap-2 rounded-xl border border-[#2a3235] bg-[#1b2024] p-4">
        <div>
          <div className="mb-1 text-xs text-[#68736f]">{t('correlations.name')}</div>
          <input
            value={name}
            onChange={(e) => setName(e.target.value)}
            placeholder={t('correlations.namePlaceholder')}
            className="rounded-lg border border-[#30383a] bg-[#14161a] px-3 py-2 text-sm text-[#edf0ee] placeholder-[#68736f] focus:border-[#24bd6b] focus:outline-none"
          />
        </div>
        <div>
          <div className="mb-1 text-xs text-[#68736f]">{t('correlations.groupBy')}</div>
          <select
            value={groupBy}
            onChange={(e) => setGroupBy(e.target.value)}
            className="rounded-lg border border-[#30383a] bg-[#252b2e] px-3 py-2 text-sm text-[#b9c5bf] focus:outline-none"
          >
            <option value="tag">tag</option>
            <option value="host">host</option>
            <option value="trigger">trigger</option>
          </select>
        </div>
        {groupBy === 'tag' && (
          <div>
            <div className="mb-1 text-xs text-[#68736f]">{t('correlations.tagKey')}</div>
            <input
              value={groupKey}
              onChange={(e) => setGroupKey(e.target.value)}
              placeholder="{$SERVICE}"
              className="rounded-lg border border-[#30383a] bg-[#14161a] px-3 py-2 text-sm text-[#edf0ee] placeholder-[#68736f] focus:border-[#24bd6b] focus:outline-none"
            />
          </div>
        )}
        <div>
          <div className="mb-1 text-xs text-[#68736f]">{t('correlations.action')}</div>
          <select
            value={action}
            onChange={(e) => setAction(e.target.value)}
            className="rounded-lg border border-[#30383a] bg-[#252b2e] px-3 py-2 text-sm text-[#b9c5bf] focus:outline-none"
          >
            <option value="link">link</option>
            <option value="suppress">suppress</option>
          </select>
        </div>
        <button
          onClick={create}
          className="rounded-lg bg-[#24bd6b] px-4 py-2 text-sm font-medium text-[#14161a] hover:bg-[#1fa35c]"
        >
          {t('correlations.create')}
        </button>
      </div>

      {loading ? (
        <LoadingState label={t('correlations.loading')} />
      ) : error ? (
        <ErrorState message={error} onRetry={load} />
      ) : items.length === 0 ? (
        <EmptyState title={t('correlations.noRules')} description={t('correlations.noRulesDescription')} />
      ) : (
        <div className="overflow-hidden rounded-xl border border-[#2a3235] bg-[#1b2024]">
          <table className="w-full text-sm">
            <thead>
              <tr className="border-b border-[#2a3235] text-left text-[11px] text-[#68736f]">
                <th className="px-4 py-3 font-medium">{t('correlations.colName')}</th>
                <th className="px-4 py-3 font-medium">{t('correlations.colGroupBy')}</th>
                <th className="px-4 py-3 font-medium">{t('correlations.colKey')}</th>
                <th className="px-4 py-3 font-medium">{t('correlations.colAction')}</th>
                <th className="px-4 py-3 font-medium"></th>
              </tr>
            </thead>
            <tbody>
              {items.map((c) => (
                <tr key={c.correlationid} className="border-b border-[#252c2f] last:border-0 hover:bg-[#1a1d21]">
                  <td className="px-4 py-3 text-[#edf0ee]">{c.name}</td>
                  <td className="px-4 py-3 text-[#a8b4af]">{c.group_by}</td>
                  <td className="px-4 py-3 text-[#a8b4af]">{c.group_key || '—'}</td>
                  <td className="px-4 py-3 text-[#a8b4af]">{c.action}</td>
                  <td className="px-4 py-3 text-right">
                    <button onClick={() => remove(c.correlationid)} className="text-xs text-[#ff6b6b] hover:underline">
                      {t('correlations.delete')}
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
