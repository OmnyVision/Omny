import { useState } from 'react'
import { Link } from 'react-router-dom'
import { useTranslation } from 'react-i18next'
import { EmptyState, ErrorState, LoadingState } from '../components/States'
import { useProblems } from '../hooks/useProblems'

const severityColors = [
  'bg-[#8b949e]',
  'bg-[#38bdf8]',
  'bg-[#facc15]',
  'bg-[#fb923c]',
  'bg-[#f87171]',
  'bg-[#dc2626]',
]

export default function Problems() {
  const { t } = useTranslation()
  const { rows, status, reading, error, stale, blocked, refresh, reconnect, acknowledge } = useProblems()
  const [severityFilter, setSeverityFilter] = useState<number | 'all'>('all')

  const severityNames = [
    t('severity.notClassified'),
    t('severity.information'),
    t('severity.warning'),
    t('severity.average'),
    t('severity.high'),
    t('severity.disaster'),
  ]

  const problems = rows ?? []
  const filtered = severityFilter === 'all' ? problems : problems.filter(p => p.severity === severityFilter)
  const critical = problems.filter(p => p.severity >= 4).length
  const unauthorized = status === 'unauthorized'
  const disconnected = status === 'retrying' || status === 'closed'
  const transportMessage = disconnected ? 'problems.disconnected' : 'problems.connecting'
  const actionClass = 'rounded bg-[#252b2e] px-3 py-1 text-[#edf0ee] disabled:opacity-50'

  return (
    <div className="@container wrap-anywhere">
      <div className="mb-4">
        <h1 className="text-xl font-semibold text-[#edf0ee]">{t('problems.title')}</h1>
        <div className="text-sm text-[#7e8984]">{t('problems.subtitle')}</div>
      </div>

      {unauthorized ? (
        <Link to="/login" className="text-red-300 underline">{t('realtime.unauthorized')}</Link>
      ) : (
        <>
          {status !== 'open' && (
            <div role="status" className="mb-3 text-sm text-[#ffbd69]">{t(transportMessage)}</div>
          )}
          {rows && stale && (error || status === 'open') && (
            <div role={error ? 'alert' : 'status'} className="mb-3 text-sm text-[#ffbd69]">
              {error ? t(`problems.${error}`) : t('problems.syncing')}
            </div>
          )}
          {(status === 'closed' || (rows && (error || disconnected))) && (
            <div className="mb-4 flex flex-wrap gap-2 text-sm">
              <button className={actionClass} disabled={reading} onClick={refresh}>{t('problems.refresh')}</button>
              {status === 'closed' && (
                <button className={actionClass} onClick={reconnect}>{t('problems.reconnect')}</button>
              )}
            </div>
          )}
        </>
      )}

      {!rows ? (
        !unauthorized && (reading ? (
          <LoadingState label={t('problems.loading')} />
        ) : (
          <ErrorState message={t('problems.syncFailed')} onRetry={status === 'closed' ? undefined : refresh} />
        ))
      ) : (
        <>
          {/* Summary */}
          <div className="mb-4 grid grid-cols-1 gap-3 @md:grid-cols-2 @2xl:grid-cols-3">
            <div className="rounded-lg border border-[#2b3335] bg-[#1b2024] p-4">
              <div className="text-xs text-[#68736f]">{t('problems.active')}</div>
              <div className="text-2xl font-bold text-[#edf0ee]">{problems.length}</div>
            </div>
            <div className="rounded-lg border border-[#2b3335] bg-[#1b2024] p-4">
              <div className="text-xs text-[#68736f]">{t('problems.critical')}</div>
              <div className="text-2xl font-bold text-[#ff6b6b]">{critical}</div>
            </div>
            <div className="rounded-lg border border-[#2b3335] bg-[#1b2024] p-4">
              <div className="text-xs text-[#68736f]">{t('problems.unacknowledged')}</div>
              <div className="text-2xl font-bold text-[#ffbd69]">
                {problems.filter((p) => p.acknowledged === 0).length}
              </div>
            </div>
          </div>

          {/* Severity filter */}
          <div className="mb-4 flex flex-wrap gap-2">
            <button
              aria-pressed={severityFilter === 'all'}
              onClick={() => setSeverityFilter('all')}
              className={`rounded px-3 py-1 text-xs ${
                severityFilter === 'all' ? 'bg-[#24bd6b] text-[#08110c]' : 'bg-[#252b2e] text-[#a9b4af]'
              }`}
            >
              {t('problems.all')}
            </button>
            {severityNames.map((name, i) => (
              <button
                key={i}
                aria-pressed={severityFilter === i}
                onClick={() => setSeverityFilter(i)}
                className={`rounded px-3 py-1 text-xs ${
                  severityFilter === i ? 'bg-[#24bd6b] text-[#08110c]' : 'bg-[#252b2e] text-[#a9b4af]'
                }`}
              >
                {name}
              </button>
            ))}
          </div>

          {problems.length === 0 ? (
            <EmptyState
              title={t(stale ? 'problems.emptySnapshot' : 'problems.noOpenProblems')}
              description={stale ? undefined : t('problems.allClear')}
            />
          ) : filtered.length === 0 ? (
            <EmptyState title={t('problems.noMatch')} />
          ) : (
            <div className="overflow-x-auto rounded-lg border border-[#2b3335]">
              <table className="w-full text-sm">
                <thead>
                  <tr className="border-b border-[#2b3335] bg-[#1a1d21] text-left text-[#68736f]">
                    <th className="px-4 py-3 text-xs font-medium">{t('problems.colSeverity')}</th>
                    <th className="px-4 py-3 text-xs font-medium">{t('problems.colProblem')}</th>
                    <th className="px-4 py-3 text-xs font-medium">{t('problems.colTime')}</th>
                    <th className="px-4 py-3 text-xs font-medium">{t('problems.colStatus')}</th>
                    <th className="px-4 py-3" />
                  </tr>
                </thead>
                <tbody>
                  {filtered.map((p) => (
                    <tr key={p.eventid} className="border-b border-[#252c2f] last:border-0">
                      <td className="px-4 py-3">
                        <span
                          className={`inline-block rounded px-2 py-0.5 text-xs text-white ${
                            severityColors[p.severity] ?? 'bg-[#8b949e]'
                          }`}
                        >
                          {severityNames[p.severity] ?? p.severity}
                        </span>
                      </td>
                      <td className="px-4 py-3 text-[#edf0ee]">{p.name}</td>
                      <td className="px-4 py-3 text-[#8b949e]">
                        {new Date(p.clock * 1000).toLocaleString()}
                      </td>
                      <td className="px-4 py-3 text-[#edf0ee]">
                        {p.acknowledged ? t('problems.acknowledged') : t('problems.open')}
                      </td>
                      <td className="px-4 py-3 text-right">
                        {!unauthorized && !p.acknowledged && (
                          <button
                            disabled={blocked.has(p.eventid)}
                            onClick={() => acknowledge(p.eventid)}
                            className="text-[#24bd6b] hover:underline disabled:opacity-50"
                          >
                            {t('problems.acknowledge')}
                          </button>
                        )}
                      </td>
                    </tr>
                  ))}
                </tbody>
              </table>
            </div>
          )}
        </>
      )}
    </div>
  )
}
