import { useEffect, useRef, useState } from 'react'
import { openWebSocket, type SessionStatus, type WSMessage } from '../api/ws'

// useWebSocket подписывается на канал и вызывает onEvent на каждое сообщение.
// Использует ref для актуального callback, чтобы избежать stale closure.
export function useWebSocket(channel: string, onEvent: (event: unknown) => void) {
  const [status, setStatus] = useState<SessionStatus>('connecting')
  const onEventRef = useRef(onEvent)
  onEventRef.current = onEvent

  useEffect(() => {
    const close = openWebSocket({
      channel,
      onStatus: setStatus,
      onMessage: (msg: WSMessage) => {
        if (msg.channel === channel) {
          onEventRef.current(msg.event)
        }
      },
    })
    return close
  }, [channel])
  return status
}
