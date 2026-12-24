import { afterEach, describe, expect, it, vi } from 'vitest'
import { flushPromises, mount, type VueWrapper } from '@vue/test-utils'
import TurnstileWidget from '../TurnstileWidget.vue'

vi.mock('vue-i18n', () => ({
  useI18n: () => ({ t: (key: string) => key })
}))

const scriptSelector = 'script[src*="challenges.cloudflare.com/turnstile"]'
let wrapper: VueWrapper | undefined

function installSDK() {
  const render = vi.fn<NonNullable<typeof window.turnstile>['render']>(() => 'widget-1')
  window.turnstile = { render, reset: vi.fn(), remove: vi.fn() }
  return render
}

afterEach(() => {
  wrapper?.unmount()
  wrapper = undefined
  delete window.turnstile
  delete window.onTurnstileLoad
  document.querySelectorAll(scriptSelector).forEach((script) => script.remove())
  vi.restoreAllMocks()
})

describe('TurnstileWidget', () => {
  it('shows a loading placeholder until the SDK initializes the widget', async () => {
    wrapper = mount(TurnstileWidget, { props: { siteKey: 'site-key' } })

    expect(wrapper.get('[role="status"]').text()).toBe('auth.captchaLoading')
    expect(document.querySelector(scriptSelector)).not.toBeNull()
    const container = wrapper.get('.turnstile-container').element

    const render = installSDK()
    window.onTurnstileLoad?.()
    await flushPromises()

    expect(render).toHaveBeenCalledWith(container, expect.objectContaining({ sitekey: 'site-key' }))
    expect(wrapper.find('[role="status"]').exists()).toBe(false)
    expect(wrapper.get('.turnstile-container').element).toBe(container)
  })

  it('initializes an already loaded SDK and still forwards verification', async () => {
    const render = installSDK()
    wrapper = mount(TurnstileWidget, { props: { siteKey: 'site-key' } })
    await flushPromises()

    expect(render).toHaveBeenCalledOnce()
    expect(document.querySelector(scriptSelector)).toBeNull()
    expect(wrapper.find('[role="status"]').exists()).toBe(false)

    render.mock.calls[0]![1].callback('verified-token')
    expect(wrapper.emitted('verify')).toEqual([['verified-token']])
  })

  it('ends loading and reports a script load failure', async () => {
    vi.spyOn(console, 'error').mockImplementation(() => {})
    wrapper = mount(TurnstileWidget, { props: { siteKey: 'site-key' } })

    document.querySelector(scriptSelector)!.dispatchEvent(new Event('error'))
    await flushPromises()

    expect(wrapper.find('[role="status"]').exists()).toBe(false)
    expect(wrapper.emitted('error')).toEqual([[]])
  })

  it('does not show a placeholder or load the SDK without a site key', async () => {
    wrapper = mount(TurnstileWidget, { props: { siteKey: '' } })
    await flushPromises()

    expect(wrapper.find('.turnstile-wrapper').exists()).toBe(false)
    expect(wrapper.find('[role="status"]').exists()).toBe(false)
    expect(document.querySelector(scriptSelector)).toBeNull()
  })

  it('times out a stalled script and retries with one fresh request', async () => {
    vi.useFakeTimers()
    try {
      wrapper = mount(TurnstileWidget, { props: { siteKey: 'site-key' } })
      const first = document.querySelector(scriptSelector)
      await vi.advanceTimersByTimeAsync(15001)
      expect(wrapper.emitted('error')).toHaveLength(1)
      expect(first?.isConnected).toBe(false)
      await wrapper.get('button').trigger('click')
      expect(document.querySelectorAll(scriptSelector)).toHaveLength(1)
      const render = installSDK()
      window.onTurnstileLoad?.()
      await flushPromises()
      expect(render).toHaveBeenCalledOnce()
      expect(wrapper.find('button').exists()).toBe(false)
    } finally {
      vi.useRealTimers()
    }
  })

  it('shares a preload and ignores callbacks after retry or unmount', async () => {
    const { loadTurnstile } = await import('@/utils/turnstile')
    const preload = loadTurnstile()
    const onVerify = vi.fn()
    wrapper = mount(TurnstileWidget, { props: { siteKey: 'site-key', onVerify } })
    expect(document.querySelectorAll(scriptSelector)).toHaveLength(1)
    const render = installSDK()
    window.onTurnstileLoad?.()
    await preload
    await flushPromises()
    const stale = render.mock.calls[0]![1]
    stale['error-callback']?.()
    await wrapper.vm.$nextTick()
    await wrapper.get('button').trigger('click')
    await flushPromises()
    expect(window.turnstile?.remove).toHaveBeenCalledOnce()
    stale.callback('old')
    expect(wrapper.emitted('verify')).toBeUndefined()
    const active = render.mock.calls[1]![1]
    active.callback('new')
    expect(wrapper.emitted('verify')).toEqual([['new']])
    wrapper.unmount()
    active.callback('late')
    expect(onVerify).toHaveBeenCalledTimes(1)
    expect(onVerify).toHaveBeenCalledWith('new')
    wrapper = undefined
  })
})
