import { describe, expect, it, vi } from 'vitest'
import { mount, flushPromises } from '@vue/test-utils'
import { createI18n } from 'vue-i18n'
import admin from '@/i18n/locales/zh/admin/overview'
import { apiClient } from '@/api/client'
import GroupStreamWarmup from '../GroupStreamWarmup.vue'

vi.mock('@/api/client', () => ({ apiClient: { get: vi.fn(), put: vi.fn() } }))
function render() {
  return mount(GroupStreamWarmup, {
    props: { groupId: 202, disabled: false },
    global: { plugins: [createI18n({ legacy: false, locale: 'zh', messages: { zh: { admin } } })] }
  })
}
describe('group stream warmup', () => {
  it('preserves untouched policy and validates the group-specific update', async () => {
    vi.mocked(apiClient.get).mockResolvedValueOnce({ data: { mode: 'inherit', chat_ms: 500, responses_ms: 500, account_ids: [] } })
    const wrapper = render()
    await flushPromises()
    expect(wrapper.get('label').text()).toBe('流式响应预热')
    expect(await wrapper.vm.save()).toBe(true)
    expect(apiClient.put).not.toHaveBeenCalled()
    await wrapper.get('select').setValue('on')
    await wrapper.get('input[type=number]').setValue('120')
    expect(wrapper.vm.validate()).toBe(false)
    await wrapper.get('input[type=number]').setValue('750')
    await wrapper.get('input[type=text]').setValue('29724')
    expect(await wrapper.vm.save()).toBe(true)
    expect(apiClient.put).toHaveBeenCalledWith('/admin/groups/202/stream-warmup', {
      mode: 'on', responses_ms: 750, chat_ms: 500, account_ids: [29724]
    })
    await wrapper.get('select').setValue('off')
    expect(await wrapper.vm.save()).toBe(true)
    expect(apiClient.put).toHaveBeenLastCalledWith('/admin/groups/202/stream-warmup', expect.objectContaining({ mode: 'off' }))
  })
  it('does not overwrite a failed load', async () => {
    vi.clearAllMocks()
    vi.mocked(apiClient.get).mockRejectedValueOnce(new Error('unavailable'))
    const wrapper = render()
    await flushPromises()
    expect(wrapper.find('select').exists()).toBe(false)
    await wrapper.vm.save()
    expect(apiClient.put).not.toHaveBeenCalled()
  })
})
