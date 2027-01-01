import { afterEach, describe, expect, it, vi } from 'vitest'
import { flushPromises, mount, type VueWrapper } from '@vue/test-utils'
import TurnstileWidget from '../TurnstileWidget.vue'

vi.mock('vue-i18n', () => ({
  useI18n: () => ({ t: (key: string) => key })
}))

const scriptSelector = 'script[src*="challenges.cloudflare.com/turnstile"]'
let wrapper: VueWrapper | undefined
let second: VueWrapper | undefined

function installSDK() {
  const render = vi.fn<NonNullable<typeof window.turnstile>['render']>(() => 'widget-1')
  window.turnstile = { render, reset: vi.fn(), remove: vi.fn() }
  return render
}

afterEach(() => {
  wrapper?.unmount()
  wrapper = undefined
  second?.unmount()
  second = undefined
  delete window.turnstile
  delete window.onTurnstileLoad
  document.querySelectorAll(scriptSelector).forEach((script) => script.remove())
  vi.useRealTimers()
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

  it('shares the SDK load across widgets but keeps their callbacks independent', async () => {
    wrapper = mount(TurnstileWidget, { props: { siteKey: 'first' } })
    second = mount(TurnstileWidget, { props: { siteKey: 'second' } })
    expect(document.querySelectorAll(scriptSelector)).toHaveLength(1)

    const render = installSDK()
    window.onTurnstileLoad?.()
    await flushPromises()

    expect(render).toHaveBeenCalledTimes(2)
    expect(wrapper.find('[role="status"]').exists()).toBe(false)
    expect(second.find('[role="status"]').exists()).toBe(false)
    render.mock.calls[0]![1].callback('first-token')
    render.mock.calls[1]![1]['expired-callback']?.()
    expect(wrapper.emitted('verify')).toEqual([['first-token']])
    expect(second.emitted('verify')).toBeUndefined()
    expect(second.emitted('expire')).toEqual([[]])
    expect(wrapper.emitted('expire')).toBeUndefined()
  })

  it('ends loading for all widgets on a script error and retries on remount', async () => {
    vi.spyOn(console, 'error').mockImplementation(() => {})
    wrapper = mount(TurnstileWidget, { props: { siteKey: 'site-key' } })
    second = mount(TurnstileWidget, { props: { siteKey: 'second' } })

    const failed = document.querySelector(scriptSelector)!
    failed.dispatchEvent(new Event('error'))
    await flushPromises()

    expect(wrapper.find('[role="status"]').exists()).toBe(false)
    expect(wrapper.emitted('error')).toEqual([[]])
    expect(second.emitted('error')).toEqual([[]])
    expect(document.querySelector(scriptSelector)).toBeNull()
    expect(window.onTurnstileLoad).toBeUndefined()

    wrapper.unmount()
    wrapper = mount(TurnstileWidget, { props: { siteKey: 'site-key' } })
    expect(document.querySelector(scriptSelector)).not.toBeNull()
    expect(document.querySelector(scriptSelector)).not.toBe(failed)
    const render = installSDK()
    window.onTurnstileLoad?.()
    await flushPromises()
    expect(render).toHaveBeenCalledOnce()
    expect(wrapper.emitted('error')).toBeUndefined()
  })

  it('times out a stalled load at 12 seconds and ignores late events after a retry', async () => {
    vi.useFakeTimers()
    vi.spyOn(console, 'error').mockImplementation(() => {})
    wrapper = mount(TurnstileWidget, { props: { siteKey: 'site-key' } })
    const stalled = document.querySelector(scriptSelector)!

    await vi.advanceTimersByTimeAsync(11_999)
    expect(wrapper.find('[role="status"]').exists()).toBe(true)
    expect(wrapper.emitted('error')).toBeUndefined()
    await vi.advanceTimersByTimeAsync(1)
    expect(wrapper.find('[role="status"]').exists()).toBe(false)
    expect(wrapper.emitted('error')).toEqual([[]])
    expect(wrapper.emitted('verify')).toBeUndefined()
    expect(document.querySelector(scriptSelector)).toBeNull()
    expect(window.onTurnstileLoad).toBeUndefined()

    wrapper.unmount()
    wrapper = mount(TurnstileWidget, { props: { siteKey: 'site-key' } })
    stalled.dispatchEvent(new Event('error'))
    const render = installSDK()
    window.onTurnstileLoad?.()
    await vi.advanceTimersByTimeAsync(12_000)
    expect(render).toHaveBeenCalledOnce()
    expect(wrapper.emitted('error')).toBeUndefined()
    expect(document.querySelector(scriptSelector)).not.toBeNull()
  })

  it('uses an existing script without replacing its callback or rendering an unmounted widget', async () => {
    const existing = document.createElement('script')
    existing.src = 'https://challenges.cloudflare.com/turnstile/v0/api.js'
    document.head.appendChild(existing)
    const onLoad = vi.fn()
    window.onTurnstileLoad = onLoad
    wrapper = mount(TurnstileWidget, { props: { siteKey: 'site-key' } })
    second = mount(TurnstileWidget, { props: { siteKey: 'second' } })
    second.unmount()
    second = undefined

    const render = installSDK()
    existing.dispatchEvent(new Event('load'))
    await flushPromises()
    expect(window.onTurnstileLoad).toBe(onLoad)
    expect(document.querySelectorAll(scriptSelector)).toHaveLength(1)
    expect(render).toHaveBeenCalledOnce()
    expect(render.mock.calls[0]![1].sitekey).toBe('site-key')
  })

  it('renders only the current site key and removes the old widget when the key changes', async () => {
    wrapper = mount(TurnstileWidget, { props: { siteKey: '' } })
    await wrapper.setProps({ siteKey: 'initial' })
    await wrapper.setProps({ siteKey: 'updated' })
    expect(document.querySelectorAll(scriptSelector)).toHaveLength(1)
    const render = installSDK()
    window.onTurnstileLoad?.()
    await flushPromises()
    expect(render).toHaveBeenCalledOnce()
    expect(render.mock.calls[0]![1].sitekey).toBe('updated')

    render.mockReturnValueOnce('widget-2')
    await wrapper.setProps({ siteKey: 'replacement' })
    await flushPromises()
    expect(window.turnstile?.remove).toHaveBeenCalledWith('widget-1')
    expect(render).toHaveBeenCalledTimes(2)
    expect(render.mock.calls[1]![1].sitekey).toBe('replacement')
    await wrapper.setProps({ siteKey: '' })
    expect(window.turnstile?.remove).toHaveBeenCalledWith('widget-2')
    expect(wrapper.find('.turnstile-wrapper').exists()).toBe(false)
  })

  it('does not show a placeholder or load the SDK without a site key', async () => {
    wrapper = mount(TurnstileWidget, { props: { siteKey: '' } })
    await flushPromises()

    expect(wrapper.find('.turnstile-wrapper').exists()).toBe(false)
    expect(wrapper.find('[role="status"]').exists()).toBe(false)
    expect(document.querySelector(scriptSelector)).toBeNull()
  })
})
