<template>
  <BaseDialog
    :show="!managing && !bulk && !events"
    :title="t('history.pilot')"
    width="wide"
    @close="!busy && emit('close')"
  >
    <div v-if="error" class="mb-3 text-sm text-red-600" role="alert">
      {{ error }} <button class="underline" @click="load">{{ t('history.retry') }}</button>
    </div>
    <p v-if="busy && !policy">{{ t('history.loading') }}</p>
    <div v-if="policy" class="space-y-4 text-sm">
      <div v-if="!reviewing" class="flex flex-wrap items-center gap-2 border-b border-gray-200 pb-3 dark:border-dark-600">
        <button v-for="tab in tabs" :key="tab" type="button" class="rounded-lg px-3 py-2 text-sm font-medium" :data-testid="tab" :class="mode === tab ? 'bg-primary-50 text-primary-700' : 'text-gray-600 dark:text-gray-300'" :disabled="busy || dirty" @click="switchTab(tab)">{{ t('history.' + tab) }}</button>
        <button type="button" class="ml-auto text-xs text-primary-600" :disabled="busy" @click="events = true">{{ t('history.ctlLog') }}</button>
      </div>
      <p v-if="dirty" class="text-xs text-amber-700">{{ t('history.ctlDraft') }}</p>
      <p
        v-if="policy.guard"
        role="status"
        class="rounded-lg bg-amber-50 p-3 text-amber-800 dark:bg-amber-900/30 dark:text-amber-300"
      >
        {{ t(`history.guard_${policy.guard}`) }}
      </p>
      <p
        v-else-if="(policy.disk_percent ?? 0) >= 70"
        role="status"
        class="rounded-lg bg-amber-50 p-3 text-amber-800 dark:bg-amber-900/30 dark:text-amber-300"
      >
        {{ t('history.diskWarning') }}
      </p>
      <HistoryRecordControls v-if="mode !== 'ctlSettings'" :key="mode + ':' + serial" :policy="policy" :platform="mode === 'ctlPlatform'" :busy="busy" @busy="busy = $event" @review="reviewing = $event" @account="changeAccount" @settings="mode = 'ctlSettings'" @reload="load" />
      <div v-if="mode !== 'ctlPlatform' && !reviewing" class="flex flex-wrap items-center justify-between gap-2">
        <span class="text-xs text-gray-500">{{ t('history.ctlCurrent', { id: userId }) }}<span v-if="policy.email" class="break-all"> · {{ policy.email }}</span> · {{ t('history.storage', { used: mib(policy.used_bytes), limit: policy.quota_mib }) }}</span>
        <button v-if="policy.keys.some((k) => k.used_bytes > 0)" data-testid="history-bulk" type="button" class="btn btn-secondary text-red-600 dark:text-red-400" :disabled="busy" @click="bulk = true">{{ t('history.bulk') }}</button>
      </div>
      <form v-show="mode === 'ctlSettings'" id="history-policy" class="space-y-4" @submit.prevent="submit">
      <p class="text-xs leading-5 text-gray-500">{{ t('history.adminNotice') }}</p>
      <label class="flex items-center gap-2 font-medium"
        ><input type="checkbox" v-model="policy.enabled" />{{
          t('history.account')
        }}</label
      >
      <label class="flex items-center gap-3 rounded-xl border border-primary-100 bg-primary-50/70 p-4 dark:border-dark-600 dark:bg-dark-800">
        <span class="min-w-0 flex-1">
          <strong>{{ t('history.allowSummary') }}</strong>
          <span class="mt-1 block text-xs text-gray-500 dark:text-gray-400">{{ t('history.summaryNotice') }}</span>
        </span>
        <input v-model="policy.summary_enabled" :disabled="!policy.enabled" type="checkbox" role="switch"
          class="h-5 w-5 accent-primary-600" :aria-label="t('history.allowSummary')" />
      </label>
      <div class="grid grid-cols-2 gap-3">
        <label
          >{{ t('history.ownerQuota')
          }}<input
            class="input mt-1"
            v-model.number="policy.quota_mib"
            type="number"
            min="1"
            max="1048576"
            required
        /></label>
        <label
          >{{ t('history.warning')
          }}<input
            class="input mt-1"
            v-model.number="policy.warn_percent"
            type="number"
            min="1"
            max="99"
            required
        /></label>
      </div>
      <p class="text-xs text-gray-500 dark:text-gray-400">{{ t('history.viewerHint') }}</p>
      <p v-if="!policy.keys.length">{{ t('history.noKeys') }}</p>
      <fieldset
        v-for="key in policy.keys"
        :key="key.id"
        class="min-w-0 space-y-3 rounded-xl border border-gray-200 p-3 dark:border-dark-600"
      >
        <div class="flex flex-wrap items-center justify-between gap-2">
          <label class="flex min-w-0 items-center gap-2 font-medium"
            ><input
              type="checkbox"
              v-model="key.allowed"
              :disabled="key.retired"
            /><span class="break-all">{{ key.name }} · #{{ key.id }}</span></label
          >
          <span class="text-xs text-gray-500 dark:text-gray-400"
            >{{ t('history.' + status(key)) }} ·
            {{ t('history.storage', { used: mib(key.used_bytes), limit: key.quota_mib }) }}</span
          >
        </div>
        <HistoryDiagnostic
          v-if="key.recording && key.diagnostic"
          :value="key.diagnostic"
          class="rounded-lg bg-gray-50 px-3 py-2 dark:bg-dark-700"
        />
        <div v-if="!key.retired" class="grid gap-2 sm:grid-cols-3">
          <label
            >{{ t('history.keyQuota')
            }}<input
              class="input mt-1"
              v-model.number="key.quota_mib"
              type="number"
              min="1"
              max="1048576"
              required
          /></label>
          <label
            >{{ t('history.retention')
            }}<select
              class="input mt-1"
              v-model.number="key.retention_days"
            >
              <option v-for="n in [7, 15, 30]" :key="n" :value="n">
                {{ t('history.days', { n }) }}
              </option>
            </select></label
          >
          <label
            >{{ t('history.viewer')
            }}<input
              class="input mt-1"
              v-model.number="key.viewer_id"
              min="0"
              type="number"
          /></label>
        </div>
      </fieldset>
      </form>
      <div v-if="mode !== 'ctlPlatform' && !reviewing && policy.keys.some(k => k.used_bytes > 0)" class="flex flex-wrap gap-2">
        <button v-for="k in policy.keys.filter(k => k.used_bytes > 0)" :key="k.id" type="button" :disabled="busy" class="inline-flex items-center gap-2 rounded-md border px-2 py-1.5 text-xs dark:border-dark-600" @click="managing = k"><span class="max-w-40 truncate">{{ k.name }} · #{{ k.id }}</span><span class="text-primary-600">{{ t('history.manage') }}</span></button>
      </div>
      <section v-if="mode !== 'ctlPlatform' && !reviewing"
        class="space-y-1 rounded-lg bg-gray-50 p-3 text-xs text-gray-600 dark:bg-dark-700 dark:text-gray-300"
      >
        <h4 class="font-medium">
          {{ t('history.system') }} ·
          {{ t('history.storage', { used: mib(policy.used_bytes), limit: policy.quota_mib }) }}
        </h4>
        <p>
          {{
            t('history.stats', {
              skip: policy.dropped || 0,
              fail: policy.failures || 0,
              queue: mib(policy.queued_bytes || 0),
              disk: diskUsage(policy.disk_percent)
            })
          }}
        </p>
      </section>
    </div>
    <template #footer>
      <button class="btn btn-secondary" data-testid="history-back" :disabled="busy" @click="back">
        {{ t(mode === 'ctlSettings' ? 'history.cancel' : 'history.ctlBack') }}
      </button>
      <button
        class="btn btn-primary"
        v-if="mode === 'ctlSettings'"
        form="history-policy"
        :disabled="busy || !policy"
        type="submit"
      >
        {{ t('history.save') }}
      </button>
    </template>
  </BaseDialog>
  <HistoryRecordEvents v-if="events" :admin-user="mode === 'ctlPlatform' ? 0 : userId" @close="events = false" />
  <HistoryBulkDelete
    v-if="bulk && policy"
    :key="userId"
    :user-id="userId"
    :keys="policy.keys"
    @close="bulk = false"
    @deleted="bulkDone"
  />
  <HistoryThreadManager
    v-if="managing"
    :key="managing.id"
    :user-id="userId"
    :history-key="managing"
    @deleted="usageChanged = true"
    @close="backToPolicy"
  />
</template>
<script setup lang="ts">
import { computed, onMounted, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import BaseDialog from '@/components/common/BaseDialog.vue'
import HistoryDiagnostic from '@/components/common/HistoryDiagnostic.vue'
import HistoryRecordEvents from '@/components/common/HistoryRecordEvents.vue'
import HistoryRecordControls from './HistoryRecordControls.vue'
import HistoryBulkDelete from './HistoryBulkDelete.vue'
import HistoryThreadManager from './HistoryThreadManager.vue'
import { historyApi, type HistoryKey, type HistoryPolicy } from '@/api/history'
import { useAppStore } from '@/stores/app'
const props = defineProps<{ userId: number }>()
const emit = defineEmits<{ close: [] }>()
const { t } = useI18n()
const app = useAppStore()
const policy = ref<HistoryPolicy>()
const userId = ref(props.userId)
const events = ref(false)
const reviewing = ref(false)
const tabs = ['ctlKeys', 'ctlPlatform', 'ctlSettings'] as const
const mode = ref<(typeof tabs)[number]>('ctlKeys')
const fromPlatform = ref(false)
function switchTab(tab: typeof mode.value) {
  if (busy.value || dirty.value || reviewing.value) return
  mode.value = tab
  if (tab === 'ctlPlatform') fromPlatform.value = false
}
function back() {
  if (busy.value) return
  if (fromPlatform.value && mode.value === 'ctlKeys' && !reviewing.value) {
    switchTab('ctlPlatform')
  } else {
    emit('close')
  }
}
const serial = ref(0)
const saved = ref('')
function settings(p: HistoryPolicy) {
  return JSON.stringify([p.enabled, p.summary_enabled, p.warn_percent, p.quota_mib, p.keys.filter(k => !k.retired).map(k => [k.id, k.allowed, k.quota_mib, k.viewer_id, k.retention_days])])
}
const dirty = computed(() => !!policy.value && saved.value !== settings(policy.value))
function changeAccount(id: number) {
  if (dirty.value || busy.value || reviewing.value || !Number.isSafeInteger(id) || id <= 0) return
  if (mode.value === 'ctlPlatform') fromPlatform.value = true
  mode.value = 'ctlKeys'
  policy.value = undefined
  userId.value = id
  void load()
}
const busy = ref(false)
const managing = ref<HistoryKey>()
const bulk = ref(false)
let usageChanged = false
function bulkDone() {
  bulk.value = false
  usageChanged = true
  void backToPolicy()
}
let original = new Map<number, Pick<HistoryKey, 'retention_days' | 'viewer_id'>>()
function scopeChanged(key: HistoryKey) {
  const before = original.get(key.id)
  return (
    before &&
    (before.retention_days !== key.retention_days || before.viewer_id !== (key.viewer_id || 0))
  )
}
function status(key: HistoryKey) {
  const p = policy.value
  if (key.retired) return 'retired'
  if (!p?.enabled || !key.allowed) return 'off'
  if (key.admin_locked) return 'ctlLocked'
  if (key.recording && scopeChanged(key)) return 'willPause'
  if (!key.recording) return key.consented_at ? 'stopped' : 'pendingConsent'
  if (p.guard || p.used_bytes >= p.quota_mib * 1048576 || key.used_bytes >= key.quota_mib * 1048576)
    return 'paused'
  return key.admin_started ? 'adminOn' : 'on'
}
async function backToPolicy() {
  managing.value = undefined
  const draft = policy.value
  if (!draft || !usageChanged) return
  busy.value = true
  try {
    // Refresh only usage. Keep unsaved edits and the original revision checks.
    const fresh = await historyApi.policy(userId.value)
    draft.used_bytes = fresh.used_bytes
    const sizes = new Map(fresh.keys.map((k) => [k.id, k.used_bytes]))
    draft.keys = draft.keys.filter((k) => !k.retired || sizes.has(k.id))
    draft.keys.forEach((k) => {
      k.used_bytes = sizes.get(k.id) ?? 0
    })
    usageChanged = false
  } catch {
    error.value = t('history.error')
  } finally {
    busy.value = false
  }
}
const error = ref('')
const mib = (n: number) => (n / 1048576).toFixed(2)
// Never round a reading up across a warning, pause or recovery threshold.
const diskUsage = (n?: number) => (n == null ? '—' : (Math.floor(n * 100) / 100).toFixed(2) + '%')
async function load() {
  busy.value = true
  error.value = ''
  try {
    const next = await historyApi.policy(userId.value)
    if (next.user_id !== userId.value) throw new Error()
    policy.value = next
    serial.value++
    saved.value = settings(policy.value)
    original = new Map(
      policy.value.keys.map((k) => [
        k.id,
        { retention_days: k.retention_days, viewer_id: k.viewer_id }
      ])
    )
    usageChanged = false
  } catch {
    error.value = t('history.error')
  } finally {
    busy.value = false
  }
}
async function submit() {
  if (!policy.value || busy.value) return
  busy.value = true
  error.value = ''
  try {
    await historyApi.configure(policy.value)
    app.showSuccess(t('history.confirmed'))
    mode.value = 'ctlKeys'
    await load()
  } catch (e) {
    error.value = (e as Error).message || t('history.error')
  } finally {
    busy.value = false
  }
}
onMounted(load)
</script>
