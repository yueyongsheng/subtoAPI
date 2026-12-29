<script setup lang="ts">
import { computed, onMounted, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import BaseDialog from '@/components/common/BaseDialog.vue'
import { historyApi, type HistoryKey, type BulkTarget, type BulkReview } from '@/api/history'
import { useAppStore } from '@/stores/app'

const props = defineProps<{ userId: number; keys: HistoryKey[]; initial?: BulkTarget }>()
const emit = defineEmits<{ close: [refresh?: boolean]; deleted: [] }>()
const { t } = useI18n()
const app = useAppStore()
const picked = ref<number[]>([])
const target = ref<BulkTarget>()
const review = ref<BulkReview>()
const typed = ref('')
const busy = ref(false)
const error = ref('')
const available = computed(() => props.keys.filter((k) => k.used_bytes > 0))
const names = computed(() => {
  const b = target.value
  if (!b || b.scope === 'account') return []
  return props.keys.filter((k) => b.key_ids.includes(k.id)).map((k) => k.name + ' · #' + k.id)
})
const ready = computed(
  () =>
    !busy.value &&
    !!review.value?.token &&
    !!review.value.threads &&
    (target.value?.scope !== 'account' || typed.value === String(props.userId))
)
function back() {
  if (busy.value) return
  if (!target.value || props.initial) {
    emit('close', !!error.value)
    return
  }
  target.value = undefined
  review.value = undefined
  typed.value = ''
  error.value = ''
}
async function preview(b: BulkTarget) {
  if (busy.value || target.value) return
  busy.value = true
  target.value = b
  try {
    review.value = await historyApi.bulkPreview(props.userId, b)
  } catch (e) {
    error.value = (e as Error).message || t('history.error')
  } finally {
    busy.value = false
  }
}
async function remove() {
  const b = target.value,
    token = review.value?.token
  if (!b || !token || !ready.value) return
  busy.value = true
  try {
    const result = await historyApi.bulkDelete(props.userId, b, token)
    app.showSuccess(t('history.bulkDone', { n: result.threads, turns: result.turns }))
    emit('deleted')
  } catch (e) {
    // A failed or interrupted submission must never reuse an old confirmation.
    review.value = undefined
    typed.value = ''
    error.value = ((e as Error).message || t('history.error')) + ' ' + t('history.bulkRetry')
  } finally {
    busy.value = false
  }
}
onMounted(() => {
  if (props.initial) void preview(props.initial)
})
</script>
<template>
  <BaseDialog
    :show="true"
    :title="t(target ? 'history.bulkReview' : 'history.bulk')"
    :show-close-button="!busy"
    :close-on-escape="!busy"
    @close="back"
  >
    <div class="space-y-4 text-sm">
      <p class="font-semibold">{{ t('history.accountRef', { id: userId }) }}</p>
      <template v-if="!target">
        <div>
          <h4 class="font-medium">{{ t('history.bulkPick') }}</h4>
          <p class="mt-1 text-xs leading-relaxed text-gray-500 dark:text-gray-400">
            {{ t('history.bulkPickHint') }}
          </p>
        </div>
        <div
          class="max-h-64 divide-y divide-gray-100 overflow-y-auto rounded-xl border border-gray-200 dark:divide-dark-600 dark:border-dark-600"
        >
          <label
            v-for="key in available"
            :key="key.id"
            class="flex cursor-pointer items-center gap-3 p-3 hover:bg-gray-50 dark:hover:bg-dark-700"
          >
            <input
              v-model="picked"
              :data-testid="'key-' + key.id"
              type="checkbox"
              :value="key.id"
              class="h-4 w-4 shrink-0 accent-primary-600"
            />
            <span class="min-w-0 flex-1 break-all">{{ key.name }} · #{{ key.id }}</span>
            <span v-if="key.retired" class="text-xs text-gray-500 dark:text-gray-400">{{
              t('history.retired')
            }}</span>
          </label>
        </div>
        <p v-if="picked.length > 1000" role="alert">{{ t('history.bulkLimit') }}</p>
        <div class="border-t border-gray-100 pt-4 dark:border-dark-600">
          <button
            data-testid="review-account"
            type="button"
            class="font-medium text-red-600 hover:underline disabled:opacity-50 dark:text-red-400"
            :disabled="picked.length > 0"
            @click="preview({ scope: 'account' })"
          >
            {{ t('history.bulkAccount') }}
          </button>
          <p class="mt-1 text-xs text-gray-500 dark:text-gray-400">
            {{ t('history.bulkAccountHint') }}
          </p>
        </div>
      </template>
      <div v-else-if="error" role="alert" class="text-red-600 dark:text-red-400">{{ error }}</div>
      <p v-else-if="!review" role="status">{{ t('history.bulkReviewing') }}</p>
      <p v-else-if="!review.threads" role="status">{{ t('history.bulkEmpty') }}</p>
      <template v-else>
        <div class="space-y-2 rounded-xl bg-gray-50 p-4 dark:bg-dark-700">
          <strong>{{
            t(
              target.scope === 'account'
                ? 'history.bulkAccount'
                : target.scope === 'keys'
                  ? 'history.bulkKeys'
                  : 'history.bulkThreads'
            )
          }}</strong>
          <p v-if="names.length" class="max-h-24 overflow-y-auto break-all">
            {{ names.join('、') }}
          </p>
          <p
            v-if="target.scope === 'threads'"
            class="max-h-24 overflow-y-auto break-all font-mono text-xs"
          >
            {{ target.threads.map((item) => item.thread.slice(0, 12)).join(' · ') }}
          </p>
          <p v-if="target.scope === 'account'">{{ t('history.bulkAccountHint') }}</p>
          <p class="text-xs text-gray-500 dark:text-gray-400">{{ t('history.bulkAllDates') }}</p>
          <p class="font-semibold">
            {{
              t('history.bulkStats', {
                keys: review.keys,
                threads: review.threads,
                turns: review.turns
              })
            }}
          </p>
        </div>
        <div
          class="space-y-2 rounded-xl bg-red-50 p-4 leading-relaxed text-red-800 dark:bg-red-950/40 dark:text-red-200"
        >
          <p v-if="review.reports" class="font-semibold">
            {{ t('history.bulkReports', { n: review.reports }) }}
          </p>
          <p>{{ t('history.bulkKeep') }}</p>
        </div>
        <label v-if="target.scope === 'account'" class="block font-medium"
          >{{ t('history.bulkType', { id: userId }) }}
          <input
            v-model="typed"
            :disabled="busy"
            type="text"
            autocomplete="off"
            inputmode="numeric"
            class="input mt-2"
          />
        </label>
      </template>
    </div>
    <template #footer>
      <button class="btn btn-secondary" type="button" :disabled="busy" @click="back">
        {{ t('history.cancel') }}
      </button>
      <button
        v-if="!target"
        data-testid="review-keys"
        type="button"
        class="btn btn-primary"
        :disabled="!picked.length || picked.length > 1000"
        @click="preview({ scope: 'keys', key_ids: [...picked] })"
      >
        {{ t('history.bulkNext', { n: picked.length }) }}
      </button>
      <button
        v-else-if="review?.token && review.threads"
        data-testid="bulk-confirm"
        type="button"
        class="btn bg-red-600 text-white hover:bg-red-700 disabled:opacity-50"
        :disabled="!ready"
        @click="remove"
      >
        {{ busy ? t('history.bulkRemoving') : t('history.bulkRemove', { n: review.threads }) }}
      </button>
    </template>
  </BaseDialog>
</template>
