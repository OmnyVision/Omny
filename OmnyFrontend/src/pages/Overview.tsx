import { useEffect, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { Link } from 'react-router-dom'
import { api } from '../api/client'
import { ErrorState, LoadingState } from '../components/States'
import RealtimeStatus from '../components/monitoring/RealtimeStatus'
import type { FleetSummary, HostListItem } from '../types'
import { formatRelativeTime } from '../utils/formatters'

function pct(part: number, whole: number): string {
  if (whole <= 0) return '0.0%'
  return `${((part / whole) * 100).toFixed(1)}%`
}

function Donut({
  segments,
  center,
}: {
  segments: { value: number; color: string }[]
  center: string
}) {
  const size = 148
  const thickness = 28
  const r = (size - thickness) / 2
  const c = 2 * Math.PI * r
  const total = segments.reduce((a, s) => a + s.value, 0) || 1
  let offset = 0
  return (
    <div className="relative inline-block" style={{ width: size, height: size }}>
      <svg width={size} height={size} viewBox={`0 0 ${size} ${size}`}>
        <circle cx={size / 2} cy={size / 2} r={r} fill="none" stroke="#2b3335" strokeWidth={thickness} />
        {segments.map((s, i) => {
          const dash = (s.value / total) * c
          const el = (
            <circle
              key={i}
              cx={size / 2}
              cy={size / 2}
              r={r}
              fill="none"
              stroke={s.color}
              strokeWidth={thickness}
              strokeDasharray={`${dash} ${c - dash}`}
              strokeDashoffset={-offset}
              transform={`rotate(-90 ${size / 2} ${size / 2})`}
            />
          )
          offset += dash
          return el
        })}
      </svg>
      <div className="absolute inset-0 flex items-center justify-center text-2xl font-bold text-[#edf0ee]">
        {center}
      </div>
    </div>
  )
}

export default function Overview() {
  const { t } = useTranslation()
  const [summary, setSummary] = useState<FleetSummary | null>(null)
  const [staleHosts, setStaleHosts] = useState<HostListItem[]>([])
  const [problemHosts, setProblemHosts] = useState<HostListItem[]>([])
  const [loading, setLoading] = useState(true)
  const [error, setError] = useState('')

  const load = () => {
    setError('')
    Promise.all([
      api.monitoringSummary(),
      api.listHostsPage(10, 0, { freshness: 'stale' }),
      api.listHostsPage(10, 0, { problems: 'any' }),
    ])
      .then(([s, stale, problems]) => {
        setSummary(s)
        setStaleHosts(stale.hosts)
        setProblemHosts(problems.hosts)
      })
      .catch((e) => setError((e as Error).message))
      .finally(() => setLoading(false))
  }

  useEffect(() => {
    load()
  }, [])

  if (loading) return <LoadingState label={t('overview.loading')} />
  if (error) return <ErrorState message={error} onRetry={load} />

  const s = summary!
  const monitored = s.total_hosts - s.disabled_hosts

  const cards = [
    { label: t('overview.totalVms'), value: s.total_hosts.toLocaleString(), color: 'text-[#edf0ee]', to: '/vms' },
    { label: t('overview.fresh'), value: pct(s.fresh_hosts, monitored), color: 'text-[#24bd6b]', to: '/vms?freshness=fresh' },
    { label: t('overview.stale'), value: s.stale_hosts.toLocaleString(), color: 'text-[#ffbd69]', to: '/vms?freshness=stale' },
    { label: t('overview.unavailable'), value: s.unavailable_hosts.toLocaleString(), color: 'text-[#ff6b6b]', to: '/vms?availability=unavailable' },
    { label: t('overview.openProblems'), value: s.open_problems.toLocaleString(), color: 'text-[#ffbd69]', to: '/vms?problems=any' },
    { label: t('overview.lastIngest'), value: formatRelativeTime(s.last_ingest_at), color: 'text-[#edf0ee]', to: '/vms' },
  ]

  const freshnessSegments = [
    { label: t('freshness.fresh'), sub: t('overview.freshSub'), value: s.fresh_hosts, color: '#24bd6b' },
    { label: t('freshness.late'), sub: t('overview.lateSub'), value: s.late_hosts, color: '#ffbd69' },
    { label: t('freshness.stale'), sub: t('overview.staleSub'), value: s.stale_hosts, color: '#ff6b6b' },
    { label: t('freshness.neverReceived'), sub: t('overview.neverSub'), value: s.never_received_hosts, color: '#7a8580' },
  ]
  const freshnessTotal = freshnessSegments.reduce((a, x) => a + x.value, 0) || 1

  const availabilitySegments = [
    { label: t('availability.available'), value: s.available_hosts, color: '#24bd6b' },
    { label: t('availability.degraded'), value: s.degraded_hosts, color: '#ffbd69' },
    { label: t('availability.unavailable'), value: s.unavailable_hosts, color: '#ff6b6b' },
    { label: t('availability.unknown'), value: s.never_received_hosts, color: '#6d7874' },
  ]
  const availabilityTotal = availabilitySegments.reduce((a, x) => a + x.value, 0) || 1
  const availablePct = Math.round((s.available_hosts / availabilityTotal) * 100)

  return (
    <div>
      {/* Header */}
      <div className="mb-4 flex items-center justify-between">
        <div>
          <h1 className="text-2xl font-bold text-[#edf0ee]">{t('overview.title')}</h1>
          <div className="text-sm text-[#77827e]">
            {t('overview.subtitle', { n: s.total_hosts.toLocaleString() })}
          </div>
        </div>
        <div className="flex items-center gap-3">
          <RealtimeStatus />
          <span className="text-xs text-[#74807b]">{t('overview.updated', { time: formatRelativeTime(s.generated_at) })}</span>
        </div>
      </div>

      {/* Summary cards */}
      <div className="mb-4 grid grid-cols-2 gap-3 md:grid-cols-3 xl:grid-cols-6">
        {cards.map((c) => (
          <Link
            key={c.label}
            to={c.to}
            className="rounded-xl border border-[#2a3235] bg-[#1b2024] p-4 transition hover:border-[#24bd6b]/40"
          >
            <div className="text-[11px] text-[#68736f]">{c.label}</div>
            <div className={`mt-1 text-2xl font-bold ${c.color}`}>{c.value}</div>
          </Link>
        ))}
      </div>

      {/* Freshness + Availability */}
      <div className="mb-4 grid grid-cols-1 gap-3 xl:grid-cols-2">
        <div className="rounded-xl border border-[#2a3235] bg-[#1b2024] p-5">
          <div className="text-base font-bold text-[#edf0ee]">{t('overview.dataFreshness')}</div>
          <div className="text-[11px] text-[#68736f]">{t('overview.dataFreshnessSub')}</div>
          <div className="mt-4 flex h-7 w-full overflow-hidden rounded-md">
            {freshnessSegments.map((seg) => (
              <div
                key={seg.label}
                style={{ width: `${(seg.value / freshnessTotal) * 100}%`, background: seg.color }}
              />
            ))}
          </div>
          <div className="mt-4 space-y-2 text-sm">
            {freshnessSegments.map((seg) => (
              <div key={seg.label} className="flex items-baseline gap-2">
                <span className="w-24 font-semibold" style={{ color: seg.color }}>
                  {seg.value.toLocaleString()}
                </span>
                <span className="text-[#9ca8a3]">
                  {seg.label} · {seg.sub}
                </span>
              </div>
            ))}
          </div>
        </div>

        <div className="rounded-xl border border-[#2a3235] bg-[#1b2024] p-5">
          <div className="text-base font-bold text-[#edf0ee]">{t('overview.availability')}</div>
          <div className="text-[11px] text-[#68736f]">{t('overview.availabilitySub')}</div>
          <div className="mt-4 flex items-center gap-6">
            <Donut
              segments={availabilitySegments.map((x) => ({ value: x.value, color: x.color }))}
              center={`${availablePct}%`}
            />
            <div className="space-y-2 text-sm">
              {availabilitySegments.map((seg) => (
                <div key={seg.label} className="flex items-center gap-2">
                  <span className="h-2.5 w-2.5 rounded-full" style={{ background: seg.color }} />
                  <span className="text-[#a8b4af]">
                    {seg.label} {seg.value.toLocaleString()}
                  </span>
                </div>
              ))}
            </div>
          </div>
        </div>
      </div>

      {/* Top lists */}
      <div className="grid grid-cols-1 gap-3 xl:grid-cols-2">
        <div className="rounded-xl border border-[#2a3235] bg-[#1b2024] p-5">
          <div className="text-base font-bold text-[#edf0ee]">{t('overview.topStaleVms')}</div>
          <div className="text-[11px] text-[#68736f]">{t('overview.topStaleVmsSub')}</div>
          <div className="mt-3 divide-y divide-[#252c2f]">
            {staleHosts.length === 0 ? (
              <div className="py-3 text-sm text-[#68736f]">{t('overview.noStaleVms')}</div>
            ) : (
              staleHosts.map((h) => (
                <Link
                  key={h.hostid}
                  to={`/vms/${h.hostid}`}
                  className="flex items-center justify-between py-2.5 hover:text-[#24bd6b]"
                >
                  <span className="text-sm text-[#edf0ee]">{h.visible_name || h.name}</span>
                  <span className="text-xs text-[#ff8b8b]">
                    {h.last_received_at > 0 ? formatRelativeTime(h.last_received_at) : t('relative.never')}
                  </span>
                </Link>
              ))
            )}
          </div>
        </div>

        <div className="rounded-xl border border-[#2a3235] bg-[#1b2024] p-5">
          <div className="text-base font-bold text-[#edf0ee]">{t('overview.topProblematicVms')}</div>
          <div className="text-[11px] text-[#68736f]">{t('overview.topProblematicVmsSub')}</div>
          <div className="mt-3 divide-y divide-[#252c2f]">
            {problemHosts.length === 0 ? (
              <div className="py-3 text-sm text-[#68736f]">{t('overview.noVmsWithProblems')}</div>
            ) : (
              problemHosts.map((h) => (
                <Link
                  key={h.hostid}
                  to={`/vms/${h.hostid}`}
                  className="flex items-center justify-between py-2.5 hover:text-[#24bd6b]"
                >
                  <span className="text-sm text-[#edf0ee]">{h.visible_name || h.name}</span>
                  <span
                    className={`text-xs ${
                      h.critical_problems > 0 ? 'text-[#ff6b6b]' : 'text-[#ffbd69]'
                    }`}
                  >
                    {t('overview.problems', { n: h.problem_count })}
                  </span>
                </Link>
              ))
            )}
          </div>
        </div>
      </div>
    </div>
  )
}
