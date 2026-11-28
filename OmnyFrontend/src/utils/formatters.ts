// Единые форматтеры значений для отображения метрик.
import i18n from '../i18n'

// formatBytes приводит байты к читаемому виду (B/KB/MB/GB/TB).
export function formatBytes(bytes: number): string {
  if (!Number.isFinite(bytes) || bytes < 0) return '—'
  const units = ['B', 'KB', 'MB', 'GB', 'TB']
  let v = bytes
  let i = 0
  while (v >= 1024 && i < units.length - 1) {
    v /= 1024
    i++
  }
  return `${v.toFixed(v >= 100 || i === 0 ? 0 : 1)} ${units[i]}`
}

// formatUptime приводит секунды к виду "18d 04h" / "2h 15m" / "45s".
export function formatUptime(seconds: number): string {
  if (!Number.isFinite(seconds) || seconds < 0) return '—'
  const d = Math.floor(seconds / 86400)
  const h = Math.floor((seconds % 86400) / 3600)
  const m = Math.floor((seconds % 3600) / 60)
  const s = Math.floor(seconds % 60)
  if (d > 0) return `${d}d ${String(h).padStart(2, '0')}h`
  if (h > 0) return `${h}h ${String(m).padStart(2, '0')}m`
  if (m > 0) return `${m}m ${String(s).padStart(2, '0')}s`
  return `${s}s`
}

// formatNumber компактно форматирует большие числа (1.2K, 3.4M).
export function formatNumber(n: number): string {
  if (!Number.isFinite(n)) return '—'
  const abs = Math.abs(n)
  if (abs >= 1e9) return `${(n / 1e9).toFixed(1)}B`
  if (abs >= 1e6) return `${(n / 1e6).toFixed(1)}M`
  if (abs >= 1e3) return `${(n / 1e3).toFixed(1)}K`
  return n.toLocaleString()
}

// formatValue форматирует значение метрики с учётом её ключа/единиц.
// Возвращает строку для отображения.
export function formatMetricValue(value: string, key: string): string {
  const n = Number(value)
  if (Number.isNaN(n)) return value

  if (key.startsWith('vm.memory.size') || key.startsWith('vfs.fs.size')) {
    // Размеры в байтах (кроме процентных режимов).
    if (key.includes('pused') || key.includes('pfree')) return `${n.toFixed(1)}%`
    return formatBytes(n)
  }
  if (key === 'system.uptime') return formatUptime(n)
  if (key === 'system.cpu.util') return `${n.toFixed(1)}%`
  if (key === 'system.cpu.count') return `${n}`
  if (key === 'agent.ping') return n === 1 ? i18n.t('metric.up') : i18n.t('metric.down')
  return formatNumber(n)
}

// formatRelativeTime возвращает локализованное относительное время.
export function formatRelativeTime(epochSeconds: number): string {
  const t = i18n.t
  const diff = Math.floor(Date.now() / 1000 - epochSeconds)
  if (diff < 0) return t('relative.justNow')
  if (diff < 60) return t('relative.secAgo', { n: diff })
  if (diff < 3600) return t('relative.minAgo', { n: Math.floor(diff / 60) })
  if (diff < 86400) return t('relative.hourAgo', { n: Math.floor(diff / 3600) })
  return t('relative.dayAgo', { n: Math.floor(diff / 86400) })
}
