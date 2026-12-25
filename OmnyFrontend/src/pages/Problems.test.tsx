// @vitest-environment jsdom
import { act, StrictMode } from 'react'
import { createRoot } from 'react-dom/client'
import { MemoryRouter } from 'react-router-dom'
import { afterEach, beforeEach, expect, it, vi } from 'vitest'
import { getToken, setOnUnauthorized, setToken } from '../api/client'
import i18n from '../i18n'
import { toast } from '../utils/toast'
import Problems from './Problems'

const a = { eventid: 101, name: 'IS50-new', clock: 1700000000, severity: 4, acknowledged: 0 }
const b = { ...a, eventid: 102, name: 'Warning', severity: 2, clock: a.clock + 1 }
const c = { ...a, eventid: 103, name: 'Disaster', severity: 5, clock: a.clock + 2 }
const confirmed = { ...a, acknowledged: 1 }
const response = (result: unknown) => Response.json({ result })
const failure = (status: number) => Response.json({ error: {} }, { status })

function pending<T>() {
  let resolve!: (value: T) => void
  const promise = new Promise<T>(done => { resolve = done })
  return { promise, resolve }
}

class Socket {
  onopen = () => {}
  onmessage: (event: { data: string }) => void = () => {}
  onclose: (event: { code: number }) => void = () => {}
  close = vi.fn()
  constructor() { sockets.push(this) }
  send(data: string) { order.push(JSON.parse(data).type) }
  frame(body: unknown) { this.onmessage({ data: JSON.stringify(body) }) }
  ready() { this.onopen(); this.frame({ type: 'ready' }) }
  tick(channel = 'problems') { this.frame({ channel, event: { objectid: 7 } }) }
  drop(code = 1006) { this.onclose({ code }) }
}

let sockets: Socket[]
let order: string[]
let host: HTMLDivElement
let root: ReturnType<typeof createRoot>
let snapshot: (typeof a)[] | null
const read = vi.fn<() => Promise<Response>>()
const write = vi.fn<(id: number) => Promise<Response>>()
let reads: AbortSignal[]
let writes: AbortSignal[]
const socket = () => sockets[sockets.length - 1]
const advance = (ms: number) => act(async () => { await vi.advanceTimersByTimeAsync(ms) })
const run = (action: () => void) => act(async () => { action() })
const button = (label: string) => Array.from(host.querySelectorAll('button')).find(el => el.textContent === label)!
const ack = (index = 0) => host.querySelectorAll<HTMLButtonElement>('tbody button')[index]
const text = () => host.textContent
const names = () => Array.from(host.querySelectorAll<HTMLTableRowElement>('tbody tr'), row => row.cells[1].textContent)
const counts = () => Array.from(host.querySelectorAll('.grid > div'), el => Number(el.lastElementChild?.textContent))
const stale = () => expect(text()).toContain('устаревшими')

async function mount(strict = false) {
  const page = <MemoryRouter future={{ v7_startTransition: true, v7_relativeSplatPath: true }}><Problems /></MemoryRouter>
  await run(() => root.render(strict ? <StrictMode>{page}</StrictMode> : page))
}

async function start() {
  await mount()
  await run(() => socket().ready())
}

async function reconnect() {
  await run(() => socket().drop())
  await advance(1000)
  await run(() => socket().ready())
}

async function tick() {
  await run(() => socket().tick())
  await advance(250)
}

beforeEach(async () => {
  vi.useFakeTimers()
  vi.stubGlobal('IS_REACT_ACT_ENVIRONMENT', true)
  vi.stubGlobal('WebSocket', Socket)
  sockets = []
  order = []
  snapshot = [a]
  reads = []
  writes = []
  read.mockReset().mockImplementation(async () => response(snapshot))
  write.mockReset().mockImplementation(async eventid => response({ eventid }))
  vi.stubGlobal('fetch', (url: string, init: RequestInit) => {
    const post = url.match(/^\/api\/v1\/problems\/(\d+)\/ack$/)
    if (post && init.method === 'POST') {
      writes.push(init.signal!)
      return write(Number(post[1]))
    }
    expect(url).toBe('/api/v1/problems')
    order.push('GET')
    reads.push(init.signal!)
    return read()
  })
  for (const kind of ['success', 'error', 'warning'] as const) vi.spyOn(toast, kind).mockImplementation(() => {})
  await i18n.changeLanguage('ru')
  setToken('first')
  host = document.createElement('div')
  document.body.append(host)
  root = createRoot(host)
})

afterEach(async () => {
  await run(() => root.unmount())
  host.remove()
  setOnUnauthorized(null)
  // Flush jsdom's zero-delay storage events before counting outstanding work.
  await advance(0)
  const timers = vi.getTimerCount()
  vi.restoreAllMocks()
  vi.useRealTimers()
  vi.unstubAllGlobals()
  expect(timers).toBe(0)
})

it('reads after each subscription without waiting for a problem event', async () => {
  snapshot = null
  await start()
  expect(text()).toContain('Всё чисто.')
  snapshot = [a]
  await reconnect()
  expect(order).toEqual(['GET', 'auth', 'subscribe', 'GET', 'auth', 'subscribe', 'GET'])
  expect(names()).toEqual([a.name])
  expect(counts()).toEqual([1, 1, 1])
})

it('updates full counts independently of the exact severity filter, including ACK-only changes', async () => {
  snapshot = [a, b]
  await start()
  await run(() => button('Высокая').click())
  expect(counts()).toEqual([2, 1, 2])
  snapshot = [confirmed, b]
  await reconnect()
  expect(counts()).toEqual([2, 1, 1])
  snapshot = [confirmed, c]
  await reconnect()
  expect(button('Высокая').getAttribute('aria-pressed')).toBe('true')
  expect(names()).toEqual([a.name])
  expect(text()).toContain('Подтверждена')
  expect(counts()).toEqual([2, 2, 1])
  await run(() => button('Все').click())
  expect(names()).toEqual([a.name, c.name])
})

it.each([{ empty: null }, { empty: [] }])('distinguishes an empty snapshot $empty from an empty filter', async ({ empty }) => {
  await start()
  await run(() => button('Высокая').click())
  read.mockResolvedValueOnce(response(empty))
  await reconnect()
  expect(counts()).toEqual([0, 0, 0])
  expect(text()).toContain('Всё чисто.')
  snapshot = [b]
  await tick()
  expect(counts()).toEqual([1, 0, 1])
  expect(text()).toContain('Нет проблем выбранной важности')
  expect(text()).not.toContain('Всё чисто.')
})

it('covers changes before first ready and ignores early, duplicate, foreign and old frames', async () => {
  await mount()
  expect(names()).toEqual([a.name])
  const old = socket()
  await tick()
  expect(reads).toHaveLength(1)
  snapshot = [b]
  await run(() => old.ready())
  expect(names()).toEqual([b.name])
  await reconnect()
  await run(() => {
    old.tick()
    socket().tick('other')
    socket().frame({ type: 'ready' })
  })
  await advance(500)
  expect(order.filter(x => x === 'subscribe')).toHaveLength(2)
  expect(reads).toHaveLength(3)
})

it.each([200, 401, 503, 'json'])('ignores a late %s after reconnect even if abort is ignored', async kind => {
  await start()
  const old = pending<Response>()
  const body = pending<unknown>()
  const delayed = response(null)
  delayed.json = () => body.promise
  read.mockReturnValueOnce(kind === 'json' ? Promise.resolve(delayed) : old.promise)
  await tick()
  snapshot = [b]
  await reconnect()
  expect(reads[2].aborted).toBe(true)
  await run(() => {
    old.resolve(kind === 200 ? response([a]) : failure(Number(kind) || 503))
    body.resolve({ result: [a] })
  })
  expect(names()).toEqual([b.name])
  expect(getToken()).toBe('first')
  expect(host.querySelector('[role=alert]')).toBeNull()
})

it('keeps the warning and ownership until the current read and trailing read complete', async () => {
  snapshot = []
  await start()
  const old = pending<Response>()
  const next = pending<Response>()
  read.mockReturnValueOnce(old.promise).mockReturnValueOnce(next.promise)
  await tick()
  await run(() => socket().drop())
  stale()
  expect(text()).not.toContain('Всё чисто.')
  await advance(1000)
  await run(() => socket().onopen())
  stale()
  await run(() => socket().frame({ type: 'ready' }))
  stale()
  await run(() => old.resolve(failure(503)))
  await tick()
  expect(reads).toHaveLength(4)
  stale()
  await run(() => next.resolve(response([a])))
  expect(names()).toEqual([a.name])
  stale()
  snapshot = [c]
  await advance(250)
  expect(names()).toEqual([c.name])
  expect(text()).not.toContain('устаревшими')
})

it('deduplicates ACK and discards a late pre-ACK read', async () => {
  await start()
  const old = pending<Response>()
  read.mockReturnValueOnce(old.promise)
  await tick()
  snapshot = [confirmed]
  await run(() => { ack().click(); ack().click() })
  expect(write).toHaveBeenCalledExactlyOnceWith(101)
  expect(toast.success).toHaveBeenCalledTimes(1)
  expect(reads[2].aborted).toBe(true)
  await run(() => old.resolve(response([a])))
  expect(text()).toContain('Подтверждена')
  expect(counts()).toEqual([1, 1, 0])
  expect(ack()).toBeUndefined()
})

it('distinguishes denied, unknown and successful writes from read errors', async () => {
  await start()
  write.mockResolvedValueOnce(failure(403))
  await run(() => ack().click())
  expect(toast.error).toHaveBeenCalledWith('Недостаточно прав для подтверждения')
  expect(ack().disabled).toBe(false)
  const late = pending<Response>()
  write.mockReturnValueOnce(late.promise)
  await run(() => ack().click())
  await advance(10000)
  expect(writes[1].aborted).toBe(true)
  expect(toast.warning).toHaveBeenCalledTimes(1)
  expect(ack().disabled).toBe(true)
  await run(() => late.resolve(response({ eventid: 101 })))
  expect(toast.success).not.toHaveBeenCalled()
  await run(() => button('Обновить список').click())
  expect(ack().disabled).toBe(false)
  read.mockResolvedValueOnce(failure(503))
  await run(() => ack().click())
  expect(ack().disabled).toBe(true)
  expect(toast.success).toHaveBeenCalledTimes(1)
  expect(toast.error).toHaveBeenCalledTimes(1)
  expect(names()).toEqual([a.name])
  snapshot = [confirmed]
  await run(() => button('Обновить список').click())
  expect(writes).toHaveLength(3)
  expect(ack()).toBeUndefined()
})

it('reconciles independent writes in reverse completion order', async () => {
  snapshot = [a, b]
  await start()
  const first = pending<Response>()
  const obsolete = pending<Response>()
  write.mockReturnValueOnce(first.promise)
  read.mockReturnValueOnce(obsolete.promise)
  await run(() => { ack().click(); ack(1).click() })
  expect(write.mock.calls).toEqual([[101], [102]])
  expect(reads).toHaveLength(3)
  snapshot = [confirmed, { ...b, acknowledged: 1 }]
  await run(() => first.resolve(response({ eventid: 101 })))
  expect(reads).toHaveLength(4)
  await run(() => obsolete.resolve(response([a, b])))
  expect(counts()).toEqual([2, 1, 0])
  expect(toast.success).toHaveBeenCalledTimes(2)
})

it('bounds a burst to one active read and one trailing reconciliation', async () => {
  await start()
  const held = pending<Response>()
  read.mockReturnValueOnce(held.promise)
  const burst = () => { for (let i = 0; i < 100; i++) socket().tick() }
  await run(burst)
  await advance(500)
  await run(burst)
  await advance(500)
  expect(reads).toHaveLength(3)
  expect(reads[2].aborted).toBe(false)
  snapshot = [c]
  await run(() => held.resolve(response([b])))
  expect(names()).toEqual([b.name])
  await advance(500)
  expect(names()).toEqual([c.name])
  expect(reads).toHaveLength(4)
  expect(vi.getTimerCount()).toBe(0)
})

it('makes continuous progress and settles on the last of 1000 signals', async () => {
  await start()
  const seen = new Set<string>()
  for (let i = 1; i <= 1000; i++) {
    snapshot = [{ ...a, name: String(i) }]
    socket().tick()
    await advance(10)
    if (i % 100 === 0) seen.add(names()[0]!)
  }
  expect(seen.size).toBe(10)
  await advance(500)
  expect(names()).toEqual(['1000'])
  expect(reads.length - 2).toBeLessThanOrEqual(51)
  expect(vi.getTimerCount()).toBe(0)
})

it('stops after five retries and offers separate HTTP and socket recovery', async () => {
  await start()
  await run(() => socket().drop())
  for (const delay of [1000, 2000, 4000, 8000, 16000]) {
    const count = sockets.length
    await advance(delay - 1)
    expect(sockets).toHaveLength(count)
    await advance(1)
    expect(sockets).toHaveLength(count + 1)
    await run(() => socket().drop())
  }
  await advance(60000)
  expect(sockets).toHaveLength(6)
  expect(vi.getTimerCount()).toBe(0)
  snapshot = [c]
  await run(() => button('Обновить список').click())
  expect(names()).toEqual([c.name])
  stale()
  expect(sockets).toHaveLength(6)
  await run(() => button('Переподключиться').click())
  expect(sockets).toHaveLength(7)
  await run(() => socket().ready())
  expect(reads).toHaveLength(4)
  expect(text()).not.toContain('устаревшими')
})

it('shows initial errors, then retains data through bad responses and a timeout', async () => {
  read.mockRejectedValueOnce(new Error('offline'))
  await mount()
  expect(host.querySelector('[role=alert]')).toBeTruthy()
  await run(() => button('Повторить').click())
  expect(names()).toEqual([a.name])
  await run(() => socket().ready())
  await run(() => button('Высокая').click())
  for (const invalid of [failure(503), new Response('{'), Response.json(null), response({}), response([{}]), response([a, a])]) {
    read.mockResolvedValueOnce(invalid)
    await tick()
    expect(names()).toEqual([a.name])
    expect(host.querySelector('[role=alert]')).toBeTruthy()
    stale()
    expect(vi.getTimerCount()).toBe(0)
  }
  const held = pending<Response>()
  read.mockReturnValueOnce(held.promise)
  const before = reads.length
  await run(() => button('Обновить список').click())
  await run(() => button('Обновить список').click())
  expect(reads).toHaveLength(before + 1)
  await advance(10000)
  expect(reads[before].aborted).toBe(true)
  expect(names()).toEqual([a.name])
  snapshot = [confirmed]
  await run(() => button('Обновить список').click())
  await run(() => held.resolve(response([])))
  expect(counts()).toEqual([1, 1, 0])
  expect(button('Высокая').getAttribute('aria-pressed')).toBe('true')
  expect(sockets).toHaveLength(1)
})

it.each(['type', 'error', 'close'])('prioritizes sign-in on WS rejection via %s', async mode => {
  await start()
  await run(() => mode === 'close' ? socket().drop(4401) : socket().frame({ [mode]: 'unauthorized' }))
  await advance(60000)
  expect(sockets).toHaveLength(1)
  expect(host.querySelector('a')?.getAttribute('href')).toBe('/login')
  expect(host.querySelector('tbody button')).toBeNull()
  expect(reads).toHaveLength(2)
  await run(() => setToken('next'))
  expect(sockets).toHaveLength(2)
  await run(() => socket().ready())
  expect(host.querySelector('a')).toBeNull()
})

it.each(['GET', 'POST'])('uses central logout for a current %s 401', async method => {
  const logout = vi.fn()
  setOnUnauthorized(logout)
  await start()
  if (method === 'GET') {
    read.mockResolvedValueOnce(failure(401))
    await tick()
  } else {
    write.mockResolvedValueOnce(failure(401))
    await run(() => ack().click())
  }
  expect(logout).toHaveBeenCalledTimes(1)
  expect(getToken()).toBeNull()
  expect(names()).toEqual([])
  expect(reads).toHaveLength(method === 'GET' ? 3 : 2)
  expect(toast.warning).not.toHaveBeenCalled()
})

it('does not log out a replacement account before its storage event arrives', async () => {
  const late = pending<Response>()
  read.mockReturnValueOnce(late.promise)
  await mount()
  localStorage.setItem('omny-token', 'next')
  await run(() => late.resolve(failure(401)))
  expect(getToken()).toBe('next')
  await run(() => window.dispatchEvent(new Event('storage')))
  expect(names()).toEqual([a.name])
})

it.each(['local', 'storage'])('clears rows and rejects old callbacks on %s token change', async mode => {
  await start()
  const old = pending<Response>()
  const post = pending<Response>()
  read.mockReturnValueOnce(old.promise).mockReturnValueOnce(pending<Response>().promise)
  write.mockReturnValueOnce(post.promise)
  await tick()
  await run(() => ack().click())
  await run(() => {
    if (mode === 'local') setToken('next')
    else {
      localStorage.setItem('omny-token', 'next')
      window.dispatchEvent(new Event('storage'))
    }
  })
  expect(names()).toEqual([])
  expect(reads[2].aborted && writes[0].aborted).toBe(true)
  snapshot = [b]
  await run(() => socket().ready())
  await run(() => { old.resolve(failure(401)); post.resolve(response({ eventid: 101 })) })
  expect(names()).toEqual([b.name])
  expect(getToken()).toBe('next')
  expect(toast.success).not.toHaveBeenCalled()
  expect(reads).toHaveLength(5)
})

it.each(['pending', 'timer', 'backoff'])('disposes %s work and listeners on navigation', async mode => {
  const add = vi.spyOn(window, 'addEventListener')
  const remove = vi.spyOn(window, 'removeEventListener')
  await start()
  const old = pending<Response>()
  const post = pending<Response>()
  write.mockReturnValueOnce(post.promise)
  await run(() => ack().click())
  if (mode === 'pending') {
    read.mockReturnValueOnce(old.promise)
    await tick()
  }
  await run(() => mode === 'backoff' ? socket().drop() : socket().tick())
  const count = reads.length
  await run(() => root.render(null))
  expect(vi.getTimerCount()).toBe(0)
  for (const name of ['storage', 'omny-token-changed']) {
    const listener = add.mock.calls.find(([key]) => key === name)?.[1]
    expect(listener).toBeDefined()
    expect(remove).toHaveBeenCalledWith(name, listener)
  }
  if (mode === 'pending') expect(reads[2].aborted).toBe(true)
  expect(writes[0].aborted).toBe(true)
  await run(() => { old.resolve(failure(401)); post.resolve(response({ eventid: 101 })); socket().tick() })
  await advance(60000)
  expect(getToken()).toBe('first')
  expect(sockets).toHaveLength(1)
  expect(reads).toHaveLength(count)
  expect(writes).toHaveLength(1)
  for (const fn of [toast.success, toast.error, toast.warning]) expect(fn).not.toHaveBeenCalled()
})

it('keeps one StrictMode socket and handles batched reconnects and language changes', async () => {
  await mount(true)
  expect(sockets).toHaveLength(2)
  expect(sockets[0].close).toHaveBeenCalledTimes(1)
  expect(reads[0].aborted).toBe(true)
  await run(() => socket().ready())
  await run(() => button('Высокая').click())
  await act(async () => { await i18n.changeLanguage('en') })
  expect(sockets).toHaveLength(2)
  expect(reads).toHaveLength(3)
  for (let i = 0; i < 3; i++) {
    snapshot = [{ ...a, name: String(i) }]
    await run(() => { socket().drop(); vi.advanceTimersByTime(1000); socket().ready() })
    expect(names()).toEqual([String(i)])
    expect(button('High').getAttribute('aria-pressed')).toBe('true')
    expect(sockets.filter(s => !s.close.mock.calls.length)).toEqual([socket()])
  }
  expect(order.filter(x => x === 'subscribe')).toHaveLength(4)
  expect(reads).toHaveLength(6)
  await run(() => socket().drop())
  expect(text()).toContain('Connection lost.')
  await run(() => root.render(null))
  expect(sockets.every(s => s.close.mock.calls.length === 1)).toBe(true)
})

it('aborts an unfinished mount on ready and keeps the new retry independent', async () => {
  const first = pending<Response>()
  read.mockReturnValueOnce(first.promise).mockResolvedValueOnce(failure(503))
  await mount()
  expect(text()).toContain(i18n.t('problems.loading'))
  await run(() => socket().ready())
  expect(reads[0].aborted).toBe(true)
  expect(host.querySelector('[role=alert]')).toBeTruthy()
  await run(() => first.resolve(response([b])))
  expect(names()).toEqual([])
  await run(() => button('Повторить').click())
  expect(names()).toEqual([a.name])
  expect(reads).toHaveLength(3)
  expect(sockets).toHaveLength(1)
})

it('rejects mismatched ACK responses and recovers via GET only', async () => {
  await start()
  write.mockResolvedValueOnce(response({ eventid: 102 }))
  await run(() => ack().click())
  expect(toast.success).not.toHaveBeenCalled()
  expect(host.querySelector('[role=alert]')?.textContent).toContain('Результат подтверждения неизвестен')
  expect(ack().disabled).toBe(true)
  await run(() => button('Обновить список').click())
  expect(ack().disabled).toBe(false)
  expect(writes).toHaveLength(1)
})

it('PR79 R1a: late ACK failure must not discard the only reconnect read', async () => {
  await start()
  const post = pending<Response>()
  const fresh = pending<Response>()
  write.mockReturnValueOnce(post.promise)
  await run(() => ack().click())
  read.mockReturnValueOnce(fresh.promise)
  snapshot = [c, a]
  await reconnect()
  await run(() => post.resolve(failure(503)))
  await run(() => fresh.resolve(response(snapshot)))
  await advance(30000)
  expect(writes).toHaveLength(1)
  expect(names()).toEqual([c.name, a.name])
  expect(counts()).toEqual([2, 2, 2])
  expect(reads).toHaveLength(4)
  expect(toast.warning).toHaveBeenCalledTimes(1)
})

it('PR79 R1b: late unknown ACK must not undo the read for an independent successful ACK', async () => {
  snapshot = [a, b]
  await start()
  const post = pending<Response>()
  const fresh = pending<Response>()
  write.mockReturnValueOnce(post.promise)
  read.mockReturnValueOnce(fresh.promise)
  await run(() => { ack().click(); ack(1).click() })
  snapshot = [a, { ...b, acknowledged: 1 }]
  await run(() => post.resolve(failure(503)))
  await run(() => fresh.resolve(response(snapshot)))
  await advance(30000)
  expect(writes).toHaveLength(2)
  expect(counts()).toEqual([2, 1, 1])
  expect(host.querySelector('tbody tr:nth-child(2)')?.textContent).toContain('Подтверждена')
  expect(ack().disabled).toBe(false)
  expect(toast.success).toHaveBeenCalledTimes(1)
  expect(toast.warning).toHaveBeenCalledTimes(1)
  expect(reads).toHaveLength(4)
})

it('PR79 R2: allow all rows returned by OmnyServer ListProblems', async () => {
  snapshot = []
  await start()
  const serverRows = [
    { eventid: 2, objectid: 2, clock: 401, severity: 6, name: 'case-6', acknowledged: 0 },
    { eventid: 1, objectid: 1, clock: 401, severity: 4, name: 'case-4', acknowledged: 0 },
  ]
  snapshot = serverRows
  await reconnect()
  await advance(500)
  expect(names()).toEqual(['case-6', 'case-4'])
  expect(counts()).toEqual([2, 2, 2])
  const level = host.querySelector('tbody td span')!
  expect(level.textContent).toBe('6')
  expect(level.classList.contains('bg-[#8b949e]')).toBe(true)
  await run(() => button('Высокая').click())
  expect(names()).toEqual(['case-4'])
  expect(counts()).toEqual([2, 2, 2])
  expect(reads).toHaveLength(3)
})

it('PR79 R3: a new signal while reading an empty list must not yield all clear', async () => {
  await start()
  const delayed = pending<Response>()
  read.mockReturnValueOnce(delayed.promise)
  await tick()
  snapshot = [c]
  await run(() => socket().tick())
  await run(() => delayed.resolve(response([])))
  const trailing = pending<Response>()
  read.mockReturnValueOnce(trailing.promise)
  await advance(9000)
  const intermediate = text()
  expect(host.querySelector('[role=status]')?.textContent).toContain('Сверяем список')
  expect(intermediate).toContain('В последнем снимке нет открытых проблем')
  await run(() => trailing.resolve(response(snapshot)))
  await advance(250)
  expect(names()).toEqual([c.name])
  expect(intermediate).not.toContain('Всё чисто.')
  expect(host.querySelector('[role=status]')).toBeNull()
  expect(counts()).toEqual([1, 1, 1])
  expect(reads).toHaveLength(4)
})

it('replaces a pending read once when an ACK times out with a newer signal', async () => {
  await start()
  const post = pending<Response>()
  const old = pending<Response>()
  const next = pending<Response>()
  write.mockReturnValueOnce(post.promise)
  read.mockReturnValueOnce(old.promise).mockReturnValueOnce(next.promise)
  await run(() => ack().click())
  await advance(9000)
  await tick()
  await run(() => socket().tick())
  await advance(750)
  expect(writes[0].aborted).toBe(true)
  expect(reads[2].aborted).toBe(true)
  expect(reads[3].aborted).toBe(false)
  expect(ack().disabled).toBe(true)
  await run(() => { old.resolve(response([a])); post.resolve(response({ eventid: 101 })) })
  expect(ack().disabled).toBe(true)
  expect(toast.success).not.toHaveBeenCalled()
  await run(() => next.resolve(response([c, confirmed])))
  await advance(30000)
  expect(names()).toEqual([c.name, a.name])
  expect(counts()).toEqual([2, 2, 1])
  expect(reads).toHaveLength(4)
  expect(writes).toHaveLength(1)
  expect(vi.getTimerCount()).toBe(0)
})

it('preserves the original batching deadline when an ACK fails between signals', async () => {
  await start()
  const post = pending<Response>()
  write.mockReturnValueOnce(post.promise)
  await run(() => ack().click())
  await run(() => socket().tick())
  await advance(100)
  await run(() => post.resolve(failure(503)))
  expect(ack().disabled).toBe(true)
  snapshot = [c, a]
  await run(() => socket().tick())
  await advance(99)
  expect(reads).toHaveLength(2)
  await advance(1)
  expect(counts()).toEqual([2, 2, 2])
  expect(ack(1).disabled).toBe(false)
  expect(reads).toHaveLength(3)
  expect(writes).toHaveLength(1)
  expect(vi.getTimerCount()).toBe(0)
})

it('accepts signed PostgreSQL integer levels and rejects malformed snapshots', async () => {
  snapshot = [{ ...a, severity: -2_147_483_648 }, { ...b, severity: 2_147_483_647 }]
  await start()
  expect(counts()).toEqual([2, 1, 2])
  expect(names()).toEqual([a.name, b.name])
  for (const severity of [-2_147_483_649, 2_147_483_648, 4.5, '6', null]) {
    read.mockResolvedValueOnce(response([{ ...c, severity }]))
    await tick()
    expect(host.querySelector('[role=alert]')).toBeTruthy()
    expect(names()).toEqual([a.name, b.name])
  }
  snapshot = [c]
  await run(() => button('Обновить список').click())
  expect(names()).toEqual([c.name])
  expect(host.querySelector('[role=alert]')).toBeNull()
})

it('keeps the intermediate empty snapshot qualified after a failed trailing read in English', async () => {
  await i18n.changeLanguage('en')
  await start()
  const first = pending<Response>()
  read.mockReturnValueOnce(first.promise).mockResolvedValueOnce(failure(503))
  await tick()
  await run(() => socket().tick())
  await run(() => first.resolve(response([])))
  expect(host.querySelector('[role=status]')?.textContent).toContain('Refreshing list')
  expect(text()).not.toContain('All clear.')
  await advance(200)
  expect(host.querySelector('[role=alert]')?.textContent).toContain('Could not refresh')
  expect(text()).not.toContain('All clear.')
  expect(text()).toContain('No open problems in the last snapshot')
  snapshot = [c]
  await run(() => button('Refresh list').click())
  expect(names()).toEqual([c.name])
  expect(host.querySelector('[role=alert], [role=status]')).toBeNull()
  expect(reads).toHaveLength(5)
})
