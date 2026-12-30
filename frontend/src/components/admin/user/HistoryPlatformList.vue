<script setup lang="ts">
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'
import type { RecordAccount } from '@/api/history'
import HistoryAccountLabel from './HistoryAccountLabel.vue'
import HistoryListPager from './HistoryListPager.vue'
import HistoryListSearch from './HistoryListSearch.vue'
import { matchesAccount, useHistoryPage, type PlatformFilters } from './historyLists'

const props = defineProps<{ accounts: RecordAccount[]; busy: boolean }>()
const emit = defineEmits<{ account: [RecordAccount, boolean] }>()
const filters = defineModel<PlatformFilters>({ required: true })
const { t } = useI18n()
const query = computed({
  get: () => filters.value.query,
  set: (query: string) => { filters.value = { ...filters.value, query, page: 1 } }
})
const status = computed({
  get: () => filters.value.status,
  set: (status: PlatformFilters['status']) => { filters.value = { ...filters.value, status, page: 1 } }
})
const requested = computed({
  get: () => filters.value.page,
  set: (page: number) => { filters.value = { ...filters.value, page } }
})
const matches = computed(() => props.accounts.filter(a => matchesAccount(a, filters.value)))
const { page, pages, visible } = useHistoryPage(matches, 5, requested)
const columns = [
  ['total', 'ctlManaged'], ['recording', 'ctlEnabled'],
  ['paused', 'ctlPaused'], ['startable', 'ctlCanStart']
] as const
</script>

<template>
  <div class="space-y-3" data-testid="platform-list">
    <div class="grid grid-cols-[minmax(0,1fr)_auto] gap-2 sm:grid-cols-[minmax(0,1fr)_auto_auto]">
      <HistoryListSearch v-model="query" :label="t('history.ctlAccountSearch')" class="col-span-full sm:col-span-1" :disabled="busy" />
      <select v-model="status" :disabled="busy" class="input min-w-0" :aria-label="t('history.ctlStatus')">
        <option value="">{{ t('history.ctlAllStatuses') }}</option>
        <option value="paused">{{ t('history.ctlHasPaused') }}</option>
        <option value="startable">{{ t('history.ctlHasStartable') }}</option>
        <option value="on">{{ t('history.ctlAllOn') }}</option>
        <option value="off">{{ t('history.ctlAllOff') }}</option>
      </select>
      <button type="button" class="btn btn-secondary" :disabled="busy || (!query && !status)" @click="filters = { query: '', status: '', page: 1 }">{{ t('history.reset') }}</button>
    </div>
    <div class="divide-y divide-gray-200 overflow-hidden rounded-xl border border-gray-200 dark:divide-dark-600 dark:border-dark-600">
      <div class="account-row hidden bg-gray-50 text-xs text-gray-500 dark:bg-dark-700 dark:text-gray-300 md:grid">
        <span>{{ t('history.ctlAccountIdentity') }}</span>
        <div class="grid grid-cols-4 gap-1 text-center"><span v-for="[key, label] in columns" :key="key">{{ t('history.' + label) }}</span></div>
        <span class="text-right">{{ t('history.ctlAction') }}</span>
      </div>
      <div v-for="a in visible" :key="a.user_id" class="account-row grid" :data-testid="'account-row-' + a.user_id">
        <HistoryAccountLabel :id="a.user_id" :email="a.email" />
        <div class="order-last grid grid-cols-4 gap-1 text-center text-xs tabular-nums md:order-none md:text-sm">
          <div v-for="[key, label] in columns" :key="key" :class="{ 'text-emerald-700 dark:text-emerald-400': a[key] && key === 'recording', 'text-amber-700 dark:text-amber-400': a[key] && key === 'paused' }">
            <span class="block text-xs text-gray-500 dark:text-gray-400 md:sr-only">{{ t('history.' + label) }}</span>{{ a[key] }}
          </div>
        </div>
        <div class="flex flex-wrap items-center justify-end gap-x-3 text-primary-600 dark:text-primary-400">
          <button type="button" :disabled="busy" class="py-1.5" @click="emit('account', a, false)">{{ t('history.ctlManage') }}</button>
          <button type="button" :disabled="busy" class="py-1.5" @click="emit('account', a, true)">{{ t('history.ctlConfigure') }}</button>
        </div>
      </div>
      <p v-if="!visible.length" class="p-5 text-center text-gray-500 dark:text-gray-400">{{ t('history.ctlNoAccounts') }}</p>
    </div>
    <HistoryListPager v-model="page" :pages="pages" :disabled="busy" data-testid="platform-pages">
      {{ t('history.ctlMatches', { count: matches.length, total: accounts.length }) }}
    </HistoryListPager>
  </div>
</template>

<style scoped>
.account-row {
  @apply min-w-0 items-center gap-2 px-3 py-2.5;
  grid-template-columns: minmax(0, 1fr);
}
@media (min-width: 768px) {
  .account-row { grid-template-columns: minmax(0, 1fr) minmax(0, 1.1fr) 8rem; }
}
</style>
