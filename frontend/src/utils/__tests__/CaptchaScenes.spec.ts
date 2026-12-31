import { describe, expect, it } from 'vitest'
import { defaultRules, sceneOf, setupCaptchaPrompt, requestSceneProof } from '../captchaScenes'

describe('captcha scenes', () => {
  it('keeps the legacy login provider separate from probe providers', () => {
    const rules = defaultRules(['tencent'], false)
    rules.probe.providers = ['turnstile','tencent']
    rules.probe.enabled = true
    expect(rules.login.providers).toEqual(['tencent'])
    expect(rules.login.enabled).toBe(true)
    expect(rules.key.enabled).toBe(false)
    expect(rules.redeem.enabled).toBe(false)
  })
  it('matches actions without sending a proof to the raw upload receiver', async () => {
    const urls = {
      '/auth/login':'login','/auth/passkey/login/begin':'login',
      '/auth/register':'register','/auth/forgot-password':'reset',
      '/auth/send-verify-code':'email','/auth/oauth/pending/send-verify-code':'email',
      '/auth/oauth/github/start?redirect=x':'oauth','/keys':'key',
      '/user/upload-probe/tickets':'probe','/lottery/pools/12/draw':'draw','/redeem':'redeem'
    }
    for (const [url,scene] of Object.entries(urls)) expect(sceneOf(url)).toBe(scene)
    setupCaptchaPrompt(async name=>name)
    try {
      expect(await requestSceneProof('/user/upload-probe/tickets')).toBe('probe')
      for (const url of ['/upload-probe','/admin/settings','/auth/refresh','https://example.org/keys']) {
        expect(await requestSceneProof(url)).toBe('')
      }
    } finally { setupCaptchaPrompt() }
  })
})
