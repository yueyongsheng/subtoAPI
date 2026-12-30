<script setup lang="ts">
import { computed, onMounted, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { historyApi, type HistoryKey, type HistoryPolicy, type RecordTarget, type RecordReview, type RecordAccount } from '@/api/history'
import { useAppStore } from '@/stores/app'
import Select from '@/components/common/Select.vue'
import Icon from '@/components/icons/Icon.vue'
import HistoryAccountLabel from './HistoryAccountLabel.vue'
import HistoryDiagnostic from '@/components/common/HistoryDiagnostic.vue'

const props = defineProps<{ policy: HistoryPolicy; platform: boolean; busy: boolean }>()
const emit = defineEmits<{ busy: [boolean]; reload: []; account: [number]; settings: []; review: [boolean] }>()
const { t } = useI18n()
const app = useAppStore()
const chosen = ref<number[]>([])
const accounts = ref<RecordAccount[]>([])
const loadingAccounts = ref(false)
const accountError = ref(false)
const accountOptions = computed(() => accounts.value.map(a => ({
  value: a.user_id,
  label: `#${a.user_id} ${a.email ?? ''}`.trim(),
  email: a.email
})))
const review = ref<{ target: RecordTarget; data: RecordReview }>()
const error = ref('')
const managed = computed(() => props.policy.keys.filter(k => props.policy.enabled && k.allowed && !k.retired))
const selection = computed(() => managed.value.filter(k => chosen.value.includes(k.id)))
const atLimit = (k: HistoryKey) => k.used_bytes >= k.quota_mib * 1048576 || props.policy.used_bytes >= props.policy.quota_mib * 1048576
const startable = (k: HistoryKey) => !k.recording && !k.inactive && !props.policy.guard && !atLimit(k)
const closable = (k: HistoryKey) => !k.admin_locked
const paused = (k: HistoryKey) => !k.recording && !k.admin_locked && k.changed_by === 'owner'
const canStart = computed(() => props.platform ? !props.policy.guard && accounts.value.some(a => a.startable) : managed.value.some(startable))
const canClose = computed(() => props.platform ? accounts.value.some(a => a.closable) : managed.value.some(closable))
function status(k: HistoryKey) {
  if (k.admin_locked) return 'ctlLocked'
  if (k.inactive) return 'ctlUnavailable'
  if (atLimit(k)) return 'ctlQuota'
  if (k.recording) return props.policy.guard ? 'ctlGuard' : 'on'
  if (paused(k)) return 'ctlPaused'
  return k.consented_at ? 'stopped' : 'pendingConsent'
}
function selectAll() {
  chosen.value = chosen.value.length === managed.value.length ? [] : managed.value.map(k => k.id)
}
function cancel() {
  review.value = undefined
  emit('review', false)
}
// Load the managed scope on demand. Searching is local and never applies a change.
async function overview() {
  if (loadingAccounts.value || accounts.value.length) return
  loadingAccounts.value = true
  accountError.value = false
  if (props.platform) emit('busy', true)
  try {
    accounts.value = (await historyApi.recordPreview({ scope: 'platform', action: 'start' })).accounts ?? []
  } catch {
    accountError.value = true
  } finally {
    loadingAccounts.value = false
    if (props.platform) emit('busy', false)
  }
}
function chooseAccount(value: unknown) {
  if (props.busy || value === props.policy.user_id || typeof value !== 'number') return
  if (accounts.value.some(a => a.user_id === value)) emit('account', value)
}
onMounted(() => { if (props.platform) void overview() })
async function preview(action: RecordTarget['action'], selected = false) {
  if (props.busy || (selected && !selection.value.length)) return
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
  if (props.busy || (target.scope !== 'single' && !token)) return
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
          <div v-else class="flex min-w-0 items-center gap-2 sm:gap-3">
            <label for="history-account" class="hidden shrink-0 font-semibold sm:block">{{ t('history.ctlAccountLabel') }}</label>
            <Select
              id="history-account"
              class="min-w-0 flex-1 sm:max-w-xs"
              :aria-label="t('history.ctlCurrent', { id: policy.user_id }) + ' ' + (policy.email ?? '')"
              :model-value="policy.user_id"
              :options="accountOptions"
              :disabled="busy"
              :loading="loadingAccounts"
              :searchable="true"
              :search-placeholder="t('history.ctlAccountSearch')"
              @open="overview"
              @update:model-value="chooseAccount"
            >
              <template #selected>
                <HistoryAccountLabel :id="policy.user_id" :email="policy.email" />
              </template>
              <template #option="{ option, selected }">
                <HistoryAccountLabel :id="Number(option.value)" :email="String(option.email ?? '')" />
                <Icon v-if="selected" name="check" size="sm" class="ml-auto shrink-0 text-primary-600" />
              </template>
            </Select>
          </div>
          <p class="mt-1 text-xs leading-5 text-gray-500 dark:text-gray-400">{{ platform ? t('history.ctlGlobalHint') : t('history.ctlStats', { total: managed.length, on: managed.filter(k => k.recording).length, paused: managed.filter(paused).length }) }}</p>
        </div>
        <div class="flex flex-wrap gap-2">
          <button type="button" class="btn btn-primary text-xs" data-testid="record-all-start" :disabled="busy || !canStart" @click="preview('start')">{{ t(platform ? 'history.ctlGlobalStart' : 'history.ctlAccountStart') }}</button>
          <button type="button" class="btn btn-secondary text-xs" data-testid="record-all-close" :disabled="busy || !canClose" @click="preview('close')">{{ t(platform ? 'history.ctlGlobalClose' : 'history.ctlAccountClose') }}</button>
        </div>
      </div>
      <div v-if="platform" class="divide-y divide-gray-200 rounded-xl border border-gray-200 dark:divide-dark-600 dark:border-dark-600">
        <p v-if="!accountError && !accounts.length" class="p-3">{{ t(busy ? 'history.loading' : 'history.ctlEnroll') }}</p>
        <div v-for="a in accounts" :key="a.user_id" class="grid grid-cols-[minmax(0,1fr)_auto] items-center gap-2 p-3 md:grid-cols-[minmax(0,1fr)_minmax(0,1.15fr)_auto]">
          <HistoryAccountLabel :id="a.user_id" :email="a.email" />
          <div class="order-3 col-span-full flex flex-wrap gap-x-3 gap-y-1 text-xs text-gray-500 dark:text-gray-400 md:order-none md:col-span-1">
            <span>{{ t('history.ctlManaged') }} {{ a.total }}</span><span class="text-emerald-600">{{ t('history.ctlEnabled') }} {{ a.recording }}</span>
            <span class="text-amber-600">{{ t('history.ctlPaused') }} {{ a.paused }}</span><span>{{ t('history.ctlCanStart') }} {{ a.startable }}</span>
          </div>
          <button type="button" class="whitespace-nowrap text-primary-600 dark:text-primary-400" :disabled="busy" @click="emit('account', a.user_id)">{{ t('history.ctlManage') }} ›</button>
        </div>
      </div>
      <div v-else-if="!managed.length" class="rounded-xl bg-gray-50 p-4 dark:bg-dark-700">
        <p>{{ t('history.ctlEnroll') }}</p>
        <button type="button" class="mt-2 font-medium text-primary-600" @click="emit('settings')">{{ t('history.ctlSettings') }} ›</button>
      </div>
      <div v-else class="divide-y divide-gray-200 overflow-hidden rounded-xl border border-gray-200 dark:divide-dark-600 dark:border-dark-600">
        <div class="flex flex-wrap items-center justify-between gap-2 bg-gray-50 p-3 text-xs dark:bg-dark-700">
          <label class="flex items-center gap-2"><input type="checkbox" :checked="chosen.length === managed.length" :indeterminate="chosen.length > 0 && chosen.length < managed.length" :disabled="busy" @change="selectAll" />{{ t('history.ctlAll') }} · {{ t('history.ctlCount', { n: chosen.length }) }}</label>
          <div class="flex gap-2">
            <button type="button" class="rounded-md border px-2 py-1.5 text-primary-600 disabled:opacity-50" data-testid="record-selected-start" :disabled="busy || !selection.some(startable)" @click="preview('start', true)">{{ t('history.ctlSelectedStart') }}</button>
            <button type="button" class="rounded-md border px-2 py-1.5 disabled:opacity-50" data-testid="record-selected-close" :disabled="busy || !selection.some(closable)" @click="preview('close', true)">{{ t('history.ctlSelectedClose') }}</button>
          </div>
        </div>
        <div class="hidden grid-cols-12 gap-2 px-3 py-2 text-xs text-gray-500 md:grid">
          <span class="col-span-4 pl-6">{{ t('history.ctlKey') }}</span><span class="col-span-2">{{ t('history.ctlStatus') }}</span><span class="col-span-2">{{ t('history.ctlBy') }}</span><span class="col-span-2">{{ t('history.ctlAt') }}</span><span class="col-span-2 text-right">{{ t('history.ctlAction') }}</span>
        </div>
        <div v-for="k in managed" :key="k.id" class="grid grid-cols-[1fr_auto] items-center gap-2 px-3 py-3 md:grid-cols-12" :class="{ 'bg-primary-50 dark:bg-dark-700': chosen.includes(k.id) }">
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
      <p class="text-xs leading-5 text-gray-500 dark:text-gray-400">{{ t('history.ctlHint') }}</p>
    </template>
  </section>
</template>
