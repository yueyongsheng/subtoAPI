import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { DOMWrapper, flushPromises, mount } from '@vue/test-utils'
import { createI18n } from 'vue-i18n'
import HistoryView from '../HistoryView.vue'
import history from '@/i18n/locales/zh/history'
import common from '@/i18n/locales/zh/common'
import type { HistoryFilter, HistoryPage } from '@/api/history'
const api = vi.hoisted(() => ({
  settings: vi.fn(),
  search: vi.fn(),
  models: vi.fn(),
  toggle: vi.fn(),
  pauseOwned: vi.fn(),
  recordEvents: vi.fn(),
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
      plugins: [createI18n({ legacy: false, locale: 'zh', messages: { zh: { history, ...common } } })],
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
function click(label: string) {
  return view.findAll('button').find(b => b.text() === label)!.trigger('click')
}
beforeEach(() => {
  api.settings.mockResolvedValue(policy)
  api.models.mockResolvedValue(['alpha', 'beta'])
  api.search.mockImplementation(async (f: HistoryFilter) => page(f.key_id, !!f.thread))
})
afterEach(() => {
  view.unmount()
  vi.resetAllMocks()
})
const modelOptions = () => Array.from(document.querySelectorAll('[role=option]'), el => el.textContent?.trim())
async function openModels() {
  await view.get('#history-model').trigger('click')
  await flushPromises()
}
async function chooseModel(label: string) {
  const el = Array.from(document.querySelectorAll('[role=option]')).find(o => o.textContent?.trim() === label)
  expect(el).toBeTruthy()
  await new DOMWrapper(el!).trigger('click')
}

describe('Conversation history', () => {
  it('shows an admin closure without the owner start button and retains history', async () => {
    api.settings.mockResolvedValue({ ...policy, keys: [{ ...keys[0], admin_locked: true }] })
    view = render()
    await flushPromises()
    expect(view.text()).toContain(history.ctlLockedHint)
    expect(view.text()).not.toContain(history.acceptStart)
    expect(view.text()).toContain('question 11')
  })
  it('hides both toolbar shortcuts and preserves the per-key pause and the other-key notice', async () => {
    const live = { ...keys[0], recording: true }
    api.settings.mockResolvedValue({ ...policy, keys: [live, {
      ...keys[1], recording: true, changed_by: 'admin', changed_at: '2026-12-30T02:00:00Z'
    }] })
    api.recordEvents.mockResolvedValue([])
    api.toggle.mockResolvedValue(policy)
    view = render()
    await flushPromises()
    expect(view.find('[data-testid="pause-owned"]').exists()).toBe(false)
    expect(view.findAll('button').map(b => b.text())).not.toContain(history.ctlLog)
    expect(view.text()).not.toContain(history.ctlPauseAll)
    await view.findAll('button').find(b => b.text().includes('查看记录'))!.trigger('click')
    await flushPromises()
    expect(api.recordEvents).toHaveBeenCalledWith(undefined)
    await click(history.settings)
    await view.get('#history-confirm').trigger('submit')
    await flushPromises()
    expect(api.toggle).toHaveBeenCalledWith(live, false)
    expect(api.pauseOwned).not.toHaveBeenCalled()
  })
  it('loads models on demand, searches locally and applies the choice only on submit', async () => {
    view = render()
    await flushPromises()
    expect(view.get('#history-model').text()).toBe(history.all)
    expect(api.models).not.toHaveBeenCalled()
    await openModels()
    expect(modelOptions()).toEqual([history.all, 'alpha', 'beta'])
    await new DOMWrapper(document.querySelector<HTMLInputElement>('.select-search-input')!).setValue('BET')
    expect(modelOptions()).toEqual(['beta'])
    await chooseModel('beta')
    expect(view.get('#history-model').text()).toBe('beta')
    await openModels()
    expect(modelOptions()).toEqual([history.all, 'alpha', 'beta'])
    await chooseModel('beta')
    document.dispatchEvent(new Event('visibilitychange'))
    await flushPromises()
    expect(api.models).toHaveBeenCalledTimes(1)
    expect(api.search).toHaveBeenCalledTimes(2)
    await view.get('form').trigger('submit')
    await flushPromises()
    expect(api.search.mock.calls[2][0]).toMatchObject({ page: 1, model: 'beta' })
    expect(api.search.mock.calls[3][0]).toMatchObject({ model: 'beta', thread: 'a'.repeat(64) })
    await openModels()
    await chooseModel(history.all)
    await view.get('form').trigger('submit')
    await flushPromises()
    expect(api.search.mock.calls[4][0].model).toBe('')
  })

  it('uses the edited minute window and keeps stale key responses out of the dropdown', async () => {
    let finish!: (models: string[]) => void
    api.models.mockResolvedValueOnce(['old']).mockImplementationOnce(() => new Promise(resolve => { finish = resolve }))
    view = render()
    await flushPromises()
    await view.get('#history-model').trigger('keydown', { key: 'ArrowDown' })
    await flushPromises()
    await chooseModel('old')
    await click(history.range)
    await view.get('input[type=time]').setValue('08:15')
    await openModels()
    expect(api.models.mock.calls[1][0]).toMatchObject({ key_id: 11, from_time: '08:15', to_time: '23:59' })
    expect(modelOptions()).not.toContain('old')
    await view.get('#history-key').setValue('12')
    await flushPromises()
    expect(api.models.mock.calls[1][1].aborted).toBe(true)
    await openModels()
    finish(['stale'])
    await flushPromises()
    expect(view.get('#history-model').text()).toBe(history.all)
    expect(modelOptions()).toEqual([history.all, 'alpha', 'beta'])
    expect(api.models.mock.calls[2][0]).toMatchObject({ key_id: 12, from_time: '00:00' })
  })

  it('retries failed model reads, distinguishes empty results and clears history on revocation', async () => {
    api.models.mockRejectedValueOnce(new Error('offline')).mockResolvedValueOnce([]).mockRejectedValueOnce({ status: 403 })
    view = render()
    await flushPromises()
    await openModels()
    expect(modelOptions()).toContain(history.modelsError)
    expect(view.text()).toContain('question 11')
    await chooseModel(history.all)
    await openModels()
    expect(modelOptions()).toContain(history.noModels)
    await chooseModel(history.all)
    await click(history.refresh)
    await flushPromises()
    await openModels()
    expect(view.find('#history-model').exists()).toBe(false)
    expect(view.text()).not.toContain('question 11')
    expect(view.find('[role=alert]').exists()).toBe(true)
  })

  it('starts and resets to seven whole Beijing days, including the last minute across a year boundary', async () => {
    vi.useFakeTimers({ toFake: ['Date'] })
    try {
      vi.setSystemTime(new Date('2026-12-31T16:01:02Z'))
      view = render()
      await flushPromises()
      const week = { from: '2026-12-26', to: '2027-01-01', from_time: '00:00', to_time: '23:59' }
      expect(api.search.mock.calls[0][0]).toMatchObject(week)
      await click(history.range)
      expect(view.findAll('input[type=time]').map(el => (el.element as HTMLInputElement).value)).toEqual(['00:00', '23:59'])
      await view.get('input[type=time]').setValue('01:00')
      await click(history.reset)
      await flushPromises()
      expect(api.search.mock.calls[2][0]).toMatchObject(week)
      await view.get('#history-key').setValue('12')
      await flushPromises()
      expect(api.search.mock.calls[4][0]).toMatchObject({ ...week, key_id: 12 })
    } finally {
      vi.useRealTimers()
    }
  })

  it('shows counts without monetary totals, conversation prices or individual charges', async () => {
    api.search.mockResolvedValueOnce({ ...page(11, false), cost: 8.54, other_cost: 12.34 })
    view = render()
    await flushPromises()
    expect(view.text()).toContain(history.turns)
    expect(view.get('article').text()).toContain(history.requests)
    expect(view.text()).not.toMatch(/关联费用|8[.]54|12[.]34|0[.]02|[$]/)
    expect(view.find('router-link-stub').exists()).toBe(true)
  })

  it('keeps a scrolled conversation, its pages and its range when returning, until explicitly refreshed', async () => {
    vi.useFakeTimers({ toFake: ['Date', 'setTimeout', 'clearTimeout'] })
    try {
      vi.setSystemTime(new Date('2026-12-27T01:02:03Z'))
      const b = 'b'.repeat(64)
      api.settings.mockResolvedValue({ ...policy, keys: [{ ...keys[0], recording: true }] })
      api.search.mockImplementation(async (f: HistoryFilter) => {
        const p = page(f.thread === b ? 22 : 11, !!f.thread)
        p.total = 26
        if (f.thread) p.items[0].thread = f.thread
        else p.items.push({ ...p.items[0], title: 'Topic 22', id: 22, thread: b })
        return p
      })
      view = render()
      await flushPromises()
      await view.get('aside .pager button:last-child').trigger('click')
      await flushPromises()
      await view.findAll('aside button[aria-pressed]')[1].trigger('click')
      await flushPromises()
      await click(history.context)
      await flushPromises()
      await view.get('section .pager button:first-child').trigger('click')
      await flushPromises()
      await view.get('input[type=search]').setValue('not submitted')
      const listBox = view.get('aside .overflow-y-auto').element
      const textBox = view.get('article').element.parentElement!
      listBox.scrollTop = 55
      textBox.scrollTop = 123
      expect(view.text()).toContain('2026-12-27 09:02:03')
      api.search.mockClear()
      api.settings.mockClear()
      for (let n = 0; n < 3; n++) {
        document.dispatchEvent(new Event('visibilitychange'))
        await flushPromises()
      }
      await vi.advanceTimersByTimeAsync(180000)
      expect(api.search).not.toHaveBeenCalled()
      expect(api.settings).not.toHaveBeenCalled()
      expect(view.text()).toContain('question 22')
      await click(history.refresh)
      await flushPromises()
      expect(api.search).toHaveBeenCalledTimes(2)
      expect(api.search.mock.calls[0][0]).toMatchObject({ key_id: 11, page: 2, keyword: '', from: '2026-12-21' })
      expect(api.search.mock.calls[1][0]).toMatchObject({ thread: b, page: 2, keyword: '', from: '2026-11-27' })
      expect(view.text()).toContain(history.matched)
      expect(view.text()).toContain('2026-12-27 09:05:03')
      expect(view.get('aside .overflow-y-auto').element.scrollTop).toBe(55)
      expect(view.get('article').element.parentElement!.scrollTop).toBe(123)
      await view.get('form').trigger('submit')
      await flushPromises()
      expect(api.search.mock.calls[2][0]).toMatchObject({ keyword: 'not submitted', page: 1 })
    } finally {
      vi.useRealTimers()
    }
  })

  it('explains a pre-existing task only on a verified diagnostic and clears it on refresh', async () => {
    const now = new Date().toISOString()
    const key = { ...keys[0], recording: true, consented_at: now }
    api.settings.mockResolvedValue({ ...policy, keys: [key] })
    const empty = {
      total: 0, items: [], requests: 0, turns: 0, cost: 0, unlinked_requests: 1974,
      before_recording_requests: 0, last_request_at: now
    }
    api.search.mockResolvedValueOnce({ ...empty, diagnostic: { reason: 'before_recording', at: now, child_at: now } })
      .mockResolvedValueOnce(empty)
    view = render()
    await flushPromises()
    expect(view.text()).toContain(history.reason_before_recording)
    expect(view.text()).toContain(history.newTurnHint)
    expect(view.text()).not.toContain(history.noArchivedText)
    expect(view.text()).not.toContain(history.reason_unmatched)
    expect(view.find('article').exists()).toBe(false)
    await click(history.refresh)
    await flushPromises()
    expect(view.text()).not.toContain(history.reason_before_recording)
    expect(view.text()).not.toContain(history.newTurnHint)
    expect(view.text()).toContain(history.noArchivedText)
  })

  it('keeps an empty result stable until refresh and then shows a resumed turn', async () => {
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
      await vi.advanceTimersByTimeAsync(120000)
      expect(api.search).toHaveBeenCalledTimes(1)
      await click(history.refresh)
      await flushPromises()
      expect(view.get('article').text()).toContain('原提问未保存')
      expect(view.get('article').text()).toContain('执行中')
      expect(view.text()).toContain('接续任务')
      api.search.mockImplementation(async (f: HistoryFilter) => {
        const p = page(11, !!f.thread)
        Object.assign(p.items[0], { title: '', missing_prompt: true, prompt: '【补充】 请附上日期' })
        return p
      })
      await vi.advanceTimersByTimeAsync(120000)
      expect(api.search).toHaveBeenCalledTimes(3)
      await click(history.refresh)
      await flushPromises()
      expect(view.get('article').text()).toContain('<strong>answer</strong>')
      expect(view.get('article').text()).toContain('【补充】 请附上日期')
      expect(view.get('article').text()).toContain('原提问未保存')
    } finally {
      vi.useRealTimers()
    }
  })

  it('lets the user decide when to refresh an interrupted or completed turn', async () => {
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
      await vi.advanceTimersByTimeAsync(120000)
      expect(api.search).toHaveBeenCalledTimes(2)
      await click(history.refresh)
      await flushPromises()
      expect(view.get('article').text()).toContain('执行中')
      status = 'complete'
      await vi.advanceTimersByTimeAsync(120000)
      expect(api.search).toHaveBeenCalledTimes(4)
      await click(history.refresh)
      await flushPromises()
      expect(view.get('article').text()).toContain('<strong>answer</strong>')
      await vi.advanceTimersByTimeAsync(120000)
      await flushPromises()
      expect(api.search.mock.calls.filter(([f]) => f.thread)).toHaveLength(3)
      expect(api.search.mock.calls.filter(([f]) => !f.thread)).toHaveLength(3)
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

  it('marks an idle turn as incomplete only in its own detail after a later answer', async () => {
    const summary = page(11, false)
    const detail = page(11, true)
    Object.assign(summary.items[0], { turns: 2, open_turns: 1 })
    detail.items.push({
      ...detail.items[0],
      id: 10,
      status: 'waiting',
      prompt: 'earlier question',
      answer: 'private tool progress'
    })
    api.search.mockResolvedValueOnce(summary).mockResolvedValueOnce(detail)
    view = render()
    await flushPromises()
    const [earlier, latest] = view.findAll('article')
    expect(earlier.text()).toContain('earlier question')
    expect(earlier.text()).toContain('未完成')
    expect(earlier.text()).toContain('2 小时')
    expect(latest.text()).toContain('<strong>answer</strong>')
    expect(latest.text()).not.toContain('未完成')
    expect(view.get('button[aria-pressed="true"]').text()).not.toContain('未完成')
    expect(view.text()).not.toContain('等待续接')
    expect(view.text()).not.toContain('private tool progress')
  })

  it('keeps running answers pending until a manual refresh and hides intermediate output', async () => {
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
      await vi.advanceTimersByTimeAsync(120000)
      expect(api.search).toHaveBeenCalledTimes(2)
      await click(history.refresh)
      await flushPromises()
      expect(view.get('article').text()).toContain('<strong>answer</strong>')
      expect(view.text()).not.toContain('执行中')
      await vi.advanceTimersByTimeAsync(60000)
      expect(api.search).toHaveBeenCalledTimes(4)
    } finally {
      vi.useRealTimers()
    }
  })

  it('requests one key for the Beijing week, displays text safely, and offers one-click consent', async () => {
    view = render()
    await flushPromises()
    const today = new Date(Date.now() + 8 * 3600000).toISOString().slice(0, 10)
    expect(api.search.mock.calls[0][0]).toMatchObject({
      key_id: 11,
      from: new Date(Date.now() + 8 * 3600000 - 6 * 86400000).toISOString().slice(0, 10),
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
  it('drops expired results locally without a network request, including after sleep', async () => {
    vi.useFakeTimers({ toFake: ['Date', 'setTimeout', 'clearTimeout'] })
    try {
      view = render()
      await flushPromises()
      expect(view.text()).toContain('question 11')
      await vi.advanceTimersByTimeAsync(600001)
      expect(view.text()).not.toContain('question 11')
      expect(view.text()).not.toContain('Topic 11')
      expect(view.text()).toContain(history.expired)
      expect(api.search).toHaveBeenCalledTimes(2)
      await click(history.retry)
      await flushPromises()
      expect(view.text()).toContain('question 11')
      vi.setSystemTime(Date.now() + 700000)
      document.dispatchEvent(new Event('visibilitychange'))
      await flushPromises()
      expect(view.text()).not.toContain('question 11')
      expect(api.search).toHaveBeenCalledTimes(4)
      expect(api.settings).toHaveBeenCalledTimes(2)
    } finally {
      vi.useRealTimers()
    }
  })

  it('preserves a snapshot on a network error but drops it when key access changes', async () => {
    view = render()
    await flushPromises()
    api.search.mockRejectedValueOnce(new Error('offline'))
    await click(history.refresh)
    await flushPromises()
    expect(view.get('[role=alert]').text()).toContain('offline')
    expect(view.text()).toContain('question 11')
    api.settings.mockResolvedValueOnce({ ...policy, keys: [keys[1]] })
    await click(history.retry)
    await flushPromises()
    expect(view.text()).not.toContain('Topic 11')
    expect(view.text()).not.toContain('question 11')
    expect(view.text()).not.toContain('question 12')
    expect(api.search).toHaveBeenCalledTimes(3)
  })

  it('drops old messages before fetching a changed grant even if the new search fails', async () => {
    view = render()
    await flushPromises()
    api.settings.mockResolvedValueOnce({ ...policy, keys: [{ ...keys[0], generation: 4 }] })
    api.search.mockRejectedValueOnce(new Error('offline'))
    await click(history.refresh)
    await flushPromises()
    expect(view.text()).not.toContain('Topic 11')
    expect(view.text()).not.toContain('question 11')
    expect(view.get('[role=alert]').text()).toContain('offline')
  })

  it('recovers when the previously selected conversation page no longer exists', async () => {
    const first = { ...page(11, false), total: 24 }
    const second = { ...page(12, false), total: 24 }
    api.search.mockResolvedValueOnce(first).mockResolvedValueOnce(page(11, true))
      .mockResolvedValueOnce(second).mockResolvedValueOnce(page(12, true))
      .mockResolvedValueOnce({ ...page(11, false), total: 0, items: [] })
    view = render()
    await flushPromises()
    await click(history.older)
    await flushPromises()
    expect(view.text()).toContain('question 12')
    await click(history.refresh)
    await flushPromises()
    expect(view.text()).toContain('question 11')
    expect(api.search.mock.calls[5][0].page).toBe(1)
  })

  it('does not restore an old result when changing keys mid-refresh', async () => {
    view = render()
    await flushPromises()
    let finish!: (value: typeof policy) => void
    api.settings.mockImplementationOnce(() => new Promise(resolve => { finish = resolve }))
    await click(history.refresh)
    await view.get('#history-key').setValue('12')
    await flushPromises()
    finish(policy)
    await flushPromises()
    expect(view.text()).toContain('question 12')
    expect(view.text()).not.toContain('question 11')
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
