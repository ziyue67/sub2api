import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { createPinia, setActivePinia } from 'pinia'
import { useAnnouncementStore } from '../announcements'
import type { UserAnnouncement } from '@/types'

const { list, markRead } = vi.hoisted(() => ({ list: vi.fn(), markRead: vi.fn() }))
vi.mock('@/api', () => ({ announcementsAPI: { list, markRead } }))
const notice = (id: number): UserAnnouncement => ({
  id, title: `Notice ${id}`, content: `Details ${id}`, notify_mode: 'popup',
  created_at: '2026-12-23T00:00:00Z', updated_at: '2026-12-23T00:00:00Z',
})
beforeEach(() => {
  setActivePinia(createPinia())
  vi.resetAllMocks()
  list.mockResolvedValue(Array.from({ length: 8 }, (_, i) => notice(i + 1)))
  markRead.mockResolvedValue(undefined)
  vi.spyOn(console, 'error').mockImplementation(() => {})
})
afterEach(() => vi.restoreAllMocks())

describe('announcement digest lifecycle', () => {
  it('groups all unread popup notices in API priority order, excluding silent and read items', async () => {
    list.mockResolvedValue([notice(8), { ...notice(2), notify_mode: 'silent' }, { ...notice(3), read_at: '2026-12-23' }, notice(1)])
    const store = useAnnouncementStore()
    await store.fetchAnnouncements()
    expect(store.popupAnnouncements.map(a => a.id)).toEqual([8, 1])
  })

  it('confirms only the displayed subset and closes the entire original round without a next popup', async () => {
    const store = useAnnouncementStore()
    await store.fetchAnnouncements()
    expect(await store.dismissPopup([1, 2, 3, 4, 5])).toBe(true)
    expect(markRead.mock.calls.map(call => call[0])).toEqual([1, 2, 3, 4, 5])
    expect(store.currentPopup).toBeNull()
    expect(store.unreadCount).toBe(3)
    await store.fetchAnnouncements(true)
    expect(store.currentPopup).toBeNull()
  })

  it('postpones without marking anything read, while allowing newly published notices later', async () => {
    const store = useAnnouncementStore()
    await store.fetchAnnouncements()
    store.postponePopups()
    expect(store.currentPopup).toBeNull()
    expect(store.unreadCount).toBe(8)
    expect(markRead).not.toHaveBeenCalled()
    list.mockResolvedValue([notice(9), notice(1), notice(2)])
    await store.fetchAnnouncements(true)
    expect(store.popupAnnouncements.map(a => a.id)).toEqual([9])
  })

  it('keeps failed confirmations available and retries only unread items', async () => {
    const store = useAnnouncementStore()
    await store.fetchAnnouncements()
    markRead.mockImplementation((id: number) => id === 2 ? Promise.reject(new Error('offline')) : Promise.resolve())
    expect(await store.dismissPopup([1, 2])).toBe(false)
    expect(store.popupAnnouncements.map(a => a.id)).not.toContain(1)
    expect(store.currentPopup?.id).toBe(2)
    expect(store.unreadCount).toBe(7)
    markRead.mockClear().mockResolvedValue(undefined)
    expect(await store.dismissPopup([2])).toBe(true)
    expect(markRead.mock.calls).toEqual([[2]])
    expect(store.currentPopup).toBeNull()
  })

  it('removes read items from the pending digest when mark-all is used', async () => {
    const store = useAnnouncementStore()
    await store.fetchAnnouncements()
    await store.markAllAsRead()
    expect(store.currentPopup).toBeNull()
    expect(store.popupAnnouncements).toEqual([])
  })

  it('does not mark or close a newly arrived notice outside the confirmation snapshot', async () => {
    const store = useAnnouncementStore()
    list.mockResolvedValueOnce([notice(1)])
    await store.fetchAnnouncements()
    let finish!: () => void
    markRead.mockImplementation(() => new Promise<void>(resolve => { finish = resolve }))
    const confirmation = store.dismissPopup([1])
    list.mockResolvedValueOnce([notice(9), notice(1)])
    await store.fetchAnnouncements(true)
    finish()
    await confirmation
    expect(markRead.mock.calls).toEqual([[1]])
    expect(store.currentPopup?.id).toBe(9)
    expect(store.announcements.find(a => a.id === 9)?.read_at).toBeUndefined()
  })

  it('does not apply an old read response to a new login or clear its loading state', async () => {
    const store = useAnnouncementStore()
    await store.fetchAnnouncements()
    let finish!: () => void
    markRead.mockImplementation(() => new Promise<void>(resolve => { finish = resolve }))
    const confirmation = store.dismissPopup([1])
    store.reset()
    list.mockResolvedValueOnce([notice(1)])
    await store.fetchAnnouncements()
    finish()
    expect(await confirmation).toBe(false)
    expect(store.currentPopup?.id).toBe(1)
    expect(store.announcements[0].read_at).toBeUndefined()
    expect(store.loading).toBe(false)
  })

  it('drops a retired notice when the server refreshes its visibility', async () => {
    const store = useAnnouncementStore()
    await store.fetchAnnouncements()
    list.mockResolvedValueOnce([notice(2)])
    await store.fetchAnnouncements(true)
    expect(store.popupAnnouncements.map(a => a.id)).toEqual([2])
  })
})
