import { getToken } from './client'

// WebSocket realtime client. Сервер отдаёт /ws с каналами
// "problems", "events", "item:<id>", "host:<id>".
export type WSMessage = {
  channel: string
  event: unknown
}

type Options = {
  channel?: string
  onMessage: (msg: WSMessage) => void
  onStatus?: (status: 'connecting' | 'open' | 'closed') => void
  maxRetries?: number
}

// openWebSocket открывает соединение с автоматическим переподключением
// (exponential backoff). Возвращает функцию закрытия.
export function openWebSocket(opts: Options): () => void {
  const { onMessage, onStatus, maxRetries = 5 } = opts
  const proto = location.protocol === 'https:' ? 'wss' : 'ws'
  const url = `${proto}://${location.host}/ws`

  let ws: WebSocket | null = null
  let closed = false
  let retries = 0
  let timer: ReturnType<typeof setTimeout> | null = null

  const connect = () => {
    if (closed) return
    onStatus?.('connecting')
    ws = new WebSocket(url)

    ws.onopen = () => {
      retries = 0
      // Auth-handshake: отправляем JWT первым сообщением.
      const token = getToken()
      if (token) {
        ws?.send(JSON.stringify({ type: 'auth', token }))
      }
      if (opts.channel) {
        ws?.send(JSON.stringify({ type: 'subscribe', channel: opts.channel }))
      }
      onStatus?.('open')
    }

    ws.onmessage = (e) => {
      try {
        onMessage(JSON.parse(e.data) as WSMessage)
      } catch {
        /* игнорируем некорректные сообщения */
      }
    }

    ws.onclose = () => {
      onStatus?.('closed')
      if (closed) return
      if (retries >= maxRetries) return
      const delay = Math.min(1000 * 2 ** retries, 30000)
      retries++
      timer = setTimeout(connect, delay)
    }

    ws.onerror = () => {
      // onclose будет вызван следом и запустит переподключение.
    }
  }

  connect()

  return () => {
    closed = true
    if (timer) clearTimeout(timer)
    ws?.close()
  }
}
