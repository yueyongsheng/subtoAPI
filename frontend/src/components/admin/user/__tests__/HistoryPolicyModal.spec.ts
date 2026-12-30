import { describe, expect, it, vi } from 'vitest'
import { DOMWrapper, flushPromises, mount } from '@vue/test-utils'
import { createI18n } from 'vue-i18n'
import HistoryPolicyModal from '../HistoryPolicyModal.vue'
import history from '@/i18n/locales/zh/history'
import common from '@/i18n/locales/zh/common'

const { policy, configure, adminThreads, adminDelete, bulkPreview, bulkDelete, recordApply, recordPreview } = vi.hoisted(
  () => ({
    policy: vi.fn(),
    configure: vi.fn(),
    adminThreads: vi.fn(),
    adminDelete: vi.fn(),
    bulkPreview: vi.fn(),
    recordApply: vi.fn(),
    recordPreview: vi.fn(),
    bulkDelete: vi.fn()
  })
)
vi.mock('@/api/history', () => ({
  historyApi: { policy, configure, adminThreads, adminDelete, bulkPreview, bulkDelete, recordApply, recordPreview }
}))
vi.mock('@/stores/app', () => ({ useAppStore: () => ({ showSuccess: vi.fn() }) }))

describe('History policy disk status', () => {
  it.each([
    [69.999, '', '69.99%', ''],
    [70, '', '70.00%', history.diskWarning],
    [79.999, '', '79.99%', history.diskWarning],
    [80, 'disk', '80.00%', history.guard_disk],
    [79, 'disk', '79.00%', history.guard_disk],
    [78, 'disk', '78.00%', history.guard_disk],
    [77.999, '', '77.99%', history.diskWarning],
    [undefined, 'disk_unknown', '—', history.guard_disk_unknown]
  ] as const)(
    'shows %s with guard %s even for a disabled account',
    async (disk, guard, shown, message) => {
      policy.mockResolvedValueOnce({
        user_id: 1,
        enabled: false,
        keys: [],
        quota_mib: 2048,
        warn_percent: 70,
        used_bytes: 0,
        disk_percent: disk,
        guard
      })
      const view = mount(HistoryPolicyModal, {
        props: { userId: 1 },
        global: {
          plugins: [createI18n({ legacy: false, locale: 'zh', messages: { zh: { history, ...common } } })],
          stubs: { BaseDialog: { template: '<section><slot/></section>' } }
        }
      })
      try {
        await flushPromises()
        expect(view.text()).toContain(shown)
        expect(view.text()).not.toContain('当前仍在归档')
        expect(view.findAll('[role=status]').map((el) => el.text())).toEqual(
          message ? [message] : []
        )
      } finally {
        view.unmount()
      }
    }
  )
})

function mountPolicy(key = {}) {
  policy.mockResolvedValueOnce({
    user_id: 1,
    email: 'team1@example.com',
    enabled: true,
    keys: [
      {
        id: 11,
        name: 'Test',
        allowed: true,
        recording: false,
        used_bytes: 0,
        quota_mib: 512,
        retention_days: 7,
        viewer_id: 0,
        generation: 2,
        ...key
      }
    ],
    quota_mib: 2048,
    warn_percent: 70,
    used_bytes: 0,
    guard: ''
  })
  return mount(HistoryPolicyModal, {
    props: { userId: 1 },
    global: {
      plugins: [createI18n({ legacy: false, locale: 'zh', messages: { zh: { history, ...common } } })],
      stubs: {
        BaseDialog: {
          props: ['show'],
          template: '<section v-if="show"><slot/><slot name="footer"/></section>'
        }
      }
    }
  })
}

describe('Admin history controls', () => {
  it('starts a customer-paused key directly and reads back the committed state', async () => {
    const v = mountPolicy({ consented_at: 'past', changed_by: 'owner' })
    await flushPromises()
    expect(v.text()).toContain(history.ctlPaused)
    expect(v.find('[data-testid="resume-11"]').exists()).toBe(false)
    recordApply.mockResolvedValueOnce({ changed: 1 })
    policy.mockResolvedValueOnce({ user_id: 1, enabled: true, keys: [{ id: 11, allowed: true, recording: true, generation: 3 }], guard: '' })
    await v.get('[data-testid="switch-11"]').trigger('click')
    await flushPromises()
    expect(recordApply).toHaveBeenLastCalledWith({ scope: 'single', user_id: 1, key_ids: [11], generation: 2, action: 'start' }, undefined)
    expect(v.get('[data-testid="switch-11"]').text()).toBe(history.ctlClose)
    v.unmount()
  })
  it('separates ordinary configuration from recording', async () => {
    const v = mountPolicy({ consented_at: 'past' })
    await flushPromises()
    await v.get('[data-testid="ctlSettings"]').trigger('click')
    await v.get('fieldset select').setValue('15')
    expect(v.get('[data-testid="ctlKeys"]').attributes('disabled')).toBeDefined()
    configure.mockResolvedValueOnce({})
    policy.mockResolvedValueOnce({ user_id: 1, enabled: true, keys: [], guard: '' })
    await v.get('#history-policy').trigger('submit')
    await flushPromises()
    expect(configure.mock.calls.at(-1)?.[0].keys[0]).not.toHaveProperty('authorized_resume')
    v.unmount()
  })
  it('binds selection to a review and discards a stale submission', async () => {
    const v = mountPolicy({ recording: true })
    await flushPromises()
    const next = v.get('[data-testid="record-selected-close"]')
    expect(next.attributes('disabled')).toBeDefined()
    await v.get('[data-testid="choose-11"]').setValue(true)
    recordPreview.mockResolvedValueOnce({ affected: 1, changed: 1, token: 'checked', skipped: {}, paused: 0 })
    await next.trigger('click')
    await flushPromises()
    const target = { scope: 'keys', user_id: 1, key_ids: [11], action: 'close' }
    expect(recordPreview).toHaveBeenLastCalledWith(target)
    recordApply.mockRejectedValueOnce(new Error('conflict'))
    await v.get('[data-testid="record-confirm"]').trigger('click')
    await flushPromises()
    expect(recordApply).toHaveBeenLastCalledWith(target, 'checked')
    expect(v.find('[data-testid="record-confirm"]').exists()).toBe(false)
    expect(v.text()).toContain(history.ctlReload)
    v.unmount()
  })
  it('filters managed accounts locally and discards the old selection before changing policy', async () => {
    const v = mountPolicy({ recording: true })
    try {
      await flushPromises()
      const trigger = v.get('#history-account')
      expect(trigger.text()).toContain('team1@example.com')
      await v.get('[data-testid="choose-11"]').setValue(true)
      const previews = recordPreview.mock.calls.length
      recordPreview.mockResolvedValueOnce({ accounts: [
        { user_id: 1, email: 'team1@example.com' },
        { user_id: 53, email: 'team53@example.com' }
      ] })
      await trigger.trigger('click')
      await flushPromises()
      const search = new DOMWrapper(document.querySelector<HTMLInputElement>('.select-search-input')!)
      expect(document.querySelector('[role=option][aria-selected=true]')?.textContent).toContain('team1@example.com')
      await search.setValue('missing')
      expect(document.querySelectorAll('[role=option]')).toHaveLength(0)
      await search.setValue('TEAM53@')
      expect(document.querySelectorAll('[role=option]')).toHaveLength(1)
      await search.setValue('#53')
      const option = document.querySelector('[role=option]')!
      expect(option.textContent).toContain('team53@example.com')
      expect(recordPreview.mock.calls.length).toBe(previews + 1)
      policy.mockResolvedValueOnce({ user_id: 53, email: 'team53@example.com', enabled: true, keys: [
        { id: 69, name: 'Team key', recording: true, allowed: true, generation: 8, used_bytes: 0 }
      ] })
      await new DOMWrapper(option).trigger('click')
      await flushPromises()
      expect(policy).toHaveBeenLastCalledWith(53)
      expect(v.find('[data-testid="choose-11"]').exists()).toBe(false)
      expect(v.get('#history-account').text()).toContain('team53@example.com')
      expect(v.text()).toContain('已选 0 把')
      expect(v.get('[data-testid="record-selected-close"]').attributes('disabled')).toBeDefined()
      await v.get('[data-testid="choose-69"]').setValue(true)
      recordPreview.mockResolvedValueOnce({ changed: 1, token: 'demo', skipped: {} })
      await v.get('[data-testid="record-selected-close"]').trigger('click')
      await flushPromises()
      expect(recordPreview).toHaveBeenLastCalledWith({ scope: 'keys', user_id: 53, action: 'close', key_ids: [69] })
      expect(v.get('[data-testid="record-review"]').text()).toContain('team53@example.com')
      expect(v.find('#history-account').exists()).toBe(false)
    } finally { v.unmount() }
  })
  it('returns to the platform list and rejects an account mismatch without stale controls', async () => {
    const v = mountPolicy()
    try {
      await flushPromises()
      const list = { accounts: [{ user_id: 53, email: 'team53@example.com', total: 1 }] }
      recordPreview.mockResolvedValueOnce(list).mockResolvedValueOnce(list)
      await v.get('[data-testid="ctlPlatform"]').trigger('click')
      await flushPromises()
      expect(v.text()).toContain('team53@example.com')
      policy.mockResolvedValueOnce({ user_id: 53, email: 'team53@example.com', enabled: true, keys: [] })
      const manage = () => v.findAll('button').find(b => b.text().includes(history.ctlManage))!.trigger('click')
      await manage()
      await flushPromises()
      expect(v.get('#history-account').text()).toContain('#53')
      await v.get('[data-testid="history-back"]').trigger('click')
      await flushPromises()
      expect(v.find('#history-account').exists()).toBe(false)
      expect(v.emitted('close')).toBeUndefined()
      policy.mockResolvedValueOnce({ user_id: 1, keys: [] })
      await manage()
      await flushPromises()
      expect(v.get('[role=alert]').text()).toContain(history.error)
      expect(v.find('[data-testid="record-controls"]').exists()).toBe(false)
    } finally { v.unmount() }
  })
  it('isolates platform actions and refuses inactive keys', async () => {
    const v = mountPolicy({ inactive: true })
    await flushPromises()
    expect(v.get('[data-testid="switch-11"]').attributes('disabled')).toBeDefined()
    recordPreview.mockResolvedValueOnce({ accounts: [{ user_id: 3, total: 2, startable: 1 }] })
    await v.get('[data-testid="ctlPlatform"]').trigger('click')
    await flushPromises()
    expect(recordPreview).toHaveBeenLastCalledWith({ scope: 'platform', action: 'start' })
    expect(v.text()).toContain('#3')
    v.unmount()
  })
  it('previews only metadata and requires a second action before deleting one thread', async () => {
    const view = mountPolicy({ used_bytes: 1024, retired: true, allowed: false })
    const row = { thread: 'a'.repeat(64), last_id: 123, at: '2026-12-24T21:00:00Z', turns: 3 }
    adminThreads
      .mockResolvedValueOnce({ items: [row], more: false })
      .mockResolvedValueOnce({ items: [], more: false })
    const click = async (label: string) => {
      await view
        .findAll('button')
        .find((b) => b.text() === label || (label === history.manage && b.text().includes(label)))!
        .trigger('click')
      await flushPromises()
    }
    await flushPromises()
    await click(history.manage)
    expect(adminThreads).toHaveBeenCalledWith(1, 11, 1)
    expect(view.text()).toContain('aaaaaaaaaaaa')
    expect(view.text()).toContain('05:00:00')
    expect(view.text()).not.toContain(row.thread)
    await click(history.remove)
    expect(view.text()).toContain(history.removeHint)
    await click(history.cancel)
    expect(adminDelete).not.toHaveBeenCalled()
    await click(history.remove)
    await click(history.confirmRemove)
    expect(adminDelete).toHaveBeenCalledTimes(1)
    expect(adminDelete).toHaveBeenCalledWith(1, 11, row)
    expect(view.text()).toContain(history.missing)
    view.unmount()
  })
})

const sample = { keys: 1, threads: 2, turns: 6, reports: 1, token: 'review' }
async function openBulk() {
  const v = mountPolicy({ used_bytes: 500, recording: true })
  await flushPromises()
  await v.get('[data-testid="history-bulk"]').trigger('click')
  return v
}
describe('Bulk conversation removal', () => {
  it('never converts an empty key selection to account deletion and preserves drafts', async () => {
    const v = mountPolicy({ used_bytes: 500, recording: true })
    await flushPromises()
    await v.get('fieldset input[type=number]').setValue('888')
    await v.get('[data-testid="history-bulk"]').trigger('click')
    const next = v.get('[data-testid="review-keys"]')
    expect(next.attributes('disabled')).toBeDefined()
    await v.get('[data-testid="key-11"]').setValue(true)
    bulkPreview.mockResolvedValueOnce(sample)
    await next.trigger('click')
    await flushPromises()
    expect(bulkPreview).toHaveBeenLastCalledWith(1, { scope: 'keys', key_ids: [11] })
    expect(v.text()).toContain('1 份')
    expect(bulkDelete).not.toHaveBeenCalled()
    policy.mockResolvedValueOnce({ used_bytes: 0, keys: [{ id: 11, used_bytes: 0 }] })
    bulkDelete.mockResolvedValueOnce(sample)
    const confirm = v.get('[data-testid="bulk-confirm"]')
    await Promise.all([confirm.trigger('click'), confirm.trigger('click')])
    await flushPromises()
    expect(bulkDelete).toHaveBeenCalledTimes(1)
    expect(bulkDelete).toHaveBeenCalledWith(1, { scope: 'keys', key_ids: [11] }, 'review')
    expect((v.get('fieldset input[type=number]').element as HTMLInputElement).value).toBe('888')
    expect(v.text()).not.toContain(history.manage)
    v.unmount()
  })
  it('requires the account number and discards a rejected review', async () => {
    const v = await openBulk()
    bulkPreview.mockResolvedValueOnce(sample)
    await v.get('[data-testid="review-account"]').trigger('click')
    await flushPromises()
    expect(bulkPreview).toHaveBeenLastCalledWith(1, { scope: 'account' })
    const confirm = v.get('[data-testid="bulk-confirm"]')
    await v.get('input').setValue('2')
    expect(confirm.attributes('disabled')).toBeDefined()
    await v.get('input').setValue('1')
    bulkDelete.mockRejectedValueOnce(new Error('范围已变化'))
    await confirm.trigger('click')
    await flushPromises()
    expect(bulkDelete).toHaveBeenLastCalledWith(1, { scope: 'account' }, 'review')
    expect(v.find('[data-testid="bulk-confirm"]').exists()).toBe(false)
    expect(v.get('[role=alert]').text()).toContain('范围已变化')
    v.unmount()
  })
  it('keeps reviewed thread metadata across pages and has a distinct all-pages action', async () => {
    const v = mountPolicy({ used_bytes: 500, recording: true })
    const row = (s: string, n: number) => ({
      thread: s.repeat(64),
      last_id: n,
      turns: 1,
      at: '2026-12-24T21:00:00Z'
    })
    adminThreads
      .mockResolvedValueOnce({ items: [row('a', 2)], more: true })
      .mockResolvedValueOnce({ items: [row('b', 1)], more: false })
    const click = async (label: string) => {
      await v
        .findAll('button')
        .find((b) => b.text() === label || (label === history.manage && b.text().includes(label)))!
        .trigger('click')
      await flushPromises()
    }
    await flushPromises()
    await click(history.manage)
    await v.get('[data-testid="select-page"]').setValue(true)
    await click(history.older)
    await v.get('li input').setValue(true)
    bulkPreview.mockResolvedValueOnce(sample)
    await v.get('[data-testid="review-threads"]').trigger('click')
    await flushPromises()
    expect(bulkPreview).toHaveBeenLastCalledWith(1, {
      scope: 'threads',
      key_ids: [11],
      threads: [
        { thread: 'a'.repeat(64), last_id: 2, turns: 1 },
        { thread: 'b'.repeat(64), last_id: 1, turns: 1 }
      ]
    })
    await click(history.cancel)
    await click(history.bulkReset)
    bulkPreview.mockResolvedValueOnce(sample)
    await v.get('[data-testid="review-all-threads"]').trigger('click')
    await flushPromises()
    expect(bulkPreview).toHaveBeenLastCalledWith(1, { scope: 'keys', key_ids: [11] })
    v.unmount()
  })
})
