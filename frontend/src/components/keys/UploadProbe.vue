<script setup lang="ts">
import { computed, onBeforeUnmount, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import Icon from '@/components/icons/Icon.vue'
import { useClipboard } from '@/composables/useClipboard'
import { apiClient } from '@/api/client'

type Ticket = { origin: string; token: string; name?: string; endpoint?: string }
type Result = { origin: string; name?: string; endpoint: string; state: 'waiting' | 'active' | 'done' | 'failed'; ms?: number; mbps?: number; reason?: string }
const { t } = useI18n()
const { copyToClipboard } = useClipboard()
const results = ref<Result[]>([])
const running = ref(false)
const error = ref('')
const size = ref(0)
let controller: AbortController | undefined
const fastest = computed(() => {
  const ok = results.value.filter(r => r.state === 'done')
  if (running.value || ok.length < 2) return ''
  return ok.sort((a,b) => Number(a.ms) - Number(b.ms))[0].origin
})
function cancel() {
  controller?.abort()
}
onBeforeUnmount(cancel)
async function run(bytes: number) {
  if (running.value) return
  running.value = true
  size.value = bytes
  results.value = []
  error.value = ''
  const batch = new AbortController()
  controller = batch
  try {
    const { data } = await apiClient.post<Ticket[]>('/user/upload-probe/tickets', { bytes }, { signal: batch.signal })
    if (!data.length || data.length > 4) throw new Error()
    results.value = data.map(({ origin, name, endpoint }) => ({
      origin, name, endpoint: endpoint || origin, state: 'waiting'
    }))
    const payload = new Uint8Array(bytes)
    for (let pos = 0; pos < bytes; pos += 65536) crypto.getRandomValues(payload.subarray(pos, pos + 65536))
    for (const [index, ticket] of data.entries()) {
      if (batch.signal.aborted) break
      const row = results.value[index]
      row.state = 'active'
      const request = new AbortController()
      const stop = () => request.abort()
      batch.signal.addEventListener('abort', stop)
      const timer = setTimeout(stop, 45000)
      let reason = t('keys.endpoints.invalidProbe')
      try {
        const url = new URL(ticket.origin)
        if (url.protocol !== 'https:' || url.origin !== ticket.origin || !/^[a-f0-9]{64}$/.test(ticket.token)) throw new Error()
        payload.set(new TextEncoder().encode(ticket.token))
        reason = t('keys.endpoints.networkProbe')
        const start = performance.now()
        const res = await fetch(url.origin + '/api/v1/upload-probe', {
          method: 'POST', body: payload, credentials: 'omit', redirect: 'error', referrerPolicy: 'strict-origin',
          headers: { 'Content-Type': 'text/plain' }, signal: request.signal
        })
        if (!res.ok) {
          if (res.status === 404) reason = t('keys.endpoints.missingProbe')
          else if (res.status === 403) {
            reason = t('keys.endpoints.rejectedProbe')
            const errorBody = await res.json()
            if (errorBody?.error === 'probe_route_mismatch') reason = t('keys.endpoints.routeProbe')
          } else if (res.status === 429) reason = t('keys.endpoints.limited')
          else if (res.status) reason = 'HTTP ' + res.status
          throw new Error()
        }
        reason = t('keys.endpoints.invalidProbe')
        if ((await res.json()).bytes !== bytes) throw new Error()
        const ms = Math.max(1, performance.now() - start)
        row.ms = ms
        row.mbps = bytes * 8 / ms / 1000
        row.state = 'done'
      } catch {
        row.state = 'failed'
        row.reason = request.signal.aborted ? t('keys.endpoints.timeoutProbe') : reason
      } finally {
        clearTimeout(timer)
        batch.signal.removeEventListener('abort', stop)
      }
    }
  } catch (e) {
    const status = (e as { response?: {status?: number}; status?: number })?.response?.status ?? (e as {status?: number})?.status
    error.value = status === 429 ? t('keys.endpoints.limited') : t('keys.endpoints.unavailable')
  } finally {
    if (batch.signal.aborted) {
      results.value = []
      error.value = t('keys.endpoints.cancelled')
    }
    controller = undefined
    running.value = false
  }
}
</script>

<template>
  <div class="w-full min-w-0 text-xs text-gray-700 dark:text-gray-200">
    <div class="flex flex-wrap items-center gap-2">
      <Icon name="upload" size="sm" />
      <span class="font-medium">{{ t('keys.endpoints.uploadTest') }}</span>
      <button v-for="n in [262144,4194304]" :key="n" type="button" :disabled="running"
        class="rounded border px-2.5 py-1.5 font-medium hover:border-primary-400 disabled:opacity-50 dark:border-dark-600"
        :class="size === n ? 'border-primary-500 text-primary-600 dark:text-primary-400' : 'border-gray-300'"
        @click="run(n)">{{ n === 262144 ? '256 KiB' : '4 MiB' }}</button>
      <button v-if="running" type="button" class="text-primary-600 dark:text-primary-400" @click="cancel">{{ t('common.cancel') }}</button>
    </div>
    <div aria-live="polite" class="divide-y divide-gray-100 dark:divide-dark-700">
      <p v-if="results.length" class="py-2 text-gray-500 dark:text-gray-400">{{ t('keys.endpoints.probeNote') }}</p>
      <p v-if="error" class="py-2 text-amber-600 dark:text-amber-400">{{ error }}</p>
      <div v-for="row in results" :key="row.origin" class="flex flex-wrap items-center gap-2 py-2">
        <span v-if="row.name" class="break-all font-medium">{{ row.name }}</span>
        <span class="break-all font-mono">{{ row.endpoint }}</span>
        <span v-if="row.origin === fastest" class="font-semibold text-emerald-600 dark:text-emerald-400">{{ t('keys.endpoints.fastest') }}</span>
        <span v-if="row.state === 'done'" class="ml-auto tabular-nums">{{ row.mbps?.toFixed(2) }} Mbps · {{ Math.round(row.ms ?? 0) }} ms</span>
        <span v-else class="ml-auto text-right" :class="row.state === 'failed' ? 'text-amber-600 dark:text-amber-400' : 'text-gray-500'">
          {{ t('keys.endpoints.' + row.state) }}<template v-if="row.reason"> · {{ row.reason }}</template>
        </span>
        <button v-if="row.state === 'done'" type="button" class="p-1 hover:text-primary-500"
          :aria-label="t('keys.endpoints.clickToCopy')" :title="t('keys.endpoints.clickToCopy')"
          @click="copyToClipboard(row.endpoint, t('keys.endpoints.copied'))"><Icon name="copy" size="sm" /></button>
      </div>
    </div>
  </div>
</template>
