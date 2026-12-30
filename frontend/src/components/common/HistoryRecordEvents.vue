<script setup lang="ts">
import { onMounted, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { historyApi, type RecordEvent } from '@/api/history'
import BaseDialog from './BaseDialog.vue'
const props = defineProps<{ adminUser?: number }>()
const emit = defineEmits<{ close: [] }>()
const { t } = useI18n()
const events = ref<RecordEvent[]>()
const error = ref(false)
const actions = { start: 'ctlStart', close: 'ctlClose', pause: 'ctlPause' }
onMounted(async () => {
  try { events.value = await historyApi.recordEvents(props.adminUser) } catch { error.value = true }
})
</script>
<template>
  <BaseDialog :show="true" :title="t('history.ctlLog')" @close="emit('close')">
    <p class="text-xs text-gray-500">{{ t('history.ctlLogHint') }}</p>
    <p v-if="error" role="alert">{{ t('history.error') }}</p>
    <p v-else-if="!events">{{ t('history.loading') }}</p>
    <p v-else-if="!events.length" class="py-4">{{ t('history.ctlEmpty') }}</p>
    <ul v-else class="divide-y divide-gray-100 text-sm dark:divide-dark-600">
      <li v-for="(e, index) in events" :key="index" class="space-y-1 py-3">
        <div class="flex flex-wrap justify-between gap-2">
          <strong>{{ t(e.by === 'admin' ? 'history.ctlAdmin' : 'history.ctlOwner') }} · {{ t('history.' + actions[e.action]) }}</strong>
          <time>{{ new Date(e.at).toLocaleString('zh-CN', { timeZone: 'Asia/Shanghai', hour12: false }) }}</time>
        </div>
        <p class="text-xs text-gray-500">{{ t('history.ctlCurrent', { id: e.user_id }) }} · #{{ e.key_id }} · {{ t(`history.ctlScope_${e.source}`) }}</p>
      </li>
    </ul>
    <template #footer><button class="btn btn-secondary" @click="emit('close')">{{ t('history.ctlBack') }}</button></template>
  </BaseDialog>
</template>
