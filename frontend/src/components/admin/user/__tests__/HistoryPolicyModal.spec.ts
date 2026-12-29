import { describe, expect, it, vi } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'
import { createI18n } from 'vue-i18n'
import HistoryPolicyModal from '../HistoryPolicyModal.vue'
import history from '@/i18n/locales/zh/history'

const { policy, configure, adminThreads, adminDelete, bulkPreview, bulkDelete } = vi.hoisted(
  () => ({
    policy: vi.fn(),
    configure: vi.fn(),
    adminThreads: vi.fn(),
    adminDelete: vi.fn(),
    bulkPreview: vi.fn(),
    bulkDelete: vi.fn()
  })
)
vi.mock('@/api/history', () => ({
  historyApi: { policy, configure, adminThreads, adminDelete, bulkPreview, bulkDelete }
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
          plugins: [createI18n({ legacy: false, locale: 'zh', messages: { zh: { history } } })],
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
      plugins: [createI18n({ legacy: false, locale: 'zh', messages: { zh: { history } } })],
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
  it('requires express authorization and clears it if the scope changes', async () => {
    const view = mountPolicy()
    await flushPromises()
    const check = view.findAll('fieldset input[type=checkbox]')[1]
    expect(view.text()).toContain(history.pendingConsent)
    expect(view.text()).not.toContain(history.saveAndStart)
    await check.setValue(true)
    expect(view.text()).toContain(history.saveAndStart)
    await view.get('fieldset select').setValue('15')
    expect(view.text()).not.toContain(history.saveAndStart)
    await check.setValue(true)
    await view.findAll('fieldset input[type=number]')[1].setValue('7')
    expect(view.text()).not.toContain(history.saveAndStart)
    await check.setValue(true)
    configure.mockResolvedValueOnce({ keys: [{ id: 11, recording: true, admin_started: true }] })
    await view.get('#history-policy').trigger('submit')
    await flushPromises()
    expect(configure.mock.calls[0][0].keys[0]).toMatchObject({
      authorized_start: true,
      viewer_id: 7,
      retention_days: 15
    })
    expect(view.emitted('close')).toHaveLength(1)
    view.unmount()
  })
  it('leaves customer-stopped keys off on an ordinary save', async () => {
    const view = mountPolicy({ consented_at: '2026-12-25' })
    await flushPromises()
    const resume = view.get('[data-testid="resume-11"]')
    expect((resume.element as HTMLInputElement).checked).toBe(false)
    expect(view.text()).toContain(history.resumeAttestation)
    await view.findAll('fieldset input[type=number]')[0].setValue('600')
    expect(view.text()).not.toContain(history.saveAndResume)
    configure.mockResolvedValueOnce({ keys: [] })
    await view.get('#history-policy').trigger('submit')
    await flushPromises()
    expect(configure.mock.calls.at(-1)?.[0].keys[0].authorized_resume).toBeFalsy()
    view.unmount()
  })
  it('resumes only after fresh authorization and verifies the server response', async () => {
    const view = mountPolicy({ consented_at: '2026-12-25' })
    await flushPromises()
    const resume = () => view.get('[data-testid="resume-11"]')
    await resume().setValue(true)
    expect(view.text()).toContain(history.saveAndResume)
    await view.get('fieldset select').setValue('15')
    expect(view.find('[data-testid="resume-11"]').exists()).toBe(false)
    expect(view.text()).toContain(history.scopeRestart)
    await view.get('fieldset select').setValue('7')
    expect((resume().element as HTMLInputElement).checked).toBe(false)
    await resume().setValue(true)
    await view.get('fieldset input[type=checkbox]').setValue(false)
    await view.get('fieldset input[type=checkbox]').setValue(true)
    expect((resume().element as HTMLInputElement).checked).toBe(false)
    await resume().setValue(true)
    configure.mockResolvedValueOnce({ keys: [{ id: 11, recording: true, admin_started: true }] })
    await view.get('#history-policy').trigger('submit')
    await flushPromises()
    expect(configure.mock.calls.at(-1)?.[0].keys[0]).toMatchObject({ authorized_resume: true, generation: 2 })
    expect(view.emitted('close')).toHaveLength(1)
    view.unmount()
  })
  it('does not report success if the selected key remained stopped', async () => {
    const view = mountPolicy({ consented_at: 'previous' })
    await flushPromises()
    await view.get('[data-testid="resume-11"]').setValue(true)
    configure.mockResolvedValueOnce({ keys: [{ id: 11, recording: false }] })
    policy.mockResolvedValueOnce({ keys: [], guard: '' })
    await view.get('#history-policy').trigger('submit')
    await flushPromises()
    expect(view.get('[role=alert]').text()).toContain(history.startFailed)
    expect(view.emitted('close')).toBeUndefined()
    view.unmount()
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
        .find((b) => b.text() === label)!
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
        .find((b) => b.text() === label)!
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
