<script setup lang="ts">
import { useI18n } from 'vue-i18n'
import type { HistoryDiagnostic } from '@/api/history'

defineProps<{ value: HistoryDiagnostic }>()
const { t } = useI18n()
const time = (v: string) =>
  new Date(v).toLocaleTimeString('en-GB', { timeZone: 'Asia/Shanghai', hour12: false })
</script>

<template>
  <div class="space-y-1 text-xs leading-relaxed text-gray-600 dark:text-gray-300">
    <p v-if="value.reason && value.at">
      {{ t('history.latestMain', { time: time(value.at) }) }} ·
      {{ t(`history.reason_${value.reason}`) }}
    </p>
    <p v-if="value.child_at">{{ t('history.childSeen', { time: time(value.child_at) }) }}</p>
  </div>
</template>
