<template>
  <section class="space-y-3 border-y border-gray-200 py-4 dark:border-dark-700">
    <div class="flex flex-wrap items-center justify-between gap-2">
      <label class="input-label" :for="fieldId">{{ t('admin.groups.form.streamWarmup.title') }}</label>
      <select v-if="ready" :id="fieldId" v-model="mode" :disabled="disabled" class="input !w-auto">
        <option value="inherit">{{ t('admin.groups.form.streamWarmup.inherit') }}</option>
        <option value="off">{{ t('admin.groups.form.streamWarmup.off') }}</option>
        <option value="on">{{ t('admin.groups.form.streamWarmup.on') }}</option>
      </select>
      <button v-else-if="failed" type="button" class="text-sm text-primary-600 dark:text-primary-400" @click="load">
        {{ t('admin.groups.form.streamWarmup.retry') }}
      </button>
      <span v-else class="input-hint">{{ t('admin.groups.form.streamWarmup.loading') }}</span>
    </div>
    <fieldset v-if="ready && mode === 'on'" class="space-y-3" :disabled="disabled">
      <div class="grid grid-cols-1 gap-3 sm:grid-cols-2">
        <label v-for="field in fields" :key="field.key" class="min-w-0">
          <span class="input-label">{{ field.name }} (ms)</span>
          <input v-model="delays[field.key]" class="input" type="number" min="0" max="30000" step="1" required />
        </label>
      </div>
      <p class="input-hint">{{ t('admin.groups.form.streamWarmup.hint') }}</p>
      <label class="block">
        <span class="input-label">{{ t('admin.groups.form.streamWarmup.accounts') }}</span>
        <input v-model="accounts" type="text" class="input" :placeholder="t('admin.groups.form.streamWarmup.all')" />
      </label>
    </fieldset>
    <p v-if="ready && invalid" role="alert" class="text-sm text-red-600 dark:text-red-400">{{ invalid }}</p>
    <p v-if="saveFailed" role="alert" class="text-sm text-red-600 dark:text-red-400">{{ t('admin.groups.form.streamWarmup.partial') }}</p>
  </section>
</template>

<script setup lang="ts">
import { computed, onMounted, reactive, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { apiClient } from '@/api/client'

const props = defineProps<{ groupId: number; disabled: boolean }>()
const { t } = useI18n()
type Policy = { mode: 'inherit' | 'off' | 'on'; responses_ms: number; chat_ms: number; account_ids: number[] }
const endpoint = '/admin/groups/' + props.groupId + '/stream-warmup'
const fieldId = 'stream-warmup-' + props.groupId
const fields = [{ key: 'responses_ms', name: 'Responses' }, { key: 'chat_ms', name: 'Chat' }] as const
const mode = ref<Policy['mode']>('inherit')
const delays = reactive({ responses_ms: 500, chat_ms: 500 })
const accounts = ref('')
const ready = ref(false)
const failed = ref(false)
const saveFailed = ref(false)
const original = ref('')
const ids = computed(() => accounts.value.trim() ? accounts.value.split(/[,，]/).map(id => Number(id.trim())) : [])
const invalid = computed(() => {
  if (mode.value !== 'on') return ''
  const values = Object.values(delays)
  if (!values.some(Boolean) || values.some(n => !Number.isInteger(n) || (n !== 0 && (n < 350 || n > 30000)))) return t('admin.groups.form.streamWarmup.invalid')
  const list = ids.value
  if (list.length > 100 || list.some(id => !Number.isSafeInteger(id) || id < 1) || new Set(list).size !== list.length) return t('admin.groups.form.streamWarmup.ids')
  return ''
})
function payload(): Policy {
  return { mode: mode.value, ...delays, account_ids: ids.value }
}
async function load() {
  failed.value = false
  try {
    const { data } = await apiClient.get<Policy>(endpoint)
    mode.value = data.mode
    delays.responses_ms = data.responses_ms
    delays.chat_ms = data.chat_ms
    accounts.value = (data.account_ids ?? []).join(', ')
    original.value = JSON.stringify(payload())
    ready.value = true
  } catch { failed.value = true }
}
function validate() {
  if (ready.value && invalid.value) {
    document.getElementById(fieldId)?.focus()
    return false
  }
  return true
}
async function save() {
  if (!ready.value || original.value === JSON.stringify(payload())) return true
  if (!validate()) return false
  const next = mode.value === 'on' ? payload() : { ...JSON.parse(original.value), mode: mode.value }
  try {
    await apiClient.put(endpoint, next)
    original.value = JSON.stringify(next)
    saveFailed.value = false
    return true
  } catch {
    saveFailed.value = true
    document.getElementById(fieldId)?.focus()
    return false
  }
}
onMounted(load)
defineExpose({ save, validate })
</script>
