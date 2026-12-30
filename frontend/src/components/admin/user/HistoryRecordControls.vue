<script setup lang="ts">
import { computed, onMounted, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { historyApi, type HistoryKey, type HistoryPolicy, type RecordTarget, type RecordReview, type RecordAccount } from '@/api/history'
import { useAppStore } from '@/stores/app'
import HistoryAccountPicker from './HistoryAccountPicker.vue'
import HistoryPlatformList from './HistoryPlatformList.vue'
import HistoryListPager from './HistoryListPager.vue'
import HistoryListSearch from './HistoryListSearch.vue'
import { useHistoryKeys, useManagedAccounts, type PlatformFilters } from './historyLists'
import HistoryAccountLabel from './HistoryAccountLabel.vue'
import HistoryDiagnostic from '@/components/common/HistoryDiagnostic.vue'

const props = defineProps<{ policy: HistoryPolicy; platform: boolean; busy: boolean }>()
const emit = defineEmits<{ busy: [boolean]; reload: []; account: [RecordAccount, boolean?]; settings: []; review: [boolean] }>()
const { t } = useI18n()
const app = useAppStore()
const chosen = ref<number[]>([])
const filters = defineModel<PlatformFilters>('filters', { required: true })
const { accounts, failed: accountError, loading: loadingAccounts, load } = useManagedAccounts()
const narrowed = computed(() => !!(filters.value.query.trim() || filters.value.status))
const platformLocked = computed(() => narrowed.value || loadingAccounts.value || accountError.value)
const totalKeys = computed(() => accounts.value.reduce((sum, a) => sum + a.total, 0))
const review = ref<{ target: RecordTarget; data: RecordReview }>()
const error = ref('')
const managed = computed(() => props.policy.keys.filter(k => props.policy.enabled && k.allowed && !k.retired))
const { query, filtered, page, pages, visible } = useHistoryKeys(managed, 5)
const onPage = computed(() => visible.value.filter(k => chosen.value.includes(k.id)).length)
const selection = computed(() => managed.value.filter(k => chosen.value.includes(k.id)))
const atLimit = (k: HistoryKey) => k.used_bytes >= k.quota_mib * 1048576 || props.policy.used_bytes >= props.policy.quota_mib * 1048576
const startable = (k: HistoryKey) => !k.recording && !k.inactive && !props.policy.guard && !atLimit(k)
const closable = (k: HistoryKey) => !k.admin_locked
const paused = (k: HistoryKey) => !k.recording && !k.admin_locked && k.changed_by === 'owner'
const canStart = computed(() => props.platform ? !platformLocked.value && !props.policy.guard && accounts.value.some(a => a.startable) : managed.value.some(startable))
const canClose = computed(() => props.platform ? !platformLocked.value && accounts.value.some(a => a.closable) : managed.value.some(closable))
function status(k: HistoryKey) {
  if (k.admin_locked) return 'ctlLocked'
  if (k.inactive) return 'ctlUnavailable'
  if (atLimit(k)) return 'ctlQuota'
  if (k.recording) return props.policy.guard ? 'ctlGuard' : 'on'
  if (paused(k)) return 'ctlPaused'
  return k.consented_at ? 'stopped' : 'pendingConsent'
}
function selectAll() {
  const ids = new Set(chosen.value)
  const clear = onPage.value === visible.value.length
  for (const k of visible.value) {
    if (clear) ids.delete(k.id)
    else ids.add(k.id)
  }
  chosen.value = [...ids]
}
function cancel() {
  review.value = undefined
  emit('review', false)
}
async function overview() {
  emit('busy', true)
  try { await load() } finally { emit('busy', false) }
}
onMounted(() => { if (props.platform) void overview() })
async function preview(action: RecordTarget['action'], selected = false) {
  if (props.busy || (props.platform && platformLocked.value) || (selected && !selection.value.length)) return
  if (selected && selection.value.length > 1000) { error.value = t('history.ctlLimit'); return }
  const user_id = props.policy.user_id
  const target: RecordTarget = props.platform ? { scope: 'platform', action }
    : selected ? { scope: 'keys', action, user_id, key_ids: selection.value.map(k => k.id) }
    : { scope: 'account', user_id, action }
  error.value = ''
  emit('busy', true)
  try {
    const data = await historyApi.recordPreview(target)
    if (!data.changed || !data.token) throw new Error()
    review.value = { target, data }
    emit('review', true)
  } catch { error.value = t('history.ctlReload') } finally { emit('busy', false) }
}
function single(k: HistoryKey) {
  void apply({ scope: 'single', action: k.recording ? 'close' : 'start', user_id: props.policy.user_id, key_ids: [k.id], generation: k.generation })
}
async function apply(target: RecordTarget, token?: string) {
  if (props.busy || (target.scope === 'platform' && platformLocked.value) || (target.scope !== 'single' && !token)) return
  error.value = ''
  emit('busy', true)
  try {
    const r = await historyApi.recordApply(target, token)
    if (!r.changed || r.changed !== (review.value?.data.changed ?? 1)) throw new Error()
    app.showSuccess(t('history.ctlDone', { n: r.changed }))
    chosen.value = []
    cancel()
    emit('reload')
  } catch {
    cancel()
    error.value = t('history.ctlReload')
    emit('busy', false)
  }
}
</script>
<template>
  <section class="space-y-4 text-sm" data-testid="record-controls">
    <div v-if="accountError" class="text-red-600" role="alert">
      {{ t('history.error') }} <button type="button" :disabled="busy" class="underline" @click="overview">{{ t('history.retry') }}</button>
    </div>
    <div v-if="error" class="text-red-600" role="alert">{{ error }} <button type="button" class="underline" @click="emit('reload')">{{ t('history.retry') }}</button></div>
    <div v-if="review" class="space-y-4 rounded-xl border border-primary-200 p-4 dark:border-dark-600" data-testid="record-review">
      <h3 class="font-semibold">{{ t(`history.ctlScope_${review.target.scope}`) }} · {{ t(review.target.action === 'start' ? 'history.ctlStart' : 'history.ctlClose') }}</h3>
      <HistoryAccountLabel v-if="!platform" :id="policy.user_id" :email="policy.email" />
      <p>{{ t('history.ctlEffect', { a: review.data.affected, n: review.data.changed, p: review.data.paused }) }}</p>
      <p v-if="Object.keys(review.data.skipped).length" class="text-gray-500">{{ t('history.ctlKeep') }}<span v-for="(n, reason) in review.data.skipped" :key="reason"> · {{ t(`history.ctlSkip_${reason}`) }} {{ n }}</span></p>
      <details v-if="review.data.key_ids?.length"><summary class="cursor-pointer text-primary-600">{{ t('history.ctlCheck') }}</summary><p class="max-h-32 overflow-y-auto break-words py-2">{{ review.data.key_ids.map(id => '#' + id).join(' · ') }}</p></details>
      <p class="rounded-lg bg-primary-50 p-3 dark:bg-dark-700">{{ t(review.target.action === 'start' ? 'history.ctlReviewStart' : 'history.ctlReviewClose') }}</p>
      <div class="flex flex-wrap justify-end gap-2">
        <button type="button" class="btn btn-secondary" :disabled="busy" @click="cancel">{{ t('history.cancel') }}</button>
        <button type="button" class="btn btn-primary" :disabled="busy" data-testid="record-confirm" @click="apply(review.target, review.data.token)">{{ t('history.ctlConfirm', { action: t(review.target.action === 'start' ? 'history.ctlStart' : 'history.ctlClose') }) }} ({{ review.data.changed }})</button>
      </div>
    </div>
    <template v-else>
      <div class="flex flex-wrap items-center justify-between gap-3">
        <div class="min-w-0 grow basis-56">
          <h3 v-if="platform" class="text-base font-semibold">{{ t('history.ctlPlatform') }}</h3>
          <HistoryAccountPicker v-else :policy="policy" :busy="busy" @account="emit('account', $event)" />
          <p v-if="platform" class="mt-1 text-xs leading-5" :class="narrowed ? 'text-amber-700 dark:text-amber-300' : 'text-gray-500 dark:text-gray-400'" aria-live="polite">
            {{ narrowed ? t('history.ctlFilteredLock') : t('history.ctlPlatformTotal', { count: accounts.length, keys: totalKeys }) }}
          </p>
          <p v-else class="mt-1 text-xs leading-5 text-gray-500 dark:text-gray-400">{{ t('history.ctlStats', { total: managed.length, on: managed.filter(k => k.recording).length, paused: managed.filter(paused).length }) }}</p>
        </div>
        <div class="flex flex-wrap gap-2">
          <button type="button" class="btn btn-primary text-xs" data-testid="record-all-start" :disabled="busy || !canStart" @click="preview('start')">{{ t(platform ? 'history.ctlGlobalStart' : 'history.ctlAccountStart') }}</button>
          <button type="button" class="btn btn-secondary text-xs" data-testid="record-all-close" :disabled="busy || !canClose" @click="preview('close')">{{ t(platform ? 'history.ctlGlobalClose' : 'history.ctlAccountClose') }}</button>
        </div>
      </div>
      <template v-if="platform">
        <HistoryPlatformList v-if="accounts.length" v-model="filters" :accounts="accounts" :busy="busy" @account="(a, settings) => emit('account', a, settings)" />
        <p v-else-if="!accountError" class="p-3">{{ t(busy ? 'history.loading' : 'history.ctlEnroll') }}</p>
      </template>
      <div v-else-if="!managed.length" class="rounded-xl bg-gray-50 p-4 dark:bg-dark-700">
        <p>{{ t('history.ctlEnroll') }}</p>
        <button type="button" class="mt-2 font-medium text-primary-600" @click="emit('settings')">{{ t('history.ctlSettings') }} ›</button>
      </div>
      <template v-else>
        <HistoryListSearch v-model="query" class="sm:max-w-xs" :label="t('history.ctlKeySearch')" :disabled="busy" />
        <div class="divide-y divide-gray-200 overflow-hidden rounded-xl border border-gray-200 dark:divide-dark-600 dark:border-dark-600">
          <div class="flex flex-wrap items-center justify-between gap-2 bg-gray-50 p-3 text-xs dark:bg-dark-700">
            <label class="flex items-center gap-2"><input type="checkbox" :checked="!!onPage && onPage === visible.length" :indeterminate="onPage > 0 && onPage < visible.length" :disabled="busy || !visible.length" @change="selectAll" />{{ t('history.bulkPage') }} · {{ t('history.ctlCount', { n: chosen.length }) }}</label>
            <div class="flex gap-2">
              <button type="button" class="rounded-md border px-2 py-1.5 text-primary-600 disabled:opacity-50" data-testid="record-selected-start" :disabled="busy || !selection.some(startable)" @click="preview('start', true)">{{ t('history.ctlSelectedStart') }}</button>
              <button type="button" class="rounded-md border px-2 py-1.5 disabled:opacity-50" data-testid="record-selected-close" :disabled="busy || !selection.some(closable)" @click="preview('close', true)">{{ t('history.ctlSelectedClose') }}</button>
            </div>
          </div>
          <div class="hidden grid-cols-12 gap-2 px-3 py-2 text-xs text-gray-500 md:grid">
            <span class="col-span-4 pl-6">{{ t('history.ctlKey') }}</span><span class="col-span-2">{{ t('history.ctlStatus') }}</span><span class="col-span-2">{{ t('history.ctlBy') }}</span><span class="col-span-2">{{ t('history.ctlAt') }}</span><span class="col-span-2 text-right">{{ t('history.ctlAction') }}</span>
          </div>
          <p v-if="!visible.length" class="p-4 text-center text-gray-500">{{ t('history.ctlNoKeys') }}</p>
          <div v-for="k in visible" :key="k.id" class="grid grid-cols-[1fr_auto] items-center gap-2 px-3 py-3 md:grid-cols-12" :class="{ 'bg-primary-50 dark:bg-dark-700': chosen.includes(k.id) }">
            <label class="flex min-w-0 items-center gap-2 md:col-span-4"><input v-model="chosen" :data-testid="'choose-' + k.id" :value="k.id" :disabled="busy" type="checkbox" class="shrink-0" /><span class="break-all font-medium">{{ k.name }} <small class="text-gray-500">#{{ k.id }}</small></span></label>
            <div class="col-start-1 pl-5 text-xs md:col-span-2 md:pl-0"><span class="inline-flex rounded-md px-2 py-1 font-medium" :class="status(k) === 'on' ? 'bg-emerald-50 text-emerald-800' : paused(k) ? 'bg-amber-50 text-amber-800' : 'bg-gray-100 text-gray-700'">{{ t('history.' + status(k)) }}</span></div>
            <span class="hidden text-xs md:col-span-2 md:inline">{{ k.changed_by ? t(k.changed_by === 'owner' ? 'history.ctlOwner' : 'history.ctlAdmin') : '—' }}</span>
            <span class="col-start-1 pl-6 text-xs text-gray-500 md:col-span-2 md:pl-0">{{ k.changed_at ? new Date(k.changed_at).toLocaleString('zh-CN', { timeZone: 'Asia/Shanghai', hour12: false }) : '—' }}</span>
            <div class="col-start-2 row-span-3 row-start-1 text-right md:col-span-2 md:row-auto">
              <button type="button" :data-testid="'switch-' + k.id" class="rounded-lg border px-2.5 py-2 text-xs font-medium disabled:opacity-50" :class="!k.recording && 'border-primary-200 bg-primary-50 text-primary-700'" :disabled="busy || (!k.recording && !startable(k))" @click="single(k)">{{ t(k.recording ? 'history.ctlClose' : 'history.ctlStart') }}</button>
            </div>
            <HistoryDiagnostic v-if="k.recording && k.diagnostic" :value="k.diagnostic" class="col-span-full text-xs" />
          </div>
        </div>
        <HistoryListPager v-model="page" :pages="pages" :disabled="busy" data-testid="managed-pages">
          {{ t('history.ctlKeyTotal', { n: filtered.length }) }}
        </HistoryListPager>
      </template>
      <p class="text-xs leading-5 text-gray-500 dark:text-gray-400">{{ t(platform ? 'history.ctlGlobalHint' : 'history.ctlHint') }}</p>
    </template>
  </section>
</template>
