import { computed, ref, watch, type Ref } from 'vue'
import { historyApi, type HistoryKey, type RecordAccount } from '@/api/history'

export type PlatformFilters = {
  query: string
  status: '' | 'paused' | 'startable' | 'on' | 'off'
  page: number
}

export function matchesEntry(id: number, label: string | undefined, query: string) {
  const text = query.trim().toLowerCase()
  if (text.startsWith('#')) return String(id) === text.slice(1).trim()
  return !text || String(id).includes(text) || !!label?.toLowerCase().includes(text)
}

export function matchesAccount(account: RecordAccount, filters: PlatformFilters) {
  if (!matchesEntry(account.user_id, account.email, filters.query)) return false
  switch (filters.status) {
    case 'paused': return account.paused > 0
    case 'startable': return account.startable > 0
    case 'on': return account.total > 0 && account.recording === account.total
    case 'off': return account.total > 0 && account.recording === 0
    default: return true
  }
}

// Only read enrolled accounts. Never retain or reuse the overview's action token.
export function useManagedAccounts() {
  const accounts = ref<RecordAccount[]>([])
  const loading = ref(false)
  const failed = ref(false)
  let loaded = false
  async function load() {
    if (loaded || loading.value) return
    loading.value = true
    failed.value = false
    try {
      const overview = await historyApi.recordPreview({ scope: 'platform', action: 'start' })
      accounts.value = overview.accounts ?? []
      loaded = true
    } catch {
      failed.value = true
    } finally {
      loading.value = false
    }
  }
  return { accounts, loading, failed, load }
}

export function useHistoryPage<T>(rows: Ref<T[]>, size: number, requested = ref(1)) {
  const pages = computed(() => Math.max(1, Math.ceil(rows.value.length / size)))
  const page = computed({
    get: () => Math.min(requested.value, pages.value),
    set: (n: number) => { requested.value = Math.max(1, Math.min(n, pages.value)) }
  })
  const visible = computed(() => rows.value.slice((page.value - 1) * size, page.value * size))
  return { page, pages, visible }
}

export function useHistoryKeys(keys: Ref<HistoryKey[]>, size: number) {
  const query = ref('')
  const filtered = computed(() => keys.value.filter(k => matchesEntry(k.id, k.name, query.value)))
  const list = useHistoryPage(filtered, size)
  watch(query, () => { list.page.value = 1 })
  return { query, filtered, ...list }
}
