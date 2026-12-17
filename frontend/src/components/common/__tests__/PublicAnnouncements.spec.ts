import { mount, flushPromises } from '@vue/test-utils'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import PublicAnnouncements from '../PublicAnnouncements.vue'

const get = vi.hoisted(() => vi.fn())
vi.mock('@/api/client', () => ({ apiClient: { get } }))
vi.mock('vue-i18n', () => ({ useI18n: () => ({ t: (key: string) => key }) }))

const notice = { id: 41, title: 'Restored', content: '**OK**', mode: 'popup', tone: 'success', pages: ['home'], version: 1 }

async function render() {
  const wrapper = mount(PublicAnnouncements, {
    props: { page: 'home' },
    global: { stubs: { Icon: true, BaseDialog: {
      props: ['show'], template: '<div v-if="show"><button class="close" @click="$emit(\'close\')" /><slot /></div>'
    } } }
  })
  await flushPromises()
  return wrapper
}

describe('public announcements', () => {
  beforeEach(() => {
    get.mockReset()
    localStorage.clear()
  })

  it('filters by page and expiry, and fails quietly on network errors', async () => {
    get.mockResolvedValueOnce({ data: [{ ...notice, pages: ['register'] }, { ...notice, ends_at: '2000-01-01' }] })
      .mockRejectedValueOnce(new Error('offline'))
    for (let i = 0; i < 2; i++) {
      const view = await render()
      expect(view.find('aside').exists()).toBe(false)
      view.unmount()
    }
  })

  it('dismisses popups for the day, but allows new versions and manual access', async () => {
    get.mockResolvedValue({ data: [notice] })
    let view = await render()
    expect(view.get('.markdown-body strong').text()).toBe('OK')
    await view.get('.close').trigger('click')
    view.unmount()
    view = await render()
    expect(view.find('.markdown-body').exists()).toBe(false)
    await view.get('.list').trigger('click')
    expect(view.text()).toContain('Restored')
    view.unmount()
    get.mockResolvedValue({ data: [{ ...notice, version: 2 }] })
    view = await render()
    expect(view.find('.markdown-body').exists()).toBe(true)
    view.unmount()
  })

  it('switches items and opens detail without marking a user notification read', async () => {
    get.mockResolvedValue({ data: [{ ...notice, mode: 'ticker' }, { ...notice, id: 42, mode: 'ticker', title: 'Next' }] })
    const view = await render()
    await view.get('[aria-label="common.bulletin.next"]').trigger('click')
    expect(view.get('.headline').text()).toContain('Next')
    await view.get('.headline').trigger('click')
    expect(view.get('.markdown-body').text()).toContain('OK')
    view.unmount()
  })
})
