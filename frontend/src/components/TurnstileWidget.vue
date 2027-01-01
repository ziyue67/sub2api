<template>
  <div v-if="siteKey" class="turnstile-wrapper relative">
    <div
      v-if="loading"
      role="status"
      class="absolute inset-0 flex items-center justify-center rounded-lg border border-gray-200 bg-gray-50 text-sm text-gray-500 dark:border-dark-600 dark:bg-dark-700 dark:text-gray-400"
    >
      {{ t('auth.captchaLoading') }}
    </div>
    <div ref="containerRef" class="turnstile-container"></div>
  </div>
</template>

<script lang="ts">
interface TurnstileRenderOptions {
  sitekey: string
  callback: (token: string) => void
  'expired-callback'?: () => void
  'error-callback'?: () => void
  theme?: 'light' | 'dark' | 'auto'
  size?: 'normal' | 'compact' | 'flexible'
}

interface TurnstileAPI {
  render: (container: HTMLElement, options: TurnstileRenderOptions) => string
  reset: (widgetId?: string) => void
  remove: (widgetId?: string) => void
}

declare global {
  interface Window {
    turnstile?: TurnstileAPI
    onTurnstileLoad?: () => void
  }
}

const sdkUrl = 'https://challenges.cloudflare.com/turnstile/v0/api.js'
const sdkTimeoutMs = 12_000
// Share only the in-flight request. A failed load must not poison future mounts.
let pendingScript: Promise<void> | undefined

function loadScript(): Promise<void> {
  if (pendingScript) return pendingScript
  if (typeof window.turnstile?.render === 'function') return Promise.resolve()

  pendingScript = new Promise<void>((resolve, reject) => {
    const existing = document.querySelector<HTMLScriptElement>(`script[src^="${sdkUrl}"]`)
    const script = existing ?? document.createElement('script')
    const timer = window.setTimeout(() => fail('Turnstile SDK load timed out'), sdkTimeoutMs)

    function cleanup() {
      window.clearTimeout(timer)
      script.removeEventListener('load', onLoad)
      script.removeEventListener('error', onError)
      if (window.onTurnstileLoad === onLoad) delete window.onTurnstileLoad
    }

    function onLoad() {
      if (typeof window.turnstile?.render !== 'function') return
      cleanup()
      resolve()
    }

    function fail(message: string) {
      cleanup()
      script.remove()
      reject(new Error(message))
    }

    function onError() {
      fail('Failed to load Turnstile script')
    }

    script.addEventListener('load', onLoad)
    script.addEventListener('error', onError)
    if (!window.onTurnstileLoad) window.onTurnstileLoad = onLoad
    if (!existing) {
      const callback = window.onTurnstileLoad === onLoad ? '&onload=onTurnstileLoad' : ''
      script.src = `${sdkUrl}?render=explicit${callback}`
      script.async = true
      script.defer = true
      document.head.appendChild(script)
    }
  }).finally(() => {
    pendingScript = undefined
  })
  return pendingScript
}
</script>

<script setup lang="ts">
import { ref, watchPostEffect } from 'vue'
import { useI18n } from 'vue-i18n'

const props = withDefaults(
  defineProps<{
    siteKey: string
    theme?: 'light' | 'dark' | 'auto'
    size?: 'normal' | 'compact' | 'flexible'
  }>(),
  {
    theme: 'auto',
    size: 'flexible'
  }
)

const emit = defineEmits<{
  (e: 'verify', token: string): void
  (e: 'expire'): void
  (e: 'error'): void
}>()

const { t } = useI18n()
const loading = ref(true)
const containerRef = ref<HTMLElement | null>(null)
const widgetId = ref<string | null>(null)

const removeWidget = () => {
  if (widgetId.value) {
    try {
      window.turnstile?.remove(widgetId.value)
    } catch {
      // Ignore errors when removing
    }
    widgetId.value = null
  }
}

const renderWidget = () => {
  if (!window.turnstile || !containerRef.value || !props.siteKey) {
    return
  }

  // Clear container
  containerRef.value.innerHTML = ''

  widgetId.value = window.turnstile.render(containerRef.value, {
    sitekey: props.siteKey,
    callback: (token: string) => {
      emit('verify', token)
    },
    'expired-callback': () => {
      emit('expire')
    },
    'error-callback': () => {
      emit('error')
    },
    theme: props.theme,
    size: props.size
  })
}

const reset = () => {
  if (window.turnstile && widgetId.value) {
    window.turnstile.reset(widgetId.value)
  }
}

// Expose reset method to parent
defineExpose({ reset })

watchPostEffect(async (onCleanup) => {
  if (!props.siteKey) {
    return
  }

  let active = true
  onCleanup(() => {
    active = false
    removeWidget()
  })
  loading.value = true
  try {
    await loadScript()
    if (active) renderWidget()
  } catch (error) {
    if (!active) return
    console.error('Failed to initialize Turnstile:', error)
    emit('error')
  } finally {
    if (active) loading.value = false
  }
})
</script>

<style scoped>
.turnstile-wrapper {
  width: 100%;
}

.turnstile-container {
  width: 100%;
  min-height: 65px;
}

/* Make the Turnstile iframe fill the container width */
.turnstile-container :deep(iframe) {
  width: 100% !important;
}
</style>
