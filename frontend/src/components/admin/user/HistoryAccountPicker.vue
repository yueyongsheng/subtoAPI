<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import type { HistoryPolicy, RecordAccount } from '@/api/history'
import Select from '@/components/common/Select.vue'
import Icon from '@/components/icons/Icon.vue'
import HistoryAccountLabel from './HistoryAccountLabel.vue'
import HistoryListPager from './HistoryListPager.vue'
import { matchesEntry, useHistoryPage, useManagedAccounts } from './historyLists'

const props = defineProps<{ policy: HistoryPolicy; busy: boolean }>()
const emit = defineEmits<{ account: [RecordAccount] }>()
const { t } = useI18n()
const { accounts, loading, failed, load } = useManagedAccounts()
const query = ref('')
const matches = computed(() => {
  const rows = accounts.value.filter(a => matchesEntry(a.user_id, a.email, query.value))
  const i = rows.findIndex(a => a.user_id === props.policy.user_id)
  if (i > 0) rows.unshift(...rows.splice(i, 1))
  return rows
})
const { page, pages, visible } = useHistoryPage(matches, 4)
const options = computed(() => visible.value.map(a => ({
  value: a.user_id,
  label: ('#' + a.user_id + ' ' + (a.email ?? '')).trim(),
  email: a.email
})))
watch(query, () => { page.value = 1 })
function open() {
  page.value = 1
  void load()
}
function choose(value: unknown) {
  if (props.busy || props.policy.user_id === value) return
  const target = visible.value.find(a => a.user_id === value)
  if (target) emit('account', target)
}
</script>

<template>
  <div class="min-w-0 grow basis-56">
    <div class="flex min-w-0 items-center gap-2 sm:gap-3">
      <label for="history-account" class="hidden shrink-0 font-semibold sm:block">{{ t('history.ctlAccountLabel') }}</label>
      <Select
        id="history-account"
        v-model:search-query="query"
        class="min-w-0 flex-1 sm:max-w-sm"
        :aria-label="t('history.ctlCurrent', { id: policy.user_id }) + ' ' + (policy.email ?? '')"
        :model-value="policy.user_id"
        :options="options"
        :disabled="busy"
        :loading="loading"
        :searchable="true"
        :remote="true"
        :search-placeholder="t('history.ctlAccountSearch')"
        :empty-text="t(failed ? 'history.error' : 'history.ctlNoAccounts')"
        @open="open"
        @update:model-value="choose"
      >
        <template #selected>
          <HistoryAccountLabel :id="policy.user_id" :email="policy.email" />
        </template>
        <template #option="{ option, selected }">
          <HistoryAccountLabel :id="Number(option.value)" :email="String(option.email ?? '')" />
          <Icon v-if="selected" name="check" size="sm" class="ml-auto shrink-0 text-primary-600" />
        </template>
        <template #footer>
          <div class="shrink-0 border-t p-2 dark:border-dark-600" @keydown.enter.stop @keydown.space.stop>
            <button v-if="failed" type="button" class="text-primary-600" @click="load">{{ t('history.retry') }}</button>
            <HistoryListPager v-else v-model="page" :pages="pages" data-testid="account-pages">
              {{ t('history.ctlAccountTotal', { n: matches.length }) }}
            </HistoryListPager>
          </div>
        </template>
      </Select>
    </div>
  </div>
</template>
