<template>
  <!-- The existing account editor is teleported before this dialog at z-50. -->
  <BaseDialog :show="true" :title="label('title')" width="wide" :z-index="49" @close="emit('close')">
    <div class="flex flex-wrap items-center justify-between gap-3">
      <div class="inline-flex gap-1 rounded-lg bg-gray-100 p-1 dark:bg-dark-800">
        <button
          v-for="tab in tabs" :key="tab.key" :aria-pressed="filter === tab.key" :data-testid="'rates-' + tab.key"
          class="rounded-md px-2.5 py-1.5 text-xs font-medium transition-colors"
          :class="filter === tab.key ? 'bg-white text-gray-900 shadow-sm dark:bg-dark-600 dark:text-white' : 'text-gray-500 hover:text-gray-800 dark:text-gray-400 dark:hover:text-white'"
          @click="filter = tab.key"
        >
          {{ label(tab.key) }} <span class="ml-1 tabular-nums" :class="{ 'text-red-600 dark:text-red-400': tab.key === 'risk' && tab.count }">{{ tab.count }}</span>
        </button>
      </div>
      <div class="flex flex-wrap items-center gap-2 text-xs text-gray-600 dark:text-gray-300">
        <label class="flex items-center gap-1.5">
          {{ label('formula') }}
          <input v-model.number="factor" type="number" step="any" min="0" class="input !w-16 !px-2 !py-1.5 text-sm" :aria-invalid="!validFactor" data-testid="rate-factor" />
        </label>
        <HelpTooltip :content="label('hint')" width-class="w-72" />
        <button class="btn btn-secondary !px-3 !py-1.5 text-xs" :disabled="busy" data-testid="rate-recheck" @click="recheck">
          <Icon name="refresh" size="sm" :class="{ 'animate-spin': busy }" />{{ label(busy ? 'checking' : 'recheck') }}
        </button>
      </div>
    </div>
    <div class="mt-4 flex flex-wrap items-center gap-x-4 gap-y-1 text-xs text-gray-500 dark:text-gray-400" aria-live="polite">
      <span v-if="busy">{{ label('progress', { done, total }) }}</span>
      <span v-else-if="checkedAt">{{ label('checked', { time: checkedTime, count: rows.length }) }}</span>
      <span v-if="unsupported">{{ label('unsupported', { count: unsupported }) }}</span>
      <span v-if="skipped">{{ label('skipped', { count: skipped }) }}</span>
      <span v-if="failed" class="text-amber-700 dark:text-amber-400">{{ label('failed', { count: failed }) }}</span>
    </div>
    <div v-if="error || !validFactor" role="alert" class="py-8 text-center text-sm text-red-600 dark:text-red-400">{{ label(error ? 'loadError' : 'factorError') }}</div>
    <div v-else-if="!visibleRows.length" class="py-10 text-center text-sm text-gray-500 dark:text-gray-400" role="status">
      {{ label(busy ? 'checking' : !rows.length ? 'noResults' : filter === 'risk' ? 'noRisk' : 'noChanges') }}
    </div>
    <div v-else class="mt-3 overflow-hidden rounded-lg border border-gray-200 dark:border-dark-700" role="table" :aria-label="label('title')">
      <div class="rate-grid hidden bg-gray-50 py-2.5 text-xs font-medium text-gray-500 dark:bg-dark-800 dark:text-gray-400 md:grid" role="row">
        <span role="columnheader">{{ label('account') }}</span>
        <span role="columnheader">{{ t('admin.accounts.columns.upstreamBillingRate') }}</span>
        <span role="columnheader">{{ label('threshold') }}</span>
        <span role="columnheader">{{ t('admin.accounts.columns.groups') }}</span>
        <span role="columnheader" class="text-right">{{ t('admin.accounts.columns.actions') }}</span>
      </div>
      <div v-for="row in visibleRows" :key="row.account_id" role="row" :data-account="row.account_id"
        class="rate-grid grid grid-cols-2 items-center gap-y-2.5 border-t border-gray-100 py-3 first-of-type:border-0 hover:bg-gray-50/60 dark:border-dark-700 dark:hover:bg-dark-800/50">
        <div role="cell" class="min-w-0 break-words text-sm font-medium text-gray-900 dark:text-gray-100">
          {{ row.name }} <span class="whitespace-nowrap text-xs font-normal text-gray-400">#{{ row.account_id }}</span>
        </div>
        <div role="cell" class="text-sm tabular-nums">
          <span class="block text-xs text-gray-500 md:hidden">{{ t('admin.accounts.columns.upstreamBillingRate') }}</span>
          <span v-if="row.changed && row.previous != null" class="mr-1 text-xs text-gray-500 dark:text-gray-400">{{ fmt(row.previous) }} →</span>
          <span class="font-medium text-gray-900 dark:text-gray-100">{{ fmt(row.rate) }}</span>
          <div v-if="row.delta != null" class="text-xs" :class="row.delta > 0 ? 'text-amber-700 dark:text-amber-400' : 'text-green-700 dark:text-green-400'">{{ percent(row.delta) }}</div>
        </div>
        <div role="cell" class="text-sm tabular-nums text-gray-700 dark:text-gray-200">
          <span class="block text-xs text-gray-500 md:hidden">{{ label('threshold') }}</span>{{ fmt(row.threshold) }}
        </div>
        <div role="cell" class="col-span-2 flex min-w-0 flex-wrap items-center gap-1.5 md:col-span-1">
          <span v-if="!row.bindings.length" class="text-xs text-gray-500">{{ label('unbound') }}</span>
          <button v-for="group in shownGroups(row)" :key="group.id" :data-group="group.id" :disabled="busy"
            class="inline-flex min-w-0 max-w-full items-center gap-1 rounded-md px-2 py-1 text-xs font-medium hover:underline"
            :class="group.rate_multiplier < row.threshold ? 'bg-red-50 text-red-700 dark:bg-red-900/30 dark:text-red-300' : 'bg-green-50 text-green-700 dark:bg-green-900/20 dark:text-green-300'"
            :title="label('editGroup')" @click="openGroup(group)">
            <Icon v-if="group.rate_multiplier < row.threshold" name="exclamationTriangle" size="xs" class="shrink-0" :aria-label="label('risk')" />
            <span class="min-w-0 break-all text-left">{{ group.name }}</span><span class="whitespace-nowrap font-semibold tabular-nums">{{ fmt(group.rate_multiplier) }}</span>
          </button>
          <button v-if="hiddenCount(row) > 0" class="rounded-md bg-gray-100 px-2 py-1 text-xs font-medium text-gray-600 hover:bg-gray-200 dark:bg-dark-700 dark:text-gray-300"
            :aria-expanded="expanded.has(row.account_id)" :aria-label="label(expanded.has(row.account_id) ? 'collapse' : 'expand')" @click="toggle(row.account_id)">
            {{ expanded.has(row.account_id) ? label('collapse') : '+' + hiddenCount(row) }}
          </button>
        </div>
        <div role="cell" class="col-start-2 row-start-1 text-right md:col-auto md:row-auto">
          <button class="inline-flex items-center gap-1 text-xs font-medium text-primary-600 hover:underline dark:text-primary-400" :disabled="busy" @click="emit('edit', row.account_id)">
            <Icon name="edit" size="xs" />{{ t('admin.accounts.editAccount') }}
          </button>
        </div>
      </div>
    </div>
  </BaseDialog>
  <BaseDialog :show="!!editing" :title="label('editGroup')" width="narrow" :z-index="60" :close-on-escape="!saving" :show-close-button="!saving" @close="editing = null">
    <form v-if="editing" class="space-y-4" @submit.prevent="saveGroup">
      <p class="break-words text-sm font-medium">{{ editing.name }} · {{ fmt(editing.rate_multiplier) }}</p>
      <label class="block text-sm">{{ label('groupRate') }}
        <input v-model.number="draft" class="input mt-1" type="number" min="0.0001" max="999999.9999" step="0.0001" :disabled="saving" required data-testid="group-rate" />
      </label>
      <p class="text-sm text-amber-700 dark:text-amber-400">{{ label('groupWarning') }}</p>
      <p v-if="saveError" role="alert" class="text-sm text-red-600 dark:text-red-400">{{ saveError }}</p>
      <div class="flex justify-end gap-2">
        <button type="button" class="btn btn-secondary" :disabled="saving" @click="editing = null">{{ t('common.cancel') }}</button>
        <button type="submit" class="btn btn-primary" :disabled="saving || !canSave" data-testid="save-group-rate">{{ t('common.save') }}</button>
      </div>
    </form>
  </BaseDialog>
</template>

<script setup lang="ts">
import { computed, onMounted, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { adminAPI } from '@/api/admin'
import BaseDialog from '@/components/common/BaseDialog.vue'
import HelpTooltip from '@/components/common/HelpTooltip.vue'
import Icon from '@/components/icons/Icon.vue'
import type { AdminGroup } from '@/types'
import { useRateCheck } from './useRateCheck'

const props = defineProps<{ userId: number }>()
const emit = defineEmits<{ close: []; edit: [id: number]; groups: [groups: AdminGroup[]] }>()
const { t } = useI18n()
const label = (key: string, values: Record<string, string | number> = {}) => t('admin.accounts.rateCheck.' + key, values)
const {
  factor, validFactor, busy, error, done, total, failed, skipped, unsupported, checkedAt, rows,
  run, updateGroup, updateAccount
} = useRateCheck(props.userId, groups => emit('groups', groups))
defineExpose({ updateAccount })
type Row = typeof rows.value[number]
const filter = ref<'risk' | 'changed' | 'all'>('risk')
const expanded = ref(new Set<number>())
const riskRows = computed(() => rows.value.filter(row => row.risk.length))
const changedRows = computed(() => rows.value.filter(row => row.changed))
const tabs = computed(() => [
  { key: 'risk', count: validFactor.value ? riskRows.value.length : '–' },
  { key: 'changed', count: changedRows.value.length },
  { key: 'all', count: rows.value.length }
] as const)
const visibleRows = computed(() => filter.value === 'risk' ? riskRows.value : filter.value === 'changed' ? changedRows.value : rows.value)
const checkedTime = computed(() => checkedAt.value?.toLocaleTimeString('zh-CN', { timeZone: 'Asia/Shanghai', hour12: false }) ?? '')
const fmt = (value: number) => Number(value.toPrecision(12)) + '×'
const percent = (value: number) => (value > 0 ? '+' : '') + Number(value.toFixed(2)) + '%'
const compactGroups = (row: Row) => row.risk.length ? row.risk : row.bindings.slice(0, 1)
const shownGroups = (row: Row) => expanded.value.has(row.account_id) ? row.bindings : compactGroups(row)
const hiddenCount = (row: Row) => row.bindings.length - compactGroups(row).length
function toggle(id: number) {
  if (expanded.value.has(id)) expanded.value.delete(id)
  else expanded.value.add(id)
}
function recheck() {
  expanded.value.clear()
  void run()
}
onMounted(recheck)

const editing = ref<AdminGroup | null>(null)
const draft = ref<number | ''>('')
const saving = ref(false)
const saveError = ref('')
const canSave = computed(() => editing.value?.status === 'active' && typeof draft.value === 'number' && draft.value > 0 && draft.value !== editing.value.rate_multiplier)
function openGroup(group: AdminGroup) {
  editing.value = group
  draft.value = group.rate_multiplier
  saveError.value = ''
}
async function saveGroup() {
  const group = editing.value
  const rate = draft.value
  if (!group || saving.value || !canSave.value || typeof rate !== 'number') return
  saving.value = true
  saveError.value = ''
  try {
    const current = await adminAPI.groups.getById(group.id)
    if (current.rate_multiplier !== group.rate_multiplier || current.name !== group.name || current.status !== 'active') {
      updateGroup(current)
      editing.value = current
      saveError.value = label('conflict')
      return
    }
    const updated = await adminAPI.groups.update(group.id, { rate_multiplier: rate })
    updateGroup(updated)
    editing.value = null
  } catch {
    saveError.value = label('saveError')
  } finally {
    saving.value = false
  }
}
</script>

<style scoped>
.rate-grid {
  padding-inline: 1rem;
  column-gap: 0.875rem;
  overflow-wrap: anywhere;
}
@media (min-width: 768px) {
  .rate-grid {
    grid-template-columns: minmax(0, 1.2fr) minmax(0, 1fr) minmax(0, 0.7fr) minmax(0, 1.9fr) minmax(5rem, auto);
  }
}
</style>
