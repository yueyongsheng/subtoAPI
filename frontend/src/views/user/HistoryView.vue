<script setup lang="ts">
import { nextTick, computed, ref, reactive, onMounted, onUnmounted, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { useRoute } from 'vue-router'
import AppLayout from '@/components/layout/AppLayout.vue'
import HistorySummary from './HistorySummary.vue'
import HistoryRecordEvents from '@/components/common/HistoryRecordEvents.vue'
import HistoryDiagnostic from '@/components/common/HistoryDiagnostic.vue'
import Select, { type SelectOption } from '@/components/common/Select.vue'
import BaseDialog from '@/components/common/BaseDialog.vue'
import Icon from '@/components/icons/Icon.vue'
import { useAuthStore } from '@/stores/auth'
import { useAppStore } from '@/stores/app'
import {
  historyApi,
  type HistoryPolicy,
  type HistoryFilter,
  type HistoryItem,
  type HistoryPage
} from '@/api/history'

const { t } = useI18n()
const route = useRoute()
const auth = useAuthStore()
const app = useAppStore()
const policy = ref<HistoryPolicy>()
const summarizing = ref(false)
let historyScroll = 0
function enterSummary() {
  historyScroll = window.scrollY
  summarizing.value = true
  void nextTick(() => window.scrollTo(0, 0))
}
function leaveSummary(revoked = false) {
  summarizing.value = false
  if (revoked) {
    clear()
    policy.value = undefined
    error.value = t('history.accessChanged')
  }
  void nextTick(() => window.scrollTo(0, historyScroll))
}
const beijingNow = () => Date.now() + 8 * 3600000
const day = (ms: number) => new Date(ms).toISOString().slice(0, 10)
const wholeDay = { from_time: '00:00', to_time: '23:59' }
function initial(days = 7) {
  const now = beijingNow()
  return {
    from: day(now - (days - 1) * 86400000),
    to: day(now),
    ...wholeDay,
    keyword: '',
    model: ''
  }
}
const draft = reactive({ ...initial(), key_id: Number(route.query.key) || 0 })
const key = computed(() => policy.value?.keys.find((k) => k.id === draft.key_id))
const filter = ref<HistoryFilter>()
const list = ref<HistoryPage>()
const selected = ref<HistoryItem>()
const detail = ref<HistoryPage>()
const detailPage = ref(1)
const full = ref(false)
const narrow = ref(false)
const loading = ref(false)
const reading = ref(false)
const saving = ref(false)
const error = ref('')
// Keep the per-key settings and the other-key notice available independently.
const showRecordingShortcuts = false
const showEvents = ref(false)
const otherChanges = computed(() => policy.value?.keys.filter(k =>
  k.owner && k.id !== key.value?.id && k.changed_by === 'admin' && k.changed_at
).sort((a, b) => Date.parse(b.changed_at!) - Date.parse(a.changed_at!))[0])
const modal = ref<'' | 'rename' | 'settings' | 'ctlPauseAll'>('')
const recordingKeys = computed(() => policy.value?.keys.filter(k => k.owner && k.recording) ?? [])
const name = ref('')
const formatSecond = (value: string) =>
  new Date(value).toLocaleString('sv-SE', { timeZone: 'Asia/Shanghai' })
const format = (value: string) => formatSecond(value).slice(0, 16)
const mib = (v: number) => (v / 1048576).toFixed(2)
const percent = (v: { used_bytes: number; quota_mib: number }) =>
  (100 * v.used_bytes) / 1048576 / v.quota_mib
const utilization = computed(() =>
  Math.max(
    key.value ? percent(key.value) : 0,
    key.value?.owner && policy.value ? percent(policy.value) : 0
  )
)
const guard = computed(() =>
  policy.value?.guard ? 'guard_' + policy.value.guard : utilization.value >= 100 ? 'full' : ''
)
const state = computed(() => (!key.value?.recording ? 'off' : guard.value ? 'paused' : 'on'))
const summary = computed(() => {
  const data = list.value
  if (!data) return []
  return [
    ['threads', data.total],
    ['turns', data.turns],
    ['requests', data.requests]
  ]
})
const updatedAt = ref('')
const unfinished = (status: string) => ['running', 'waiting', 'interrupted'].includes(status)
let job: AbortController | undefined
let expiry: ReturnType<typeof setTimeout> | undefined

// Options belong to the editable time window, independently of the submitted results.
const modelRange = computed(() => ({
  key_id: draft.key_id,
  from: draft.from,
  to: draft.to,
  from_time: draft.from_time,
  to_time: draft.to_time
}))
const models = ref<string[]>()
const modelLoading = ref(false)
const modelError = ref(false)
let modelJob: AbortController | undefined
const modelOptions = computed<SelectOption[]>(() => {
  const all = { value: '', label: t('history.all') }
  if (models.value?.length) return [all, ...models.value.map(value => ({ value, label: value }))]
  if (!models.value && !modelLoading.value && !modelError.value) return [all]
  const hint = modelLoading.value ? 'history.loading' : modelError.value ? 'history.modelsError' : 'history.noModels'
  return [all, { value: null, label: t(hint), disabled: true }]
})
function clearModels() {
  modelJob?.abort()
  models.value = undefined
  modelLoading.value = false
  modelError.value = false
}
watch(modelRange, clearModels, { flush: 'sync' })
async function loadModels() {
  if (!key.value || modelLoading.value || models.value) return
  const { signal } = (modelJob = new AbortController())
  modelLoading.value = true
  modelError.value = false
  try {
    const names = await historyApi.models(modelRange.value, signal)
    if (!signal.aborted) models.value = names
  } catch (e) {
    if (signal.aborted) return
    const status = (e as { status?: number }).status
    if (status === 401 || status === 403) failed(e)
    else modelError.value = true
  } finally {
    if (!signal.aborted) modelLoading.value = false
  }
}

function clearDetail() {
  detail.value = undefined
  selected.value = undefined
  reading.value = false
  modal.value = ''
  name.value = ''
}
function clear() {
  clearModels()
  job?.abort()
  clearTimeout(expiry)
  clearDetail()
  loading.value = false
  list.value = undefined
  updatedAt.value = ''
  error.value = ''
}
function failed(e: unknown) {
  const status = (e as { status?: number }).status
  if (status === 401 || status === 403) {
    clear()
    policy.value = undefined
  }
  error.value = (e as Error).message || t('history.error')
}

// Retain results in this component only. Expiry invalidates the snapshot locally,
// even after a background tab's timers have been suspended.
function checkExpiry() {
  clearTimeout(expiry)
  const visible = [...(list.value?.items || []), ...(detail.value?.items || [])]
  if (!visible.length) return
  const remaining = Math.min(...visible.map(i => Date.parse(i.expires))) - Date.now()
  if (!Number.isFinite(remaining) || remaining <= 0) {
    clear()
    error.value = t('history.expired')
    return
  }
  expiry = setTimeout(checkExpiry, Math.min(2147483647, remaining))
}

// An empty page after a deletion or expiry has no pager. Retry page one once.
async function searchPage(params: HistoryFilter, signal: AbortSignal) {
  const result = await historyApi.search(params, signal)
  if (!signal.aborted && params.page > 1 && !result.items.length) {
    return { data: await historyApi.search({ ...params, page: 1 }, signal), page: 1 }
  }
  return { data: result, page: params.page }
}
async function readTurns(
  params: HistoryFilter,
  row: HistoryItem,
  page: number,
  all: boolean,
  signal: AbortSignal
) {
  const request = { ...params, keyword: '', thread: row.thread, page }
  if (all) Object.assign(request, initial(31))
  const result = await searchPage(request, signal)
  const { data } = result
  // Older servers may still return intermediate tool steps during a rolling update.
  const items = data.items
    .filter(
      (item) =>
        item.status === 'unavailable' ||
        (unfinished(item.status) && (item.prompt || item.missing_prompt)) ||
        (['complete', 'truncated'].includes(item.status) && (item.prompt || item.missing_prompt) && item.answer)
    )
    .reverse()
  return { page: result.page, data: { ...data, items } }
}

async function open(row: HistoryItem, page = 1, all = false) {
  if (!filter.value || loading.value) return
  job?.abort()
  const { signal } = (job = new AbortController())
  clearDetail()
  selected.value = row
  full.value = all
  detailPage.value = page
  reading.value = true
  error.value = ''
  checkExpiry()
  try {
    const result = await readTurns(filter.value, row, page, all, signal)
    if (signal.aborted) return
    detailPage.value = result.page
    detail.value = result.data
    checkExpiry()
  } catch (e) {
    if (!signal.aborted) failed(e)
  } finally {
    if (!signal.aborted) reading.value = false
  }
}

// Refresh reuses the last submitted filters, never a half-edited search form.
function refresh() {
  return load(filter.value ? { ...filter.value } : { ...draft, page: 1 }, true)
}
function query(page?: number) {
  return load(page && filter.value ? { ...filter.value, page } : { ...draft, page: 1 }, false)
}
async function load(params: HistoryFilter, refreshCurrent: boolean): Promise<void> {
  const previous = refreshCurrent ? selected.value : undefined
  if (!refreshCurrent) clear()
  else clearModels()
  job?.abort()
  const { signal } = (job = new AbortController())
  loading.value = true
  error.value = ''
  try {
    if (refreshCurrent) {
      const prior = key.value
      const p = await historyApi.settings()
      if (signal.aborted) return
      policy.value = p
      if (!key.value && !previous && !filter.value) draft.key_id = p.keys[0]?.id || 0
      if (!key.value) {
        clear()
        filter.value = undefined
        error.value = t('history.accessChanged')
        return
      }
      params.key_id = key.value.id
      if (prior && (prior.generation !== key.value.generation || prior.owner !== key.value.owner)) {
        // A stale response must never be retained under a different grant.
        return load({ ...params, page: 1 }, false)
      }
    }
    if (!key.value) return
    filter.value = params
    const latest = await searchPage(params, signal)
    if (signal.aborted) return
    const row = latest.data.items.find(i => i.thread === previous?.thread) || latest.data.items[0]
    const same = row && row.thread === previous?.thread
    const page = same ? detailPage.value : 1
    const all = same ? full.value : false
    // Keep the existing DOM and scroll containers until both reads succeed.
    const turns = row && previous ? await readTurns(params, row, page, all, signal) : undefined
    if (signal.aborted) return
    filter.value = { ...params, page: latest.page }
    list.value = latest.data
    updatedAt.value = formatSecond(new Date().toISOString())
    if (!row) clearDetail()
    else if (turns) {
      selected.value = row
      detail.value = turns.data
      full.value = all
      detailPage.value = turns.page
    }
    loading.value = false
    checkExpiry()
    if (row && !previous && !signal.aborted) void open(row)
  } catch (e) {
    if (!signal.aborted) failed(e)
  } finally {
    if (!signal.aborted) loading.value = false
  }
}
function dialog(action: typeof modal.value) {
  name.value = action === 'rename' ? selected.value?.title || '' : ''
  modal.value = action
}
function toggleRange() {
  narrow.value = !narrow.value
  Object.assign(draft, wholeDay)
}
function reset() {
  narrow.value = false
  Object.assign(draft, initial())
  void query()
}
async function save(action: 'start' | 'settings' | 'ctlPauseAll' | 'rename' | '' = modal.value) {
  const active = key.value
  const row = selected.value
  const userId = auth.user?.id
  const sameAccount = () => key.value?.id === active?.id && auth.user?.id === userId
  if (saving.value || !active?.owner || !action) return
  if (action === 'start' && (active.recording || active.admin_locked || active.inactive || guard.value)) return
  if (action === 'settings' && !active.recording) return
  saving.value = true
  try {
    if (action === 'ctlPauseAll') {
      if (!recordingKeys.value.length) return
      const result = await historyApi.pauseOwned(recordingKeys.value)
      if (!sameAccount()) return
      policy.value = result
    } else if (action === 'settings' || action === 'start') {
      const result = await historyApi.toggle(active, action === 'start')
      if (!sameAccount()) return
      policy.value = result
    } else if (row && action === 'rename') {
      await historyApi.rename(active.id, row.thread, name.value.trim())
      if (!sameAccount()) return
    } else return
    app.showSuccess(t('history.confirmed'))
    modal.value = ''
    await refresh()
  } catch (e) {
    if (!sameAccount()) return
    modal.value = ''
    failed(e)
  } finally {
    saving.value = false
  }
}
watch(
  [() => auth.user?.id, () => auth.user?.conversation_history],
  () => {
    summarizing.value = false
    showEvents.value = false
    modal.value = ''
    clear()
    policy.value = undefined
    filter.value = undefined
    Object.assign(draft, initial(), { key_id: 0 })
    if (auth.user?.conversation_history) void refresh()
  }
)
onMounted(() => {
  void refresh()
  document.addEventListener('visibilitychange', checkExpiry)
})
onUnmounted(() => {
  clear()
  document.removeEventListener('visibilitychange', checkExpiry)
})
</script>

<template>
  <AppLayout>
    <HistorySummary v-if="summarizing && policy?.summary_enabled && filter" :filter="filter" :keys="policy.keys.filter(k => k.owner && k.allowed && !k.retired)" @back="leaveSummary()" @revoked="leaveSummary(true)" />
    <div v-show="!summarizing" class="history space-y-4 text-sm text-gray-800 dark:text-gray-100">
      <div
        v-if="error"
        role="alert"
        class="rounded-xl bg-red-50 p-4 text-red-700 dark:bg-red-950 dark:text-red-200"
      >
        {{ error }} <button class="underline" @click="refresh">{{ t('history.retry') }}</button>
      </div>
      <template v-if="policy && key">
        <section class="card space-y-4 p-4 sm:p-5">
          <div class="flex flex-wrap items-center justify-between gap-3">
            <div class="flex min-w-0 flex-wrap items-center gap-3">
              <label class="sr-only" for="history-key">{{ t('history.key') }}</label>
              <select
                id="history-key"
                :disabled="saving"
                v-model.number="draft.key_id"
                class="input max-w-full font-semibold sm:w-64"
                @change="reset"
              >
                <option v-for="k in policy.keys" :value="k.id" :key="k.id">
                  {{ k.name }} · #{{ k.id }}
                </option>
              </select>
              <span
                class="inline-flex items-center gap-1.5"
                :class="state === 'on' ? 'text-emerald-600 dark:text-emerald-400' : 'text-gray-500'"
                ><span class="h-2 w-2 rounded-full bg-current"></span>{{ t('history.' + state) }}</span
              >
              <span class="muted">{{ t('history.days', { n: key.retention_days }) }}</span>
            </div>
            <div class="flex flex-wrap items-center gap-4">
              <div>
                <p class="muted">
                  {{ t('history.storage', { used: mib(key.used_bytes), limit: key.quota_mib }) }}
                </p>
                <div class="mt-1.5 h-1 overflow-hidden rounded-full bg-gray-100 dark:bg-dark-600">
                  <div
                    class="h-full rounded-full"
                    :class="percent(key) >= policy.warn_percent ? 'bg-amber-500' : 'bg-primary-500'"
                    :style="{ width: Math.min(100, percent(key)) + '%' }"
                  ></div>
                </div>
              </div>
              <button
                v-if="key.owner && key.recording"
                :disabled="saving"
                class="btn btn-secondary"
                @click="dialog('settings')"
              >
                {{ t('history.settings') }}</button><span v-else-if="!key.owner" class="muted">{{
                t('history.readonly')
              }}</span>
              <template v-if="showRecordingShortcuts && key.owner">
                <button v-if="recordingKeys.length > 0" class="text-sm text-primary-600" data-testid="pause-owned" :disabled="saving || loading" @click="dialog('ctlPauseAll')">{{ t('history.ctlPauseAll') }}</button>
                <button class="text-sm text-primary-600" :disabled="saving" @click="showEvents = true">{{ t('history.ctlLog') }}</button>
              </template>
              <button v-if="policy.summary_enabled && key.owner && filter" class="btn btn-primary w-full gap-1.5 sm:w-auto" :disabled="saving || loading || reading" @click="enterSummary">
                <Icon name="sparkles" size="sm" />{{ t('history.aiSummary') }}
              </button>
            </div>
          </div>
          <div
            v-if="guard || utilization >= policy.warn_percent || key.issue"
            role="status"
            class="rounded-lg bg-amber-50 p-3 text-amber-800 dark:bg-amber-900/30 dark:text-amber-300"
          >
            {{ t('history.' + (guard || (utilization >= policy.warn_percent ? 'near' : 'issue'))) }}
          </div>
          <div v-if="key.owner && key.admin_locked" class="rounded-xl bg-gray-100 p-4 text-sm dark:bg-dark-700" data-testid="admin-closed">
            <strong>{{ t('history.ctlLocked') }} {{ key.changed_at && formatSecond(key.changed_at) }}</strong>
            <p class="mt-1">{{ t('history.ctlLockedHint') }}</p>
          </div>
          <div v-else-if="key.owner && !key.recording" class="rounded-xl bg-primary-50 p-4 dark:bg-primary-900/20">
            <h3 class="font-semibold">{{ t(key.consented_at ? 'history.restart' : 'history.pendingConsent') }}</h3>
            <p class="mt-1 text-xs leading-relaxed">
              {{ t('history.notice', { n: key.retention_days }) }}
              {{ key.viewer_id ? t('history.shared', { id: key.viewer_id }) : t('history.exclusive') }}
              {{ t('history.consent') }}
            </p>
            <button class="btn btn-primary mt-3" :disabled="saving || !!guard || key.inactive" @click="save('start')">
              {{ t('history.acceptStart') }}
            </button>
          </div>
          <p v-else-if="key.owner && key.admin_started" class="rounded-lg bg-primary-50 p-3 text-sm dark:bg-primary-900/20">{{ key.changed_at ? t('history.ctlOnNotice', { time: formatSecond(key.changed_at), name: key.name }) : t('history.startedByAdmin') }}</p>
          <button v-if="otherChanges?.changed_at" type="button" class="block w-full break-all text-left text-xs text-primary-700 dark:text-primary-300" @click="showEvents = true">
            {{ t('history.ctlElse', { time: formatSecond(otherChanges.changed_at), action: t(otherChanges.admin_locked ? 'history.ctlClose' : 'history.ctlStart'), name: otherChanges.name }) }} ›
          </button>
          <HistoryRecordEvents v-if="showEvents && (key.owner || otherChanges)" @close="showEvents = false" />
          <form class="space-y-3" @submit.prevent="query()">
            <div class="grid grid-cols-2 items-end gap-3 lg:grid-cols-[1fr_1fr_1.1fr_1.5fr_auto]">
              <label
                >{{ t('history.from')
                }}<input class="input mt-1" type="date" v-model="draft.from" required :max="draft.to"
              /></label>
              <label
                >{{ t('history.to')
                }}<input
                  class="input mt-1"
                  type="date"
                  v-model="draft.to"
                  required
                  :min="draft.from"
                  :max="day(beijingNow())"
              /></label>
              <div class="min-w-0">
                <label for="history-model">{{ t('history.model') }}</label>
                <Select
                  id="history-model"
                  v-model="draft.model"
                  class="mt-1"
                  :aria-label="t('history.model')"
                  :placeholder="draft.model || t('history.all')"
                  :options="modelOptions"
                  :loading="modelLoading"
                  :disabled="loading"
                  searchable
                  @open="loadModels"
                />
              </div>
              <label
                >{{ t('history.keyword')
                }}<input
                  class="input mt-1"
                  v-model.trim="draft.keyword"
                  type="search"
                  :placeholder="t('history.searchHint')"
                  maxlength="80"
                  autocomplete="off"
              /></label>
              <div class="col-span-2 flex gap-2 lg:col-span-1">
                <button class="btn btn-primary grow" :disabled="loading">{{ t('history.find') }}</button
                ><button class="btn btn-secondary" type="button" @click="reset">
                  {{ t('history.reset') }}
                </button>
              </div>
            </div>
            <div class="flex flex-wrap items-center gap-2">
              <button
                type="button"
                class="link text-xs"
                @click="toggleRange"
              >
                {{ t('history.range') }}
              </button>
              <template v-if="narrow"
                ><input
                  class="input w-32"
                  type="time"
                  :aria-label="t('history.from')"
                  v-model="draft.from_time" />–<input
                  class="input w-32"
                  type="time"
                  :aria-label="t('history.to')"
                  v-model="draft.to_time"
              /></template>
              <span class="muted">{{ t('history.hours') }}</span>
            </div>
          </form>
        </section>
        <div v-if="list" class="card flex flex-wrap items-center gap-4 p-4 sm:px-5" :aria-busy="loading">
          <div class="grid flex-1 basis-full grid-cols-3 gap-2 sm:basis-80">
            <div v-for="[label, value] in summary" :key="label">
              <p class="muted">{{ t('history.' + label) }}</p>
              <p class="mt-1 text-lg font-semibold tabular-nums">{{ value }}</p>
            </div>
          </div>
          <div class="flex w-full items-center justify-between gap-2 sm:w-auto sm:gap-3">
            <span class="muted tabular-nums" role="status">{{ t('history.updated', { time: updatedAt }) }}</span>
            <button
              class="btn btn-secondary shrink-0 gap-2"
              type="button"
              :disabled="loading || reading || saving"
              @click="refresh"
            >
              <Icon name="refresh" size="sm" :class="{ 'animate-spin': loading }" />
              {{ t('history.refresh') }}
            </button>
          </div>
        </div>
        <div class="flex flex-wrap items-center justify-between gap-2">
          <span class="muted">{{ t('history.info') }}</span>
          <RouterLink
            v-if="key.owner"
            class="link text-xs"
            :to="{ path: '/usage', query: { historyKey: key.id, from: filter?.from, to: filter?.to } }"
            >{{ t('history.openUsage') }} ↗</RouterLink
          >
        </div>
        <section
          v-if="key.owner && list?.unlinked_requests && list.last_request_at"
          class="card space-y-2 px-5 py-4 text-sm"
          role="status"
        >
          <div class="flex flex-wrap items-center justify-between gap-2">
            <h3 class="font-semibold">{{ t('history.unlinked', { n: list.unlinked_requests }) }}</h3>
            <span class="muted">{{ t('history.lastUse', { time: format(list.last_request_at) }) }}</span>
          </div>
          <p v-if="key.recording && key.consented_at && list.before_recording_requests" class="muted">
            {{
              t('history.recordingWindow', {
                time: formatSecond(key.consented_at),
                before: list.before_recording_requests,
                after: list.unlinked_requests - list.before_recording_requests
              })
            }}
          </p>
          <HistoryDiagnostic v-if="list.diagnostic" :value="list.diagnostic" />
          <p v-if="!list.total && list.before_recording_requests !== list.unlinked_requests" class="muted">
            {{ t(key.recording && list.diagnostic?.reason === 'before_recording' ? 'history.newTurnHint' : 'history.noArchivedText') }}
          </p>
        </section>
        <div v-else-if="list && !list.total" class="card p-10 text-center">
          <Icon name="chatBubble" class="mx-auto mb-3 text-primary-500" size="lg" />
          <h3 class="font-semibold">{{ t('history.missing') }}</h3>
          <p class="muted mt-1">{{ t('history.empty') }}</p>
        </div>
        <div
          v-if="list?.total && filter"
          class="card grid min-w-0 overflow-hidden lg:grid-cols-[minmax(16rem,30%)_minmax(0,1fr)]"
        >
          <aside class="min-w-0 border-b border-gray-200 dark:border-dark-600 lg:border-b-0 lg:border-r">
            <h2 class="px-4 py-4 font-semibold">
              {{ t('history.threads') }} <span class="muted">{{ list.total }}</span>
            </h2>
            <div class="max-h-64 overflow-y-auto lg:max-h-[65vh]">
              <button
                v-for="item in list.items"
                :key="item.thread"
                type="button"
                class="block w-full border-l-2 px-4 py-3 text-left"
                :class="
                  item.thread === selected?.thread
                    ? 'border-primary-500 bg-primary-50 dark:bg-primary-900/20'
                    : 'border-transparent hover:bg-gray-50 dark:hover:bg-dark-700'
                "
                :aria-pressed="item.thread === selected?.thread"
                @click="open(item)"
              >
                <strong class="line-clamp-2 break-words font-medium">{{ item.title || t('history.resumed') }}</strong>
                <p class="muted mt-1.5">{{ format(item.at).slice(5) }}</p>
                <p class="muted mt-1">
                  {{ t('history.detail', { turns: item.turns, requests: item.requests }) }}
                  <span v-if="item.ungrouped || item.status !== 'complete'" class="text-amber-600"
                    >· {{ t('history.' + (item.ungrouped && !unfinished(item.status) ? 'ungrouped' : item.status)) }}</span
                  >
                </p>
              </button>
            </div>
            <div v-if="list.total > 20" class="pager">
              <button :disabled="filter.page <= 1" @click="query(filter.page - 1)">
                {{ t('history.newer') }}</button
              >{{ filter.page }} / {{ Math.ceil(list.total / 20)
              }}<button :disabled="filter.page * 20 >= list.total" @click="query(filter.page + 1)">
                {{ t('history.older') }}
              </button>
            </div>
          </aside>
          <section v-if="selected" class="min-w-0">
            <div
              class="flex flex-wrap items-center justify-between gap-3 border-b border-gray-100 px-5 py-4 dark:border-dark-600"
            >
              <div class="min-w-0">
                <h2 class="break-words font-semibold">{{ selected.title || t('history.resumed') }}</h2>
                <p v-if="key.owner" class="muted mt-1">{{ t('history.threadRef', { id: selected.thread.slice(0, 12) }) }} · {{ t('history.askAdmin') }}</p>
              </div>
              <div v-if="key.owner" class="flex gap-3 text-xs">
                <button
                  class="link"
                  @click="dialog('rename')"
                >
                  {{ t('history.rename') }}</button>
              </div>
            </div>
            <div class="px-5 pt-3 text-xs">
              <button class="link" @click="open(selected, 1, !full)">
                {{ t(full ? 'history.matched' : 'history.context') }}
              </button>
              <p v-if="full" class="muted mt-1">{{ t('history.contextHint') }}</p>
            </div>
            <p v-if="reading" class="muted p-5" role="status">{{ t('history.loading') }}</p>
            <template v-if="detail">
              <div v-if="detail.total > 20" class="pager">
                <button
                  :disabled="detailPage * 20 >= detail.total"
                  @click="open(selected, detailPage + 1, full)"
                >
                  {{ t('history.older') }}</button
                >{{ detailPage }} / {{ Math.ceil(detail.total / 20)
                }}<button :disabled="detailPage <= 1" @click="open(selected, detailPage - 1, full)">
                  {{ t('history.newer') }}
                </button>
              </div>
              <div
                class="max-h-[65vh] divide-y divide-gray-100 overflow-y-auto px-5 dark:divide-dark-600"
                :key="selected.thread + detailPage"
              >
                <article v-for="item in detail.items" :key="item.id" class="space-y-3 py-5">
                  <div class="muted flex flex-wrap items-center gap-x-3 gap-y-1">
                    <time>{{ format(item.at) }}</time
                    ><span class="break-all">{{ item.model }}</span
                    ><span
                      >{{ t('history.requests') }} {{ item.requests }}</span
                    >
                    <span v-if="item.pending">{{ t('history.linking', { n: item.pending }) }}</span><span
                      v-if="item.status !== 'complete' && !unfinished(item.status)"
                      class="text-amber-600"
                      >{{ t('history.' + item.status) }}</span
                    >
                  </div>
                  <p v-if="item.missing_prompt" class="rounded-xl bg-gray-50 px-4 py-3 text-sm text-gray-600 dark:bg-dark-700 dark:text-gray-300">
                    {{ t('history.missingPrompt') }}
                  </p>
                  <div
                    v-if="item.prompt"
                    class="rounded-xl bg-primary-50 px-4 py-3 dark:bg-primary-900/20"
                  >
                    <h3 class="mb-1 text-xs font-semibold text-primary-700 dark:text-primary-300">
                      {{ t('history.question') }}
                    </h3>
                    <p class="text-body">{{ item.prompt }}</p>
                  </div>
                  <div v-if="unfinished(item.status)" role="status" class="flex flex-wrap items-center gap-2 px-4">
                    <span class="inline-flex items-center gap-1.5 rounded-full bg-amber-50 px-2.5 py-1 text-xs font-medium text-amber-800 dark:bg-amber-900/30 dark:text-amber-300">
                      <span class="h-1.5 w-1.5 rounded-full bg-current" aria-hidden="true"></span>
                      {{ t('history.' + item.status) }}
                    </span>
                    <span class="muted">{{ t('history.' + item.status + 'Hint') }}</span>
                  </div>
                  <div v-else-if="item.status !== 'unavailable'" class="px-4">
                    <h3 class="mb-1 text-xs font-semibold text-emerald-700 dark:text-emerald-400">
                      {{ t('history.reply') }}
                    </h3>
                    <p class="text-body">{{ item.answer }}</p>
                  </div>
                  <p class="muted text-right">
                    {{ t('history.expires', { time: format(item.expires) }) }}
                  </p>
                </article>
              </div>
            </template>
          </section>
        </div>
        <BaseDialog
          v-if="modal"
          :show="true"
          :title="t('history.' + modal)"
          @close="dialog('')"
        >
          <form id="history-confirm" @submit.prevent="save()" class="space-y-4 leading-relaxed">
            <p v-if="modal === 'ctlPauseAll'">{{ t('history.ctlPauseHint', { n: recordingKeys.length }) }}</p>
            <strong v-else class="break-words">{{ modal === 'settings' ? key.name : selected?.title }}</strong>
            <input
              v-if="modal === 'rename'"
              v-model="name"
              class="input"
              maxlength="80"
              required
              :aria-label="t('history.rename')"
              autocomplete="off"
            />
            <template v-else>
              <p v-if="modal === 'settings'">
                {{ t('history.notice', { n: key.retention_days }) }}
                {{ key.viewer_id ? t('history.shared', { id: key.viewer_id }) : t('history.exclusive') }}
              </p>
              <p>{{ t('history.stopping') }}</p>
              <p class="muted">
                {{ t('history.ownerQuota') }} ·
                {{ t('history.storage', { used: mib(policy.used_bytes), limit: policy.quota_mib }) }}
              </p>
            </template>
          </form>
          <template #footer
            ><button
              class="btn btn-secondary"
              @click="dialog('')"
            >
              {{ t('history.cancel') }}
            </button>
            <button
              type="submit"
              form="history-confirm"
              class="btn btn-primary"
              :disabled="saving || (modal === 'rename' && !name.trim())"
            >
              {{ t(modal === 'ctlPauseAll' ? 'history.ctlPauseAll' : modal === 'settings' ? 'history.stop' : 'history.save') }}
            </button>
          </template>
        </BaseDialog>
      </template>
      <p v-if="loading && !list" class="card muted p-6 text-center" role="status">{{ t('history.loading') }}</p>
    </div>
  </AppLayout>
</template>
<style scoped>
.muted {
  @apply text-xs leading-relaxed text-gray-500 dark:text-gray-400;
}
.link,
.pager button {
  @apply font-medium text-primary-700 hover:underline dark:text-primary-300;
}
.pager {
  @apply flex items-center justify-between gap-2 px-5 py-3 text-xs;
}
.pager button:disabled {
  @apply cursor-default text-gray-400 no-underline;
}
.text-body {
  white-space: pre-wrap;
  overflow-wrap: anywhere;
  line-height: 1.8;
}
.history label,
.history .input {
  min-width: 0;
}
</style>
