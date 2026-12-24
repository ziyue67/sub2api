<template>
  <BaseDialog
    :show="!!displayedAnnouncement"
    :title="preview || items.length === 1 ? displayedAnnouncement?.title || '' : t('announcements.digestTitle')"
    :description="!preview && items.length > 1 ? t('announcements.digestHint', { count: items.length }) : undefined"
    width="wide"
    :z-index="120"
    :show-close-button="!confirming"
    :close-on-escape="!confirming"
    content-class="announcement-digest-dialog"
    @close="postpone"
  >
    <template v-if="displayedAnnouncement">
      <div v-if="preview || items.length === 1" class="space-y-4">
        <time class="text-xs text-gray-500 dark:text-gray-400">{{ formatRelativeWithDateTime(displayedAnnouncement.created_at) }}</time>
        <div class="markdown-body prose prose-sm max-w-none break-words dark:prose-invert" v-html="render(displayedAnnouncement.content)" />
      </div>
      <div v-else class="space-y-3">
        <article v-for="item in summaries" :key="item.id" data-testid="announcement-digest-item"
          class="rounded-xl border border-gray-200 bg-gray-50/60 p-4 dark:border-dark-700 dark:bg-dark-900/40">
          <h4 class="break-words text-sm font-semibold text-gray-900 dark:text-white">{{ item.title }}</h4>
          <time class="mt-1 block text-xs text-gray-500 dark:text-gray-400">{{ formatRelativeWithDateTime(item.created_at) }}</time>
          <p class="mt-2 line-clamp-2 break-words text-sm leading-6 text-gray-600 dark:text-gray-300">{{ item.summary }}</p>
          <details class="mt-2" @toggle="toggleDetails(item.id, $event)">
            <summary tabindex="0" class="cursor-pointer text-sm font-medium text-primary-700 focus-visible:outline focus-visible:outline-2 dark:text-primary-300">{{ t('announcements.readDetails') }}</summary>
            <div v-if="openDetails.has(item.id)" class="markdown-body prose prose-sm mt-3 max-w-none break-words dark:prose-invert" v-html="item.html" />
          </details>
        </article>
        <button v-if="items.length > 5" type="button" data-testid="announcement-digest-more"
          :aria-expanded="expanded" :disabled="confirming"
          class="w-full rounded-lg px-3 py-2 text-sm font-medium text-primary-700 hover:bg-primary-50 dark:text-primary-300 dark:hover:bg-dark-700"
          @click="expanded = !expanded">
          {{ expanded ? t('announcements.showLess') : t('announcements.showMore', { count: items.length - 5 }) }}
        </button>
      </div>
      <p v-if="error" role="alert" class="mt-4 text-sm text-red-600 dark:text-red-400">{{ error }}</p>
    </template>
    <template #footer>
      <div class="flex w-full flex-col gap-3 sm:flex-row sm:items-center sm:justify-between">
        <p v-if="!preview" class="text-xs leading-5 text-gray-500 dark:text-gray-400">{{ t('announcements.digestReadHint') }}</p>
        <div class="flex flex-wrap justify-end gap-2 sm:shrink-0">
          <button v-if="!preview" type="button" data-testid="announcement-digest-later" class="btn btn-secondary" :disabled="confirming" @click="postpone">{{ t('announcements.readLater') }}</button>
          <button type="button" data-testid="announcement-popup-dismiss" class="btn btn-primary" :disabled="confirming" @click="confirm">
            {{ preview ? t('common.close') : confirming ? t('common.loading') : t('announcements.confirmShown', { count: visibleItems.length }) }}
          </button>
        </div>
      </div>
    </template>
  </BaseDialog>
</template>

<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { marked } from 'marked'
import DOMPurify from 'dompurify'
import BaseDialog from './BaseDialog.vue'
import { useAnnouncementStore } from '@/stores/announcements'
import { formatRelativeWithDateTime } from '@/utils/format'
import type { Announcement, UserAnnouncement } from '@/types'
import '@/styles/announcement-markdown.css'

type PreviewAnnouncement = Pick<Announcement | UserAnnouncement, 'title' | 'content' | 'created_at'>
const props = withDefaults(defineProps<{ announcement?: PreviewAnnouncement | null; preview?: boolean }>(), { announcement: null, preview: false })
const emit = defineEmits<{ close: [] }>()
const { t } = useI18n()
const announcementStore = useAnnouncementStore()
const expanded = ref(false)
const confirming = ref(false)
const error = ref('')
const openDetails = ref(new Set<number>())
let dialogGeneration = 0
const items = computed(() => announcementStore.popupAnnouncements)
const displayedAnnouncement = computed(() => props.preview ? props.announcement : announcementStore.currentPopup)
const visibleItems = computed(() => expanded.value ? items.value : items.value.slice(0, 5))
function toggleDetails(id: number, event: Event) {
  if ((event.target as HTMLDetailsElement).open) openDetails.value.add(id)
  else openDetails.value.delete(id)
}
function render(content: string) {
  return DOMPurify.sanitize(marked.parse(content, { async: false, breaks: true, gfm: true }))
}
const summaries = computed(() => visibleItems.value.map(item => {
  const html = render(item.content)
  // A literal excerpt, never an invented or remotely generated summary.
  const text = DOMPurify.sanitize(html, { RETURN_DOM_FRAGMENT: true })?.textContent?.replace(/\s+/g, ' ').trim() || ''
  const chars = Array.from(text)
  return { ...item, html, summary: chars.slice(0, 140).join('') + (chars.length > 140 ? '…' : '') }
}))
function postpone() {
  if (confirming.value) return
  if (props.preview) emit('close')
  else announcementStore.postponePopups()
}
async function confirm() {
  if (props.preview) { emit('close'); return }
  if (confirming.value) return
  const ids = visibleItems.value.map(item => item.id)
  const generation = dialogGeneration
  confirming.value = true
  error.value = ''
  try {
    const confirmed = await announcementStore.dismissPopup(ids)
    if (generation === dialogGeneration && confirmed === false) error.value = t('announcements.confirmFailed')
  } catch {
    if (generation === dialogGeneration) error.value = t('announcements.confirmFailed')
  } finally {
    if (generation === dialogGeneration) confirming.value = false
  }
}
watch(() => !!displayedAnnouncement.value, () => {
  dialogGeneration++
  expanded.value = false
  openDetails.value.clear()
  error.value = ''
  confirming.value = false
})
</script>
