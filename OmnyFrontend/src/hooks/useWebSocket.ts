import { useEffect, useRef, useState } from 'react'
import { openWebSocket, type SessionStatus } from '../api/ws'

export function useWebSocket(
  channel: string,
  onEvent: (event: unknown) => void,
  onStatus: (status: SessionStatus) => void,
) {
  const [attempt, setAttempt] = useState(0)
  const callbacks = useRef({ onEvent, onStatus })
  useEffect(() => {
    callbacks.current = { onEvent, onStatus }
  }, [onEvent, onStatus])

  // Deliver every transition, including two opens in one React batch.
  useEffect(() => openWebSocket({
    channel,
    onStatus: status => callbacks.current.onStatus(status),
    onMessage: msg => {
      if (msg.channel === channel) callbacks.current.onEvent(msg.event)
    },
  }), [channel, attempt])

  return () => setAttempt(value => value + 1)
}
