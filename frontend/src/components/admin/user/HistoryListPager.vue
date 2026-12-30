<script setup lang="ts">
import { useI18n } from 'vue-i18n'
import Icon from '@/components/icons/Icon.vue'

defineProps<{ pages: number; disabled?: boolean }>()
const page = defineModel<number>({ required: true })
const { t } = useI18n()
</script>

<template>
  <div class="flex flex-wrap items-center justify-between gap-2 text-xs text-gray-500 dark:text-gray-400">
    <span aria-live="polite"><slot /></span>
    <div v-if="pages > 1" class="flex items-center gap-1.5 tabular-nums">
      <button type="button" class="rounded-lg border p-2 disabled:opacity-40 dark:border-dark-600" :aria-label="t('history.ctlPrevious')" :disabled="disabled || page <= 1" @click="page--">
        <Icon name="chevronLeft" size="sm" />
      </button>
      <span aria-live="polite">{{ page }} / {{ pages }}</span>
      <button type="button" class="rounded-lg border p-2 disabled:opacity-40 dark:border-dark-600" :aria-label="t('history.ctlNext')" :disabled="disabled || page >= pages" @click="page++">
        <Icon name="chevronRight" size="sm" />
      </button>
    </div>
  </div>
</template>
