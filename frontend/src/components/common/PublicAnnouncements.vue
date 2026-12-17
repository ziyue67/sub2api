<template>
  <aside v-if="items.length" class="bulletin" :aria-label="t('common.bulletin.title')" :data-tone="current?.tone"
    @mouseenter="paused = true" @mouseleave="paused = false">
    <template v-if="current">
      <button type="button" class="headline" :title="current.title" @click="selected = current">
        <strong>{{ t('common.bulletin.' + current.tone) }}</strong>
        <span>{{ current.title }}</span>
      </button>
      <button v-if="visible.length > 1" type="button" :aria-label="t('common.bulletin.next')" @click="index++">
        <Icon name="chevronRight" size="sm" />
      </button>
    </template>
    <button v-if="!current || items.length > 1" type="button" class="list" @click="listing = true">
      {{ t('common.bulletin.title') }} · {{ items.length }}
    </button>
    <button v-if="current" type="button" :aria-label="t('common.close')" @click="dismiss(current)">
      <Icon name="x" size="sm" />
    </button>
    <BaseDialog :show="listing || !!selected" :title="selected?.title || t('common.bulletin.title')" @close="close">
      <div v-if="selected" class="markdown-body prose prose-sm max-w-none break-words dark:prose-invert" v-html="html" />
      <div v-else class="divide-y dark:divide-dark-700">
        <button v-for="item in items" :key="item.id" type="button"
          class="block w-full break-words py-3 text-left text-sm hover:underline" @click="selected = item">
          {{ item.title }}
        </button>
      </div>
    </BaseDialog>
  </aside>
</template>

<script setup lang="ts">
import { computed, onMounted, onUnmounted, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { apiClient } from '@/api/client'
import type { AnnouncementPage, PublicDisplay } from '@/types'
import Icon from '@/components/icons/Icon.vue'
import BaseDialog from './BaseDialog.vue'
import DOMPurify from 'dompurify'
import { marked } from 'marked'
import '@/styles/announcement-markdown.css'

type Notice = Omit<PublicDisplay, 'public_only'> & {
  id: number
  title: string
  content: string
  version: number
  ends_at?: string
}
const props = defineProps<{ page: AnnouncementPage }>()
const { t } = useI18n()
const items = ref<Notice[]>([])
const selected = ref<Notice>()
const listing = ref(false)
const index = ref(0)
const paused = ref(false)
const hidden = ref(new Set<number>())
const visible = computed(() => items.value.filter(a => a.mode !== 'silent' && !hidden.value.has(a.id)))
const current = computed(() => visible.value[index.value % visible.value.length])
const html = computed(() => DOMPurify.sanitize(marked.parse(selected.value?.content ?? '', { async: false, breaks: true })))
const storageKey = (a: Notice) => 'public-notice:' + a.id
const stamp = (a: Notice) => new Date().toDateString() + ':' + a.version
function dismissed(a: Notice) {
  try { return localStorage.getItem(storageKey(a)) === stamp(a) } catch { return false }
}
function dismiss(a: Notice) {
  hidden.value.add(a.id)
  try { localStorage.setItem(storageKey(a), stamp(a)) } catch { /* private browsing */ }
}
function close() {
  if (selected.value?.mode === 'popup') dismiss(selected.value)
  selected.value = undefined
  listing.value = false
}
let timer: ReturnType<typeof setInterval>
const controller = new AbortController()
onMounted(async () => {
  try {
    const { data } = await apiClient.get<Notice[]>('/settings/announcements', { signal: controller.signal })
    if (controller.signal.aborted || !Array.isArray(data)) return
    items.value = data.filter(a => a.pages.includes(props.page) && (!a.ends_at || Date.parse(a.ends_at) > Date.now()))
    for (const a of items.value) if (dismissed(a)) hidden.value.add(a.id)
    selected.value = visible.value.find(a => a.mode === 'popup')
    if (!items.value.length) return
    timer = setInterval(() => {
      items.value = items.value.filter(a => !a.ends_at || Date.parse(a.ends_at) > Date.now())
      if (selected.value && !items.value.includes(selected.value)) close()
      if (!paused.value && !listing.value && !selected.value && visible.value.length > 1 &&
          visible.value.some(a => a.mode === 'ticker') && !window.matchMedia?.('(prefers-reduced-motion: reduce)').matches) {
        index.value++
      }
    }, 6000)
  } catch { /* A notice outage must not block login or registration. */ }
})
onUnmounted(() => {
  controller.abort()
  clearInterval(timer)
})
</script>

<style scoped>
.bulletin {
  contain: inline-size;
  --accent: #2563eb;
  position: relative;
  z-index: 12;
  display: flex;
  align-items: center;
  width: 100%;
  max-width: 48rem;
  min-width: 0;
  margin: 0 auto 12px;
  padding: 0 6px;
  border-radius: 8px;
  background: color-mix(in srgb, var(--accent) 9%, transparent);
  font-size: 14px;
  line-height: 1.4;
  color: #1e293b;
}
.bulletin[data-tone="success"] { --accent: #047857; }
.bulletin[data-tone="warning"] { --accent: #b45309; }
.bulletin[data-tone="error"] { --accent: #be123c; }
.bulletin > button { display: flex; align-items: center; justify-content: center; min-height: 40px; min-width: 32px; padding: 0 6px; white-space: nowrap; }
.bulletin > button:hover { text-decoration: underline; }
.bulletin > .headline { flex: 1; min-width: 0; gap: 8px; justify-content: flex-start; }
.headline strong { color: var(--accent); font-size: 12px; }
.headline span { overflow: hidden; text-overflow: ellipsis; }
.list { font-size: 12px; }
:global(.dark .bulletin) { color: #f1f5f9; }
:global(.dark .bulletin .headline strong) { color: color-mix(in srgb, var(--accent) 45%, white); }
</style>
