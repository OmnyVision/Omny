import { useEffect, useRef } from 'react'
import { openWebSocket, type WSMessage } from '../api/ws'

// useWebSocket подписывается на канал и вызывает onEvent на каждое сообщение.
// Использует ref для актуального callback, чтобы избежать stale closure.
export function useWebSocket(channel: string, onEvent: (event: unknown) => void) {
  const onEventRef = useRef(onEvent)
  onEventRef.current = onEvent

  useEffect(() => {
    const close = openWebSocket({
      channel,
      onMessage: (msg: WSMessage) => {
        if (msg.channel === channel) {
          onEventRef.current(msg.event)
        }
      },
    })
    return close
  }, [channel])
}
