import { useEffect, useMemo, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { Link, useParams } from 'react-router-dom'
import { api } from '../api/client'
import LineChart from '../components/LineChart'
import { EmptyState, ErrorState, LoadingState } from '../components/States'
import type { HistoryValue, Host, Item, LogEntry } from '../types'
import { formatMetricValue, formatUptime } from '../utils/formatters'

const RANGES = [
  { label: '1h', seconds: 3600 },
  { label: '6h', seconds: 6 * 3600 },
  { label: '24h', seconds: 24 * 3600 },
  { label: '7d', seconds: 7 * 86400 },
]

export default function HostDetail() {
  const { t } = useTranslation()
  const { id } = useParams()
  const hostid = Number(id)

  const [host, setHost] = useState<Host | null>(null)
  const [items, setItems] = useState<Item[]>([])
  const [history, setHistory] = useState<Record<number, HistoryValue[]>>({})
  const [visible, setVisible] = useState<Set<number>>(new Set())
  const [range, setRange] = useState(3600)
  const [autoRefresh, setAutoRefresh] = useState(false)
  const [loading, setLoading] = useState(true)
  const [error, setError] = useState('')

  const [tab, setTab] = useState<'metrics' | 'logs'>('metrics')
  const [logs, setLogs] = useState<LogEntry[]>([])
  const [logsTotal, setLogsTotal] = useState(0)
  const [logsOffset, setLogsOffset] = useState(0)
  const [logsSource, setLogsSource] = useState('')
  const [logsLoading, setLogsLoading] = useState(false)
  const [logsError, setLogsError] = useState('')

  const load = () => {
    setError('')
    api
      .getHost(hostid)
      .then(setHost)
      .catch((e) => setError((e as Error).message))
    api
      .listItems(hostid)
      .then((its) => {
        setItems(its)
        setVisible(new Set(its.map((i) => i.itemid)))
      })
      .catch(() => setItems([]))
      .finally(() => setLoading(false))
  }

  useEffect(() => {
    load()
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [hostid])

  const loadHistory = () => {
    if (items.length === 0) return
    const till = Math.floor(Date.now() / 1000)
    const from = till - range
    api
      .history(items.map((i) => i.itemid), from, till)
      .then((values) => {
        const grouped: Record<number, HistoryValue[]> = {}
        for (const v of values) {
          ;(grouped[v.itemid] ??= []).push(v)
        }
        setHistory(grouped)
      })
      .catch(() => setHistory({}))
  }

  useEffect(() => {
    loadHistory()
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [items, range])

  useEffect(() => {
    if (!autoRefresh) return
    const timer = setInterval(loadHistory, 30000)
    return () => clearInterval(timer)
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [autoRefresh, items, range])

  const toggle = (itemid: number) => {
    setVisible((prev) => {
      const next = new Set(prev)
      if (next.has(itemid)) next.delete(itemid)
      else next.add(itemid)
      return next
    })
  }

  const loadLogs = () => {
    setLogsLoading(true)
    setLogsError('')
    api
      .listLogs(hostid, { source: logsSource || undefined, offset: logsOffset, limit: 20 })
      .then((r) => {
        setLogs(r.result)
        setLogsTotal(r.total)
      })
      .catch((e) => setLogsError((e as Error).message))
      .finally(() => setLogsLoading(false))
  }

  useEffect(() => {
    if (tab === 'logs') loadLogs()
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [tab, logsOffset, logsSource, hostid])

  // Только числовые метрики (float/uint). Discovery/текстовые элементы не графим.
  const numericItems = useMemo(
    () => items.filter((i) => i.value_type === 0 || i.value_type === 3),
    [items],
  )

  const uptime = useMemo(() => {
    const item = items.find((i) => i.key === 'system.uptime')
    if (!item) return null
    const values = history[item.itemid] ?? []
    const latest = values[values.length - 1]
    return latest ? Number(latest.value) : null
  }, [items, history])

  if (loading) return <LoadingState label={t('hostDetail.loading')} />
  if (error) return <ErrorState message={error} onRetry={load} />

  return (
    <div>
      {/* Breadcrumb + status */}
      <div className="mb-2 flex items-center gap-2 text-sm">
        <Link to="/vms" className="text-[#71807a] hover:text-[#24bd6b]">
          {t('hostDetail.back')}
        </Link>
        <span className="text-[#71807a]">/</span>
        <span className="text-[#edf0ee]">{host?.visible_name || host?.name}</span>
        {host && (
          <span className="ml-2 inline-flex items-center gap-1.5 rounded bg-[#263d30] px-2 py-0.5 text-xs text-[#7ee0a5]">
            <span className="h-1.5 w-1.5 rounded-full bg-[#24bd6b]" />
            {host.status === 0 ? t('hostDetail.monitored') : t('hostDetail.unmonitored')}
          </span>
        )}
      </div>

      <h1 className="text-2xl font-bold text-[#edf0ee]">{host?.visible_name || host?.name}</h1>
      <div className="mb-4 text-sm text-[#76827e]">
        {host?.description || host?.name}
        {host && ` · ID ${host.hostid}`}
      </div>

      {/* Summary strip */}
      <div className="mb-4 grid grid-cols-2 gap-3 rounded-lg border border-[#2b3335] bg-[#1b2024] p-4 md:grid-cols-4">
        <div>
          <div className="text-xs text-[#68736f]">{t('hostDetail.metrics')}</div>
          <div className="text-xl font-bold text-[#edf0ee]">{numericItems.length}</div>
        </div>
        <div>
          <div className="text-xs text-[#68736f]">{t('hostDetail.uptime')}</div>
          <div className="text-xl font-bold text-[#edf0ee]">
            {uptime !== null ? formatUptime(uptime) : '—'}
          </div>
        </div>
        <div>
          <div className="text-xs text-[#68736f]">{t('hostDetail.dataFreshness')}</div>
          <div className="text-xl font-bold text-[#24bd6b]">{t('hostDetail.live')}</div>
        </div>
        <div>
          <div className="text-xs text-[#68736f]">{t('hostDetail.status')}</div>
          <div className="text-xl font-bold text-[#edf0ee]">
            {host?.status === 0 ? t('hostDetail.monitored') : t('hostDetail.unmonitored')}
          </div>
        </div>
      </div>

      {/* Tabs */}
      <div className="mb-4 flex gap-2 border-b border-[#2b3335]">
        <button
          onClick={() => setTab('metrics')}
          className={`px-3 py-2 text-sm font-medium ${
            tab === 'metrics'
              ? 'border-b-2 border-[#24bd6b] text-[#24bd6b]'
              : 'text-[#8b949e] hover:text-[#edf0ee]'
          }`}
        >
          {t('hostDetail.tabMetrics')}
        </button>
        <button
          onClick={() => setTab('logs')}
          className={`px-3 py-2 text-sm font-medium ${
            tab === 'logs'
              ? 'border-b-2 border-[#24bd6b] text-[#24bd6b]'
              : 'text-[#8b949e] hover:text-[#edf0ee]'
          }`}
        >
          {t('hostDetail.tabLogs')}
        </button>
      </div>

      {tab === 'logs' ? (
        /* Logs */
        <div>
          <div className="mb-3 flex items-center gap-2">
            <span className="text-sm text-[#7e8984]">{t('logs.source')}</span>
            <select
              value={logsSource}
              onChange={(e) => {
                setLogsSource(e.target.value)
                setLogsOffset(0)
              }}
              className="rounded-lg border border-[#30383a] bg-[#252b2e] px-3 py-2 text-sm text-[#b9c5bf] focus:outline-none"
            >
              <option value="">{t('logs.allSources')}</option>
              <option value="auth">auth</option>
              <option value="syslog">syslog</option>
              <option value="nginx">nginx</option>
            </select>
          </div>

          {logsLoading ? (
            <LoadingState label={t('logs.loading')} />
          ) : logsError ? (
            <ErrorState message={logsError} onRetry={loadLogs} />
          ) : logs.length === 0 ? (
            <EmptyState title={t('logs.noLogs')} description={t('logs.noLogsDescription')} />
          ) : (
            <div className="overflow-hidden rounded-lg border border-[#2b3335]">
              <table className="w-full text-sm">
                <thead>
                  <tr className="border-b border-[#2b3335] bg-[#1a1d21] text-left text-[#68736f]">
                    <th className="px-4 py-3 text-xs font-medium">{t('logs.time')}</th>
                    <th className="px-4 py-3 text-xs font-medium">{t('logs.source')}</th>
                    <th className="px-4 py-3 text-xs font-medium">{t('logs.severity')}</th>
                    <th className="px-4 py-3 text-xs font-medium">{t('logs.message')}</th>
                  </tr>
                </thead>
                <tbody>
                  {logs.map((log) => (
                    <tr key={log.logid} className="border-b border-[#252c2f] last:border-0">
                      <td className="px-4 py-3 text-[#8b949e] whitespace-nowrap">
                        {new Date(log.clock * 1000).toLocaleString()}
                      </td>
                      <td className="px-4 py-3 text-[#a8b4af]">{log.source}</td>
                      <td className="px-4 py-3">
                        <span
                          className={`inline-block rounded px-2 py-0.5 text-xs ${
                            log.severity === 'ERROR' || log.severity === 'CRIT'
                              ? 'bg-red-900/40 text-red-300'
                              : log.severity === 'WARN'
                                ? 'bg-[#ffbd69]/20 text-[#ffbd69]'
                                : log.severity === 'DEBUG'
                                  ? 'bg-[#2e3238] text-[#8b949e]'
                                  : 'bg-[#24bd6b]/20 text-[#7ee0a5]'
                          }`}
                        >
                          {log.severity}
                        </span>
                      </td>
                      <td className="px-4 py-3 font-mono text-xs text-[#edf0ee] break-all">{log.message}</td>
                    </tr>
                  ))}
                </tbody>
              </table>
            </div>
          )}

          {/* Pagination */}
          <div className="mt-3 flex items-center justify-between">
            <span className="text-xs text-[#a8b4af]">
              {logsTotal > 0 ? `${logsOffset + 1}–${Math.min(logsOffset + 20, logsTotal)} / ${logsTotal}` : '0 / 0'}
            </span>
            <div className="flex items-center gap-2">
              <button
                onClick={() => setLogsOffset((o) => Math.max(0, o - 20))}
                disabled={logsOffset <= 0}
                className="rounded border border-[#2e3238] px-3 py-1.5 text-sm text-[#a9b4af] disabled:opacity-40 hover:bg-[#24272c]"
              >
                {t('logs.prev')}
              </button>
              <button
                onClick={() => setLogsOffset((o) => o + 20)}
                disabled={logsOffset + 20 >= logsTotal}
                className="rounded border border-[#2e3238] px-3 py-1.5 text-sm text-[#a9b4af] disabled:opacity-40 hover:bg-[#24272c]"
              >
                {t('logs.next')}
              </button>
            </div>
          </div>
        </div>
      ) : (
        <>
          {/* Time range toolbar */}
      <div className="mb-4 flex items-center gap-2 rounded-lg border border-[#2b3335] bg-[#1b2024] px-3 py-2">
        <span className="text-sm text-[#7e8984]">{t('hostDetail.timeRange')}</span>
        {RANGES.map((r) => (
          <button
            key={r.label}
            onClick={() => setRange(r.seconds)}
            className={`rounded px-3 py-1 text-xs font-medium ${
              range === r.seconds
                ? 'bg-[#24bd6b] text-[#08110c]'
                : 'bg-[#252b2e] text-[#a9b4af] hover:bg-[#2e3238]'
            }`}
          >
            {r.label}
          </button>
        ))}
        <span className="ml-auto flex items-center gap-2 text-xs text-[#7e8984]">
          <span className="text-[#24bd6b]">● {t('hostDetail.live')}</span>
          <button
            onClick={() => setAutoRefresh((v) => !v)}
            className={`rounded px-2 py-1 ${autoRefresh ? 'bg-[#263d30] text-[#7ee0a5]' : 'text-[#a9b4af]'}`}
          >
            {t('hostDetail.autoRefresh')} {autoRefresh ? '30s' : t('hostDetail.off')}
          </button>
          <button onClick={loadHistory} aria-label={t('common.refresh')} className="text-lg text-[#a9b4af] hover:text-[#24bd6b]">
            ↻
          </button>
        </span>
      </div>

      {/* Metric selector */}
      <div className="mb-4 rounded-lg border border-[#2e3238] bg-[#1a1d21] p-4">
        <div className="mb-2 text-sm font-medium text-[#edf0ee]">{t('hostDetail.metricsSelector')}</div>
        <div className="flex flex-wrap gap-2">
          {numericItems.map((it) => (
            <label
              key={it.itemid}
              className="flex cursor-pointer items-center gap-2 rounded border border-[#2e3238] px-3 py-1.5 text-sm"
            >
              <input
                type="checkbox"
                checked={visible.has(it.itemid)}
                onChange={() => toggle(it.itemid)}
                className="accent-[#24bd6b]"
              />
              <span className={visible.has(it.itemid) ? 'text-[#edf0ee]' : 'text-[#8b949e]'}>
                {it.name}
              </span>
            </label>
          ))}
        </div>
      </div>

      {/* Graphs */}
      {numericItems.length === 0 ? (
        <EmptyState title={t('hostDetail.noMetrics')} description={t('hostDetail.noMetricsDescription')} />
      ) : (
        <div className="grid grid-cols-1 gap-4 xl:grid-cols-2">
          {numericItems
            .filter((it) => visible.has(it.itemid))
            .map((it) => {
              const values = history[it.itemid] ?? []
              const latest = values[values.length - 1]
              const points = values
                .filter((v) => !Number.isNaN(Number(v.value)))
                .map((v) => ({ clock: v.clock, value: Number(v.value) }))
              const isPercent = it.key.includes('pused') || it.key.includes('pfree') || it.key === 'system.cpu.util'

              return (
                <div key={it.itemid} className="rounded-lg border border-[#2e3238] bg-[#1a1d21] p-4">
                  <div className="mb-1 flex items-start justify-between">
                    <div>
                      <div className="text-sm font-medium text-[#edf0ee]">{it.name}</div>
                      <div className="font-mono text-xs text-[#68736f]">{it.key}</div>
                    </div>
                    <div className="text-right">
                      <div className="text-xl font-semibold text-[#24bd6b]">
                        {latest ? formatMetricValue(latest.value, it.key) : '—'}
                      </div>
                    </div>
                  </div>
                  <LineChart
                    points={points}
                    height={160}
                    unit={isPercent ? '%' : ''}
                    threshold={isPercent ? 80 : undefined}
                  />
                </div>
              )
            })}
        </div>
      )}
        </>
      )}
    </div>
  )
}
