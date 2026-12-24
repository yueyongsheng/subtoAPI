<template>
  <BaseDialog
    :show="true"
    :title="t('history.pilot') + ' · #' + userId"
    width="wide"
    @close="emit('close')"
  >
    <div v-if="error" class="mb-3 text-sm text-red-600" role="alert">
      {{ error }} <button class="underline" @click="load">{{ t('history.retry') }}</button>
    </div>
    <p v-if="busy && !policy">{{ t('history.loading') }}</p>
    <form v-if="policy" id="history-policy" class="space-y-4 text-sm" @submit.prevent="submit">
      <p class="text-gray-500 dark:text-gray-400">{{ t('history.adminNotice') }}</p>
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
        ><input type="checkbox" v-model="policy.enabled" />{{ t('history.account') }}</label
      >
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
            ><input type="checkbox" v-model="key.allowed" /><span class="break-all"
              >{{ key.name }} · #{{ key.id }}</span
            ></label
          >
          <span class="text-xs text-gray-500 dark:text-gray-400"
            >{{ t(key.recording ? 'history.on' : 'history.off') }} ·
            {{ t('history.storage', { used: mib(key.used_bytes), limit: key.quota_mib }) }}</span
          >
        </div>
        <div class="grid gap-2 sm:grid-cols-3">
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
            >{{ t('history.settings')
            }}<select class="input mt-1" v-model.number="key.retention_days">
              <option v-for="n in [7, 15, 30]" :key="n" :value="n">
                {{ t('history.days', { n }) }}
              </option>
            </select></label
          >
          <label
            >{{ t('history.viewer')
            }}<input class="input mt-1" v-model.number="key.viewer_id" min="0" type="number"
          /></label>
        </div>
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
      <button class="btn btn-secondary" @click="emit('close')">{{ t('history.cancel') }}</button>
      <button class="btn btn-primary" form="history-policy" :disabled="busy || !policy" type="submit">
        {{ t('history.save') }}
      </button>
    </template>
  </BaseDialog>
</template>
<script setup lang="ts">
import { onMounted, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import BaseDialog from '@/components/common/BaseDialog.vue'
import { historyApi, type HistoryPolicy } from '@/api/history'
import { useAppStore } from '@/stores/app'
const props = defineProps<{ userId: number }>()
const emit = defineEmits<{ close: [] }>()
const { t } = useI18n()
const app = useAppStore()
const policy = ref<HistoryPolicy>()
const busy = ref(false)
const error = ref('')
const mib = (n: number) => (n / 1048576).toFixed(2)
// Never round a reading up across a warning, pause or recovery threshold.
const diskUsage = (n?: number) =>
  n == null ? '—' : (Math.floor(n * 100) / 100).toFixed(2) + '%'
async function load() {
  busy.value = true
  error.value = ''
  try {
    policy.value = await historyApi.policy(props.userId)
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
    emit('close')
  } catch (e) {
    error.value = (e as Error).message || t('history.error')
  } finally {
    busy.value = false
  }
}
onMounted(load)
</script>
