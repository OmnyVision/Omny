import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { openWebSocket } from './ws'
import { setToken } from './client'

class Socket {
  static all: Socket[] = []
  onopen = () => {}
  onmessage: (message: { data: string }) => void = () => {}
  onclose: (event: { code: number }) => void = () => {}
  send = vi.fn()
  close = vi.fn()
  constructor() { Socket.all.push(this) }
  frame(body: unknown) { this.onmessage({ data: JSON.stringify(body) }) }
}

describe('WebSocket session', () => {
  let dispose: () => void
  let token: string | null
  beforeEach(() => {
    vi.useFakeTimers()
    token = 'first'
    Socket.all = []
    vi.stubGlobal('WebSocket', Socket)
    vi.stubGlobal('window', new EventTarget())
    vi.stubGlobal('location', { protocol: 'https:', host: 'omny' })
    vi.stubGlobal('localStorage', { getItem: () => token, setItem: (_: string, t: string) => { token = t } })
  })
  afterEach(() => { dispose(); vi.useRealTimers(); vi.unstubAllGlobals() })
  function begin() {
    const onMessage = vi.fn(), onStatus = vi.fn()
    dispose = openWebSocket({ channel: 'problems', onMessage, onStatus })
    const socket = Socket.all[0]
    socket.onopen()
    return { socket, onMessage, onStatus }
  }
  it('requires ready, subscribes once per session and resumes delivery after reconnect', () => {
    const { socket, onMessage, onStatus } = begin()
    expect(onStatus).toHaveBeenLastCalledWith('authenticating')
    expect(socket.send.mock.calls).toEqual([[JSON.stringify({ type: 'auth', token })]])
    socket.frame({ channel: 'problems', event: 'early' })
    socket.frame({ type: 'ready' })
    socket.frame({ type: 'ready' })
    expect(onStatus).toHaveBeenLastCalledWith('open')
    const subscribe = JSON.stringify({ type: 'subscribe', channel: 'problems' })
    expect(socket.send.mock.calls.slice(1)).toEqual([[subscribe]])
    socket.onclose({ code: 1006 })
    vi.advanceTimersByTime(1000)
    const next = Socket.all[1]
    next.onopen()
    next.frame({ type: 'ready' })
    expect(next.send).toHaveBeenLastCalledWith(subscribe)
    socket.frame({ channel: 'problems', event: 'stale' })
    next.frame({ channel: 'problems', event: 'current' })
    expect(onMessage.mock.calls).toEqual([[{ channel: 'problems', event: 'current' }]])
    dispose()
    next.onclose({ code: 1006 })
    expect(vi.getTimerCount()).toBe(0)
  })
  it.each(['frame', 'close'])('stops on unauthorized %s until token replacement', how => {
    const { socket, onStatus } = begin()
    if (how === 'frame') socket.frame({ error: 'unauthorized' })
    else socket.onclose({ code: 4401 })
    socket.onclose({ code: 4401 })
    vi.runAllTimers()
    expect(Socket.all).toHaveLength(1)
    expect(onStatus).toHaveBeenLastCalledWith('unauthorized')
    setToken('second')
    socket.frame({ type: 'ready' })
    const next = Socket.all[1]
    next.onopen()
    expect(next.send).toHaveBeenCalledWith(JSON.stringify({ type: 'auth', token: 'second' }))
    next.frame({ type: 'ready' })
    expect(onStatus).toHaveBeenLastCalledWith('open')
  })
  it('bounds unconfirmed reconnects and cancels pending timers on disposal', () => {
    const { onStatus } = begin()
    for (const [i, delay] of [1000,2000,4000,8000,16000].entries()) {
      vi.advanceTimersByTime(5000)
      expect(vi.getTimerCount()).toBe(1)
      vi.advanceTimersByTime(delay-1)
      expect(Socket.all).toHaveLength(i+1)
      vi.advanceTimersByTime(1)
      Socket.all[i+1].onopen()
    }
    vi.advanceTimersByTime(5000)
    expect(onStatus).toHaveBeenLastCalledWith('closed')
    expect(vi.getTimerCount()).toBe(0)
    setToken('second')
    Socket.all[6].onclose({code:1006})
    dispose()
    vi.runAllTimers()
    expect(Socket.all).toHaveLength(7)
  })
})
