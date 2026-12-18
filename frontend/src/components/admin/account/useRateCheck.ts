import { computed, onBeforeUnmount, ref, watch } from 'vue'
import { adminAPI } from '@/api/admin'
import { compareRate, isRate, readRateHistory, saveRateSetting, type RateObservation } from './rateCheck'
import type { Account, AdminGroup } from '@/types'

// Two waves of four probes fit within the request timeout, even on slow upstreams.
const batchSize = 8

export function useRateCheck(userId: number, setGroups: (groups: AdminGroup[]) => void) {
  const key = `account-rate-check:v1:` + userId
  const factorKey = key + ':factor'
  let savedFactor = 10
  try {
    const value = Number(localStorage.getItem(factorKey))
    if (value > 0 && Number.isFinite(value)) savedFactor = value
  } catch { /* Local preferences are optional. */ }
  const factor = ref<number | ''>(savedFactor)
  const validFactor = computed(() => isRate(factor.value) && factor.value > 0)
  watch(factor, value => {
    if (isRate(value) && value > 0) saveRateSetting(factorKey, value)
  })
  const groups = ref<AdminGroup[]>([])
  const observations = ref<RateObservation[]>([])
  const rows = computed(() => {
    const byId = new Map(groups.value.map(group => [group.id, group]))
    return observations.value.map(row => compareRate(row, byId, Number(factor.value)))
      .sort((a, b) => Number(!!b.risk.length) - Number(!!a.risk.length) || Number(b.changed) - Number(a.changed) || a.account_id - b.account_id)
  })
  const busy = ref(false)
  const error = ref(false)
  const failed = ref(0)
  const skipped = ref(0)
  const unsupported = ref(0)
  const total = ref(0)
  const done = ref(0)
  const checkedAt = ref<Date>()
  let controller: AbortController | undefined
  onBeforeUnmount(() => controller?.abort())

  async function run() {
    if (busy.value) return
    busy.value = true
    error.value = false
    failed.value = skipped.value = unsupported.value = total.value = done.value = 0
    checkedAt.value = undefined
    observations.value = []
    controller = new AbortController()
    const { signal } = controller
    const history = readRateHistory(key)
    try {
      const freshGroups = await adminAPI.groups.getAll()
      if (signal.aborted) return
      groups.value = freshGroups
      setGroups(freshGroups)
      const ids = new Set<number>()
      // The rates index only returns IDs and snapshots. Never reuse old rates for risk decisions.
      for (let page = 1; ; page++) {
        const { data } = await adminAPI.accounts.getUpstreamBillingRatesWithEtag(page, 100, {
          type: 'apikey', status: 'active', sort_by: 'id', sort_order: 'asc'
        }, { signal })
        if (signal.aborted) return
        if (!data || data.page_size <= 0) throw new Error('Missing account index')
        for (const item of data.items) ids.add(item.account_id)
        if (page * data.page_size >= data.total) break
        if (!data.items.length) throw new Error('Incomplete account index')
      }
      const targets = [...ids]
      total.value = targets.length
      for (let offset = 0; offset < targets.length; offset += batchSize) {
        const batch = targets.slice(offset, offset + batchSize)
        try {
          const results = await adminAPI.accounts.checkBillingRates(batch, signal)
          if (signal.aborted) return
          const byId = new Map(results.map(result => [result.account_id, result]))
          for (const id of batch) {
            const result = byId.get(id)
            if (result?.status === 'unsupported') unsupported.value++
            else if (result?.status === 'skipped') skipped.value++
            else if (result?.status === 'ok' && isRate(result.rate)) {
              const previous = history[id]
              observations.value.push({ ...result, rate: result.rate, previous: isRate(previous) ? previous : undefined })
            } else failed.value++
          }
        } catch {
          if (signal.aborted) return
          failed.value += batch.length
        }
        done.value += batch.length
      }
      // Commit only completed runs. Failed accounts retain their last successful comparison.
      for (const row of observations.value) history[row.account_id] = row.rate
      saveRateSetting(key, history)
      checkedAt.value = new Date()
    } catch {
      if (!signal.aborted) error.value = true
    } finally {
      busy.value = false
    }
  }

  function updateGroup(updated: AdminGroup) {
    groups.value = groups.value.map(group => group.id === updated.id ? updated : group).filter(group => group.status === 'active')
    setGroups(groups.value)
  }

  function updateAccount(account: Account) {
    const row = observations.value.find(row => row.account_id === account.id)
    if (!row) return
    if (!account.schedulable || account.status !== 'active' || account.type !== 'apikey') {
      observations.value = observations.value.filter(item => item.account_id !== account.id)
      skipped.value++
      return
    }
    row.name = account.name
    row.group_ids = account.group_ids ?? account.groups?.map(group => group.id) ?? []
  }

  return { factor, validFactor, busy, error, done, total, failed, skipped, unsupported, checkedAt, rows, run, updateGroup, updateAccount }
}
