import { getToken } from './client'

export type WSMessage = { channel: string; event: unknown }
export type SessionStatus = 'connecting' | 'authenticating' | 'open' | 'retrying' | 'unauthorized' | 'closed'

type Options = {
  channel?: string
  onMessage: (msg: WSMessage) => void
  onStatus?: (status: SessionStatus) => void
  maxRetries?: number
}

export function openWebSocket({ channel, onMessage, onStatus, maxRetries = 5 }: Options): () => void {
  const url = `${location.protocol === 'https:' ? 'wss' : 'ws'}://${location.host}/ws`
  let token = getToken()
  let current: WebSocket | null = null
  let timer: ReturnType<typeof setTimeout> | undefined
  let retries = 0
  let stopped = false

  function disconnect() {
    clearTimeout(timer)
    const socket = current
    current = null
    socket?.close()
  }

  function retry() {
    disconnect()
    if (retries >= maxRetries) {
      onStatus?.('closed')
      return
    }
    const delay = 1000 * 2 ** retries++
    onStatus?.('retrying')
    timer = setTimeout(connect, delay)
  }

  function reject() {
    disconnect()
    onStatus?.('unauthorized')
  }

  function connect() {
    if (stopped) return
    const socket = new WebSocket(url)
    current = socket
    let ready = false
    onStatus?.('connecting')
    socket.onopen = () => {
      if (current !== socket) return
      onStatus?.('authenticating')
      socket.send(JSON.stringify({ type: 'auth', token: token ?? '' }))
      timer = setTimeout(() => { if (current === socket) retry() }, 5000)
    }
    socket.onmessage = ({ data }) => {
      if (current !== socket) return
      let msg
      try { msg = JSON.parse(data) } catch { return }
      if (!msg || typeof msg !== 'object') return
      if (msg.type === 'unauthorized' || msg.error === 'unauthorized') {
        reject()
      } else if (msg.type === 'ready' && !ready) {
        clearTimeout(timer)
        ready = true
        retries = 0
        if (channel) socket.send(JSON.stringify({ type: 'subscribe', channel }))
        onStatus?.('open')
      } else if (ready && typeof msg.channel === 'string' && 'event' in msg) {
        onMessage(msg as WSMessage)
      }
    }
    socket.onclose = ({ code }) => {
      if (current !== socket) return
      if (code === 4401) reject()
      else retry()
    }
  }

  function tokenChanged() {
    const next = getToken()
    if (stopped || next === token) return
    disconnect()
    token = next
    retries = 0
    connect()
  }

  window.addEventListener('omny-token-changed', tokenChanged)
  window.addEventListener('storage', tokenChanged)
  connect()
  return () => {
    stopped = true
    window.removeEventListener('storage', tokenChanged)
    window.removeEventListener('omny-token-changed', tokenChanged)
    disconnect()
  }
}
