import { useEffect, useState } from 'react'
import { Link } from 'react-router-dom'
import { useTranslation } from 'react-i18next'
import { openWebSocket, type SessionStatus } from '../../api/ws'

// RealtimeStatus — индикатор состояния WebSocket-соединения.
export default function RealtimeStatus() {
  const { t } = useTranslation()
  const [status, setStatus] = useState<SessionStatus>('connecting')

  useEffect(() => {
    const close = openWebSocket({
      onMessage: () => {},
      onStatus: setStatus,
    })
    return close
  }, [])

  const color = status === 'open' ? 'bg-[#24bd6b]' : status === 'unauthorized' ? 'bg-red-400' : 'bg-[#ffbd69]'

  return (
    <span className="inline-flex items-center gap-1.5 text-xs">
      <span className={`h-2 w-2 rounded-full ${color}`} />
       {status === 'unauthorized'
        ? <Link to="/login" className="underline">{t('realtime.unauthorized')}</Link>
        : <span>{t(`realtime.${status}`)}</span>}
    </span>
  )
}
