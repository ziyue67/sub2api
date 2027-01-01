import { describe, expect, it, vi } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'
import { defaultRules, requestSceneProof } from '@/utils/captchaScenes'
import CaptchaScenePrompt from '../CaptchaScenePrompt.vue'
import CaptchaSceneTable from '../admin/CaptchaSceneTable.vue'

const cfg = vi.hoisted(() => ({ captcha_scenes: '', turnstile_site_key: 'test-cf', tencent_captcha_app_id: 'test-tc' }))
vi.mock('@/stores/app', () => ({ useAppStore: () => ({ cachedPublicSettings: cfg }) }))
vi.mock('vue-router', () => ({ useRoute: () => ({ fullPath: '/keys' }) }))
vi.mock('vue-i18n', () => ({ useI18n: () => ({ t: (key: string) => key }) }))

describe('captcha use settings', () => {
  it.each(['zh', 'en'])('ships all verification labels in the public %s catalogue', async lang => {
    const { default: messages } = lang === 'zh'
      ? await import('@/i18n/locales/zh/core')
      : await import('@/i18n/locales/en/core')
    const labels = messages.auth.captchaPrompt
    expect(labels.scenes.login).toBe(lang === 'zh' ? '用户登录' : 'Sign in')
    expect(Object.keys(labels.scenes).sort()).toEqual(Object.keys(defaultRules([], false)).sort())
    for (const key of ['verify', 'reload', 'retry', 'unavailable', 'turnstile', 'tencent', 'aliyun'] as const) {
      expect(labels[key]).toBeTruthy()
    }
  })

  it('remounts a failed challenge on retry without accepting the old callback', async () => {
    cfg.captcha_scenes = JSON.stringify(defaultRules(['tencent'], true))
    let late!: (value: { token: string; randstr: string }) => void
    const verifyAction = vi.fn()
      .mockImplementationOnce(() => new Promise(resolve => { late = resolve }))
      .mockResolvedValue({ token: 'fresh', randstr: 'ok' })
    const wrapper = mount(CaptchaScenePrompt, { global: { stubs: {
      teleport: true, CaptchaChallenge: { name: 'CaptchaChallenge', emits: ['error', 'verify', 'expire'], template: '<span />', methods: { verifyAction } }
    } } })
    try {
      const proof = requestSceneProof('/auth/login')
      await flushPromises()
      expect(wrapper.text()).not.toContain('admin.settings.')
      const primary = () => wrapper.get('button.btn-primary')
      const initial = wrapper.getComponent({ name: 'CaptchaChallenge' })
      await primary().trigger('click')
      expect(primary().attributes('disabled')).toBeDefined()
      wrapper.getComponent({ name: 'CaptchaChallenge' }).vm.$emit('error')
      await flushPromises()
      expect(primary().text()).toBe('auth.captchaPrompt.reload')
      await primary().trigger('click')
      expect(wrapper.getComponent({ name: 'CaptchaChallenge' }).element).not.toBe(initial.element)
      late({ token: 'old', randstr: 'old' })
      await flushPromises()
      await primary().trigger('click')
      expect(JSON.parse(atob(await proof))).toEqual({ ticket: 'fresh', rand: 'ok' })
    } finally {
      wrapper.unmount()
    }
  })

  it('adds Cloudflare to probe without changing the login setting', async () => {
    const rules = defaultRules(['tencent'], true)
    const wrapper = mount(CaptchaSceneTable, {
      props: { active: ['turnstile', 'tencent'], modelValue: JSON.stringify(rules) }
    })
    await wrapper.get('input[aria-label="admin.settings.captcha.scenes.probe admin.settings.captcha.turnstile"]').setValue(true)
    const raw = wrapper.emitted('update:modelValue')![0][0] as string
    expect(JSON.parse(raw).login).toEqual(rules.login)
    expect(JSON.parse(raw).probe).toEqual({ enabled: true, providers: ['tencent', 'turnstile'], mode: 'all' })
    wrapper.unmount()
  })

  it('collects both proofs once, rejects cancellation and skips legacy settings', async () => {
    const rules = defaultRules(['tencent'], true)
    rules.probe.providers.push('turnstile')
    cfg.captcha_scenes = JSON.stringify(rules)
    const wrapper = mount(CaptchaScenePrompt, { global: { stubs: {
      teleport: true,
      CaptchaChallenge: {
        name: 'CaptchaChallenge', template: '<span />',
        methods: { verifyAction: async () => ({ token: 'tc-test', randstr: 'rand' }) }
      }
    } } })
    try {
      const proof = requestSceneProof('/user/upload-probe/tickets')
      await flushPromises()
      expect(wrapper.get('button.btn-primary').attributes('disabled')).toBeDefined()
      wrapper.getComponent({ name: 'CaptchaChallenge' }).vm.$emit('verify', 'cf-test', '')
      await flushPromises()
      await wrapper.get('button.btn-primary').trigger('click')
      expect(JSON.parse(atob(await proof))).toEqual({ ticket: 'tc-test', rand: 'rand', cf: 'cf-test' })
      const cancelled = expect(requestSceneProof('/auth/login')).rejects.toThrow('common.cancel')
      await flushPromises()
      expect(wrapper.get('button.btn-primary').attributes('disabled')).toBeUndefined()
      await wrapper.get('button.btn-secondary').trigger('click')
      await cancelled
      cfg.captcha_scenes = ''
      expect(await requestSceneProof('/auth/login')).toBe('')
    } finally {
      wrapper.unmount()
    }
  })
})
