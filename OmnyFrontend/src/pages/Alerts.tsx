import { useEffect, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { api } from '../api/client'
import { EmptyState, ErrorState, LoadingState } from '../components/States'
import type { Alert, AlertDelivery } from '../types'
import { formatRelativeTime } from '../utils/formatters'
import { toast } from '../utils/toast'

export default function Alerts() {
  const { t } = useTranslation()
  const [items, setItems] = useState<Alert[]>([])
  const [loading, setLoading] = useState(true)
  const [error, setError] = useState('')
  const [deliveries, setDeliveries] = useState<AlertDelivery[]>([])
  const [selected, setSelected] = useState<Alert | null>(null)

  const statusLabel: Record<number, { label: string; color: string }> = {
    0: { label: t('alerts.pending'), color: 'text-[#ffbd69]' },
    1: { label: t('alerts.sent'), color: 'text-[#24bd6b]' },
    2: { label: t('alerts.failed'), color: 'text-[#ff6b6b]' },
    3: { label: t('alerts.recovered'), color: 'text-[#a8b4af]' },
  }

  const load = () => {
    setError('')
    api
      .listAlerts()
      .then(setItems)
      .catch((e) => setError((e as Error).message))
      .finally(() => setLoading(false))
  }

  useEffect(() => {
    load()
  }, [])

  const retry = (id: number) => {
    api
      .retryAlert(id)
      .then(() => {
        toast.success(t('alerts.queued'))
        load()
      })
      .catch((e) => toast.error((e as Error).message))
  }

  const showDeliveries = (a: Alert) => {
    setSelected(a)
    api
      .listAlertDeliveries(a.alertid)
      .then(setDeliveries)
      .catch((e) => toast.error((e as Error).message))
  }

  return (
    <div>
      <h1 className="mb-1 text-2xl font-bold text-[#edf0ee]">{t('alerts.title')}</h1>
      <div className="mb-4 text-sm text-[#77827e]">{t('alerts.subtitle')}</div>

      {loading ? (
        <LoadingState label={t('alerts.loading')} />
      ) : error ? (
        <ErrorState message={error} onRetry={load} />
      ) : items.length === 0 ? (
        <EmptyState title={t('alerts.noAlerts')} description={t('alerts.noAlertsDescription')} />
      ) : (
        <div className="grid grid-cols-1 gap-4 xl:grid-cols-3">
          <div className="xl:col-span-2 overflow-hidden rounded-xl border border-[#2a3235] bg-[#1b2024]">
            <table className="w-full text-sm">
              <thead>
                <tr className="border-b border-[#2a3235] text-left text-[11px] text-[#68736f]">
                  <th className="px-4 py-3 font-medium">{t('alerts.colSubject')}</th>
                  <th className="px-4 py-3 font-medium">{t('alerts.colStatus')}</th>
                  <th className="px-4 py-3 font-medium">{t('alerts.colEscalation')}</th>
                  <th className="px-4 py-3 font-medium">{t('alerts.colSent')}</th>
                  <th className="px-4 py-3 font-medium"></th>
                </tr>
              </thead>
              <tbody>
                {items.map((a) => {
                  const st = statusLabel[a.status] ?? statusLabel[0]
                  return (
                    <tr key={a.alertid} className="border-b border-[#252c2f] last:border-0 hover:bg-[#1a1d21]">
                      <td className="px-4 py-3">
                        <div className="text-[#edf0ee]">{a.subject || t('alerts.noSubject')}</div>
                        {a.last_error && <div className="text-xs text-[#ff8b8b]">{a.last_error}</div>}
                      </td>
                      <td className="px-4 py-3">
                        <span className={st.color}>{st.label}</span>
                      </td>
                      <td className="px-4 py-3 text-[#a8b4af]">
                        {a.escalation_id ? `#${a.escalation_id}` : '—'}
                      </td>
                      <td className="px-4 py-3 text-[#a8b4af]">
                        {a.sent_at > 0 ? formatRelativeTime(a.sent_at) : '—'}
                      </td>
                      <td className="px-4 py-3 text-right">
                        <button onClick={() => showDeliveries(a)} className="text-xs text-[#24bd6b] hover:underline">
                          {t('alerts.timeline')}
                        </button>
                        {a.status === 2 && (
                          <button onClick={() => retry(a.alertid)} className="ml-2 text-xs text-[#24bd6b] hover:underline">
                            {t('alerts.retry')}
                          </button>
                        )}
                      </td>
                    </tr>
                  )
                })}
              </tbody>
            </table>
          </div>

          {/* Escalation timeline */}
          <div className="rounded-xl border border-[#2a3235] bg-[#1b2024] p-4">
            <div className="mb-2 text-sm font-semibold text-[#edf0ee]">
              {selected ? t('alerts.deliveries', { id: selected.alertid }) : t('alerts.escalationTimeline')}
            </div>
            {!selected ? (
              <div className="text-sm text-[#68736f]">{t('alerts.selectAlert')}</div>
            ) : deliveries.length === 0 ? (
              <div className="text-sm text-[#68736f]">{t('alerts.noDeliveries')}</div>
            ) : (
              <div className="space-y-2">
                {deliveries.map((d) => (
                  <div key={d.deliveryid} className="rounded-lg bg-[#14161a] p-2 text-xs">
                    <div className="flex items-center justify-between">
                      <span className="text-[#edf0ee]">
                        {d.escalation_step ? t('alerts.step', { n: d.escalation_step }) : t('alerts.notify')}
                      </span>
                      <span className={d.status === 1 ? 'text-[#24bd6b]' : 'text-[#ff6b6b]'}>
                        {d.status === 1 ? t('alerts.sentLower') : t('alerts.failedLower')}
                      </span>
                    </div>
                    <div className="text-[#68736f]">{formatRelativeTime(d.sent_at)}</div>
                    {d.error && <div className="text-[#ff8b8b]">{d.error}</div>}
                  </div>
                ))}
              </div>
            )}
          </div>
        </div>
      )}
    </div>
  )
}
