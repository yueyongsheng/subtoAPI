import { mount, flushPromises } from '@vue/test-utils'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import HistorySummary from '../HistorySummary.vue'
import type { HistoryKey } from '@/api/history'
const api = vi.hoisted(() => ({
  preview: vi.fn(),
  generate: vi.fn(),
  reports: vi.fn(),
  report: vi.fn(),
  source: vi.fn()
}))
vi.mock('@/api/historySummary', () => ({ summaryApi: api }))
const filter = {
  key_id: 12,
  page: 4,
  model: 'source-model',
  keyword: '订单',
  from: '2026-12-23',
  to: '2026-12-29'
}
const keys = [11, 12, 13].map((id) => ({
  id,
  name: '项目' + id,
  owner: true,
  allowed: true
})) as HistoryKey[]
const expires = new Date(Date.now() + 60000).toISOString()
const preview = {
  counts: [],
  threads: 4,
  turns: 31,
  calls: 1,
  skipped: 2,
  expires,
  token: 'preview-token',
  models: [
    { id: 'gpt-6.3-astra', efforts: ['low', 'medium', 'high', 'xhigh', 'max'] },
    { id: 'gpt-6.1-sol', efforts: ['low', 'medium'] }
  ],
  existing: []
}
const testNow = Date.now()
const running = (stage = 'analyzing', completed = 0, total = 3) => ({
  id: 'one', state: 'running', model: 'gpt-6.3-astra', effort: 'max',
  scope: { keys: [11, 12], filter, billing_key: 12 }, expires,
  created: new Date(testNow - 125000).toISOString(),
  checked_at: new Date(testNow).toISOString(), threads: 27, turns: 115,
  progress: { stage, completed, total, since: new Date(testNow - 9000).toISOString() }
})
const ready = {
  id: 'one',
  state: 'ready',
  model: 'gpt-6.3-astra',
  effort: 'xhigh',
  scope: { keys: [11, 12], filter, billing_key: 12 },
  expires,
  source_keys: [11, 12],
  content: {
    headline: '研发进度',
    items: [{ project: '商品', title: '测试', status: '已确认', detail: '通过', sources: [1, 2] }],
    tips: [],
    followups: []
  }
}
async function view() {
  const v = mount(HistorySummary, {
    props: { filter, keys },
    global: {
      stubs: {
        Icon: true,
        BaseDialog: { props: ['show'], template: '<div v-if="show"><slot/><slot name="footer"/></div>' }
      }
    }
  })
  await flushPromises()
  return v
}
async function click(v: Awaited<ReturnType<typeof view>>, name: string) {
  const b = v.findAll('button').find((b) => b.text().includes(name))
  expect(b, name).toBeTruthy()
  await b!.trigger('click')
  await flushPromises()
}
beforeEach(() => {
  vi.resetAllMocks()
  api.preview.mockResolvedValue(preview)
  api.generate.mockResolvedValue(ready)
  api.report.mockResolvedValue(ready)
})
describe('HistorySummary', () => {
  it('uses the submitted filter, searches across selection and keeps billing independent of key ordering', async () => {
    const v = await view()
    expect(api.preview.mock.calls[0][0]).toMatchObject({
      keys: [12],
      billing_key: 12,
      filter: { ...filter, page: 1 }
    })
    expect(v.text()).toContain('31 轮问答')
    await click(v, '选择密钥')
    await v.get('input[type=search]').setValue('11')
    await click(v, '全选匹配结果')
    await click(v, '确定')
    expect(api.preview.mock.calls.at(-1)?.[0]).toMatchObject({ keys: [11, 12], billing_key: 12 })
    expect(api.generate).not.toHaveBeenCalled()
    v.unmount()
  })
  it('requires confirmation, supports all five efforts and never silently changes effort', async () => {
    const v = await view()
    await click(v, '按量计费')
    expect(v.text()).toContain('查看已有报告不扣费')
    await click(v, '更换')
    for (const label of ['低', '中', '高', '极高', 'Max']) expect(v.text()).toContain(label)
    expect(v.text()).not.toContain('Ultra')
    await click(v, 'GPT-6.1 Sol')
    expect(v.get('button.btn-primary[disabled]').exists()).toBe(true)
    await click(v, '低')
    await click(v, '确定')
    expect(api.generate).not.toHaveBeenCalled()
    await click(v, '同意并生成')
    expect(api.generate).toHaveBeenCalledWith(
      expect.anything(),
      'gpt-6.1-sol',
      'low',
      'preview-token',
      undefined
    )
    v.unmount()
  })
  it('reuses the report, changes views and reads original text without a second generation', async () => {
    api.preview.mockResolvedValue({ ...preview, existing: [ready] })
    api.source.mockResolvedValue({
      at: new Date().toISOString(),
      prompt: '用户问题',
      answer: '最终结果'
    })
    const v = await view()
    await click(v, '查看已有报告')
    await click(v, '按密钥')
    expect(v.text()).toContain('项目11')
    await click(v, '原问答')
    expect(v.text()).toContain('最终结果')
    await click(v, '下一轮')
    expect(api.source).toHaveBeenLastCalledWith('one', 2)
    document.dispatchEvent(new Event('visibilitychange'))
    expect(api.preview).toHaveBeenCalledTimes(1)
    expect(api.generate).not.toHaveBeenCalled()
    v.unmount()
  })
  it('disables empty selection and clears access on revocation', async () => {
    api.preview.mockResolvedValue({ ...preview, turns: 0 })
    const v = await view()
    await click(v, '同意并生成')
    expect(api.generate).not.toHaveBeenCalled()
    api.reports.mockRejectedValue({ status: 403 })
    await click(v, '历史报告')
    expect(v.emitted('revoked')).toHaveLength(1)
    v.unmount()
  })
  it('shows actual validated calls, elapsed time, merge and save until ready, without resubmitting', async () => {
    vi.useFakeTimers()
    api.generate.mockResolvedValue(running('accepted'))
    api.report.mockResolvedValueOnce(running('analyzing', 1))
      .mockResolvedValueOnce(running('merging', 2))
      .mockResolvedValueOnce(running('saving', 3))
    const v = await view()
    try {
      await click(v, '同意并生成')
      expect(v.text()).toContain('第 2 / 2 段')
      expect(v.text()).toContain('已用时 02:05')
      expect(v.get('[role="progressbar"]').attributes('aria-valuenow')).toBe('1')
      await vi.advanceTimersByTimeAsync(1000)
      expect(v.text()).toContain('已用时 02:06')
      await vi.advanceTimersByTimeAsync(4000)
      expect(v.text()).toContain('正在合并')
      expect(v.get('[role="progressbar"]').attributes('aria-valuenow')).toBe('2')
      await vi.advanceTimersByTimeAsync(5000)
      expect(v.text()).toContain('正在保存报告')
      await vi.advanceTimersByTimeAsync(30000)
      expect(v.text()).toContain('研发进度')
      expect(api.report).toHaveBeenCalledTimes(4)
      expect(api.generate).toHaveBeenCalledTimes(1)
    } finally {
      v.unmount()
      vi.useRealTimers()
    }
  })
  it('keeps the accepted job on a lost status response and recovers with GET only', async () => {
    vi.useFakeTimers()
    api.generate.mockResolvedValue(running('accepted'))
    api.report.mockRejectedValueOnce({ status: 0, message: 'internal text' })
      .mockResolvedValueOnce(running('merging', 2))
    const v = await view()
    try {
      await click(v, '同意并生成')
      expect(v.text()).toContain('后台已受理')
      expect(v.text()).toContain('进度暂时无法更新')
      expect(v.text()).not.toContain('internal text')
      await vi.advanceTimersByTimeAsync(5000)
      expect(v.text()).toContain('正在合并')
      expect(v.text()).not.toContain('暂时无法更新')
      await click(v, '刷新进度')
      expect(v.text()).toContain('研发进度')
      await vi.advanceTimersByTimeAsync(30000)
      expect(api.report).toHaveBeenCalledTimes(3)
      expect(api.generate).toHaveBeenCalledTimes(1)
    } finally {
      v.unmount()
      vi.useRealTimers()
    }
  })
  it('shows which phase failed without retrying a billable request', async () => {
    vi.useFakeTimers()
    const failed = running('merging', 2)
    api.generate.mockResolvedValue(running('accepted'))
    api.report.mockResolvedValue({
      ...failed, state: 'failed', progress: { ...failed.progress, failure: 'timeout' }
    })
    const v = await view()
    try {
      await click(v, '同意并生成')
      expect(v.text()).toContain('合并报告时超时')
      expect(v.text()).toContain('2 / 3')
      expect(v.text()).toContain('不会自动重试')
      expect(v.find('[role="progressbar"]').exists()).toBe(false)
      await vi.advanceTimersByTimeAsync(30000)
      await click(v, '重新核对范围')
      expect(api.generate).toHaveBeenCalledTimes(1)
      expect(api.report).toHaveBeenCalledTimes(1)
    } finally {
      v.unmount()
      vi.useRealTimers()
    }
  })
  it('pauses after three failed rechecks, clears on revocation and never starts a new run', async () => {
    vi.useFakeTimers()
    api.preview.mockResolvedValue({ ...preview, existing: [{ ...running(), effort: 'xhigh' }] })
    api.report.mockRejectedValue({ status: 503 })
    const v = await view()
    try {
      await click(v, '查看生成进度')
      await vi.advanceTimersByTimeAsync(42000)
      expect(api.report).toHaveBeenCalledTimes(4)
      expect(v.text()).toContain('已暂停自动查询')
      api.report.mockRejectedValueOnce({ status: 403 })
      await click(v, '刷新进度')
      expect(v.emitted('revoked')).toHaveLength(1)
      expect(v.text()).not.toContain('115 轮')
      expect(api.generate).not.toHaveBeenCalled()
    } finally {
      v.unmount()
      vi.useRealTimers()
    }
  })
  it('leaves a lost submission unconfirmed and directs the user to existing reports', async () => {
    api.generate.mockRejectedValue({ status: 0 })
    api.reports.mockResolvedValue([running('analyzing', 0, 1)])
    api.report.mockResolvedValue(running('analyzing', 0, 1))
    const v = await view()
    await click(v, '同意并生成')
    expect(v.text()).toContain('无法确认是否已受理')
    await click(v, '历史报告')
    await click(v, '查看进度')
    expect(v.text()).toContain('正在生成报告')
    expect(v.text()).toContain('0 / 1')
    expect(v.text()).toContain('本次等待 00:09')
    expect(api.generate).toHaveBeenCalledTimes(1)
    v.unmount()
  })
  it('ignores late GETs after leaving the report and cancels the in-flight read', async () => {
    let resolve!: (value: unknown) => void
    api.report.mockReturnValue(new Promise((r) => { resolve = r }))
    api.generate.mockResolvedValue(running('accepted'))
    api.reports.mockResolvedValue([])
    const v = await view()
    await click(v, '同意并生成')
    expect(v.text()).toContain('后台已受理')
    const signal = api.report.mock.calls[0][1] as AbortSignal
    await click(v, '历史报告')
    expect(signal.aborted).toBe(true)
    resolve(ready)
    await flushPromises()
    expect(v.text()).not.toContain('研发进度')
    expect(v.text()).toContain('暂无有效报告')
    v.unmount()
  })
})
