<script setup lang="ts">
import { computed, onUnmounted, ref, watch } from 'vue'
import type { SummaryReportInfo } from '@/api/historySummary'
import Icon from '@/components/icons/Icon.vue'
import { summaryStage } from './summaryProgress'

const props = defineProps<{ report: SummaryReportInfo; checking: boolean; notice: string }>()
defineEmits<{ refresh: [] }>()
const progress = computed(() => props.report.progress)
const now = ref(Date.now())
const received = ref(now.value)
watch(() => props.report, () => { received.value = now.value = Date.now() })
const ticker = setInterval(() => { now.value = Date.now() }, 1000)
onUnmounted(() => clearInterval(ticker))
const checked = computed(() => Date.parse(props.report.checked_at || '') || received.value)
const checkedTime = computed(() => new Date(checked.value).toLocaleTimeString('zh-CN', {
  timeZone: 'Asia/Shanghai', hour12: false
}))
// Only the clock advances locally. Counts and stages always come from the server.
const serverNow = computed(() => checked.value + (props.notice ? 0 : now.value - received.value))
const elapsed = computed(() => Math.max(0, serverNow.value - Date.parse(props.report.created)))
const waiting = computed(() => {
  const p = progress.value
  if (!p || (p.stage !== 'analyzing' && p.stage !== 'merging')) return null
  return Math.max(0, serverNow.value - Date.parse(p.since))
})
function duration(ms: number) {
  const seconds = Math.floor(ms / 1000)
  return [Math.floor(seconds / 60), seconds % 60].map(n => String(n).padStart(2, '0')).join(':')
}
const detail = computed(() => {
  const p = progress.value
  if (!p) return '这份报告没有分段进度，完成后会自动显示。'
  if (p.stage === 'saving') return '模型已返回全部结果，保存后会自动打开报告。'
  if (p.stage === 'accepted') return '后台正在准备模型请求，请勿重复提交。'
  if (p.stage === 'merging') return '分段整理已完成，正在等待模型返回最后一次结果。'
  return p.total > 1 ? '正在等待模型返回本段结果，全部整理后会合并为一份报告。' : '正在等待模型返回结果，完成后会自动打开报告。'
})
</script>

<template>
  <section class="card px-5 py-6 sm:px-8 sm:py-8" aria-label="报告生成进度">
    <div class="mx-auto max-w-3xl">
      <div class="flex flex-wrap items-center justify-between gap-2 text-xs">
        <span class="flex items-center gap-1.5 font-medium text-emerald-700 dark:text-emerald-400">
          <Icon name="checkCircle" size="sm" />后台已受理
        </span>
        <span class="muted tabular-nums">
          <span v-if="!notice && waiting !== null">本次等待 {{ duration(waiting) }} · </span>
          {{ notice ? '上次确认时' : '' }}已用时 {{ duration(elapsed) }}
        </span>
      </div>
      <div v-if="notice" role="alert" class="mt-4 rounded-xl bg-amber-50 p-4 text-amber-800 dark:bg-amber-900/40 dark:text-amber-200">
        <strong>{{ notice }}</strong>
        <p class="mt-1">上次确认的状态为「{{ summaryStage(progress) }}」。</p>
      </div>
      <div v-else class="mt-4" role="status" aria-atomic="true">
        <h2 class="flex items-center gap-2 text-lg font-semibold">
          <span class="h-4 w-4 shrink-0 rounded-full border-2 border-primary-200 border-t-primary-600 motion-safe:animate-spin" aria-hidden="true"></span>
          {{ summaryStage(progress) }}
        </h2>
        <p class="mt-1.5 leading-6 text-gray-600 dark:text-dark-200">{{ detail }}</p>
      </div>
      <div class="mt-5 flex flex-wrap items-center justify-between gap-2 text-xs">
        <span class="muted">{{ report.scope.keys.length }} 把密钥 · {{ report.threads }} 个会话 · {{ report.turns }} 轮问答</span>
        <strong v-if="progress" class="tabular-nums text-primary-700 dark:text-primary-300">
          模型调用已完成 {{ progress.completed }} / {{ progress.total }} 次
        </strong>
      </div>
      <div v-if="progress" role="progressbar" aria-label="模型调用完成次数" aria-valuemin="0"
        :aria-valuenow="progress.completed" :aria-valuemax="progress.total"
        class="mt-2.5 flex h-2 gap-1 overflow-hidden rounded-full">
        <div v-for="n in progress.total" :key="n" class="flex-1 rounded-sm"
          :class="n <= progress.completed ? 'bg-primary-500' : 'bg-gray-100 dark:bg-dark-700'"></div>
      </div>
      <p v-if="!notice && elapsed >= 1200000" class="mt-3 text-amber-700 dark:text-amber-300">
        已到任务时限，正在核对最终状态。请勿重复提交。
      </p>
      <div class="muted mt-6 flex flex-wrap items-center justify-between gap-2 border-t border-gray-100 pt-4 text-xs dark:border-dark-700">
        <span>可从「历史报告」继续查看。刷新进度不扣费。</span>
        <div class="flex flex-wrap items-center gap-x-3">
          <span class="tabular-nums">上次更新 {{ checkedTime }}（北京时间）</span>
          <button class="flex min-h-10 items-center gap-1 text-sm font-medium text-primary-600 disabled:opacity-60 dark:text-primary-400"
            :disabled="checking" @click="$emit('refresh')">
            <Icon name="refresh" :class="{ 'motion-safe:animate-spin': checking }" size="sm" />刷新进度
          </button>
        </div>
      </div>
    </div>
  </section>
</template>

<style scoped>
.muted {
  @apply text-gray-500 dark:text-dark-300;
}
</style>
