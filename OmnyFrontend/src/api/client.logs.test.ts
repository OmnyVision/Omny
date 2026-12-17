import { afterEach, beforeEach, expect, it, vi } from 'vitest'
import { api, getToken, setOnUnauthorized } from './client'

const fetchPage = vi.fn<typeof fetch>()
const logout = vi.fn()
const row = { logid: 1, hostid: 7, clock: 10, message: 'line', source: 'app', severity: 'INFO' }
const page = { result: [row], total: 42 }

beforeEach(() => {
  let token: string | null = 'fixture'
  vi.stubGlobal('localStorage', { getItem: () => token, removeItem: () => { token = null } })
  vi.stubGlobal('window', new EventTarget())
  vi.stubGlobal('fetch', fetchPage.mockReset())
  setOnUnauthorized(logout.mockClear())
})

afterEach(() => {
  setOnUnauthorized(null)
  vi.unstubAllGlobals()
})

function session(expired = false) {
  expect(getToken()).toBe(expired ? null : 'fixture')
  expect(logout).toHaveBeenCalledTimes(expired ? 1 : 0)
}

it.each([0, 20, 40])('keeps filters and total at offset %i', async offset => {
  const { signal } = new AbortController()
  fetchPage.mockResolvedValueOnce(Response.json(page))
  expect(await api.listLogs(7, { source: 'app+test x', offset }, signal)).toEqual(page)
  const [url, options] = fetchPage.mock.calls[0]
  expect(url).toBe(`/api/v1/logs?hostid=7&source=app%2Btest+x&offset=${offset}&limit=20`)
  expect(options?.signal).toBe(signal)
  expect(new Headers(options?.headers).get('Authorization') === 'Bearer fixture').toBe(true)
  expect(options?.redirect).toBe('error')
  session()
})

it('normalizes empty pages', async () => {
  for (const result of [null, []]) {
    fetchPage.mockResolvedValueOnce(Response.json({ result, total: 0 }))
    expect(await api.listLogs(7, {})).toEqual({ result: [], total: 0 })
    session()
  }
})

it.each([503, 502, 504, 'network', 'html', 'malformed', 'bad-row'])('recovers after %s without logout', async kind => {
  if (kind === 'network') fetchPage.mockRejectedValueOnce(new TypeError('offline'))
  else if (kind === 'bad-row') fetchPage.mockResolvedValueOnce(Response.json({ result: [null], total: 1 }))
  else if (kind === 'malformed') fetchPage.mockResolvedValueOnce(Response.json({ total: 0 }))
  else if (kind === 503) fetchPage.mockResolvedValueOnce(Response.json({ error: { code: 'internal' } }, { status: 503 }))
  else fetchPage.mockResolvedValueOnce(new Response('<html>error</html>', { status: typeof kind === 'number' ? kind : 200 }))
  await checkRecovery()
})

it.each([
  { source: {} }, { severity: {} }, { message: {} }, { hostid: 8 }, { hostid: '7' },
  { clock: 1.5 }, { clock: 9e12 }, { ns: -1 }, { ns: 1e9 }, { logid: '1' },
])('rejects the entire page for invalid row %j', async invalid => {
  const result = [row, { ...row, logid: 2, ...invalid }]
  fetchPage.mockResolvedValueOnce(Response.json({ result, total: 2 }))
  await checkRecovery()
})

it('allows omitted logid and ns and custom severity', async () => {
  const result = [{ hostid: 7, clock: 10, message: 'line', source: '', severity: 'NOTICE' }]
  fetchPage.mockResolvedValueOnce(Response.json({ result, total: 1 }))
  expect(await api.listLogs(7, {})).toEqual({ result, total: 1 })
  session()
})

async function checkRecovery() {
  await expect(api.listLogs(7, {})).rejects.toThrow('logs.unavailable')
  expect(fetchPage).toHaveBeenCalledTimes(1)
  session()
  fetchPage.mockResolvedValueOnce(Response.json(page))
  expect(await api.listLogs(7, {})).toEqual(page)
  session()
}

it.each([400, 401, 403])('expires the session only for 401 (HTTP %i)', async status => {
  fetchPage.mockResolvedValueOnce(new Response(null, { status }))
  await expect(api.listLogs(7, {})).rejects.toThrow(status === 401 ? 'Session expired' : `HTTP ${status}`)
  session(status === 401)
})

it('ignores a late 401 after cancellation', async () => {
  const controller = new AbortController()
  fetchPage.mockResolvedValueOnce(new Response(null, { status: 401 }))
  const pending = api.listLogs(7, {}, controller.signal)
  controller.abort()
  await expect(pending).rejects.toMatchObject({ name: 'AbortError' })
  session()
})
