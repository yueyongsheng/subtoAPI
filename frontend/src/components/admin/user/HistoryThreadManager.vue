<script setup lang="ts">
import { onMounted, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import BaseDialog from '@/components/common/BaseDialog.vue'
import { historyApi, type HistoryKey, type ThreadPage, type ThreadSummary } from '@/api/history'
import { useAppStore } from '@/stores/app'

const props = defineProps<{ userId: number; historyKey: HistoryKey }>()
const emit = defineEmits<{ close: []; deleted: [] }>()
const { t } = useI18n()
const app = useAppStore()
const page = ref(1)
const data = ref<ThreadPage>()
const selected = ref<ThreadSummary>()
const loading = ref(false)
const deleting = ref(false)
const error = ref('')
const format = (at: string) => new Date(at).toLocaleString('sv-SE', { timeZone: 'Asia/Shanghai' })

async function load(n: number) {
  if (loading.value || deleting.value) return
  selected.value = undefined
  loading.value = true
  error.value = ''
  data.value = undefined
  page.value = n
  try {
    data.value = await historyApi.adminThreads(props.userId, props.historyKey.id, n)
  } catch (e) {
    error.value = (e as Error).message || t('history.error')
  } finally {
    loading.value = false
  }
}

function back() {
  if (deleting.value) return
  if (selected.value) selected.value = undefined
  else emit('close')
}

async function remove() {
  const target = selected.value
  if (!target || deleting.value) return
  deleting.value = true
  try {
    await historyApi.adminDelete(props.userId, props.historyKey.id, target)
    emit('deleted')
    app.showSuccess(t('history.removed'))
  } catch (e) {
    // A change to the conversation requires a new preview and confirmation.
    error.value = (e as Error).message || t('history.error')
    data.value = undefined
  } finally {
    deleting.value = false
    selected.value = undefined
  }
  if (!error.value)
    await load(data.value?.items.length === 1 ? Math.max(1, page.value - 1) : page.value)
}
onMounted(() => load(1))
</script>

<template>
  <BaseDialog
    :show="true"
    :title="t(selected ? 'history.remove' : 'history.manage')"
    :show-close-button="!deleting"
    :close-on-escape="!deleting"
    @close="back"
  >
    <div class="space-y-4 text-sm">
      <p class="break-all font-semibold">
        {{ t('history.accountRef', { id: userId }) }} · {{ historyKey.name }} · #{{ historyKey.id }}
      </p>
      <template v-if="selected">
        <div
          class="space-y-2 rounded-lg bg-red-50 p-4 text-red-800 dark:bg-red-950/40 dark:text-red-200"
        >
          <strong>{{ t('history.threadRef', { id: selected.thread.slice(0, 12) }) }}</strong>
          <p>{{ t('history.threadTime', { time: format(selected.at), n: selected.turns }) }}</p>
          <p>{{ t('history.removeHint') }}</p>
        </div>
      </template>
      <template v-else>
        <p class="text-xs leading-relaxed text-gray-500 dark:text-gray-400">
          {{ t('history.manageHint') }}
        </p>
        <div v-if="error" role="alert" class="text-red-600">
          {{ error }}
          <button class="underline" @click="load(page)">{{ t('history.retry') }}</button>
        </div>
        <p v-else-if="loading" role="status">{{ t('history.loading') }}</p>
        <template v-else-if="data">
          <p v-if="!data.items.length" class="py-6 text-center text-gray-500">
            {{ t('history.missing') }}
          </p>
          <ul class="divide-y divide-gray-100 dark:divide-dark-600">
            <li
              v-for="item in data.items"
              :key="item.thread"
              class="flex flex-wrap items-center justify-between gap-2 py-3"
            >
              <div>
                <p class="font-mono font-medium">
                  {{ t('history.threadRef', { id: item.thread.slice(0, 12) }) }}
                </p>
                <p class="mt-1 text-xs text-gray-500 dark:text-gray-400">
                  {{ t('history.threadTime', { time: format(item.at), n: item.turns }) }}
                </p>
              </div>
              <button
                type="button"
                class="py-2 text-sm font-medium text-red-600 hover:underline dark:text-red-400"
                @click="selected = item"
              >
                {{ t('history.remove') }}
              </button>
            </li>
          </ul>
          <div v-if="page > 1 || data.more" class="flex justify-between">
            <button class="btn btn-secondary" :disabled="page <= 1" @click="load(page - 1)">
              {{ t('history.newer') }}
            </button>
            <button class="btn btn-secondary" :disabled="!data.more" @click="load(page + 1)">
              {{ t('history.older') }}
            </button>
          </div>
        </template>
      </template>
    </div>
    <template #footer>
      <button class="btn btn-secondary" :disabled="deleting" @click="back">
        {{ t(selected ? 'history.cancel' : 'history.backToPolicy') }}
      </button>
      <button
        v-if="selected"
        type="button"
        class="btn bg-red-600 text-white hover:bg-red-700"
        :disabled="deleting"
        @click="remove"
      >
        {{ t('history.confirmRemove') }}
      </button>
    </template>
  </BaseDialog>
</template>
