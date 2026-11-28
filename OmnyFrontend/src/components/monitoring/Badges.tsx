import { useTranslation } from 'react-i18next'
import type { AvailabilityState, FreshnessState } from '../../types'

const freshnessStyles: Record<FreshnessState, { dot: string; text: string }> = {
  fresh: { dot: 'bg-[#24bd6b]', text: 'text-[#7ee0a5]' },
  late: { dot: 'bg-[#ffbd69]', text: 'text-[#ffcf8d]' },
  stale: { dot: 'bg-[#ffbd69]', text: 'text-[#ffcf8d]' },
  never_received: { dot: 'bg-[#a8b4af]', text: 'text-[#c5cfca]' },
  disabled: { dot: 'bg-[#68736f]', text: 'text-[#8b949e]' },
  unknown: { dot: 'bg-[#a8b4af]', text: 'text-[#c5cfca]' },
}

export function FreshnessBadge({ state }: { state: FreshnessState }) {
  const { t } = useTranslation()
  const s = freshnessStyles[state] ?? freshnessStyles.unknown
  return (
    <span className="inline-flex items-center gap-1.5">
      <span className={`h-2 w-2 rounded-full ${s.dot}`} />
      <span className={s.text}>{t(`freshness.${state}`)}</span>
    </span>
  )
}

const availabilityStyles: Record<AvailabilityState, { dot: string; text: string }> = {
  available: { dot: 'bg-[#24bd6b]', text: 'text-[#7ee0a5]' },
  degraded: { dot: 'bg-[#ffbd69]', text: 'text-[#ffcf8d]' },
  unavailable: { dot: 'bg-[#ff6b6b]', text: 'text-[#ff8a8a]' },
  unknown: { dot: 'bg-[#a8b4af]', text: 'text-[#c5cfca]' },
  disabled: { dot: 'bg-[#68736f]', text: 'text-[#8b949e]' },
}

export function AvailabilityBadge({ state }: { state: AvailabilityState }) {
  const { t } = useTranslation()
  const s = availabilityStyles[state] ?? availabilityStyles.unknown
  return (
    <span className="inline-flex items-center gap-1.5">
      <span className={`h-2 w-2 rounded-full ${s.dot}`} />
      <span className={s.text}>{t(`availability.${state}`)}</span>
    </span>
  )
}
