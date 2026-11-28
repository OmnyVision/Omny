// Единые состояния загрузки, пустоты и ошибки (локализованы).
import { useTranslation } from 'react-i18next'

export function LoadingState({ label }: { label?: string }) {
  const { t } = useTranslation()
  return (
    <div
      role="status"
      className="flex items-center justify-center gap-2 rounded-lg border border-[#2e3238] bg-[#1a1d21] p-8 text-sm text-[#8b949e]"
    >
      <span className="inline-block h-4 w-4 animate-spin rounded-full border-2 border-[#2e3238] border-t-[#24bd6b]" />
      {label ?? t('common.loading')}
    </div>
  )
}

export function EmptyState({ title, description }: { title: string; description?: string }) {
  return (
    <div className="rounded-lg border border-[#2e3238] bg-[#1a1d21] p-8 text-center">
      <div className="text-sm font-medium text-[#edf0ee]">{title}</div>
      {description && <div className="mt-1 text-sm text-[#8b949e]">{description}</div>}
    </div>
  )
}

export function ErrorState({
  message,
  onRetry,
}: {
  message: string
  onRetry?: () => void
}) {
  const { t } = useTranslation()
  return (
    <div
      role="alert"
      className="rounded-lg border border-red-900/40 bg-red-900/10 p-8 text-center"
    >
      <div className="text-sm font-medium text-red-300">{t('common.error')}</div>
      <div className="mt-1 text-sm text-red-300/70">{message}</div>
      {onRetry && (
        <button
          onClick={onRetry}
          className="mt-3 rounded bg-[#24bd6b] px-4 py-1.5 text-sm font-medium text-[#14161a] hover:bg-[#1fa35c]"
        >
          {t('common.retry')}
        </button>
      )}
    </div>
  )
}
