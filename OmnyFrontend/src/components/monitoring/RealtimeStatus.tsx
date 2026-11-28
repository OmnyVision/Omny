import { useEffect, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { openWebSocket } from '../../api/ws'

type Status = 'live' | 'reconnecting' | 'polling'

// RealtimeStatus — индикатор состояния WebSocket-соединения.
export default function RealtimeStatus() {
  const { t } = useTranslation()
  const [status, setStatus] = useState<Status>('polling')

  useEffect(() => {
    const close = openWebSocket({
      onMessage: () => {},
      onStatus: (s) => {
        if (s === 'open') setStatus('live')
        else if (s === 'connecting') setStatus('reconnecting')
        else if (s === 'closed') setStatus('polling')
      },
    })
    return close
  }, [])

  const cfg = {
    live: { dot: 'bg-[#24bd6b]', text: 'text-[#7ee0a5]', label: t('realtime.live') },
    reconnecting: { dot: 'bg-[#ffbd69]', text: 'text-[#ffcf8d]', label: t('realtime.reconnecting') },
    polling: { dot: 'bg-[#a8b4af]', text: 'text-[#c5cfca]', label: t('realtime.polling') },
  }[status]

  return (
    <span className="inline-flex items-center gap-1.5 text-xs">
      <span className={`h-2 w-2 rounded-full ${cfg.dot}`} />
      <span className={cfg.text}>{cfg.label}</span>
    </span>
  )
}
