import { defineStore } from 'pinia'
import { ref, computed } from 'vue'
import { announcementsAPI } from '@/api'
import type { UserAnnouncement } from '@/types'

const THROTTLE_MS = 20 * 60 * 1000 // 20 minutes

export const useAnnouncementStore = defineStore('announcements', () => {
  // State
  const announcements = ref<UserAnnouncement[]>([])
  const headerAnnouncements = ref<UserAnnouncement[]>([])
  const fetching = ref(false)
  const pendingReads = ref(0)
  const loading = computed(() => fetching.value || pendingReads.value > 0)
  const lastFetchTime = ref(0)
  const popupQueue = ref<UserAnnouncement[]>([])
  const currentPopup = ref<UserAnnouncement | null>(null)

  // Session-scoped dedup set — not reactive, used as plain lookup only
  let shownPopupIds = new Set<number>()
  let fetchGeneration = 0
  let sessionGeneration = 0

  // Getters
  const unreadCount = computed(() =>
    announcements.value.filter((a) => !a.read_at).length
  )
  const popupAnnouncements = computed(() =>
    [currentPopup.value, ...popupQueue.value].filter((a): a is UserAnnouncement => !!a && !a.read_at)
  )

  function setPopups(items: UserAnnouncement[]) {
    currentPopup.value = items[0] ?? null
    popupQueue.value = items.slice(1)
  }

  // Actions
  async function fetchAnnouncements(force = false, maxAge = THROTTLE_MS) {
    const now = Date.now()
    if (!force && lastFetchTime.value > 0 && now - lastFetchTime.value < maxAge) {
      return
    }

    // Set immediately to prevent concurrent duplicate requests
    lastFetchTime.value = now
    const generation = ++fetchGeneration

    try {
      fetching.value = true
      const all = await announcementsAPI.list(false)
      if (generation !== fetchGeneration) return
      // Header order stays independent of the bell's unread-first ordering and display limit.
      headerAnnouncements.value = all.filter(a => a.show_in_header).sort((a, b) => b.id - a.id)
      announcements.value = all.slice(0, 20)
      enqueueNewPopups()
    } catch (err: any) {
      if (generation !== fetchGeneration) return
      // Revert throttle timestamp on failure so retry is allowed
      lastFetchTime.value = 0
      console.error('Failed to fetch announcements:', err)
    } finally {
      if (generation === fetchGeneration) fetching.value = false
    }
  }

  function enqueueNewPopups() {
    const activeIds = new Set(popupAnnouncements.value.map(a => a.id))
    const items = announcements.value.filter(
      a => a.notify_mode === 'popup' && !a.read_at &&
        (activeIds.has(a.id) || !shownPopupIds.has(a.id))
    )
    // One round per notice in this page session, including notices deferred unread.
    for (const item of items) shownPopupIds.add(item.id)
    setPopups(items)
  }

  function closePopups(ids: Set<number>) {
    setPopups(popupAnnouncements.value.filter(a => !ids.has(a.id)))
  }

  function postponePopups() {
    setPopups([])
  }

  async function dismissPopup(displayedIds = popupAnnouncements.value.map(a => a.id)) {
    const generation = sessionGeneration
    const roundIds = new Set(popupAnnouncements.value.map(a => a.id))
    const selected = [...new Set(displayedIds)].filter(id => roundIds.has(id))
    if (selected.length === 0) return false
    const results = await Promise.all(selected.map(id => markAsRead(id)))
    if (generation !== sessionGeneration || results.some(ok => !ok)) return false
    // Deferred notices stay unread; genuinely new arrivals keep their own round.
    closePopups(roundIds)
    return true
  }

  async function persistRead(id: number) {
    const generation = sessionGeneration
    pendingReads.value++
    try {
      await announcementsAPI.markRead(id)
      if (generation !== sessionGeneration) return false
      const readAt = new Date().toISOString()
      for (const ann of [...announcements.value, ...headerAnnouncements.value, ...popupAnnouncements.value]) {
        if (ann.id === id) ann.read_at = readAt
      }
      setPopups(popupAnnouncements.value)
      return true
    } finally {
      if (generation === sessionGeneration) pendingReads.value--
    }
  }

  async function markAsRead(id: number) {
    try {
      return await persistRead(id)
    } catch (err: any) {
      console.error('Failed to mark announcement as read:', err)
      return false
    }
  }

  async function markAllAsRead() {
    const unread = announcements.value.filter((a) => !a.read_at)
    if (unread.length === 0) return

    // Preserve the original errors for the caller and wait for every request.
    const results = await Promise.allSettled(unread.map(a => persistRead(a.id)))
    const failure = results.find(result => result.status === 'rejected')
    if (failure) throw failure.reason
  }

  function reset() {
    fetchGeneration++
    sessionGeneration++
    announcements.value = []
    headerAnnouncements.value = []
    lastFetchTime.value = 0
    shownPopupIds = new Set()
    popupQueue.value = []
    currentPopup.value = null
    fetching.value = false
    pendingReads.value = 0
  }

  return {
    // State
    announcements,
    headerAnnouncements,
    loading,
    currentPopup,
    popupAnnouncements,
    // Getters
    unreadCount,
    // Actions
    fetchAnnouncements,
    dismissPopup,
    postponePopups,
    markAsRead,
    markAllAsRead,
    reset,
  }
})
