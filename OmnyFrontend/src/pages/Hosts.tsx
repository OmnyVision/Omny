import { useEffect, useMemo, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { Link, useSearchParams } from 'react-router-dom'
import { api, type HostListFilters } from '../api/client'
import { EmptyState, ErrorState, LoadingState } from '../components/States'
import { AvailabilityBadge, FreshnessBadge } from '../components/monitoring/Badges'
import type { AvailabilityState, FreshnessState, HostListItem } from '../types'
import { formatRelativeTime } from '../utils/formatters'

const PAGE_SIZE = 50

type SavedViewId = 'all' | 'stale' | 'unavailable' | 'missing' | 'critical'

export default function Hosts() {
  const { t } = useTranslation()
  const [searchParams] = useSearchParams()
  const [hosts, setHosts] = useState<HostListItem[]>([])
  const [total, setTotal] = useState(0)
  const [loading, setLoading] = useState(true)
  const [error, setError] = useState('')

  const [searchInput, setSearchInput] = useState('')
  const [search, setSearch] = useState('')
  const [freshness, setFreshness] = useState<FreshnessState | ''>(
    (searchParams.get('freshness') as FreshnessState) || '',
  )
  const [availability, setAvailability] = useState<AvailabilityState | ''>(
    (searchParams.get('availability') as AvailabilityState) || '',
  )
  const [problems, setProblems] = useState<'any' | 'critical' | ''>(
    searchParams.get('problems') === 'any' || searchParams.get('problems') === 'critical'
      ? (searchParams.get('problems') as 'any' | 'critical')
      : '',
  )
  const [missing, setMissing] = useState(
    searchParams.get('missing') === '1' || searchParams.get('missing') === 'true',
  )
  const [savedView, setSavedView] = useState<SavedViewId>('all')
  const [page, setPage] = useState(1)
  const [autoRefresh, setAutoRefresh] = useState(false)
  const [refreshTick, setRefreshTick] = useState(0)

  const savedViews: { id: SavedViewId; label: string; filters: HostListFilters }[] = [
    { id: 'all', label: t('hosts.view.allVms'), filters: {} },
    { id: 'stale', label: t('hosts.view.stale'), filters: { freshness: 'stale' } },
    { id: 'unavailable', label: t('hosts.view.unavailable'), filters: { availability: 'unavailable' } },
    { id: 'missing', label: t('hosts.view.missingRequired'), filters: { missing: true } },
    { id: 'critical', label: t('hosts.view.criticalProblems'), filters: { problems: 'critical' } },
  ]

  const freshnessOptions: { value: FreshnessState | ''; label: string }[] = [
    { value: '', label: t('hosts.filterFreshness') },
    { value: 'fresh', label: t('freshness.fresh') },
    { value: 'late', label: t('freshness.late') },
    { value: 'stale', label: t('freshness.stale') },
    { value: 'never_received', label: t('freshness.neverReceived') },
    { value: 'disabled', label: t('freshness.disabled') },
  ]

  const availabilityOptions: { value: AvailabilityState | ''; label: string }[] = [
    { value: '', label: t('hosts.filterAvailability') },
    { value: 'available', label: t('availability.available') },
    { value: 'degraded', label: t('availability.degraded') },
    { value: 'unavailable', label: t('availability.unavailable') },
    { value: 'unknown', label: t('availability.unknown') },
    { value: 'disabled', label: t('availability.disabled') },
  ]

  // Debounce поиска (серверная фильтрация по имени/описанию).
  useEffect(() => {
    const t = setTimeout(() => {
      setSearch(searchInput)
      setPage(1)
    }, 300)
    return () => clearTimeout(t)
  }, [searchInput])

  // Автообновление каждые 30 секунд.
  useEffect(() => {
    if (!autoRefresh) return
    const t = setInterval(() => setRefreshTick((n) => n + 1), 30000)
    return () => clearInterval(t)
  }, [autoRefresh])

  const load = () => {
    setLoading(true)
    setError('')
    const offset = (page - 1) * PAGE_SIZE
    api
      .listHostsPage(PAGE_SIZE, offset, { q: search, freshness, availability, problems, missing })
      .then((pageData) => {
        setHosts(pageData.hosts)
        setTotal(pageData.total)
      })
      .catch((e) => setError((e as Error).message))
      .finally(() => setLoading(false))
  }

  useEffect(() => {
    load()
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [page, search, freshness, availability, problems, missing, refreshTick])

  const applySavedView = (id: SavedViewId) => {
    setSavedView(id)
    const sv = savedViews.find((v) => v.id === id)!
    setFreshness(sv.filters.freshness ?? '')
    setAvailability(sv.filters.availability ?? '')
    setProblems(sv.filters.problems ?? '')
    setMissing(sv.filters.missing ?? false)
    setPage(1)
  }

  const activeFilters = useMemo(() => {
    const chips: { key: string; label: string; clear: () => void }[] = []
    if (search) chips.push({ key: 'q', label: `“${search}”`, clear: () => setSearchInput('') })
    if (freshness)
      chips.push({ key: 'freshness', label: `${t('hosts.filterFreshness')}: ${freshness}`, clear: () => setFreshness('') })
    if (availability)
      chips.push({
        key: 'availability',
        label: `${t('hosts.filterAvailability')}: ${availability}`,
        clear: () => setAvailability(''),
      })
    if (problems)
      chips.push({ key: 'problems', label: `${t('hosts.colProblems')}: ${problems}`, clear: () => setProblems('') })
    if (missing) chips.push({ key: 'missing', label: t('hosts.view.missingRequired'), clear: () => setMissing(false) })
    return chips
  }, [search, freshness, availability, problems, missing, t])

  const totalPages = Math.max(1, Math.ceil(total / PAGE_SIZE))
  const start = total === 0 ? 0 : (page - 1) * PAGE_SIZE + 1
  const end = Math.min(page * PAGE_SIZE, total)

  return (
    <div>
      {/* Header */}
      <div className="mb-4 flex items-start justify-between">
        <div>
          <h1 className="text-2xl font-bold text-[#edf0ee]">{t('hosts.title')}</h1>
          <div className="text-sm text-[#77827e]">
            {t('hosts.subtitle', { start, end, total: total.toLocaleString() })}
          </div>
        </div>
        <select
          value={savedView}
          onChange={(e) => applySavedView(e.target.value as SavedViewId)}
          className="rounded-lg border border-[#30383a] bg-[#252b2e] px-3 py-2 text-sm text-[#b9c5bf] focus:outline-none"
        >
          {savedViews.map((v) => (
            <option key={v.id} value={v.id}>
              {t('hosts.savedView')} {v.label}
            </option>
          ))}
        </select>
      </div>

      {loading ? (
        <LoadingState label={t('hosts.loading')} />
      ) : error ? (
        <ErrorState message={error} onRetry={load} />
      ) : (
        <>
          {/* Filter bar */}
          <div className="mb-4 rounded-xl border border-[#2a3235] bg-[#1b2024] p-4">
            <div className="flex flex-wrap items-center gap-2">
              <input
                value={searchInput}
                onChange={(e) => setSearchInput(e.target.value)}
                placeholder={t('hosts.searchPlaceholder')}
                className="w-64 rounded-lg border border-[#30383a] bg-[#14161a] px-3 py-2 text-sm text-[#edf0ee] placeholder-[#68736f] focus:border-[#24bd6b] focus:outline-none"
              />
              <select
                value={freshness}
                onChange={(e) => {
                  setFreshness(e.target.value as FreshnessState | '')
                  setSavedView('all')
                  setPage(1)
                }}
                className={`rounded-lg border px-3 py-2 text-sm focus:outline-none ${
                  freshness
                    ? 'border-[#263d30] bg-[#263d30] text-[#7ee0a5]'
                    : 'border-[#30383a] bg-[#252b2e] text-[#b9c5bf]'
                }`}
              >
                {freshnessOptions.map((o) => (
                  <option key={o.value} value={o.value}>
                    {o.label}
                  </option>
                ))}
              </select>
              <select
                value={availability}
                onChange={(e) => {
                  setAvailability(e.target.value as AvailabilityState | '')
                  setSavedView('all')
                  setPage(1)
                }}
                className={`rounded-lg border px-3 py-2 text-sm focus:outline-none ${
                  availability
                    ? 'border-[#263d30] bg-[#263d30] text-[#7ee0a5]'
                    : 'border-[#30383a] bg-[#252b2e] text-[#b9c5bf]'
                }`}
              >
                {availabilityOptions.map((o) => (
                  <option key={o.value} value={o.value}>
                    {o.label}
                  </option>
                ))}
              </select>
              <span className="text-sm text-[#7d8984]">{t('hosts.filters', { n: activeFilters.length })}</span>
              <div className="ml-auto flex items-center gap-2">
                <button
                  onClick={() => setAutoRefresh((v) => !v)}
                  className={`rounded-lg border px-3 py-2 text-xs focus:outline-none ${
                    autoRefresh
                      ? 'border-[#263d30] bg-[#263d30] text-[#7ee0a5]'
                      : 'border-[#30383a] bg-[#252b2e] text-[#7d8984]'
                  }`}
                >
                  {t('hosts.autoRefresh')}
                </button>
              </div>
            </div>
            {activeFilters.length > 0 && (
              <div className="mt-3 flex flex-wrap items-center gap-2">
                {activeFilters.map((c) => (
                  <button
                    key={c.key}
                    onClick={c.clear}
                    className="inline-flex items-center gap-1 rounded-full bg-[#252b2e] px-2.5 py-1 text-xs text-[#b9c5bf] hover:bg-[#2e3238]"
                  >
                    {c.label} <span className="text-[#68736f]">×</span>
                  </button>
                ))}
              </div>
            )}
          </div>

          {/* Table */}
          {hosts.length === 0 ? (
            <EmptyState
              title={t('hosts.noVmsFound')}
              description={t('hosts.noVmsDescription')}
            />
          ) : (
            <div className="overflow-hidden rounded-xl border border-[#2a3235] bg-[#1b2024]">
              <table className="w-full text-sm">
                <thead>
                  <tr className="border-b border-[#2a3235] text-left text-[11px] text-[#68736f]">
                    <th className="px-4 py-3 font-medium">{t('hosts.colVmGroup')}</th>
                    <th className="px-4 py-3 font-medium">{t('hosts.colTemplates')}</th>
                    <th className="px-4 py-3 font-medium">{t('hosts.colAvailability')}</th>
                    <th className="px-4 py-3 font-medium">{t('hosts.colFreshness')}</th>
                    <th className="px-4 py-3 font-medium">{t('hosts.colLastReceived')}</th>
                    <th className="px-4 py-3 font-medium">{t('hosts.colMetrics')}</th>
                    <th className="px-4 py-3 font-medium">{t('hosts.colProblems')}</th>
                  </tr>
                </thead>
                <tbody>
                  {hosts.map((h) => (
                    <tr
                      key={h.hostid}
                      className="border-b border-[#252c2f] last:border-0 hover:bg-[#1a1d21]"
                    >
                      <td className="px-4 py-3">
                        <Link
                          to={`/vms/${h.hostid}`}
                          className="text-[#edf0ee] hover:text-[#24bd6b]"
                        >
                          {h.visible_name || h.name}
                        </Link>
                        <div className="text-[11px] text-[#68736f]">
                          {h.groups.length > 0 ? h.groups.join(' / ') : h.description || t('hosts.unassigned')}
                        </div>
                      </td>
                      <td className="px-4 py-3 text-[#a8b4af]">
                        {h.templates.length > 0 ? h.templates.join(' + ') : '—'}
                      </td>
                      <td className="px-4 py-3">
                        <AvailabilityBadge state={h.availability} />
                      </td>
                      <td className="px-4 py-3">
                        <FreshnessBadge state={h.freshness} />
                      </td>
                      <td className="px-4 py-3">
                        {h.last_received_at > 0 ? (
                          <span
                            className={
                              h.freshness === 'stale'
                                ? 'text-[#ff8b8b]'
                                : h.freshness === 'late'
                                  ? 'text-[#ffcf8d]'
                                  : 'text-[#edf0ee]'
                            }
                          >
                            {formatRelativeTime(h.last_received_at)}
                          </span>
                        ) : (
                          <span className="text-[#a8b4af]">{t('relative.never')}</span>
                        )}
                      </td>
                      <td className="px-4 py-3">
                        <span
                          className={
                            h.missing_metrics > 0
                              ? 'text-[#ffbd69]'
                              : h.stale_metrics > 0
                                ? 'text-[#ffbd69]'
                                : 'text-[#a8b4af]'
                          }
                        >
                          {h.received_metrics} / {h.expected_metrics}
                        </span>
                      </td>
                      <td className="px-4 py-3">
                        <span
                          className={
                            h.critical_problems > 0
                              ? 'text-[#ff6b6b]'
                              : h.problem_count > 0
                                ? 'text-[#ffbd69]'
                                : 'text-[#24bd6b]'
                          }
                        >
                          {h.problem_count}
                        </span>
                      </td>
                    </tr>
                  ))}
                </tbody>
              </table>
            </div>
          )}

          {/* Pagination */}
          <div className="mt-4 flex items-center justify-between">
            <span className="text-xs text-[#a8b4af]">{t('hosts.windowedList')}</span>
            <div className="flex items-center gap-2">
              <button
                onClick={() => setPage((p) => Math.max(1, p - 1))}
                disabled={page <= 1}
                className="rounded border border-[#2e3238] px-3 py-1.5 text-sm text-[#a9b4af] disabled:opacity-40 hover:bg-[#24272c]"
              >
                {t('hosts.prev')}
              </button>
              <span className="text-sm text-[#73807b]">
                {page} / {totalPages}
              </span>
              <button
                onClick={() => setPage((p) => Math.min(totalPages, p + 1))}
                disabled={page >= totalPages}
                className="rounded border border-[#2e3238] px-3 py-1.5 text-sm text-[#a9b4af] disabled:opacity-40 hover:bg-[#24272c]"
              >
                {t('hosts.next')}
              </button>
            </div>
          </div>
        </>
      )}
    </div>
  )
}
