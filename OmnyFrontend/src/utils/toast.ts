// Глобальный store toast-уведомлений (pub/sub), чтобы страницы могли
// вызывать toast без пробрасывания пропсов.

export type ToastType = 'success' | 'error' | 'warning' | 'info'

export type Toast = {
  id: number
  type: ToastType
  message: string
}

type Listener = (toasts: Toast[]) => void

let toasts: Toast[] = []
let listeners: Listener[] = []
let nextId = 1

function emit() {
  for (const l of listeners) l([...toasts])
}

export function subscribeToast(l: Listener): () => void {
  listeners.push(l)
  l([...toasts])
  return () => {
    listeners = listeners.filter((x) => x !== l)
  }
}

export function dismissToast(id: number) {
  toasts = toasts.filter((t) => t.id !== id)
  emit()
}

function push(type: ToastType, message: string) {
  const id = nextId++
  toasts = [...toasts, { id, type, message }]
  emit()
  setTimeout(() => dismissToast(id), 4000)
}

export const toast = {
  success: (m: string) => push('success', m),
  error: (m: string) => push('error', m),
  warning: (m: string) => push('warning', m),
  info: (m: string) => push('info', m),
}
