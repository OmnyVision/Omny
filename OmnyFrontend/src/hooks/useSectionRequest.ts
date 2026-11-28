import { useCallback, useEffect, useLayoutEffect, useRef, useState } from 'react'

type Loader<T> = (signal: AbortSignal) => Promise<T>
type Result<T> = { key: Loader<T> | null; data?: T; error?: string; loading: boolean; updated?: number }

// The memoized loader identifies both the resource and the parameters used to fetch it.
export function useSectionRequest<T>(load: Loader<T> | null, interval = 0) {
  const active = useRef<AbortController | null>(null)
  const [result, setResult] = useState<Result<T>>({ key: null, loading: false })

  const start = useCallback((background: boolean) => {
    if (!load || (background && active.current)) return
    active.current?.abort()
    const controller = new AbortController()
    active.current = controller
    setResult({ key: load, loading: true })
    load(controller.signal).then(
      data => {
        if (!controller.signal.aborted) setResult({ key: load, loading: false, data, updated: Date.now() })
      },
      err => {
        if (!controller.signal.aborted) setResult({ key: load, loading: false, error: String(err?.message || err) })
      },
    ).finally(() => {
      if (active.current === controller) active.current = null
    })
  }, [load])

  useLayoutEffect(() => {
    start(false)
    return () => {
      active.current?.abort()
      active.current = null
    }
  }, [start])

  useEffect(() => {
    if (!interval || !load) return
    const timer = setInterval(() => start(true), interval)
    return () => clearInterval(timer)
  }, [interval, load, start])

  const current = result.key === load ? result : { key: load, loading: !!load }
  return { ...current, retry: () => start(false) }
}
