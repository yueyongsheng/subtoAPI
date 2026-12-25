import { describe, expect, it, vi } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'
import { createI18n } from 'vue-i18n'
import HistoryPolicyModal from '../HistoryPolicyModal.vue'
import history from '@/i18n/locales/zh/history'

const { policy, configure, adminThreads, adminDelete } = vi.hoisted(() => ({
  policy: vi.fn(),
  configure: vi.fn(),
  adminThreads: vi.fn(),
  adminDelete: vi.fn()
}))
vi.mock('@/api/history', () => ({ historyApi: { policy, configure, adminThreads, adminDelete } }))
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
    expect(view.findAll('fieldset input[type=checkbox]')).toHaveLength(1)
    expect(view.text()).toContain(history.ownerRestart)
    await view.findAll('fieldset input[type=number]')[0].setValue('600')
    expect(view.text()).not.toContain(history.saveAndStart)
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
