import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { enableAutoUnmount, flushPromises, mount } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import AnnouncementPopup from '../AnnouncementPopup.vue'
import { useAnnouncementStore } from '@/stores/announcements'

const { list, markRead } = vi.hoisted(() => ({ list: vi.fn(), markRead: vi.fn() }))
vi.mock('@/api', () => ({ announcementsAPI: { list, markRead } }))
vi.mock('vue-i18n', async () => ({ ...await vi.importActual<typeof import('vue-i18n')>('vue-i18n'), useI18n: () => ({ t: (key: string) => key }) }))
enableAutoUnmount(afterEach)
beforeEach(() => {
  setActivePinia(createPinia())
  vi.resetAllMocks()
  list.mockResolvedValue(Array.from({ length: 8 }, (_, i) => ({
    id: i + 1, title: `Notice ${i + 1}`, content: `## Details ${i + 1}\n\n**Important** <script>window.bad = true</script>`,
    notify_mode: 'popup', created_at: '2026-12-23T00:00:00Z', updated_at: '2026-12-23T00:00:00Z',
  })))
  markRead.mockResolvedValue(undefined)
  vi.spyOn(console, 'warn').mockImplementation(() => {})
  vi.spyOn(console, 'error').mockImplementation(() => {})
})
afterEach(() => { vi.restoreAllMocks(); document.body.innerHTML = ''; document.body.style.overflow = '' })
const button = (id: string) => document.querySelector<HTMLButtonElement>(`[data-testid="${id}"]`)!
async function open() {
  const store = useAnnouncementStore()
  await store.fetchAnnouncements()
  const wrapper = mount(AnnouncementPopup)
  await flushPromises()
  return { store, wrapper }
}

describe('announcement digest dialog', () => {
  it('shows five summaries in one accessible dialog and does not mark anything just for opening it', async () => {
    await open()
    expect(document.querySelectorAll('[role="dialog"]')).toHaveLength(1)
    expect(document.querySelectorAll('[data-testid="announcement-digest-item"]')).toHaveLength(5)
    expect(document.body.textContent).toContain('Details 1')
    expect(document.querySelector('script')).toBeNull()
    expect(markRead).not.toHaveBeenCalled()
  })
  it('expands the remaining summaries and confirms all eight once', async () => {
    const { store } = await open()
    button('announcement-digest-more').click()
    await flushPromises()
    expect(document.querySelectorAll('[data-testid="announcement-digest-item"]')).toHaveLength(8)
    button('announcement-popup-dismiss').click()
    await flushPromises()
    expect(markRead).toHaveBeenCalledTimes(8)
    expect(store.currentPopup).toBeNull()
  })
  it('only confirms the five visible summaries and leaves the hidden three unread', async () => {
    const { store } = await open()
    button('announcement-popup-dismiss').click()
    await flushPromises()
    expect(markRead.mock.calls.map(call => call[0])).toEqual([1, 2, 3, 4, 5])
    expect(store.unreadCount).toBe(3)
    expect(store.currentPopup).toBeNull()
  })
  it('postpones the entire round without marking notices read', async () => {
    const { store } = await open()
    button('announcement-digest-later').click()
    await flushPromises()
    expect(store.currentPopup).toBeNull()
    expect(store.unreadCount).toBe(8)
    expect(markRead).not.toHaveBeenCalled()
  })
  it('keeps the dialog open with a retry message when marking read fails', async () => {
    const { store } = await open()
    markRead.mockRejectedValue(new Error('offline'))
    button('announcement-popup-dismiss').click()
    await flushPromises()
    expect(store.currentPopup).not.toBeNull()
    expect(document.querySelector('[role="alert"]')?.textContent).toContain('announcements.confirmFailed')
    expect(button('announcement-popup-dismiss').disabled).toBe(false)
  })
  it('does not duplicate submissions or allow postponing while confirmation is pending', async () => {
    const { store } = await open()
    let finish!: () => void
    const pending = new Promise<void>(resolve => { finish = resolve })
    markRead.mockReturnValue(pending)
    button('announcement-popup-dismiss').click()
    button('announcement-popup-dismiss').click()
    await flushPromises()
    expect(markRead).toHaveBeenCalledTimes(5)
    expect(button('announcement-digest-later').disabled).toBe(true)
    document.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape' }))
    expect(store.currentPopup).not.toBeNull()
    finish()
    await flushPromises()
    expect(store.currentPopup).toBeNull()
  })
  it('allows Escape to postpone and releases the dialog scroll lock', async () => {
    const { store } = await open()
    expect(document.body.classList.contains('modal-open')).toBe(true)
    document.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape' }))
    await flushPromises()
    expect(store.currentPopup).toBeNull()
    expect(markRead).not.toHaveBeenCalled()
    expect(document.body.classList.contains('modal-open')).toBe(false)
  })
  it('does not display an old confirmation error after another user signs in', async () => {
    const { store } = await open()
    let finish!: () => void
    const pending = new Promise<void>(resolve => { finish = resolve })
    markRead.mockReturnValue(pending)
    button('announcement-popup-dismiss').click()
    await flushPromises()
    store.reset()
    await flushPromises()
    await store.fetchAnnouncements()
    await flushPromises()
    finish()
    await flushPromises()
    expect(document.querySelector('[role="alert"]')).toBeNull()
    expect(store.unreadCount).toBe(8)
  })
})
