import type {
  Action,
  Alert,
  AlertDelivery,
  AvailabilityState,
  DiscoveredObject,
  Escalation,
  EscalationStep,
  EventCorrelation,
  EventCorrelationLink,
  EventSuppression,
  ItemPrototype,
  LLDRule,
  LLDRun,
  Dashboard,
  EffectiveConfig,
  FleetSummary,
  FreshnessState,
  HistoryValue,
  Host,
  HostListItem,
  Item,
  LogEntry,
  MaintenanceWindow,
  MediaType,
  Problem,
  Service,
  Template,
  TemplateMacro,
  TemplateVersion,
  TimePeriod,
  Widget,
} from '../types'

const BASE = '/api/v1'

const TOKEN_KEY = 'omny-token'

export type HostListFilters = {
  q?: string
  freshness?: FreshnessState | ''
  availability?: AvailabilityState | ''
  problems?: 'any' | 'critical' | ''
  missing?: boolean
}

// onUnauthorized — колбэк, вызываемый при получении 401 (истёкшая сессия).
// Устанавливается в App.tsx для централизованного logout + redirect.
let onUnauthorized: (() => void) | null = null

export function setOnUnauthorized(fn: (() => void) | null) {
  onUnauthorized = fn
}

export function getToken(): string | null {
  return localStorage.getItem(TOKEN_KEY)
}

export function setToken(token: string | null) {
  if (token === getToken()) return
  if (token) {
    localStorage.setItem(TOKEN_KEY, token)
  } else {
    localStorage.removeItem(TOKEN_KEY)
  }
  window.dispatchEvent(new Event("omny-token-changed"))
}

function checkSession(res: Response, signal?: AbortSignal | null) {
  signal?.throwIfAborted()
  if (res.status === 401) {
    // Истёкшая/недействительная сессия: очищаем токен и уведомляем App.
    setToken(null)
    onUnauthorized?.()
    const err = new Error('Session expired') as Error & { status?: number }
    err.status = 401
    throw err
  }
}

async function requestJSON(path: string, init?: RequestInit, session?: string | null) {
  const token = session === undefined ? getToken() : session
  const res = await fetch(`${BASE}${path}`, {
    ...init,
    headers: {
      'Content-Type': 'application/json',
      ...(token ? { Authorization: `Bearer ${token}` } : {}),
      ...(init?.headers ?? {}),
    },
  })

  // Another tab can replace the token before its storage event is delivered.
  if (session !== undefined && session !== getToken()) throw new DOMException('Session changed', 'AbortError')
  checkSession(res, init?.signal)
  if (res.status === 204) return undefined
  if (!res.ok) {
    const body = await res.json().catch(() => null)
    const err = new Error(body?.error?.message ?? `HTTP ${res.status}`) as Error & { status?: number }
    err.status = res.status
    throw err
  }
  return res.json()
}

async function request<T>(path: string, init?: RequestInit): Promise<T> {
  const data = await requestJSON(path, init)
  if (data === undefined) return undefined as T
  // Сервер возвращает {"result": null} для пустых списков — нормализуем в [].
  const result = data && 'result' in data ? data.result : data
  return (result == null ? [] : result) as T
}

// PostgreSQL stores severity as a signed integer, including levels without a UI label.
function isSeverity(value: unknown): value is number {
  return typeof value === 'number' && Number.isInteger(value) && value >= -2_147_483_648 && value <= 2_147_483_647
}

function isProblem(value: unknown): value is Problem {
  if (!value || typeof value !== 'object') return false
  const row = value as Partial<Problem>
  return typeof row.eventid === 'number' && Number.isSafeInteger(row.eventid) && row.eventid > 0 &&
    typeof row.name === 'string' && typeof row.clock === 'number' && Number.isSafeInteger(row.clock) &&
    Number.isFinite(new Date(row.clock * 1000).getTime()) &&
    isSeverity(row.severity) &&
    (row.acknowledged === 0 || row.acknowledged === 1)
}

function isLogEntry(value: unknown, hostid: number): value is LogEntry {
  if (!value || typeof value !== 'object') return false
  const row = value as Partial<LogEntry>
  return row.hostid === hostid && Number.isSafeInteger(row.hostid) && row.hostid > 0 &&
    typeof row.message === 'string' && typeof row.source === 'string' && typeof row.severity === 'string' &&
    typeof row.clock === 'number' && Number.isSafeInteger(row.clock) && Number.isFinite(new Date(row.clock * 1000).getTime()) &&
    (row.logid === undefined || (Number.isSafeInteger(row.logid) && row.logid > 0)) &&
    (row.ns === undefined || (Number.isInteger(row.ns) && row.ns >= 0 && row.ns < 1e9))
}

export const api = {
  login: (username: string, password: string) =>
    request<{ token: string; role: string }>('/auth/login', {
      method: 'POST',
      body: JSON.stringify({ username, password }),
    }),

  listHosts: () => request<Host[]>('/hosts'),
  listHostsPage: async (limit: number, offset: number, filters: HostListFilters = {}) => {
    const token = getToken()
    const params = new URLSearchParams({ limit: String(limit), offset: String(offset) })
    if (filters.q) params.set('q', filters.q)
    if (filters.freshness) params.set('freshness', filters.freshness)
    if (filters.availability) params.set('availability', filters.availability)
    if (filters.problems) params.set('problems', filters.problems)
    if (filters.missing) params.set('missing', '1')
    const res = await fetch(`${BASE}/hosts?${params.toString()}`, {
      headers: token ? { Authorization: `Bearer ${token}` } : {},
    })
    checkSession(res)
    if (!res.ok) throw new Error(`HTTP ${res.status}`)
    const data = await res.json()
    return { hosts: (data.result ?? []) as HostListItem[], total: (data.total ?? 0) as number }
  },
  getHost: (id: number, signal?: AbortSignal) => request<Host>(`/hosts/${id}`, { signal }),
  createHost: (h: Partial<Host>) =>
    request<Host>('/hosts', { method: 'POST', body: JSON.stringify(h) }),
  deleteHost: (id: number) =>
    request<void>(`/hosts/${id}`, { method: 'DELETE' }),

  listItems: (hostid?: number, signal?: AbortSignal) =>
    request<Item[]>(hostid ? `/items?hostid=${hostid}` : '/items', { signal }),
  createItem: (it: Partial<Item>) =>
    request<Item>('/items', { method: 'POST', body: JSON.stringify(it) }),

  history: (itemids: number[], from: number, till: number, signal?: AbortSignal) =>
    request<HistoryValue[]>(
      `/history?itemids=${itemids.join(',')}&time_from=${from}&time_till=${till}`, { signal },
    ),

  listLogs: async (hostid: number, opts: { source?: string; offset?: number; limit?: number }, signal?: AbortSignal) => {
    const token = getToken()
    const params = new URLSearchParams({ hostid: String(hostid) })
    if (opts.source) params.set('source', opts.source)
    params.set('offset', String(opts.offset ?? 0))
    params.set('limit', String(opts.limit ?? 20))
    let res: Response
    try {
      res = await fetch(`${BASE}/logs?${params}`, {
        signal, redirect: 'error',
        headers: token ? { Authorization: `Bearer ${token}` } : {},
      })
    } catch {
      signal?.throwIfAborted()
      throw new Error('logs.unavailable')
    }
    checkSession(res, signal)
    if (res.status >= 500) throw new Error('logs.unavailable')
    if (!res.ok) throw new Error(`HTTP ${res.status}`)
    const data = await res.json().catch(() => null)
    signal?.throwIfAborted()
    const rows: unknown = data?.result === null ? [] : data?.result
    if (!Number.isSafeInteger(data?.total) || data.total < 0 || !Array.isArray(rows) ||
        !rows.every(row => isLogEntry(row, hostid))) {
      throw new Error('logs.unavailable')
    }
    return { result: rows, total: data.total as number }
  },

  monitoringSummary: () => request<FleetSummary>('/monitoring/summary'),

  async listProblems(signal?: AbortSignal): Promise<Problem[]> {
    const data = await requestJSON('/problems', { signal }, getToken())
    const rows: unknown = data?.result
    if (rows === null) return []
    if (!Array.isArray(rows) || !rows.every(isProblem) ||
        new Set(rows.map(row => row.eventid)).size !== rows.length) throw new Error('Invalid problem list')
    return rows
  },
  async ackProblem(id: number, signal?: AbortSignal) {
    const data = await requestJSON(`/problems/${id}/ack`, { method: 'POST', signal }, getToken())
    if (data?.result?.eventid !== id) throw new Error('Invalid acknowledgement')
  },

  listDashboards: () => request<Dashboard[]>('/dashboards'),
  createDashboard: (name: string) =>
    request<Dashboard>('/dashboards', { method: 'POST', body: JSON.stringify({ name }) }),
  listWidgets: (dashboardid: number) =>
    request<Widget[]>(`/dashboards/${dashboardid}/widgets`),
  createWidget: (dashboardid: number, w: Partial<Widget>) =>
    request<Widget>(`/dashboards/${dashboardid}/widgets`, {
      method: 'POST',
      body: JSON.stringify(w),
    }),

  listServices: () => request<Service[]>('/services'),
  createService: (s: Partial<Service>) =>
    request<Service>('/services', { method: 'POST', body: JSON.stringify(s) }),

  // Alerting
  listMediaTypes: () => request<MediaType[]>('/mediatypes'),
  createMediaType: (m: Partial<MediaType>) =>
    request<MediaType>('/mediatypes', { method: 'POST', body: JSON.stringify(m) }),
  deleteMediaType: (id: number) => request<void>(`/mediatypes/${id}`, { method: 'DELETE' }),

  listActions: () => request<Action[]>('/actions'),
  createAction: (a: Partial<Action>) =>
    request<Action>('/actions', { method: 'POST', body: JSON.stringify(a) }),
  deleteAction: (id: number) => request<void>(`/actions/${id}`, { method: 'DELETE' }),

  listAlerts: () => request<Alert[]>('/alerts'),
  retryAlert: (id: number) => request<Alert>(`/alerts/${id}/retry`, { method: 'POST' }),
  listAlertDeliveries: (id: number) => request<AlertDelivery[]>(`/alerts/${id}/escalations`),

  listEscalations: () => request<Escalation[]>('/escalations'),
  createEscalation: (e: Partial<Escalation>) =>
    request<Escalation>('/escalations', { method: 'POST', body: JSON.stringify(e) }),
  getEscalation: (id: number) =>
    request<{ result: Escalation; steps: EscalationStep[] }>(`/escalations/${id}`),
  addEscalationStep: (id: number, s: Partial<EscalationStep>) =>
    request<EscalationStep>(`/escalations/${id}/steps`, { method: 'POST', body: JSON.stringify(s) }),

  listMaintenance: () => request<MaintenanceWindow[]>('/maintenance'),
  createMaintenance: (m: Partial<MaintenanceWindow>) =>
    request<MaintenanceWindow>('/maintenance', { method: 'POST', body: JSON.stringify(m) }),
  deleteMaintenance: (id: number) => request<void>(`/maintenance/${id}`, { method: 'DELETE' }),

  listTimePeriods: () => request<TimePeriod[]>('/timeperiods'),
  createTimePeriod: (t: Partial<TimePeriod>) =>
    request<TimePeriod>('/timeperiods', { method: 'POST', body: JSON.stringify(t) }),
  deleteTimePeriod: (id: number) => request<void>(`/timeperiods/${id}`, { method: 'DELETE' }),

  listCorrelations: () => request<EventCorrelation[]>('/correlations'),
  createCorrelation: (c: Partial<EventCorrelation>) =>
    request<EventCorrelation>('/correlations', { method: 'POST', body: JSON.stringify(c) }),
  deleteCorrelation: (id: number) => request<void>(`/correlations/${id}`, { method: 'DELETE' }),
  listEventCorrelationLinks: (eventid: number) =>
    request<EventCorrelationLink[]>(`/events/${eventid}/correlations`),

  listSuppressions: () => request<EventSuppression[]>('/suppressions'),
  createSuppression: (s: Partial<EventSuppression>) =>
    request<EventSuppression>('/suppressions', { method: 'POST', body: JSON.stringify(s) }),
  deleteSuppression: (id: number) => request<void>(`/suppressions/${id}`, { method: 'DELETE' }),

  // LLD
  listLLDRules: () => request<LLDRule[]>('/lld/rules'),
  createLLDRule: (r: Partial<LLDRule>) =>
    request<LLDRule>('/lld/rules', { method: 'POST', body: JSON.stringify(r) }),
  deleteLLDRule: (id: number) => request<void>(`/lld/rules/${id}`, { method: 'DELETE' }),
  runLLDRule: (id: number) =>
    request<{ created: number; updated: number; stale: number; removed: number }>(
      `/lld/rules/${id}/run`,
      { method: 'POST' },
    ),
  listLLDRuns: (id: number) => request<LLDRun[]>(`/lld/rules/${id}/runs`),
  listItemPrototypes: (id: number) => request<ItemPrototype[]>(`/lld/rules/${id}/item-prototypes`),
  createItemPrototype: (id: number, p: Partial<ItemPrototype>) =>
    request<ItemPrototype>(`/lld/rules/${id}/item-prototypes`, { method: 'POST', body: JSON.stringify(p) }),
  listDiscoveredObjects: (ruleid: number) =>
    request<DiscoveredObject[]>(`/discovered-objects?lld_ruleid=${ruleid}`),

  // Templates
  listTemplates: () => request<Template[]>('/templates'),
  createTemplate: (t: Partial<Template>) =>
    request<Template>('/templates', { method: 'POST', body: JSON.stringify(t) }),
  deleteTemplate: (id: number) => request<void>(`/templates/${id}`, { method: 'DELETE' }),
  getTemplateEffective: (id: number) => request<EffectiveConfig>(`/templates/${id}/effective`),
  listTemplateVersions: (id: number) => request<TemplateVersion[]>(`/templates/${id}/versions`),
  createTemplateVersion: (id: number) =>
    request<TemplateVersion>(`/templates/${id}/versions`, { method: 'POST' }),
  publishTemplateVersion: (id: number, version: number) =>
    request<{ templateid: number; version: number; status: string }>(
      `/templates/${id}/versions/${version}/publish`,
      { method: 'POST' },
    ),
  listTemplateMacros: (id: number) => request<TemplateMacro[]>(`/templates/${id}/macros`),
  setTemplateMacro: (id: number, macro: string, value: string) =>
    request<{ templateid: number; macro: string; value: string }>(`/templates/${id}/macros`, {
      method: 'POST',
      body: JSON.stringify({ macro, value }),
    }),
  linkParentTemplate: (id: number, parentid: number) =>
    request<{ templateid: number; parent_templateid: number }>(`/templates/${id}/links`, {
      method: 'POST',
      body: JSON.stringify({ parent_templateid: parentid }),
    }),
}
