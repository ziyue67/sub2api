import { describe, expect, it, vi } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'
import { defaultRules, requestSceneProof } from '@/utils/captchaScenes'
import CaptchaScenePrompt from '../CaptchaScenePrompt.vue'
import CaptchaSceneTable from '../admin/CaptchaSceneTable.vue'

const cfg = vi.hoisted(() => ({ captcha_scenes: '' }))
vi.mock('@/stores/app', () => ({ useAppStore: () => ({ cachedPublicSettings: cfg }) }))
vi.mock('vue-router', () => ({ useRoute: () => ({ fullPath: '/keys' }) }))
vi.mock('vue-i18n', () => ({ useI18n: () => ({ t: (key: string) => key }) }))

describe('captcha use settings', () => {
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
