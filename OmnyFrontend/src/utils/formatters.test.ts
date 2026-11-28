import { describe, expect, it } from 'vitest'
import { formatBytes, formatMetricValue, formatUptime } from './formatters'

describe('formatBytes', () => {
  it('форматирует байты в KB/MB/GB', () => {
    expect(formatBytes(0)).toBe('0 B')
    expect(formatBytes(1024)).toBe('1.0 KB')
    expect(formatBytes(1024 * 1024)).toBe('1.0 MB')
    expect(formatBytes(1024 * 1024 * 1024)).toBe('1.0 GB')
  })

  it('возвращает — для некорректных значений', () => {
    expect(formatBytes(-1)).toBe('—')
    expect(formatBytes(NaN)).toBe('—')
  })
})

describe('formatUptime', () => {
  it('форматирует секунды в длительность', () => {
    expect(formatUptime(45)).toBe('45s')
    expect(formatUptime(3600)).toBe('1h 00m')
    expect(formatUptime(18 * 86400 + 4 * 3600)).toBe('18d 04h')
  })
})

describe('formatMetricValue', () => {
  it('форматирует память в байты', () => {
    expect(formatMetricValue('1073741824', 'vm.memory.size[total]')).toBe('1.0 GB')
  })

  it('форматирует проценты', () => {
    expect(formatMetricValue('42.5', 'vm.memory.size[pused]')).toBe('42.5%')
    expect(formatMetricValue('12.3', 'system.cpu.util')).toBe('12.3%')
  })

  it('форматирует uptime', () => {
    expect(formatMetricValue('3600', 'system.uptime')).toBe('1h 00m')
  })

  it('возвращает значение как есть для неизвестных ключей', () => {
    expect(formatMetricValue('hello', 'custom.metric')).toBe('hello')
  })
})
