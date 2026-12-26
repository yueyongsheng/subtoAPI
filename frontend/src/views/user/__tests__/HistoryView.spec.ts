import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'
import { createI18n } from 'vue-i18n'
import HistoryView from '../HistoryView.vue'
import history from '@/i18n/locales/zh/history'
import type { HistoryFilter, HistoryPage } from '@/api/history'
const api = vi.hoisted(() => ({
  settings: vi.fn(),
  search: vi.fn(),
  toggle: vi.fn(),
  rename: vi.fn()
}))
vi.mock('@/api/history', () => ({ historyApi: api }))
vi.mock('@/stores/auth', () => ({
  useAuthStore: () => ({ user: { id: 1, conversation_history: true } })
}))
vi.mock('@/stores/app', () => ({ useAppStore: () => ({ showSuccess: vi.fn() }) }))
vi.mock('vue-router', () => ({ useRoute: () => ({ query: { key: '11' } }) }))
const keys = [11, 12].map((id) => ({
  id,
  name: 'Test ' + id,
  owner: true,
  viewer_id: 0,
  recording: false,
  quota_mib: 512,
  used_bytes: 0,
  retention_days: 7,
  generation: 3
}))
const policy = { keys, guard: '', quota_mib: 2048, warn_percent: 70, used_bytes: 0 }
function page(key: number, detail: boolean): HistoryPage {
  const now = new Date().toISOString()
  return {
    items: [
      {
        title: 'Topic ' + key,
        thread: 'a'.repeat(64),
        id: key,
        at: now,
        expires: new Date(Date.now() + 600000).toISOString(),
        model: 'fixture',
        status: 'complete',
        ungrouped: false,
        cost: 0.02,
        pending: 0,
        turns: 1,
        requests: 2,
        ...(detail ? { prompt: 'question ' + key, answer: '<strong>answer</strong>' } : {})
      }
    ],
    total: 1,
    turns: 1,
    requests: 2,
    cost: 0.02
  }
}
function render() {
  return mount(HistoryView, {
    global: {
      plugins: [createI18n({ legacy: false, locale: 'zh', messages: { zh: { history } } })],
      stubs: {
        AppLayout: { template: '<main><slot/></main>' },
        Icon: true,
        RouterLink: true,
        BaseDialog: { template: '<section><slot/><slot name="footer"/></section>' }
      }
    }
  })
}
let view: ReturnType<typeof render>
beforeEach(() => {
  api.settings.mockResolvedValue(policy)
  api.search.mockImplementation(async (f: HistoryFilter) => page(f.key_id, !!f.thread))
})
afterEach(() => {
  view.unmount()
  vi.resetAllMocks()
})
describe('Conversation history', () => {
  it('shows real unlinked activity and refreshes an empty day into a resumed turn', async () => {
    vi.useFakeTimers({ toFake: ['setTimeout', 'clearTimeout'] })
    try {
      const key = { ...keys[0], recording: true, consented_at: '2026-12-26T14:35:13Z' }
      api.settings.mockResolvedValue({ ...policy, keys: [key] })
      const now = new Date().toISOString()
      const initial = {
        total: 0, items: [], requests: 0, turns: 0, cost: 0, other_cost: 3,
        unlinked_requests: 27, before_recording_requests: 24, last_request_at: now,
        diagnostic: { reason: 'unmatched', at: now, child_at: now }
      }
      api.search.mockResolvedValueOnce(initial).mockImplementation(async (f: HistoryFilter) => {
        const p = page(11, !!f.thread)
        Object.assign(p.items[0], {
          title: '', status: 'running', missing_prompt: true, prompt: '', answer: ''
        })
        return p
      })
      view = render()
      await flushPromises()
      expect(view.text()).toContain('27 次请求未关联')
      expect(view.text()).toContain('本次开启记录前 24 次')
      expect(view.text()).toContain('开启后 3 次')
      expect(view.text()).toContain('2026-12-26 22:35:13')
      expect(view.text()).toContain('未匹配到已保存的提问')
      expect(view.text()).not.toContain(history.empty)
      expect(view.find('article').exists()).toBe(false)
      await vi.advanceTimersByTimeAsync(30000)
      await flushPromises()
      expect(view.get('article').text()).toContain('原提问未保存')
      expect(view.get('article').text()).toContain('执行中')
      expect(view.text()).toContain('接续任务')
      api.search.mockImplementation(async (f: HistoryFilter) => {
        const p = page(11, !!f.thread)
        Object.assign(p.items[0], { title: '', missing_prompt: true, prompt: '' })
        return p
      })
      await vi.advanceTimersByTimeAsync(30000)
      await flushPromises()
      expect(view.get('article').text()).toContain('<strong>answer</strong>')
      expect(view.get('article').text()).toContain('原提问未保存')
    } finally {
      vi.useRealTimers()
    }
  })

  it('picks up an interrupted task again without loading unchanged answers', async () => {
    vi.useFakeTimers({ toFake: ['setTimeout', 'clearTimeout'] })
    try {
      api.settings.mockResolvedValue({ ...policy, keys: [{ ...keys[0], recording: true }] })
      let status = 'interrupted'
      api.search.mockImplementation(async (f: HistoryFilter) => {
        const p = page(11, !!f.thread)
        p.items[0].status = status
        return p
      })
      view = render()
      await flushPromises()
      expect(view.get('article').text()).toContain('未收到完整答复')
      expect(view.get('article').text()).not.toContain('<strong>answer</strong>')
      status = 'running'
      await vi.advanceTimersByTimeAsync(30000)
      await flushPromises()
      expect(view.get('article').text()).toContain('执行中')
      status = 'complete'
      await vi.advanceTimersByTimeAsync(30000)
      await flushPromises()
      expect(view.get('article').text()).toContain('<strong>answer</strong>')
      await vi.advanceTimersByTimeAsync(120000)
      await flushPromises()
      expect(api.search.mock.calls.filter(([f]) => f.thread)).toHaveLength(3)
      expect(api.search.mock.calls.filter(([f]) => !f.thread)).toHaveLength(4)
    } finally {
      vi.useRealTimers()
    }
  })

  it('does not poll empty results after stopping or leak an owner diagnostic to a viewer', async () => {
    vi.useFakeTimers({ toFake: ['setTimeout', 'clearTimeout'] })
    try {
      api.settings.mockResolvedValue({ ...policy, keys: [{ ...keys[0], owner: false }] })
      const now = new Date().toISOString()
      api.search.mockResolvedValue({
        total: 0, items: [], unlinked_requests: 15, last_request_at: now,
        diagnostic: { reason: 'unmatched', at: now }, requests: 0, turns: 0, cost: 0
      })
      view = render()
      await flushPromises()
      await vi.advanceTimersByTimeAsync(65000)
      expect(view.text()).not.toContain('15 次请求未关联')
      expect(view.text()).not.toContain('未匹配到已保存的提问')
      expect(api.search).toHaveBeenCalledTimes(1)
    } finally {
      vi.useRealTimers()
    }
  })

  it('shows a single text pair and skips incomplete steps from an older server', async () => {
    const data = page(11, true)
    for (const status of ['pending', 'partial', 'complete']) {
      data.items.push({
        ...data.items[0],
        id: 100 + data.items.length,
        status,
        prompt: 'intermediate step',
        answer: status === 'complete' ? '' : 'tool progress'
      })
    }
    api.search.mockResolvedValueOnce(page(11, false)).mockResolvedValueOnce(data)
    view = render()
    await flushPromises()
    expect(view.findAll('article')).toHaveLength(1)
    expect(view.text()).toContain('最终文字答复')
    expect(view.text()).toContain('question 11')
    expect(view.text()).not.toContain('intermediate step')
    expect(view.text()).not.toContain(history.pending)
    expect(view.text()).not.toContain(history.noReply)
  })

  it('shows the question immediately, hides intermediate output and refreshes the final answer', async () => {
    vi.useFakeTimers({ toFake: ['setTimeout', 'clearTimeout'] })
    try {
      const summary = page(11, false)
      const detail = page(11, true)
      summary.items[0].status = detail.items[0].status = 'running'
      detail.items[0].answer = 'never show progress'
      api.search.mockResolvedValueOnce(summary).mockResolvedValueOnce(detail)
      view = render()
      await flushPromises()
      expect(view.get('article').text()).toContain('执行中')
      expect(view.get('article').text()).toContain('question 11')
      expect(view.text()).not.toContain('never show progress')
      await vi.advanceTimersByTimeAsync(30000)
      await flushPromises()
      expect(view.get('article').text()).toContain('<strong>answer</strong>')
      expect(view.text()).not.toContain('执行中')
      await vi.advanceTimersByTimeAsync(60000)
      expect(api.search).toHaveBeenCalledTimes(4)
    } finally {
      vi.useRealTimers()
    }
  })

  it('requests one key and date, displays text safely, and offers one-click consent', async () => {
    view = render()
    await flushPromises()
    const today = new Date(Date.now() + 8 * 3600000).toISOString().slice(0, 10)
    expect(api.search.mock.calls[0][0]).toMatchObject({
      key_id: 11,
      from: today,
      to: today,
      page: 1
    })
    expect(view.text()).toContain('question 11')
    expect(view.text()).toContain('<strong>answer</strong>')
    expect(view.find('article strong').exists()).toBe(false)
    expect(api.toggle).not.toHaveBeenCalled()
    expect(view.text()).toContain('保留 7 天')
    expect(view.text()).toContain(history.consent)
    expect(view.text()).not.toContain(history.remove)
    expect(view.text()).toContain('aaaaaaaaaaaa')
    expect(view.find('input[type=checkbox]').exists()).toBe(false)
    api.toggle.mockResolvedValue(policy)
    await view
      .findAll('button')
      .find((b) => b.text() === history.acceptStart)!
      .trigger('click')
    await flushPromises()
    expect(api.toggle).toHaveBeenCalledWith(keys[0], true)
  })
  it.each(['', 'disk'])(
    'lets an owner stop an admin-started key without a delete operation, guard=%s',
    async (guard) => {
      const key = { ...keys[0], recording: true, admin_started: true }
      api.settings.mockResolvedValueOnce({ ...policy, guard, keys: [key] })
      api.toggle.mockResolvedValue(policy)
      view = render()
      await flushPromises()
      expect(view.text()).toContain(history.startedByAdmin)
      expect(view.text()).not.toContain(history.acceptStart)
      expect(view.text()).not.toContain(history.remove)
      expect(api.toggle).not.toHaveBeenCalled()
      await view
        .findAll('button')
        .find((b) => b.text() === history.settings)!
        .trigger('click')
      expect(view.get('button[form="history-confirm"]').text()).toBe(history.stop)
      expect(view.text()).toContain(history.stopping)
      await view.get('#history-confirm').trigger('submit')
      await flushPromises()
      expect(api.toggle).toHaveBeenCalledWith(key, false)
      expect(view.text()).toContain('question 11')
    }
  )
  it('does not start automatically or override the disk guard', async () => {
    api.settings.mockResolvedValue({
      ...policy,
      guard: 'disk',
      keys: [{ ...keys[0], consented_at: '2026-12-16' }]
    })
    view = render()
    await flushPromises()
    expect(view.text()).toContain(history.restart)
    expect(
      view
        .findAll('button')
        .find((b) => b.text() === history.acceptStart)!
        .attributes('disabled')
    ).toBeDefined()
    expect(api.toggle).not.toHaveBeenCalled()
  })
  it('ignores late results from the previous key', async () => {
    let finish!: (r: HistoryPage) => void
    api.search
      .mockImplementationOnce(() => page(11, false))
      .mockImplementationOnce(
        () =>
          new Promise<HistoryPage>((resolve) => {
            finish = resolve
          })
      )
    view = render()
    await flushPromises()
    await view.get('#history-key').setValue('12')
    await flushPromises()
    finish(page(11, true))
    await flushPromises()
    expect(view.text()).toContain('question 12')
    expect(view.text()).not.toContain('question 11')
  })
  it('keeps viewer read-only, including during disk protection', async () => {
    api.settings.mockResolvedValue({
      ...policy,
      guard: 'disk',
      keys: [{ ...keys[0], owner: false, recording: true }]
    })
    view = render()
    await flushPromises()
    expect(view.text()).toContain('80%')
    expect(view.text()).toContain('78% 以下')
    expect(view.text()).toContain('不会补录')
    expect(view.text()).not.toContain('70%')
    expect(view.text()).toContain('只读')
    expect(view.text()).toContain('question 11')
    for (const label of ['记录设置', '重命名', '删除会话']) expect(view.text()).not.toContain(label)
  })
  it('clears a stale list if access is revoked during a read', async () => {
    api.search.mockResolvedValueOnce(page(11, false)).mockRejectedValueOnce({ status: 403 })
    view = render()
    await flushPromises()
    expect(view.text()).not.toContain('Topic 11')
    expect(view.find('article').exists()).toBe(false)
    expect(view.find('[role=alert]').exists()).toBe(true)
  })
})
