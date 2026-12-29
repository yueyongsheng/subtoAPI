<script setup lang="ts">
import { computed, onMounted, onUnmounted, ref } from 'vue'
import SummaryProgressPanel from './SummaryProgressPanel.vue'
import { summaryStage, summaryFailure } from './summaryProgress'
import BaseDialog from '@/components/common/BaseDialog.vue'
import Icon from '@/components/icons/Icon.vue'
import type { HistoryKey, HistoryFilter, HistoryItem } from '@/api/history'
import {
  summaryApi,
  type SummaryPreview,
  type SummaryReport,
  type SummaryReportInfo,
  type SummaryScope,
  type SummaryWork
} from '@/api/historySummary'

const props = defineProps<{ keys: HistoryKey[]; filter: HistoryFilter }>()
const emit = defineEmits<{ back: []; revoked: [] }>()
const screen = ref<'compose' | 'history' | 'report'>('compose')
const dialog = ref<'' | 'keys' | 'model' | 'source' | 'dates'>('')
const error = ref('')
const busy = ref(false)
const sending = ref(false)
const checking = ref(false)
const statusNotice = ref('')
let missedChecks = 0
const billing = ref(false)
const preview = ref<SummaryPreview>()
const report = ref<SummaryReport>()
const reports = ref<SummaryReportInfo[]>([])
const source = ref<HistoryItem>()
const sourceNumbers = ref<number[]>([])
const currentSource = ref(0)
const byKey = ref(false)
const scope = ref<SummaryScope>({
  keys: [props.filter.key_id],
  billing_key: props.filter.key_id,
  filter: { ...props.filter, page: 1 }
})
const dates = ref({ ...props.filter })
const model = ref('gpt-6.3-astra')
const effort = ref('xhigh')
const levels: Record<string, string> = { low: '低', medium: '中', high: '高', xhigh: '极高', max: 'Max' }
const draftModel = ref(''),
  draftEffort = ref('')
const search = ref(''),
  picks = ref<number[]>([])
const matches = computed(() =>
  props.keys.filter((k) =>
    (k.name + ' #' + k.id).toLowerCase().includes(search.value.trim().toLowerCase())
  )
)
const keyName = (id: number) => props.keys.find((k) => k.id === id)?.name || '密钥 #' + id
const modelName = (name: string) =>
  name.replace('gpt-', 'GPT-').replace(/-([a-z])/, (_, l: string) => ' ' + l.toUpperCase())
const labelDate = (v: string) =>
  new Date(v).toLocaleString('sv-SE', { timeZone: 'Asia/Shanghai' }).slice(0, 16)
const range = (f: HistoryFilter) =>
  f.from + ' ' + (f.from_time || '00:00') + ' 至 ' + f.to + ' ' + (f.to_time || '23:59')
const draftLevels = computed(
  () => preview.value?.models.find((m) => m.id === draftModel.value)?.efforts ?? []
)
const valid = computed(() =>
  preview.value?.models.some((m) => m.id === model.value && m.efforts.includes(effort.value))
)
const existing = computed(() =>
  preview.value?.existing?.find((r) => r.model === model.value && r.effort === effort.value)
)
const dateMode = computed(() =>
  [1, 0, 7].find((n) => {
    const d = days(n),
      f = scope.value.filter
    return d.from === f.from && d.to === f.to && d.from_time === f.from_time && d.to_time === f.to_time
  })
)
function days(n: number) {
  const now = Date.now() + 8 * 3600000
  const date = (ago: number) => new Date(now - ago * 86400000).toISOString().slice(0, 10)
  return {
    from: date(n === 0 ? 1 : n - 1),
    to: date(n === 0 ? 1 : 0),
    from_time: '00:00',
    to_time: '23:59'
  }
}
function setDates(n: number) {
  Object.assign(scope.value.filter, days(n))
  void review()
}
function openDates() {
  dates.value = { ...scope.value.filter }
  dialog.value = 'dates'
}
function setCustom() {
  scope.value.filter = { ...dates.value }
  dialog.value = ''
  void review()
}
function openPicks() {
  picks.value = [...scope.value.keys]
  search.value = ''
  dialog.value = 'keys'
}
function selectAll() {
  picks.value = [...new Set([...picks.value, ...matches.value.map((k) => k.id)])]
}
function applyKeys() {
  const keys = [...picks.value].sort((a, b) => a - b)
  if (!keys.length) return
  scope.value.keys = keys
  if (!keys.includes(scope.value.billing_key))
    scope.value.billing_key = keys.includes(props.filter.key_id) ? props.filter.key_id : keys[0]
  dialog.value = ''
  void review()
}
function openModel() {
  draftModel.value = model.value
  draftEffort.value = effort.value
  dialog.value = 'model'
}
function applyModel() {
  if (!draftLevels.value.includes(draftEffort.value)) return
  model.value = draftModel.value
  effort.value = draftEffort.value
  dialog.value = ''
}
const sourceNames = (item: SummaryWork) => [
  ...new Set(item.sources.map((n) => report.value?.source_keys?.[n - 1] ?? 0))
]
const groups = computed(() => {
  const grouped = new Map<string, SummaryWork[]>()
  for (const item of report.value?.content?.items ?? []) {
    const ids = byKey.value ? sourceNames(item).map((id) => keyName(id) + ' · #' + id) : [item.project]
    for (const k of ids) {
      if (!grouped.has(k)) grouped.set(k, [])
      grouped.get(k)?.push(item)
    }
  }
  return [...grouped].map(([name, items]) => ({ name, items }))
})
let serial = 0,
  controller: AbortController | undefined,
  timer: ReturnType<typeof setTimeout> | undefined,
  expiry: ReturnType<typeof setTimeout> | undefined
function reset() {
  ++serial
  checking.value = false
  statusNotice.value = ''
  missedChecks = 0
  controller?.abort()
  clearTimeout(timer)
  clearTimeout(expiry)
  error.value = ''
  busy.value = false
  billing.value = false
  source.value = undefined
  dialog.value = ''
  report.value = undefined
  preview.value = undefined
  reports.value = []
  byKey.value = false
  return serial
}
function failure(e: unknown) {
  const err = e as { status?: number; message?: string }
  if (err.status === 403 || err.status === 401) {
    reset()
    emit('revoked')
    return
  }
  error.value = err.message || '暂时无法读取汇总，请稍后重试。'
}
function checkExpiry() {
  clearTimeout(expiry)
  const dates = [
    report.value?.expires,
    preview.value?.turns ? preview.value.expires : undefined,
    ...reports.value.map((r) => r.expires)
  ].filter((d): d is string => !!d)
  if (!dates.length) return
  const left = Math.min(...dates.map(Date.parse)) - Date.now()
  if (!Number.isFinite(left) || left <= 0) {
    reset()
    screen.value = 'compose'
    error.value = '部分问答已过期，请重新核对范围。'
    return
  }
  expiry = setTimeout(checkExpiry, Math.min(2147483647, left))
}
async function review() {
  const id = reset()
  screen.value = 'compose'
  busy.value = true
  controller = new AbortController()
  try {
    const data = await summaryApi.preview(scope.value, controller.signal)
    if (id === serial) {
      preview.value = data
      checkExpiry()
    }
  } catch (e) {
    if (id === serial) failure(e)
  } finally {
    if (id === serial) busy.value = false
  }
}
async function generate() {
  if (sending.value || busy.value || !preview.value?.turns || !valid.value) return
  if (existing.value && existing.value.state !== 'failed') {
    void openReport(existing.value)
    return
  }
  sending.value = true
  error.value = ''
  const id = serial
  try {
    const data = await summaryApi.generate(
      scope.value,
      model.value,
      effort.value,
      preview.value.token,
      existing.value?.id
    )
    if (id === serial) void openReport(data)
  } catch (e) {
    if (id === serial) {
      preview.value = undefined
      const code = (e as { status?: number }).status
      if (!code || code >= 500 || code === 408) {
        error.value = '暂时无法确认是否已受理。请先查看「历史报告」，不要重复提交。'
      } else failure(e)
    }
  } finally {
    sending.value = false
  }
}
async function history() {
  const id = reset()
  screen.value = 'history'
  busy.value = true
  try {
    const data = await summaryApi.reports()
    if (id === serial) {
      reports.value = data
      checkExpiry()
    }
  } catch (e) {
    if (id === serial) failure(e)
  } finally {
    if (id === serial) busy.value = false
  }
}
function openReport(info: SummaryReportInfo) {
  reset()
  screen.value = 'report'
  report.value = info
  checkExpiry()
  void readReport()
}

// The timer, manual refresh and recovery only read the same report. Never
// replay a generation request, even when its first status check is lost.
async function readReport(manual = false) {
  if (!report.value || checking.value || screen.value !== 'report') return
  const id = serial
  clearTimeout(timer)
  if (manual) missedChecks = 0
  checking.value = true
  controller = new AbortController()
  try {
    const data = await summaryApi.report(report.value.id, controller.signal)
    if (id !== serial) return
    statusNotice.value = ''
    missedChecks = 0
    report.value = data
    checkExpiry()
    if (id === serial && data.state === 'running') {
      timer = setTimeout(() => void readReport(), 5000)
    }
  } catch (e) {
    if (id !== serial) return
    const status = (e as { status?: number }).status
    if (status === 401 || status === 403) {
      failure(e)
      return
    }
    if (status && status < 500 && status !== 408 && status !== 429) {
      reset()
      screen.value = 'history'
      error.value = '该报告暂不可用，请重新查看历史报告。'
      return
    }
    const delays = [5000, 10000, 20000]
    const delay = delays[missedChecks++]
    const issue = report.value?.state === 'running' ? '进度暂时无法更新' : '暂时无法读取报告'
    statusNotice.value = delay
      ? issue + '，' + delay / 1000 + ' 秒后自动重查。不会重复提交。'
      : issue + '，已暂停自动查询。请检查网络后手动刷新。'
    if (delay) timer = setTimeout(() => void readReport(), delay)
  } finally {
    if (id === serial) checking.value = false
  }
}
function update(r: SummaryReportInfo) {
  scope.value = { ...r.scope, keys: [...r.scope.keys], filter: { ...r.scope.filter } }
  model.value = r.model
  effort.value = r.effort
  void review()
}
async function evidence(ids: number[], idx = 0) {
  if (!report.value || !ids.length) return
  const id = ++serial
  source.value = undefined
  sourceNumbers.value = ids
  currentSource.value = idx
  dialog.value = 'source'
  try {
    const data = await summaryApi.source(report.value.id, ids[idx])
    if (id === serial && dialog.value === 'source') source.value = data
  } catch (e) {
    if (id === serial) {
      dialog.value = ''
      failure(e)
    }
  }
}
function closeDialog() {
  dialog.value = ''
  source.value = undefined
}
function outside(event: Event) {
  if (!(event.target as Element)?.closest?.('.billing')) billing.value = false
}
function escape(event: KeyboardEvent) {
  if (event.key === 'Escape') billing.value = false
}
onMounted(() => {
  document.addEventListener('click', outside)
  document.addEventListener('keydown', escape)
  document.addEventListener('visibilitychange', checkExpiry)
  void review()
})
onUnmounted(() => {
  reset()
  document.removeEventListener('click', outside)
  document.removeEventListener('keydown', escape)
  document.removeEventListener('visibilitychange', checkExpiry)
})
</script>

<template>
  <div class="summaries mx-auto max-w-7xl space-y-5 text-sm text-gray-800 dark:text-gray-100">
    <button class="link" @click="emit('back')"><Icon name="arrowLeft" size="sm" />对话历史</button>
    <header class="flex flex-wrap items-center justify-between gap-3">
      <div>
        <h1 class="flex items-center gap-2 text-xl font-bold">
          <Icon name="sparkles" class="text-primary-500" />{{
            screen === 'history' ? '历史报告' : 'AI 智能汇总'
          }}
        </h1>
        <p v-if="screen === 'compose'" class="sub mt-1">
          从已授权的文字问答中整理工作进展、待办和建议。
        </p>
        <p v-if="report" class="sub mt-1">
          {{ range(report.scope.filter) }} · 北京时间 · {{ modelName(report.model) }}（{{
            levels[report.effort]
          }}）
        </p>
      </div>
      <div class="flex flex-wrap gap-2">
        <button
          v-if="screen !== 'history'"
          class="btn btn-secondary gap-1.5"
          :disabled="sending"
          @click="history"
        >
          <Icon name="clock" size="sm" />历史报告
        </button>
        <button v-if="screen !== 'compose'" class="btn btn-primary gap-1" @click="review">
          <Icon name="plus" size="sm" />新建汇总
        </button>
      </div>
    </header>
    <div
      v-if="error"
      role="alert"
      class="rounded-xl bg-amber-50 p-4 text-amber-800 dark:bg-amber-900/40 dark:text-amber-200"
    >
      {{ error }}
      <button class="underline" @click="screen === 'compose' ? review() : history()">
        {{ screen === 'compose' ? '重新核对' : '查看历史报告' }}
      </button>
    </div>
    <div
      v-if="screen === 'compose'"
      class="grid items-start gap-5 lg:grid-cols-[minmax(0,1fr)_minmax(17rem,31%)]"
    >
      <div class="card min-w-0 !overflow-visible">
        <h2 class="heading border-b border-gray-100 p-5 dark:border-dark-700">
          <Icon name="sparkles" class="text-primary-500" />新建汇总
        </h2>
        <fieldset class="space-y-6 p-4 sm:p-6" :disabled="sending">
          <section>
            <h3>汇总密钥 <span class="sub font-normal">可多选</span></h3>
            <button
              class="mt-2 flex min-h-12 w-full flex-wrap items-center gap-2 rounded-xl border border-gray-200 p-2 text-left dark:border-dark-600"
              @click="openPicks"
            >
              <span v-for="k in scope.keys.slice(0, 4)" :key="k" class="badge"
                ><span class="h-1.5 w-1.5 shrink-0 rounded-full bg-primary-500"></span
                >{{ keyName(k) }}</span
              >
              <span v-if="scope.keys.length > 4" class="sub">另 {{ scope.keys.length - 4 }} 把</span>
              <span class="link ml-auto">选择密钥 <Icon name="chevronDown" size="sm" /></span>
            </button>
          </section>
          <section>
            <h3>时间范围</h3>
            <div class="mt-2 grid grid-cols-4 gap-1.5 sm:flex sm:gap-2">
              <button
                v-for="n in [1, 0, 7]"
                :key="n"
                class="choice"
                :aria-pressed="dateMode === n"
                @click="setDates(n)"
              >
                {{ n === 7 ? '近 7 天' : n ? '今天' : '昨天' }}
              </button>
              <button class="choice" :aria-pressed="dateMode === undefined" @click="openDates">
                自定义
              </button>
            </div>
            <div class="mt-3 space-y-2 rounded-xl bg-gray-50 p-4 dark:bg-dark-800" aria-live="polite">
              <div class="sub">{{ range(scope.filter) }} · 北京时间</div>
              <p v-if="scope.filter.model || scope.filter.keyword" class="sub">
                原问答筛选 {{ scope.filter.model }}
                {{ scope.filter.keyword ? '关键词「' + scope.filter.keyword + '」' : '' }}
              </p>
              <strong v-if="busy">正在核对可用问答…</strong>
              <strong v-else-if="preview"
                >{{ scope.keys.length }} 把密钥 · {{ preview.threads }} 个会话 · {{
                  preview.turns
                }}
                轮问答</strong
              >
              <p v-if="preview?.skipped" class="sub">
                另有 {{ preview.skipped }} 轮缺少提问或最终答复，已跳过。
              </p>
              <p v-if="preview && !preview.turns">没有可汇总的完整问答，请调整密钥或时间范围。</p>
            </div>
          </section>
          <section v-if="scope.keys.length > 1">
            <label class="font-semibold"
              >结算密钥<select
                class="input mt-2 font-normal"
                v-model.number="scope.billing_key"
                @change="review"
              >
                <option v-for="id in scope.keys" :key="id" :value="id">
                  {{ keyName(id) }} · #{{ id }}
                </option>
              </select></label
            >
            <div class="sub mt-1">只通过此密钥结算，其他密钥仅提供问答。{{ preview?.group }}</div>
          </section>
          <div class="flex flex-wrap items-center gap-x-3 gap-y-2">
            <h3>汇总模型</h3>
            <span class="font-medium">{{ modelName(model) }}</span
            ><span class="badge">{{ levels[effort] }}</span>
            <div class="billing relative">
              <button
                class="flex min-h-10 items-center gap-1 text-xs text-amber-700 dark:text-amber-300"
                :aria-expanded="billing"
                @click="billing = !billing"
              >
                <Icon name="infoCircle" size="sm" />按量计费
              </button>
              <div
                v-if="billing"
                role="note"
                class="bill-note absolute bottom-full z-20 w-64 rounded-xl border bg-white p-4 text-sm shadow-lg dark:border-dark-600 dark:bg-dark-800"
              >
                <button aria-label="关闭说明" class="float-right" @click="billing = false">
                  <Icon name="x" size="sm" /></button
                ><b>生成和更新汇总会扣费</b>
                <p class="mt-2 leading-6">
                  按所选模型的平台单价和实际用量计费，规则与普通请求一致。查看已有报告不扣费。
                </p>
              </div>
            </div>
            <button class="link ml-auto" :disabled="!preview" @click="openModel">
              更换 <Icon name="chevronRight" size="sm" />
            </button>
          </div>
          <p v-if="preview && !valid" role="status" class="text-amber-700">
            当前分组不支持该选项，请点击「更换」选择可用模型和强度。
          </p>
          <div class="space-y-2 border-t border-gray-100 pt-4 dark:border-dark-700">
            <p v-if="sending" role="status" class="text-primary-700 dark:text-primary-300">
              正在提交并核对问答，等待后台确认受理，请勿重复提交。
            </p>
            <p v-if="existing?.state === 'failed'" class="text-amber-700">
              上次生成失败，已发生的用量可能已计费。再次生成会发起新请求。
            </p>
            <p
              v-if="preview && preview.calls > 1 && (!existing || existing.state === 'failed')"
              class="text-amber-700 dark:text-amber-300"
            >
              内容较长，将分段整理并合并，计划调用 {{ preview.calls }} 次，按实际请求计费。
            </p>
            <div class="flex flex-wrap items-center justify-between gap-3">
              <span class="sub max-w-md">{{
                existing && existing.state !== 'failed'
                  ? '相同范围已有报告，直接打开不重复扣费。'
                  : '确认后，模型服务商将分析所选的脱敏文字问答。'
              }}</span>
              <button
                class="btn btn-primary min-h-11 w-full gap-1.5 sm:w-auto"
                :disabled="busy || !preview?.turns || !valid || sending"
                @click="generate"
              >
                <Icon name="sparkles" size="sm" />{{
                  sending
                    ? '正在提交…'
                    : existing?.state === 'ready'
                      ? '查看已有报告'
                      : existing?.state === 'running'
                        ? '查看生成进度'
                        : existing?.state === 'failed'
                          ? '同意并重试'
                          : '同意并生成'
                }}
              </button>
            </div>
          </div>
        </fieldset>
      </div>
      <aside class="space-y-4">
        <div class="hero hidden lg:block">
          <Icon name="document" size="xl" class="float-right text-primary-500" />
          <h3>一份报告，两个视角</h3>
          <p class="sub mt-2">按项目看进展，按密钥看明细。<br />每项工作都能回到原问答。</p>
        </div>
        <section class="card p-5">
          <div class="flex justify-between gap-2">
            <h3>本次包含的问答</h3>
            <button class="link" :disabled="sending" @click="openPicks">调整范围</button>
          </div>
          <div v-for="c in preview?.counts" :key="c.key" class="line flex items-center gap-3">
            <Icon name="key" class="shrink-0 text-primary-500" />
            <div class="min-w-0 flex-1">
              <b>{{ keyName(c.key) }}</b>
              <p class="sub mt-1">密钥 #{{ c.key }} · {{ c.threads }} 个会话</p>
            </div>
            <b>{{ c.turns }} 轮</b>
          </div>
          <p class="sub mt-3">仅包含已授权且仍在保留期内的问答。</p>
        </section>
      </aside>
    </div>
    <section v-if="screen === 'history'" class="card p-5">
      <p v-if="busy">正在读取报告…</p>
      <p v-else-if="!reports.length && !error" class="py-10 text-center">
        暂无有效报告。生成后可在这里查看。
      </p>
      <div v-for="r in reports" :key="r.id" class="line flex flex-wrap items-center gap-3">
        <div class="min-w-0 flex-1 basis-60">
          <b>{{ range(r.scope.filter) }}</b>
          <p class="sub mt-1">
            {{ r.scope.keys.map(keyName).join('、') }} · {{ r.turns }} 轮 · {{ modelName(r.model) }}（{{
              levels[r.effort]
            }}）
          </p>
          <p class="sub">{{ labelDate(r.created) }} 提交 · {{ labelDate(r.expires) }} 到期</p>
          <p v-if="r.state === 'running'" class="mt-1 text-xs text-primary-700 dark:text-primary-300">
            {{ summaryStage(r.progress) }}
            <span v-if="r.progress"> · 已完成 {{ r.progress.completed }} / {{ r.progress.total }} 次模型调用</span>
          </p>
          <p v-if="r.state === 'failed'" class="mt-1 text-xs text-amber-700 dark:text-amber-300">
            {{ summaryFailure(r.progress) }}
          </p>
        </div>
        <button class="btn btn-secondary" @click="openReport(r)">
          {{ r.state === 'running' ? '查看进度' : r.state === 'ready' ? '查看报告' : '生成失败' }}
        </button>
        <button v-if="r.state !== 'running'" class="link" @click="update(r)">
          {{ r.state === 'ready' ? '检查更新' : '重新核对' }}
        </button>
      </div>
    </section>
    <SummaryProgressPanel
      v-if="report?.state === 'running'"
      :report="report"
      :checking="checking"
      :notice="statusNotice"
      @refresh="readReport(true)"
    />
    <section v-else-if="statusNotice" class="card space-y-3 p-5" role="alert">
      <p>{{ statusNotice }}</p>
      <button class="link" :disabled="checking" @click="readReport(true)">重新读取报告</button>
    </section>
    <section v-else-if="checking" role="status" class="card p-8 text-center">正在读取报告…</section>
    <section v-else-if="report?.state === 'failed'" class="card space-y-3 p-6" role="alert">
      <h2 class="heading"><Icon name="exclamationCircle" class="text-amber-500" />报告生成失败</h2>
      <p>{{ summaryFailure(report.progress) }}</p>
      <p v-if="report.progress" class="sub">
        已通过校验的模型结果 {{ report.progress.completed }} / {{ report.progress.total }} 次
      </p>
      <p class="sub">已产生的用量可能计费，请核对使用记录。系统不会自动重试。</p>
      <button class="btn btn-secondary" @click="update(report)">重新核对范围</button>
    </section>
    <template v-if="report?.content">
      <section class="hero">
        <div class="flex flex-wrap items-center justify-between gap-2">
          <h3 class="flex items-center gap-2 text-primary-700 dark:text-primary-300">
            <Icon name="sparkles" size="sm" />工作概览
          </h3>
          <button class="link" @click="update(report)">
            检查更新 <Icon name="refresh" size="sm" />
          </button>
        </div>
        <h2 class="my-3 text-xl font-bold sm:text-2xl">{{ report.content.headline }}</h2>
        <p class="leading-7">{{ report.content.overview }}</p>
        <div class="mt-4 flex flex-wrap gap-x-5 gap-y-1 text-xs">
          <span>{{ report.scope.keys.length }} 把密钥</span
          ><span>{{ report.threads }} 个会话 · {{ report.turns }} 轮问答</span
          ><span>{{ report.content.items.length }} 项工作</span
          ><span>{{ report.content.followups?.length || 0 }} 项待跟进</span>
        </div>
      </section>
      <div class="grid items-start gap-5 lg:grid-cols-[minmax(0,1fr)_minmax(17rem,31%)]">
        <section class="card p-4 sm:p-5">
          <div class="flex flex-wrap items-center justify-between gap-2">
            <h2 class="heading"><Icon name="document" class="text-primary-500" />主要工作</h2>
            <div v-if="report.scope.keys.length > 1" class="flex gap-1">
              <button class="choice" :aria-pressed="!byKey" @click="byKey = false">按项目</button
              ><button class="choice" :aria-pressed="byKey" @click="byKey = true">按密钥</button>
            </div>
          </div>
          <div
            v-for="group in groups"
            :key="group.name"
            class="line grid gap-2 sm:grid-cols-[minmax(7rem,23%)_minmax(0,1fr)]"
          >
            <h3 class="text-primary-700 dark:text-primary-300">{{ group.name }}</h3>
            <div class="space-y-5">
              <article v-for="(item, i) in group.items" :key="i">
                <div class="flex flex-wrap items-center gap-2">
                  <b>{{ item.title }}</b
                  ><span class="badge" :class="item.status === '已确认' ? 'confirmed' : 'pending'">{{
                    item.status
                  }}</span>
                  <button class="link ml-auto" @click="evidence(item.sources)">原问答 ↗</button>
                </div>
                <p class="my-1.5 leading-6 text-gray-600 dark:text-dark-200">{{ item.detail }}</p>
                <p class="sub">
                  {{ byKey ? item.project : sourceNames(item).map(keyName).join('、') }} ·
                  {{ item.sources.length }} 轮问答
                </p>
              </article>
            </div>
          </div>
        </section>
        <aside class="space-y-4">
          <section v-for="field in ['followups', 'tips'] as const" :key="field" class="card p-5">
            <h2 class="heading">
              <Icon
                :name="field === 'tips' ? 'lightbulb' : 'clock'"
                :class="field === 'tips' ? 'text-teal-600' : 'text-amber-600'"
              />{{ field === 'tips' ? '复盘建议' : '待跟进' }}
            </h2>
            <p v-if="!report.content[field]?.length" class="sub mt-3">暂无相关事项</p>
            <button
              v-for="(item, i) in report.content[field]"
              :key="i"
              class="line flex w-full items-center justify-between gap-2 text-left leading-6 hover:text-primary-600"
              @click="evidence(item.sources)"
            >
              <span>{{ i + 1 }}. {{ item.text }}</span
              ><Icon name="chevronRight" class="shrink-0" size="sm" />
            </button>
          </section>
          <p class="sub">
            仅反映已保存的文字问答。共用密钥无法识别具体人员，重要结论请核对原问答。报告最晚保留至
            {{ labelDate(report.expires) }}。
          </p>
        </aside>
      </div>
    </template>
    <BaseDialog :show="dialog === 'keys'" title="选择密钥" @close="closeDialog">
      <input
        v-model="search"
        class="input"
        type="search"
        placeholder="搜索名称或编号"
        aria-label="搜索密钥"
      />
      <div class="flex flex-wrap items-center justify-between gap-2 py-4 text-sm">
        <button class="link" @click="selectAll">
          {{ search ? '全选匹配结果' : '全选' }}（{{ matches.length }}）</button
        ><span>已选 {{ picks.length }} 把</span><button class="link" @click="picks = []">清空</button>
      </div>
      <label
        v-for="k in matches"
        :key="k.id"
        class="flex min-h-12 cursor-pointer items-center gap-3 border-t border-gray-100 py-2 dark:border-dark-700"
        ><input type="checkbox" v-model="picks" :value="k.id" class="h-4 w-4" /><span class="break-all"
          >{{ k.name }} · #{{ k.id }}</span
        ></label
      >
      <p v-if="!matches.length" class="sub">没有匹配的密钥</p>
      <template #footer
        ><button class="btn btn-secondary" @click="closeDialog">取消</button
        ><button class="btn btn-primary" :disabled="!picks.length" @click="applyKeys">
          确定
        </button></template
      >
    </BaseDialog>
    <BaseDialog :show="dialog === 'model'" title="更换汇总模型" @close="closeDialog">
      <div class="space-y-2">
        <button
          v-for="m in preview?.models"
          :key="m.id"
          class="choice flex w-full items-center justify-between"
          :aria-pressed="draftModel === m.id"
          @click="draftModel = m.id"
        >
          {{ modelName(m.id) }}<Icon v-if="draftModel === m.id" name="check" size="sm" />
        </button>
      </div>
      <h3 class="mb-3 mt-6">推理强度</h3>
      <div class="efforts">
        <button
          v-for="e in draftLevels"
          :key="e"
          class="choice !px-0"
          :aria-pressed="draftEffort === e"
          @click="draftEffort = e"
        >
          {{ levels[e] }}
        </button>
      </div>
      <p v-if="!draftLevels.includes(draftEffort)" class="sub mt-3">请选择此模型支持的推理强度。</p>
      <template #footer
        ><button class="btn btn-secondary" @click="closeDialog">取消</button
        ><button
          class="btn btn-primary"
          :disabled="!draftLevels.includes(draftEffort)"
          @click="applyModel"
        >
          确定
        </button></template
      >
    </BaseDialog>
    <BaseDialog :show="dialog === 'dates'" title="自定义时间范围（北京时间）" @close="closeDialog">
      <form id="summary-dates" class="space-y-4" @submit.prevent="setCustom">
        <label class="block"
          >开始时间
          <div class="flex flex-wrap gap-2">
            <input v-model="dates.from" required type="date" class="input min-w-0 flex-1" /><input
              v-model="dates.from_time"
              required
              type="time"
              class="input !w-32"
            /></div
        ></label>
        <label class="block"
          >结束时间
          <div class="flex flex-wrap gap-2">
            <input v-model="dates.to" required type="date" class="input min-w-0 flex-1" /><input
              v-model="dates.to_time"
              required
              type="time"
              class="input !w-32"
            /></div
        ></label>
      </form>
      <template #footer
        ><button class="btn btn-secondary" @click="closeDialog">取消</button
        ><button class="btn btn-primary" form="summary-dates" type="submit">确定</button></template
      >
    </BaseDialog>
    <BaseDialog :show="dialog === 'source'" width="wide" title="回看原问答" @close="closeDialog">
      <div v-if="source" class="space-y-4 text-sm">
        <p class="sub">
          {{ keyName(report?.source_keys?.[sourceNumbers[currentSource] - 1] ?? 0) }} ·
          {{ labelDate(source.at) }} · 北京时间
        </p>
        <h3>提问</h3>
        <p
          class="whitespace-pre-wrap break-words rounded-lg bg-primary-50 p-4 leading-6 dark:bg-dark-800"
        >
          {{ source.prompt }}
        </p>
        <h3>AI 最终回复</h3>
        <p class="whitespace-pre-wrap break-words leading-6">{{ source.answer }}</p>
      </div>
      <p v-else>正在读取原问答…</p>
      <template #footer
        ><template v-if="sourceNumbers.length > 1"
          ><button
            class="link"
            :disabled="currentSource === 0"
            @click="evidence(sourceNumbers, currentSource - 1)"
          >
            上一轮</button
          ><span>{{ currentSource + 1 }} / {{ sourceNumbers.length }}</span
          ><button
            class="link"
            :disabled="currentSource === sourceNumbers.length - 1"
            @click="evidence(sourceNumbers, currentSource + 1)"
          >
            下一轮
          </button></template
        ><button class="btn btn-primary" @click="closeDialog">返回报告</button></template
      >
    </BaseDialog>
  </div>
</template>
<style scoped>
.summaries {
  overflow-wrap: anywhere;
}
.summaries h3,
h3 {
  @apply font-semibold;
}
.heading {
  @apply flex items-center gap-2 text-base font-semibold;
}
.link {
  @apply inline-flex min-h-8 items-center gap-1 text-sm font-medium text-primary-600 hover:text-primary-700 disabled:opacity-50 dark:text-primary-400;
}
.sub {
  @apply text-xs leading-5 text-gray-500 dark:text-dark-300;
}
.badge {
  @apply inline-flex max-w-full items-center gap-1.5 rounded-md bg-primary-50 px-2 py-1 text-xs font-medium text-primary-700 dark:bg-primary-900/30 dark:text-primary-300;
}
.confirmed {
  @apply bg-emerald-50 text-emerald-700 dark:bg-emerald-900/30 dark:text-emerald-300;
}
.pending {
  @apply bg-amber-50 text-amber-700 dark:bg-amber-900/30 dark:text-amber-300;
}
.line {
  @apply mt-4 border-t border-gray-100 pt-4 dark:border-dark-700;
}
.choice {
  @apply min-h-11 rounded-lg border border-gray-200 px-1.5 text-sm font-medium transition-colors hover:border-primary-400 sm:px-4 dark:border-dark-600;
}
.choice[aria-pressed='true'] {
  @apply border-primary-400 bg-primary-50 text-primary-700 dark:bg-primary-900/30 dark:text-primary-300;
}
.hero {
  @apply rounded-2xl border border-primary-100 bg-gradient-to-br from-white to-primary-50 p-5 dark:border-dark-700 dark:from-dark-800 dark:to-primary-900/20;
}
.efforts {
  display: grid;
  grid-template-columns: repeat(auto-fit, minmax(44px, 1fr));
  gap: 6px;
}
.bill-note {
  left: 50%;
  transform: translateX(-50%);
}
@media (max-width: 640px) {
  .billing {
    position: static;
  }
  .bill-note {
    left: 50%;
    bottom: auto;
    top: 50%;
    position: fixed;
    transform: translate(-50%, -50%);
    max-width: 90vw;
  }
  .choice {
    font-size: 13px;
  }
}
</style>
