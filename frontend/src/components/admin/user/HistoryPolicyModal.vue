<template>
  <BaseDialog
    :show="!managing && !bulk"
    :title="t('history.pilot') + ' · #' + userId"
    width="wide"
    @close="!busy && emit('close')"
  >
    <div v-if="error" class="mb-3 text-sm text-red-600" role="alert">
      {{ error }} <button class="underline" @click="load">{{ t('history.retry') }}</button>
    </div>
    <p v-if="busy && !policy">{{ t('history.loading') }}</p>
    <form v-if="policy" id="history-policy" class="space-y-4 text-sm" @submit.prevent="submit">
      <div class="flex flex-wrap items-center justify-between gap-2">
        <p class="min-w-0 flex-1 basis-80 text-gray-500 dark:text-gray-400">
          {{ t('history.adminNotice') }}
        </p>
        <button
          v-if="policy.keys.some((k) => k.used_bytes > 0)"
          data-testid="history-bulk"
          type="button"
          class="btn btn-secondary text-red-600 dark:text-red-400"
          :disabled="busy"
          @click="bulk = true"
        >
          {{ t('history.bulk') }}
        </button>
      </div>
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
      <label class="flex items-center gap-2 font-medium"
        ><input type="checkbox" v-model="policy.enabled" @change="clearStarts" />{{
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
              @change="clearGrant(key)"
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
              @change="clearGrant(key)"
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
              @input="clearGrant(key)"
              min="0"
              type="number"
          /></label>
        </div>
        <div v-if="policy.enabled && key.allowed && !key.retired">
          <label
            v-if="!key.recording && !key.consented_at"
            class="flex items-start gap-2 rounded-lg bg-primary-50 p-3 text-sm dark:bg-primary-900/20"
          >
            <input
              type="checkbox"
              class="mt-1 shrink-0"
              v-model="key.authorized_start"
              :disabled="!!policy.guard"
            />
            <span
              >{{ t('history.attestation') }}
              <span class="mt-1 block text-xs text-gray-500 dark:text-gray-400">{{
                t('history.noAttestation')
              }}</span>
            </span>
          </label>
          <label
            v-else-if="!key.recording && enrolled.has(key.id) && !scopeChanged(key)"
            class="flex items-start gap-2 rounded-lg bg-primary-50 p-3 text-sm dark:bg-primary-900/20"
          >
            <input
              v-model="key.authorized_resume"
              :data-testid="'resume-' + key.id"
              type="checkbox"
              class="mt-1 shrink-0"
              :disabled="!!policy.guard || busy"
            />
            <span>
              {{ t('history.resumeAttestation') }}
              <span class="mt-1 block text-xs text-gray-500 dark:text-gray-400">{{
                t('history.resumeHint')
              }}</span>
            </span>
          </label>
          <p
            v-else-if="!key.recording || scopeChanged(key)"
            class="text-xs text-amber-700 dark:text-amber-300"
          >
            {{ t('history.scopeRestart') }}
          </p>
        </div>
        <button
          v-if="key.used_bytes > 0"
          type="button"
          class="text-sm font-medium text-primary-700 hover:underline dark:text-primary-300"
          :disabled="busy"
          @click="managing = key"
        >
          {{ t('history.manage') }}
        </button>
      </fieldset>
      <section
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
    </form>
    <template #footer>
      <button class="btn btn-secondary" :disabled="busy" @click="emit('close')">
        {{ t('history.cancel') }}
      </button>
      <button
        class="btn btn-primary"
        form="history-policy"
        :disabled="busy || !policy"
        type="submit"
      >
        {{ t(saveLabel) }}
      </button>
    </template>
  </BaseDialog>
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
import HistoryBulkDelete from './HistoryBulkDelete.vue'
import HistoryThreadManager from './HistoryThreadManager.vue'
import { historyApi, type HistoryKey, type HistoryPolicy } from '@/api/history'
import { useAppStore } from '@/stores/app'
const props = defineProps<{ userId: number }>()
const emit = defineEmits<{ close: [] }>()
const { t } = useI18n()
const app = useAppStore()
const policy = ref<HistoryPolicy>()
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
let enrolled = new Set<number>()
const requested = computed(() => {
  const p = policy.value
  if (!p?.enabled) return []
  return p.keys.filter((k) => k.allowed && !k.retired && (k.authorized_start || k.authorized_resume))
})
const saveLabel = computed(() => {
  const start = requested.value.some((k) => k.authorized_start)
  const resume = requested.value.some((k) => k.authorized_resume)
  if (start && resume) return 'history.saveBoth'
  if (resume) return 'history.saveAndResume'
  return start ? 'history.saveAndStart' : 'history.save'
})
function clearGrant(key: HistoryKey) {
  key.authorized_start = false
  key.authorized_resume = false
}
function clearStarts() {
  policy.value?.keys.forEach(clearGrant)
}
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
  if (key.authorized_resume) return 'willResume'
  if (key.authorized_start) return 'willStart'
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
    const fresh = await historyApi.policy(props.userId)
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
    policy.value = await historyApi.policy(props.userId)
    enrolled = new Set(policy.value.enabled ? policy.value.keys.filter((k) => k.allowed).map((k) => k.id) : [])
    clearStarts()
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
    const starts = requested.value.map((k) => k.id)
    const resumed = requested.value.some((k) => k.authorized_resume)
    const result = await historyApi.configure(policy.value)
    if (
      starts.length &&
      !starts.every((id) => result.keys.some((k) => k.id === id && k.recording && k.admin_started))
    ) {
      await load()
      error.value = t('history.startFailed')
      return
    }
    const message = resumed ? 'history.recordingResumed' : starts.length ? 'history.started' : 'history.confirmed'
    app.showSuccess(t(message))
    emit('close')
  } catch (e) {
    clearStarts()
    error.value = (e as Error).message || t('history.error')
  } finally {
    busy.value = false
  }
}
onMounted(load)
</script>
