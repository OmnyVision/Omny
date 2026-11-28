import { useEffect, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { api } from '../api/client'
import { EmptyState, ErrorState, LoadingState } from '../components/States'
import type { MediaType } from '../types'
import { toast } from '../utils/toast'

export default function MediaTypes() {
  const { t } = useTranslation()
  const [items, setItems] = useState<MediaType[]>([])
  const [loading, setLoading] = useState(true)
  const [error, setError] = useState('')
  const [name, setName] = useState('')
  const [type, setType] = useState('webhook')
  const [url, setUrl] = useState('')

  const load = () => {
    setError('')
    api
      .listMediaTypes()
      .then(setItems)
      .catch((e) => setError((e as Error).message))
      .finally(() => setLoading(false))
  }

  useEffect(() => {
    load()
  }, [])

  const create = () => {
    if (!name) return
    const config = type === 'webhook' ? { url } : {}
    api
      .createMediaType({ name, type, config, status: 0 })
      .then(() => {
        toast.success(t('mediaTypes.created'))
        setName('')
        setUrl('')
        load()
      })
      .catch((e) => toast.error((e as Error).message))
  }

  const remove = (id: number) => {
    api
      .deleteMediaType(id)
      .then(() => {
        toast.success(t('mediaTypes.deleted'))
        load()
      })
      .catch((e) => toast.error((e as Error).message))
  }

  return (
    <div>
      <h1 className="mb-1 text-2xl font-bold text-[#edf0ee]">{t('mediaTypes.title')}</h1>
      <div className="mb-4 text-sm text-[#77827e]">{t('mediaTypes.subtitle')}</div>

      <div className="mb-4 flex flex-wrap items-end gap-2 rounded-xl border border-[#2a3235] bg-[#1b2024] p-4">
        <div>
          <div className="mb-1 text-xs text-[#68736f]">{t('mediaTypes.name')}</div>
          <input
            value={name}
            onChange={(e) => setName(e.target.value)}
            placeholder={t('mediaTypes.namePlaceholder')}
            className="rounded-lg border border-[#30383a] bg-[#14161a] px-3 py-2 text-sm text-[#edf0ee] placeholder-[#68736f] focus:border-[#24bd6b] focus:outline-none"
          />
        </div>
        <div>
          <div className="mb-1 text-xs text-[#68736f]">{t('mediaTypes.type')}</div>
          <select
            value={type}
            onChange={(e) => setType(e.target.value)}
            className="rounded-lg border border-[#30383a] bg-[#252b2e] px-3 py-2 text-sm text-[#b9c5bf] focus:outline-none"
          >
            <option value="webhook">webhook</option>
            <option value="smtp">smtp</option>
            <option value="script">script</option>
          </select>
        </div>
        {type === 'webhook' && (
          <div>
            <div className="mb-1 text-xs text-[#68736f]">{t('mediaTypes.url')}</div>
            <input
              value={url}
              onChange={(e) => setUrl(e.target.value)}
              placeholder="https://hooks.example.com/..."
              className="w-72 rounded-lg border border-[#30383a] bg-[#14161a] px-3 py-2 text-sm text-[#edf0ee] placeholder-[#68736f] focus:border-[#24bd6b] focus:outline-none"
            />
          </div>
        )}
        <button
          onClick={create}
          className="rounded-lg bg-[#24bd6b] px-4 py-2 text-sm font-medium text-[#14161a] hover:bg-[#1fa35c]"
        >
          {t('mediaTypes.create')}
        </button>
      </div>

      {loading ? (
        <LoadingState label={t('mediaTypes.loading')} />
      ) : error ? (
        <ErrorState message={error} onRetry={load} />
      ) : items.length === 0 ? (
        <EmptyState title={t('mediaTypes.noMediaTypes')} description={t('mediaTypes.noMediaTypesDescription')} />
      ) : (
        <div className="overflow-hidden rounded-xl border border-[#2a3235] bg-[#1b2024]">
          <table className="w-full text-sm">
            <thead>
              <tr className="border-b border-[#2a3235] text-left text-[11px] text-[#68736f]">
                <th className="px-4 py-3 font-medium">{t('mediaTypes.colName')}</th>
                <th className="px-4 py-3 font-medium">{t('mediaTypes.colType')}</th>
                <th className="px-4 py-3 font-medium">{t('mediaTypes.colStatus')}</th>
                <th className="px-4 py-3 font-medium"></th>
              </tr>
            </thead>
            <tbody>
              {items.map((m) => (
                <tr key={m.mediatypeid} className="border-b border-[#252c2f] last:border-0 hover:bg-[#1a1d21]">
                  <td className="px-4 py-3 text-[#edf0ee]">{m.name}</td>
                  <td className="px-4 py-3 text-[#a8b4af]">{m.type}</td>
                  <td className="px-4 py-3">
                    <span className={m.status === 0 ? 'text-[#24bd6b]' : 'text-[#68736f]'}>
                      {m.status === 0 ? t('common.enabled') : t('common.disabled')}
                    </span>
                  </td>
                  <td className="px-4 py-3 text-right">
                    <button onClick={() => remove(m.mediatypeid)} className="text-xs text-[#ff6b6b] hover:underline">
                      {t('mediaTypes.delete')}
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
