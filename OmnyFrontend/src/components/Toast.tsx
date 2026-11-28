import { useEffect, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { dismissToast, subscribeToast, type Toast as ToastItem } from '../utils/toast'

const styles: Record<string, string> = {
  success: 'border-[#24bd6b]/40 bg-[#24bd6b]/10 text-[#7ee0a5]',
  error: 'border-red-900/40 bg-red-900/10 text-red-300',
  warning: 'border-[#ffbd69]/40 bg-[#ffbd69]/10 text-[#ffbd69]',
  info: 'border-[#2e3238] bg-[#1a1d21] text-[#edf0ee]',
}

export default function ToastContainer() {
  const { t } = useTranslation()
  const [toasts, setToasts] = useState<ToastItem[]>([])

  useEffect(() => subscribeToast(setToasts), [])

  if (toasts.length === 0) return null
  return (
    <div className="fixed bottom-4 right-4 z-50 flex w-80 flex-col gap-2">
      {toasts.map((toast) => (
        <div
          key={toast.id}
          role="status"
          className={`flex items-start justify-between rounded-lg border px-3 py-2 text-sm shadow-lg ${styles[toast.type]}`}
        >
          <span>{toast.message}</span>
          <button
            onClick={() => dismissToast(toast.id)}
            aria-label={t('common.dismiss')}
            className="ml-2 text-current opacity-60 hover:opacity-100"
          >
            ×
          </button>
        </div>
      ))}
    </div>
  )
}
