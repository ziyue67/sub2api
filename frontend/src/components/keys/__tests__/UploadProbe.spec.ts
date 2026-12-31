import { afterEach, describe, expect, it, vi } from 'vitest'
import { mount, flushPromises } from '@vue/test-utils'
import { createI18n } from 'vue-i18n'
import UploadProbe from '../UploadProbe.vue'
import dashboard from '@/i18n/locales/zh/dashboard'

const { post, copy } = vi.hoisted(() => ({ post: vi.fn(), copy: vi.fn() }))
vi.mock('@/api/client', () => ({ apiClient: { post } }))
vi.mock('@/composables/useClipboard', () => ({ useClipboard: () => ({copyToClipboard:copy}) }))
const tickets = ['a','b','c'].map(c => ({origin: 'https://' + c + '.example', token: c.repeat(64)}))
function render() {
  post.mockResolvedValue({data:tickets})
  return mount(UploadProbe, {global:{plugins:[createI18n({legacy:false,locale:'zh',messages:{zh:{keys:dashboard.keys,common:{cancel:'取消'}}}})]}})
}
afterEach(() => { vi.unstubAllGlobals(); vi.restoreAllMocks(); vi.clearAllMocks() })
describe('upload measurement', () => {
  it('does not recommend a single successful route or send invalid tickets', async () => {
    post.mockResolvedValueOnce({data:[tickets[0], {...tickets[1], token: 'invalid'}, tickets[2]]})
    const send = vi.fn()
      .mockResolvedValueOnce({ok:true, json: async () => ({bytes:4194304})})
      .mockResolvedValueOnce({ok:false})
    vi.stubGlobal('fetch', send)
    const wrapper = render()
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
    await wrapper.findAll('button')[1].trigger('click')
    await flushPromises()
    await wrapper.findAll('button')[2].trigger('click')
    await flushPromises()
    expect(send).toHaveBeenCalledTimes(1)
    expect(wrapper.text()).toContain('已停止')
    wrapper.unmount()
  })
})
