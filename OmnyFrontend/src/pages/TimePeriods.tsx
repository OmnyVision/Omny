import { useEffect, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { api } from '../api/client'
import { EmptyState, ErrorState, LoadingState } from '../components/States'
import type { TimePeriod } from '../types'
import { toast } from '../utils/toast'

export default function TimePeriods() {
  const { t } = useTranslation()
  const [items, setItems] = useState<TimePeriod[]>([])
  const [loading, setLoading] = useState(true)
  const [error, setError] = useState('')
  const [name, setName] = useState('')
  const [start, setStart] = useState('09:00')
  const [end, setEnd] = useState('18:00')
  const [dayOfWeek, setDayOfWeek] = useState('-1')

  const load = () => {
    setError('')
    api
      .listTimePeriods()
      .then(setItems)
      .catch((e) => setError((e as Error).message))
      .finally(() => setLoading(false))
  }

  useEffect(() => {
    load()
  }, [])

  const create = () => {
    if (!name) return
    const config = {
      periods: [{ day_of_week: Number(dayOfWeek), start, end }],
    }
    api
      .createTimePeriod({ name, config })
      .then(() => {
        toast.success(t('timePeriods.created'))
        setName('')
        load()
      })
      .catch((e) => toast.error((e as Error).message))
  }

  const remove = (id: number) => {
    api
      .deleteTimePeriod(id)
      .then(() => {
        toast.success(t('timePeriods.deleted'))
        load()
      })
      .catch((e) => toast.error((e as Error).message))
  }

  return (
    <div>
      <h1 className="mb-1 text-2xl font-bold text-[#edf0ee]">{t('timePeriods.title')}</h1>
      <div className="mb-4 text-sm text-[#77827e]">{t('timePeriods.subtitle')}</div>

      <div className="mb-4 flex flex-wrap items-end gap-2 rounded-xl border border-[#2a3235] bg-[#1b2024] p-4">
        <div>
          <div className="mb-1 text-xs text-[#68736f]">{t('timePeriods.name')}</div>
          <input
            value={name}
            onChange={(e) => setName(e.target.value)}
            placeholder={t('timePeriods.namePlaceholder')}
            className="rounded-lg border border-[#30383a] bg-[#14161a] px-3 py-2 text-sm text-[#edf0ee] placeholder-[#68736f] focus:border-[#24bd6b] focus:outline-none"
          />
        </div>
        <div>
          <div className="mb-1 text-xs text-[#68736f]">{t('timePeriods.dayOfWeek')}</div>
          <select
            value={dayOfWeek}
            onChange={(e) => setDayOfWeek(e.target.value)}
            className="rounded-lg border border-[#30383a] bg-[#252b2e] px-3 py-2 text-sm text-[#b9c5bf] focus:outline-none"
          >
            <option value="-1">{t('timePeriods.everyDay')}</option>
            <option value="1">{t('timePeriods.monday')}</option>
            <option value="2">{t('timePeriods.tuesday')}</option>
            <option value="3">{t('timePeriods.wednesday')}</option>
            <option value="4">{t('timePeriods.thursday')}</option>
            <option value="5">{t('timePeriods.friday')}</option>
            <option value="6">{t('timePeriods.saturday')}</option>
            <option value="0">{t('timePeriods.sunday')}</option>
          </select>
        </div>
        <div>
          <div className="mb-1 text-xs text-[#68736f]">{t('timePeriods.start')}</div>
          <input
            value={start}
            onChange={(e) => setStart(e.target.value)}
            className="rounded-lg border border-[#30383a] bg-[#14161a] px-3 py-2 text-sm text-[#edf0ee] focus:border-[#24bd6b] focus:outline-none"
          />
        </div>
        <div>
          <div className="mb-1 text-xs text-[#68736f]">{t('timePeriods.end')}</div>
          <input
            value={end}
            onChange={(e) => setEnd(e.target.value)}
            className="rounded-lg border border-[#30383a] bg-[#14161a] px-3 py-2 text-sm text-[#edf0ee] focus:border-[#24bd6b] focus:outline-none"
          />
        </div>
        <button
          onClick={create}
          className="rounded-lg bg-[#24bd6b] px-4 py-2 text-sm font-medium text-[#14161a] hover:bg-[#1fa35c]"
        >
          {t('timePeriods.create')}
        </button>
      </div>

      {loading ? (
        <LoadingState label={t('timePeriods.loading')} />
      ) : error ? (
        <ErrorState message={error} onRetry={load} />
      ) : items.length === 0 ? (
        <EmptyState title={t('timePeriods.noTimePeriods')} description={t('timePeriods.noTimePeriodsDescription')} />
      ) : (
        <div className="overflow-hidden rounded-xl border border-[#2a3235] bg-[#1b2024]">
          <table className="w-full text-sm">
            <thead>
              <tr className="border-b border-[#2a3235] text-left text-[11px] text-[#68736f]">
                <th className="px-4 py-3 font-medium">{t('timePeriods.colName')}</th>
                <th className="px-4 py-3 font-medium">{t('timePeriods.colSchedule')}</th>
                <th className="px-4 py-3 font-medium"></th>
              </tr>
            </thead>
            <tbody>
              {items.map((tp) => {
                const periods = (tp.config as { periods?: { day_of_week: number; start: string; end: string }[] }).periods ?? []
                const label = periods.map((p) => `${p.start}–${p.end}`).join(', ') || '—'
                return (
                  <tr key={tp.timeperiodid} className="border-b border-[#252c2f] last:border-0 hover:bg-[#1a1d21]">
                    <td className="px-4 py-3 text-[#edf0ee]">{tp.name}</td>
                    <td className="px-4 py-3 text-[#a8b4af]">{label}</td>
                    <td className="px-4 py-3 text-right">
                      <button onClick={() => remove(tp.timeperiodid)} className="text-xs text-[#ff6b6b] hover:underline">
                        {t('timePeriods.delete')}
                      </button>
                    </td>
                  </tr>
                )
              })}
            </tbody>
          </table>
        </div>
      )}
    </div>
  )
}
