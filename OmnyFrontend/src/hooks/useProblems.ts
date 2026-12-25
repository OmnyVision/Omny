import { useEffect, useRef, useState } from 'react'
import { api, getToken } from '../api/client'
import type { SessionStatus } from '../api/ws'
import i18n from '../i18n'
import type { Problem } from '../types'
import { toast } from '../utils/toast'
import { useWebSocket } from './useWebSocket'

const requestTimeout = 10_000
const batchWindow = 200

type State = {
  rows?: Problem[]
  status: SessionStatus
  reading: boolean
  stale: boolean
  error?: 'syncFailed' | 'ackUnknown'
  blocked: ReadonlySet<number>
}

function initialState(): State {
  return { status: 'connecting', reading: true, stale: true, error: undefined, blocked: new Set() }
}

type Pending<T> = { result: Promise<T>, cancel: () => void }

// Settle even if a transport ignores abort while reading the response body.
function startRequest<T>(send: (signal: AbortSignal) => Promise<T>): Pending<T> {
  const controller = new AbortController()
  const cancel = () => controller.abort()
  const timeout = setTimeout(cancel, requestTimeout)
  const aborted = new Promise<never>((_, reject) => {
    controller.signal.addEventListener('abort', () => {
      clearTimeout(timeout)
      reject(controller.signal.reason)
    }, { once: true })
  })
  const result = Promise.race([send(controller.signal), aborted]).finally(() => clearTimeout(timeout))
  return { result, cancel }
}

function createSession(update: (patch: Partial<State>) => void) {
  let token = getToken()
  let status: SessionStatus = 'connecting'
  let read: Pending<Problem[]> | undefined
  let timer: ReturnType<typeof setTimeout> | undefined
  let dirty = false
  const writes = new Map<number, Pending<void>>()
  const awaitingSnapshot = new Set<number>()

  function blocked() {
    return new Set([...writes.keys(), ...awaitingSnapshot])
  }

  function cancelRead() {
    clearTimeout(timer)
    timer = undefined
    dirty = false
    const previous = read
    read = undefined
    previous?.cancel()
  }

  function dispose() {
    cancelRead()
    for (const write of writes.values()) write.cancel()
    writes.clear()
    awaitingSnapshot.clear()
  }

  function schedule() {
    if (read) dirty = true
    else if (!timer) timer = setTimeout(refresh, batchWindow)
  }

  function refresh() {
    if (status === 'unauthorized' || token !== getToken()) return
    cancelRead()
    const current = startRequest(api.listProblems)
    read = current
    update({ reading: true })

    function finish(rows?: Problem[]) {
      if (read !== current || token !== getToken()) return
      read = undefined
      if (rows) {
        awaitingSnapshot.clear()
        update({
          rows, reading: false, error: undefined, blocked: blocked(),
          stale: status !== 'open' || dirty,
        })
      } else {
        update({ reading: false, error: 'syncFailed', stale: true })
      }
      if (dirty) schedule()
    }
    void current.result.then(finish, () => finish())
  }

  function acknowledge(id: number) {
    if (status === 'unauthorized' || token !== getToken() || writes.has(id) || awaitingSnapshot.has(id)) return
    const write = startRequest(signal => api.ackProblem(id, signal))
    writes.set(id, write)
    update({ blocked: blocked() })
    void write.result.then(() => {
      if (writes.get(id) !== write || token !== getToken()) return
      writes.delete(id)
      awaitingSnapshot.add(id)
      toast.success(i18n.t('problems.acknowledgedToast'))
      refresh()
    }, error => {
      if (writes.get(id) !== write || token !== getToken()) return
      writes.delete(id)
      if (error?.status === 403) {
        toast.error(i18n.t('problems.ackDenied'))
        update({ blocked: blocked() })
      } else {
        awaitingSnapshot.add(id)
        update({ stale: true, error: 'ackUnknown' })
        // A scheduled read still covers this ACK. An in-flight snapshot may predate it.
        if (read) refresh()
        toast.warning(i18n.t('problems.ackUnknown'))
      }
    })
  }

  function onStatus(next: SessionStatus) {
    const previous = status
    const nextToken = getToken()
    if (token !== nextToken) {
      dispose()
      token = nextToken
      status = token ? next : 'unauthorized'
      update({ ...initialState(), rows: undefined, reading: !!token, status })
      if (token) refresh()
      return
    }
    if (previous === 'unauthorized') return
    status = next
    update({ status })
    if (next === 'open') {
      refresh()
    } else if (next === 'unauthorized') {
      dispose()
      update({ reading: false, stale: true, blocked: blocked() })
    } else if (previous === 'open') {
      cancelRead()
      update({ reading: false, stale: true })
    }
  }

  refresh()
  function retry() {
    if (!read) refresh()
  }
  return { onStatus, schedule, retry, acknowledge, dispose }
}

export function useProblems() {
  const [state, setState] = useState(initialState)
  const session = useRef<ReturnType<typeof createSession>>()
  useEffect(() => {
    const current = createSession(patch => setState(prev => ({ ...prev, ...patch })))
    session.current = current
    return () => {
      session.current = undefined
      current.dispose()
    }
  }, [])

  const reconnect = useWebSocket('problems',
    () => session.current?.schedule(),
    status => session.current?.onStatus(status),
  )
  return {
    ...state, reconnect,
    refresh: () => session.current?.retry(),
    acknowledge: (id: number) => session.current?.acknowledge(id),
  }
}
