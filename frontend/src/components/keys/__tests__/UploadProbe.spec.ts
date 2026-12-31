import { afterEach, describe, expect, it, vi } from 'vitest'
import { mount, flushPromises } from '@vue/test-utils'
import { createI18n } from 'vue-i18n'
import UploadProbe from '../UploadProbe.vue'
import dashboard from '@/i18n/locales/zh/dashboard'

const { post, copy } = vi.hoisted(() => ({ post: vi.fn(), copy: vi.fn() }))
const { policyGet } = vi.hoisted(() => ({ policyGet: vi.fn() }))
const { config } = vi.hoisted(() => ({ config: { upload_probe_captcha: false, turnstile_enabled: true, tencent_captcha_enabled: true } }))
vi.mock('@/stores/app', () => ({ useAppStore: () => ({ cachedPublicSettings: config }) }))
vi.mock('@/api/client', () => ({ apiClient: { post, get: policyGet } }))
vi.mock('@/composables/useClipboard', () => ({ useClipboard: () => ({copyToClipboard:copy}) }))
const tickets = ['a','b','c'].map(c => ({origin: 'https://' + c + '.example', token: c.repeat(64)}))
function render() {
  policyGet.mockResolvedValue({data:{recharged:true,exhausted:false}})
  post.mockResolvedValue({data:tickets})
  return mount(UploadProbe, {global:{plugins:[createI18n({legacy:false,locale:'zh',messages:{zh:{keys:dashboard.keys,common:{cancel:'取消'}}}})]}})
}
afterEach(() => { config.upload_probe_captcha = false; vi.unstubAllGlobals(); vi.restoreAllMocks(); vi.clearAllMocks() })
describe('upload measurement', () => {
  it('requires both challenges before issuing the entire batch', async () => {
    config.upload_probe_captcha = true
    policyGet.mockResolvedValueOnce({ data: { recharged: true, exhausted: false } })
    post.mockResolvedValueOnce({data:[]})
    const wrapper = mount(UploadProbe, {global:{
      plugins:[createI18n({legacy:false,locale:'zh',messages:{zh:{keys:dashboard.keys,common:{cancel:'取消'}}}})],
      stubs:{CaptchaChallenge:{name:'CaptchaChallenge',template:'<span />',methods:{
        reset:vi.fn(), verifyAction:async()=>({token:'tencent-test',randstr:'@rand'})
      }}}
    }})
    await flushPromises()
    expect(wrapper.get('button').attributes('disabled')).toBeDefined()
    wrapper.getComponent({name:'CaptchaChallenge'}).vm.$emit('verify','cf-test','')
    await flushPromises()
    await wrapper.get('button').trigger('click')
    await flushPromises()
    expect(post).toHaveBeenCalledWith('/user/upload-probe/tickets', {
      bytes:262144,turnstile_token:'cf-test',tencent_captcha_ticket:'tencent-test',tencent_captcha_randstr:'@rand'
    }, expect.anything())
    wrapper.unmount()
  })
  it('only offers one small monthly test to users without a paid recharge', async () => {
    policyGet.mockResolvedValueOnce({ data: { recharged: false, exhausted: false } })
    const send = vi.fn().mockResolvedValue({ ok: true, json: async () => ({ bytes: 262144 }) })
    vi.stubGlobal('fetch', send)
    const wrapper = render()
    await flushPromises()
    expect(wrapper.text()).not.toContain('4 MiB')
    await wrapper.get('button').trigger('click')
    await flushPromises()
    expect(send).toHaveBeenCalledTimes(3)
    expect(wrapper.text()).toContain('本月测速次数已用完')
    expect(wrapper.get('button').attributes('disabled')).toBeDefined()
    wrapper.unmount()
  })
  it('reports distinct route errors and never ranks failed transfers', async () => {
    vi.stubGlobal('fetch', vi.fn()
      .mockResolvedValueOnce({ ok: false, status: 403, json: async () => ({ error: 'probe_route_mismatch' }) })
      .mockResolvedValueOnce({ ok: false, status: 404 })
      .mockRejectedValueOnce(new TypeError('Failed to fetch')))
    const wrapper = render()
    await flushPromises()
    await wrapper.get('button').trigger('click')
    await flushPromises()
    expect(wrapper.text()).toContain('回源地址或请求大小不匹配 (403)')
    expect(wrapper.text()).toContain('未找到测速接口 (404)')
    expect(wrapper.text()).toContain('网络或跨域异常')
    expect(wrapper.text()).not.toContain('本次最快')
    wrapper.unmount()
  })
  it('does not recommend a single successful route or send invalid tickets', async () => {
    post.mockResolvedValueOnce({data:[tickets[0], {...tickets[1], token: 'invalid'}, tickets[2]]})
    const send = vi.fn()
      .mockResolvedValueOnce({ok:true, json: async () => ({bytes:4194304})})
      .mockResolvedValueOnce({ok:false})
    vi.stubGlobal('fetch', send)
    const wrapper = render()
    await flushPromises()
    await wrapper.findAll('button')[1].trigger('click')
    await flushPromises()
    expect(send).toHaveBeenCalledTimes(2)
    expect(send.mock.calls[0][1].body.length).toBe(4194304)
    expect(wrapper.findAll('button[aria-label]')).toHaveLength(1)
    expect(wrapper.text()).not.toContain('本次最快')
    wrapper.unmount()
  })
  it('explains the quota without attempting a transfer', async () => {
    post.mockRejectedValueOnce({status:429})
    const send = vi.fn()
    vi.stubGlobal('fetch', send)
    const wrapper = render()
    await flushPromises()
    await wrapper.get('button').trigger('click')
    await flushPromises()
    expect(send).not.toHaveBeenCalled()
    expect(wrapper.text()).toContain('64 MiB')
    wrapper.unmount()
  })
  it('measures successful transfers and copies the fastest origin without transmitting session credentials', async () => {
    post.mockResolvedValueOnce({ data: tickets.map(t => ({ ...t, name: '自定义线路', endpoint: t.origin + '/v1' })) })
    let now = 0
    const clock = vi.spyOn(performance,'now').mockImplementation(()=>now)
    const send = vi.fn(async (url:string, options: RequestInit) => {
      expect(options.credentials).toBe('omit')
      expect(options.redirect).toBe('error')
      expect(options.headers).toEqual({'Content-Type':'text/plain'})
      expect((options.body as Uint8Array).length).toBe(262144)
      now += url.startsWith('https://b.') ? 50 : 100
      return {ok:true,json:async()=>({bytes:url.startsWith('https://c.') ? 0 : 262144})}
    })
    vi.stubGlobal('fetch',send)
    const wrapper=render()
    await flushPromises()
    await wrapper.get('button').trigger('click')
    await flushPromises()
    clock.mockRestore()
    expect(send).toHaveBeenCalledTimes(3)
    expect(wrapper.text()).toContain('41.94 Mbps')
    expect(wrapper.text()).toContain('测速失败')
    const buttons=wrapper.findAll('button[aria-label]')
    expect(buttons).toHaveLength(2)
    expect(buttons[1].element.parentElement?.textContent).toContain('本次最快')
    await buttons[1].trigger('click')
    expect(wrapper.text()).toContain('自定义线路')
    expect(send.mock.calls[1][0]).toBe(tickets[1].origin + '/api/v1/upload-probe')
    expect(copy).toHaveBeenCalledWith(tickets[1].origin + '/v1', expect.any(String))
    wrapper.unmount()
  })
  it('aborts an in-flight test and does not start the remaining routes',async()=>{
    const send=vi.fn((_url:string,opts:RequestInit)=>new Promise((_resolve,reject)=>{
      opts.signal?.addEventListener('abort',()=>reject(new Error('stopped')))
    }))
    vi.stubGlobal('fetch',send)
    const wrapper=render()
    await flushPromises()
    await wrapper.findAll('button')[1].trigger('click')
    await flushPromises()
    await wrapper.findAll('button')[2].trigger('click')
    await flushPromises()
    expect(send).toHaveBeenCalledTimes(1)
    expect(wrapper.text()).toContain('已停止')
    wrapper.unmount()
  })
})
