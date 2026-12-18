import type { BillingRateCheck } from '@/api/admin/accounts'
import type { AdminGroup } from '@/types'

export type RateObservation = BillingRateCheck & { rate: number; previous?: number }
export type RateHistory = Record<number, number>

export function isRate(value: unknown): value is number {
  return typeof value === 'number' && Number.isFinite(value) && value >= 0
}

// Normalize floating-point noise so e.g. 0.14 × 10 does not flag a 1.4 group.
export function compareRate(row: RateObservation, groups: Map<number, AdminGroup>, factor: number) {
  const threshold = Number((row.rate * factor).toPrecision(12))
  const bindings = [...new Set(row.group_ids ?? [])]
    .map(id => groups.get(id))
    .filter((group): group is AdminGroup => !!group && group.status === 'active' && isRate(group.rate_multiplier))
    .sort((a, b) => a.rate_multiplier - b.rate_multiplier || a.id - b.id)
  const risk = bindings.filter(group => group.rate_multiplier < threshold)
  const changed = isRate(row.previous) && row.previous !== row.rate
  const delta = changed && row.previous ? (row.rate / row.previous - 1) * 100 : null
  return { ...row, threshold, bindings, risk, changed, delta }
}

export function readRateHistory(key: string): RateHistory {
  try {
    const saved = JSON.parse(localStorage.getItem(key) ?? '{}')
    return saved && typeof saved === 'object' && !Array.isArray(saved) ? saved : {}
  } catch {
    return {}
  }
}

export function saveRateSetting(key: string, value: RateHistory | number) {
  try {
    localStorage.setItem(key, JSON.stringify(value))
  } catch {
    // A blocked or full browser store must not prevent a live check.
  }
}
