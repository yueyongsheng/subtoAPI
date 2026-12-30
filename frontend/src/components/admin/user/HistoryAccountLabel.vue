<template>
  <span class="inline-flex min-w-0 items-center gap-2 text-left align-middle">
    <span class="shrink-0 rounded-full bg-primary-100 px-2 py-0.5 text-xs font-semibold text-primary-700 dark:bg-primary-900/50 dark:text-primary-200">#{{ id }}</span>
    <span v-if="email" class="min-w-0 whitespace-normal break-all font-medium">{{ email }}</span>
  </span>
</template>

<script setup lang="ts">
defineProps<{ id: number; email?: string }>()
</script>
