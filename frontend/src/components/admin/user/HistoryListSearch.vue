<script setup lang="ts">
import Icon from '@/components/icons/Icon.vue'

defineProps<{ label: string; disabled?: boolean }>()
const query = defineModel<string>({ required: true })
</script>

<template>
  <label class="relative block min-w-0">
    <Icon name="search" size="sm" class="pointer-events-none absolute left-3 top-1/2 -translate-y-1/2 text-gray-400" />
    <input v-model="query" type="search" autocomplete="off" class="input pl-9" :aria-label="label" :placeholder="label" :disabled="disabled" @keydown.enter.prevent />
  </label>
</template>
