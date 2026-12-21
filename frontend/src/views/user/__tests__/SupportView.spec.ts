import { flushPromises, mount } from '@vue/test-utils'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import SupportView from '@/views/user/SupportView.vue'

const copyToClipboard = vi.hoisted(() => vi.fn())
const get = vi.hoisted(() => vi.fn())
const auth = vi.hoisted(() => ({ isAdmin: false }))
const qr = { image: 'aW1hZ2U=', mime: 'image/jpeg', expires_on: '2026-12-28' }
const serverTime = '2026-12-27T23:59:59+08:00'
vi.mock('@/stores/auth', () => ({ useAuthStore: () => auth }))
vi.mock('@/api/client', () => ({ apiClient: { get } }))

function renderSupport() {
  return mount(SupportView, {
    global: { stubs: { AppLayout: { template: '<main><slot /></main>' }, Icon: true } }
  })
}

vi.mock('@/composables/useClipboard', () => ({
  useClipboard: () => ({
    copyToClipboard
  })
}))

vi.mock('vue-i18n', async (importOriginal) => {
  const actual = await importOriginal<typeof import('vue-i18n')>()
  return {
    ...actual,
    useI18n: () => ({
      t: (key: string, params?: Record<string, string>) => {
        if (key === 'support.copied') return `${params?.label} copied`
        return key
      }
    })
  }
})

describe('SupportView', () => {
  beforeEach(() => {
    auth.isAdmin = false
    get.mockReset().mockResolvedValue({ data: { current: qr, server_time: serverTime, expired: false } })
    copyToClipboard.mockReset()
    copyToClipboard.mockResolvedValue(true)
  })

  it('renders the confirmed support channels and both group QR codes', async () => {
    const wrapper = renderSupport()
    await flushPromises()

    expect(get).toHaveBeenCalledWith('/support/wechat')
    expect(wrapper.text()).not.toContain('support.qr.change')
    expect(wrapper.text()).toContain('504002280')
    expect(wrapper.text()).toContain('yys504002280')
    expect(wrapper.text()).toContain('09:00-23:00')
    expect(wrapper.text()).toContain('964308879')
    expect(wrapper.findAll('img').map((img) => img.attributes('src'))).toEqual([
      '/support-qq-group.png',
      'data:image/jpeg;base64,aW1hZ2U='
    ])
    expect(wrapper.get('[data-testid="support-wechat-group"]').text()).toContain('support.wechatGroupTitle')
    wrapper.unmount()
  })

  it('copies a support value from its icon button', async () => {
    const wrapper = renderSupport()
    await flushPromises()

    await wrapper.get('button.btn-icon').trigger('click')

    expect(copyToClipboard).toHaveBeenCalledWith('504002280', 'support.qq copied')
    wrapper.unmount()
  })

  it('shows replacement only for administrators and preserves fallback contacts after expiry', async () => {
    auth.isAdmin = true
    get.mockResolvedValue({ data: { current: null, server_time: serverTime, expired: true } })
    const wrapper = renderSupport()
    await flushPromises()
    const card = wrapper.get('[data-testid="support-wechat-group"]')
    expect(card.text()).toContain('support.qr.change')
    expect(card.text()).toContain('support.qr.expiredTitle')
    expect(card.find('img').exists()).toBe(false)
    await card.findAll('button')[1].trigger('click')
    expect(copyToClipboard).toHaveBeenCalledWith('yys504002280', 'support.wechat copied')
    wrapper.unmount()
  })

  it('offers retry without reverting to an expired static asset when loading fails', async () => {
    get.mockRejectedValueOnce(new Error('offline'))
    const wrapper = renderSupport()
    await flushPromises()
    const card = wrapper.get('[data-testid="support-wechat-group"]')
    expect(card.find('img').exists()).toBe(false)
    expect(card.text()).toContain('support.qr.unavailable')
    await card.findAll('button')[1].trigger('click')
    await flushPromises()
    expect(card.get('img').attributes('src')).toBe('data:image/jpeg;base64,aW1hZ2U=')
    wrapper.unmount()
  })

  it('hides the image and the enlarged copy at midnight even with a different browser clock', async () => {
    vi.useFakeTimers({ toFake: ['setTimeout', 'clearTimeout', 'Date'] })
    const wrapper = renderSupport()
    try {
      await flushPromises()
      await wrapper.get('[data-testid="support-wechat-group"] button').trigger('click')
      expect(document.body.querySelector('[role="dialog"] img')).toBeTruthy()
      await vi.advanceTimersByTimeAsync(1000)
      expect(wrapper.get('[data-testid="support-wechat-group"]').text()).toContain('support.qr.expiredTitle')
      expect(document.body.querySelector('[role="dialog"] img')).toBeNull()
    } finally {
      wrapper.unmount()
      vi.useRealTimers()
    }
  })
})
