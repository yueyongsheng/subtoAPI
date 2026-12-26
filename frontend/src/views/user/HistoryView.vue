<script setup lang="ts">
import { computed, ref, reactive, onMounted, onUnmounted, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { useRoute } from 'vue-router'
import AppLayout from '@/components/layout/AppLayout.vue'
import HistoryDiagnostic from '@/components/common/HistoryDiagnostic.vue'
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
const today = () => new Date(Date.now() + 8 * 3600000).toISOString().slice(0, 10)
const initial = () => ({
  from: today(),
  to: today(),
  from_time: '',
  to_time: '',
  keyword: '',
  model: ''
})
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
const modal = ref<'' | 'rename' | 'settings'>('')
const name = ref('')
const money = (n: number) => '$' + n.toFixed(8).replace(/0{1,6}$/, '')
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
    ['requests', data.requests],
    ['cost', money(data.cost)],
    ...(data.other_cost === undefined ? [] : [['other', money(data.other_cost)]])
  ]
})
let listJob: AbortController | undefined
let readJob: AbortController | undefined
let revision = 0
let expiry: ReturnType<typeof setTimeout> | undefined
let poll: ReturnType<typeof setTimeout> | undefined
const unfinished = (status: string) => ['running', 'waiting', 'interrupted'].includes(status)
function clearDetail() {
  clearTimeout(poll)
  readJob?.abort()
  clearTimeout(expiry)
  detail.value = undefined
  selected.value = undefined
  reading.value = false
  modal.value = ''
  name.value = ''
}
function clear() {
  revision++
  listJob?.abort()
  loading.value = false
  clearDetail()
  list.value = undefined
  error.value = ''
}
function failed(e: unknown) {
  if ((e as { status?: number }).status === 403) {
    clear()
    policy.value = undefined
  }
  error.value = (e as Error).message || t('history.error')
}
async function refresh() {
  clear()
  const stamp = revision
  loading.value = true
  try {
    const p = await historyApi.settings()
    if (stamp !== revision) return
    policy.value = p
    if (!key.value) draft.key_id = p.keys[0]?.id || 0
    if (key.value) await query()
  } catch (e) {
    if (stamp === revision) failed(e)
  } finally {
    if (stamp === revision) loading.value = false
  }
}
async function query(page = 1, keep = '') {
  const params = page === 1 && !keep ? { ...draft, page } : { ...filter.value!, page }
  clear()
  if (!key.value) return
  filter.value = params
  loading.value = true
  const job = (listJob = new AbortController())
  try {
    const result = await historyApi.search(params, job.signal)
    if (job.signal.aborted) return
    list.value = result
    const item = result.items.find((x) => x.thread === keep) || result.items[0]
    if (item) void open(item)
    else scheduleEmpty(job)
  } catch (e) {
    if (!job.signal.aborted) failed(e)
  } finally {
    if (!job.signal.aborted) loading.value = false
  }
}
async function open(row: HistoryItem, page = 1, all = false) {
  if (!filter.value) return
  clearDetail()
  selected.value = row
  full.value = all
  detailPage.value = page
  reading.value = true
  error.value = ''
  const job = (readJob = new AbortController())
  const params = { ...filter.value, keyword: '', thread: row.thread, page }
  if (all)
    Object.assign(params, initial(), {
      from: new Date(Date.now() + 8 * 3600000 - 30 * 86400000).toISOString().slice(0, 10)
    })
  try {
    const data = await historyApi.search(params, job.signal)
    if (job.signal.aborted) return
    // Older servers may still return intermediate tool steps during a rolling update.
    data.items = data.items
      .filter(
        (item) =>
          item.status === 'unavailable' ||
          (unfinished(item.status) && (item.prompt || item.missing_prompt)) ||
          (['complete', 'truncated'].includes(item.status) && (item.prompt || item.missing_prompt) && item.answer)
      )
      .reverse()
    detail.value = data
    if (data.items.length) {
      const nextExpiry = Math.min(...data.items.map((i) => Date.parse(i.expires))) - Date.now()
      expiry = setTimeout(() => void refresh(), Math.max(1000, Math.min(2147483647, nextExpiry)))
    }
  } catch (e) {
    if (!job.signal.aborted) failed(e)
  } finally {
    if (!job.signal.aborted) {
      reading.value = false
      scheduleUpdate(job)
    }
  }
}
// Watch today's empty first page without fetching or decrypting old messages.
function watchToday() {
  const f = filter.value
  return !!(
    f && f.page === 1 && !f.keyword && !f.to_time && f.to === today() &&
    f.key_id === key.value?.id && key.value.recording && !guard.value
  )
}
function watchEmpty() {
  return watchToday() && list.value?.total === 0
}
function scheduleEmpty(job: AbortController) {
  clearTimeout(poll)
  if (job.signal.aborted || !watchEmpty()) return
  poll = setTimeout(async () => {
    if (job.signal.aborted || !watchEmpty() || !filter.value) return
    if (document.visibilityState === 'hidden' || modal.value || saving.value) {
      scheduleEmpty(job)
      return
    }
    try {
      const result = await historyApi.search({ ...filter.value }, job.signal)
      if (job.signal.aborted || modal.value || saving.value || !watchEmpty()) return
      list.value = result
      if (result.items.length) void open(result.items[0])
    } catch (e) {
      if (!job.signal.aborted && (e as { status?: number }).status === 403) failed(e)
    } finally {
      if (!job.signal.aborted && watchEmpty()) scheduleEmpty(job)
    }
  }, 30000)
}
// Interrupted streams can resume on the same turn. Keep today's visible
// list current, without reloading unchanged answers from object storage.
function scheduleUpdate(job: AbortController) {
  clearTimeout(poll)
  if (
    job.signal.aborted ||
    !list.value ||
    (!watchToday() && !list.value.items.some((i) => ['running', 'waiting'].includes(i.status)))
  ) return
  const active = list.value.items.some((i) =>
    i.status === 'running' || (i.status === 'interrupted' && Date.parse(i.at) >= Date.now() - 120000)
  )
  const delay = active ? 30000 : 120000
  poll = setTimeout(async () => {
    if (job.signal.aborted || !filter.value || !selected.value) return
    if (document.visibilityState === 'hidden' || modal.value || saving.value) {
      scheduleUpdate(job)
      return
    }
    try {
      // Avoid repeated full-text decryption during a keyword search.
      const params = { ...filter.value }
      if (params.keyword) {
        params.keyword = ''
        params.thread = selected.value.thread
        params.page = detailPage.value
        const detailResult = await historyApi.search(params, job.signal)
        if (!job.signal.aborted && !modal.value && !saving.value && detailResult.items.some(
          (i) => detail.value?.items.some((old) => old.id === i.id && old.status !== i.status)
        )) void query(filter.value!.page, selected.value!.thread)
        return
      }
      const result = await historyApi.search(params, job.signal)
      if (job.signal.aborted) return
      if (modal.value || saving.value) return
      const prev = selected.value
      const next = result.items.find((i) => i.thread === prev.thread)
      list.value = result
      if (!next) {
        clearDetail()
        if (result.items.length) void open(result.items[0])
        else if (listJob) scheduleEmpty(listJob)
      } else {
        selected.value = next
        if (
          prev.status !== next.status ||
          prev.open_turns !== next.open_turns ||
          prev.turns !== next.turns ||
          prev.id !== next.id
        ) {
          void open(next, detailPage.value, full.value)
        } else if (!full.value && next.turns === 1 && detail.value?.items[0]?.id === next.id) {
          Object.assign(detail.value.items[0], next)
        }
      }
    } catch (e) {
      if (!job.signal.aborted && (e as { status?: number }).status === 403) failed(e)
    } finally {
      if (!job.signal.aborted) scheduleUpdate(job)
    }
  }, delay)
}
function dialog(action: typeof modal.value) {
  name.value = action === 'rename' ? selected.value?.title || '' : ''
  modal.value = action
}
function toggleRange() {
  narrow.value = !narrow.value
  draft.from_time = ''
  draft.to_time = ''
}
function reset() {
  narrow.value = false
  Object.assign(draft, initial())
  void query()
}
async function save(action: 'start' | 'settings' | 'rename' | '' = modal.value) {
  const active = key.value
  const row = selected.value
  if (saving.value || !active?.owner || !action) return
  if (action === 'start' && (active.recording || guard.value)) return
  if (action === 'settings' && !active.recording) return
  saving.value = true
  try {
    if (action === 'settings' || action === 'start') policy.value = await historyApi.toggle(active, action === 'start')
    else if (row && action === 'rename')
      await historyApi.rename(active.id, row.thread, name.value.trim())
    else return
    app.showSuccess(t('history.confirmed'))
    modal.value = ''
    if (action === 'rename') await query(filter.value?.page || 1, row?.thread)
    else await refresh()
  } catch (e) {
    modal.value = ''
    failed(e)
  } finally {
    saving.value = false
  }
}
function onVisible() {
  if (document.visibilityState === 'visible' && policy.value && !modal.value) void refresh()
}
watch(
  [() => auth.user?.id, () => auth.user?.conversation_history],
  () => {
    clear()
    policy.value = undefined
    if (auth.user?.conversation_history) void refresh()
  }
)
onMounted(() => {
  void refresh()
  document.addEventListener('visibilitychange', onVisible)
})
onUnmounted(() => {
  clear()
  document.removeEventListener('visibilitychange', onVisible)
})
</script>

<template>
  <AppLayout>
    <div class="history space-y-4 text-sm text-gray-800 dark:text-gray-100">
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
            </div>
          </div>
          <div
            v-if="guard || utilization >= policy.warn_percent || key.issue"
            role="status"
            class="rounded-lg bg-amber-50 p-3 text-amber-800 dark:bg-amber-900/30 dark:text-amber-300"
          >
            {{ t('history.' + (guard || (utilization >= policy.warn_percent ? 'near' : 'issue'))) }}
          </div>
          <div v-if="key.owner && !key.recording" class="rounded-xl bg-primary-50 p-4 dark:bg-primary-900/20">
            <h3 class="font-semibold">{{ t(key.consented_at ? 'history.restart' : 'history.pendingConsent') }}</h3>
            <p class="mt-1 text-xs leading-relaxed">
              {{ t('history.notice', { n: key.retention_days }) }}
              {{ key.viewer_id ? t('history.shared', { id: key.viewer_id }) : t('history.exclusive') }}
              {{ t('history.consent') }}
            </p>
            <button class="btn btn-primary mt-3" :disabled="saving || !!guard" @click="save('start')">
              {{ t('history.acceptStart') }}
            </button>
          </div>
          <p v-else-if="key.owner && key.admin_started" class="muted">{{ t('history.startedByAdmin') }}</p>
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
                  :max="today()"
              /></label>
              <label
                >{{ t('history.model')
                }}<input
                  class="input mt-1"
                  type="text"
                  v-model.trim="draft.model"
                  :placeholder="t('history.all')"
                  maxlength="100"
              /></label>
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
        <div v-if="list" class="card flex flex-wrap gap-y-4 py-4">
          <div v-for="[label, value] in summary" :key="label" class="min-w-[9rem] flex-1 px-5">
            <p class="muted">{{ t('history.' + label) }}</p>
            <p
              class="mt-1 text-lg font-semibold tabular-nums"
              :class="{ 'text-primary-600 dark:text-primary-400': label === 'cost' }"
            >
              {{ value }}
            </p>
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
          <p v-if="!list.total && list.before_recording_requests !== list.unlinked_requests" class="muted">{{ t('history.noArchivedText') }}</p>
          <p v-if="watchEmpty()" class="muted">{{ t('history.autoCheck') }}</p>
        </section>
        <div v-else-if="list && !list.total" class="card p-10 text-center">
          <Icon name="chatBubble" class="mx-auto mb-3 text-primary-500" size="lg" />
          <h3 class="font-semibold">{{ t('history.missing') }}</h3>
          <p class="muted mt-1">{{ t(watchEmpty() ? 'history.autoCheck' : 'history.empty') }}</p>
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
                <div class="muted mt-1.5 flex flex-wrap justify-between gap-1">
                  <span>{{ format(item.at).slice(5) }}</span
                  ><span>{{ money(item.cost) }}</span>
                </div>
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
                      >{{ t('history.requests') }} {{ item.requests }} · {{ money(item.cost) }}</span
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
                    v-else-if="item.prompt"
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
            <strong class="break-words">{{ modal === 'settings' ? key.name : selected?.title }}</strong>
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
              <p>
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
              {{ t(modal === 'settings' ? 'history.stop' : 'history.save') }}
            </button>
          </template>
        </BaseDialog>
      </template>
      <p v-if="loading" class="card muted p-6 text-center" role="status">{{ t('history.loading') }}</p>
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
