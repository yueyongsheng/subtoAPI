import { describe, expect, it, vi } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'
import { createI18n } from 'vue-i18n'
import HistoryPolicyModal from '../HistoryPolicyModal.vue'
import history from '@/i18n/locales/zh/history'

const policy = vi.hoisted(() => vi.fn())
vi.mock('@/api/history', () => ({ historyApi: { policy } }))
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
  ] as const)('shows %s with guard %s even for a disabled account', async (disk, guard, shown, message) => {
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
      expect(view.findAll('[role=status]').map((el) => el.text())).toEqual(message ? [message] : [])
    } finally {
      view.unmount()
    }
  })
})
