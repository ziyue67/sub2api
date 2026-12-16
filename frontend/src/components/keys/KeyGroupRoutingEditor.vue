<template>
  <fieldset class="space-y-3" data-testid="key-group-routing">
    <legend class="sr-only">{{ t('keys.unifiedRouting') }}</legend>
    <div role="group" :aria-labelledby="providerLabelId" data-tour="key-form-provider">
      <div class="mb-2 flex items-center justify-between gap-2">
        <span :id="providerLabelId" class="input-label mb-0">{{ t('keys.providerLabel') }}</span>
        <button
          type="button"
          class="rounded px-2 py-1 text-xs font-medium text-primary-700 focus-visible:outline focus-visible:outline-2 focus-visible:outline-primary-500 enabled:hover:bg-primary-50 disabled:text-gray-500 dark:text-primary-300 dark:enabled:hover:bg-primary-500/10 dark:disabled:text-gray-400"
          :disabled="!providerFilter && !platformFilter"
          data-testid="routing-provider-all"
          @click="selectProvider('')"
        >
          {{ t('common.all') }}
        </button>
      </div>
      <div class="grid grid-cols-[1.15fr_1fr_1fr_1fr] gap-1 border-b border-gray-200 dark:border-dark-600">
        <button
          v-for="provider in KEY_GROUP_PROVIDERS"
          :key="provider"
          type="button"
          class="flex min-w-0 flex-col items-center justify-center gap-1 rounded-t-md border-b-2 px-0.5 py-2 text-center text-xs font-semibold transition-colors focus-visible:outline focus-visible:outline-2 focus-visible:outline-primary-500 enabled:hover:bg-gray-50 disabled:cursor-not-allowed disabled:opacity-40 dark:enabled:hover:bg-dark-700"
          :class="providerFilter === provider
            ? 'border-primary-600 bg-primary-50 text-primary-800 dark:bg-primary-500/10 dark:text-primary-200'
            : 'border-transparent text-gray-600 dark:text-gray-300'"
          :aria-pressed="providerFilter === provider"
          :disabled="!availableProviders.has(provider)"
          :data-testid="`routing-provider-${provider}`"
          @click="selectProvider(provider)"
        >
          <span class="flex items-center gap-1.5" aria-hidden="true">
            <span
              v-for="platform in KEY_GROUP_PROVIDER_ICONS[provider]"
              :key="platform"
              class="flex h-6 w-6 items-center justify-center rounded-md"
              :class="platformBadgeLightClass(platform)"
            >
              <PlatformIcon :platform="platform" size="md" />
            </span>
          </span>
          <span class="max-w-full [overflow-wrap:anywhere]">{{ t(`keys.providers.${provider}`) }}</span>
        </button>
      </div>
    </div>
    <label v-if="platforms.length > 1" class="block text-sm font-medium">
      {{ t('keys.routingPlatform') }}
      <select :value="platformFilter" class="input mt-1 w-full" data-testid="routing-platform" @change="selectPlatform(($event.target as HTMLSelectElement).value)">
        <option value="">{{ t('keys.routingAllPlatforms') }}</option>
        <option v-for="platform in platforms" :key="platform" :value="platform">{{ platformLabel(platform) }}</option>
      </select>
    </label>
    <p v-if="!creating || multiple" class="input-hint">{{ creating ? t('keys.routingDraftTarget', { count: current.routes.length }) : t('keys.routingPlatformHint') }}</p>
    <label v-if="!modelValue || multiple" class="block text-sm">
      {{ t('keys.routingStrategy') }}
      <select class="input mt-1 w-full" :value="modelValue?.strategy ?? 'legacy'" data-testid="routing-strategy" @change="chooseStrategy">
        <option v-if="!modelValue" value="legacy">{{ t('keys.routingLegacy') }}</option>
        <option value="lowest_rate">{{ t('keys.routingLowestRate') }}</option>
        <option value="priority_weighted">{{ t('keys.routingPriorityWeighted') }}</option>
      </select>
    </label>
    <p v-if="!modelValue || multiple" class="input-hint">{{ !modelValue ? t('keys.routingLegacyHint') : t('keys.routingUnifiedHint') }}</p>
    <div v-if="singleDraft" data-testid="routing-row">
      <div class="mb-2 flex items-center gap-2">
        <span class="input-label !mb-0">{{ t('keys.group') }}</span>
        <span class="text-xs tabular-nums text-gray-500">{{ filteredGroups.length }}</span>
      </div>
      <input v-if="filteredGroups.length > 4" v-model="query" type="search"
        :aria-label="t('keys.searchGroup')" :placeholder="t('keys.searchGroup')" class="input mb-2 w-full" @keydown.enter.prevent />
      <div role="radiogroup" :aria-label="t('keys.group')" class="max-h-64 divide-y divide-gray-200 overflow-y-auto overscroll-contain rounded-lg border border-gray-200 dark:divide-dark-600 dark:border-dark-600">
        <label v-for="group in visibleGroups" :key="group.value"
          class="flex min-h-12 cursor-pointer items-center gap-3 px-3 py-2.5 focus-within:ring-2 focus-within:ring-inset focus-within:ring-primary-500"
          :class="group.value === singleDraft.group_id ? 'bg-primary-50 dark:bg-primary-500/10' : 'hover:bg-gray-50 dark:hover:bg-dark-700'">
          <input type="radio" :name="providerLabelId" :value="group.value" :checked="group.value === singleDraft.group_id"
            class="h-4 w-4 shrink-0 accent-primary-600" @change="update(0, 'group_id', group.value)" />
          <RoutingGroupOption :group="group" :hide-platform="platforms.length === 1" />
        </label>
        <p v-if="!visibleGroups.length" class="p-3 text-sm text-gray-500" role="status">{{ t('common.noOptionsFound') }}</p>
      </div>
    </div>
    <div v-for="(route, index) in singleDraft ? [] : current.routes" :key="index" class="rounded-lg border border-gray-200 p-3 dark:border-dark-600" data-testid="routing-row">
      <div class="flex items-center gap-2">
        <input type="checkbox" :checked="route.enabled" :disabled="!modelValue" :aria-label="t('common.enabled')" @change="update(index, 'enabled', ($event.target as HTMLInputElement).checked)" />
        <Select :model-value="route.group_id" :options="optionsFor(route.group_id)" :disabled="!modelValue" :searchable="true" class="min-w-0 flex-1" :aria-label="t('keys.group')" @update:model-value="update(index, 'group_id', Number($event))">
          <template #selected="{ option }">
            <RoutingGroupOption v-if="option" :group="option as RoutingGroupChoice" />
          </template>
          <template #option="{ option }">
            <RoutingGroupOption :group="option as RoutingGroupChoice" />
          </template>
        </Select>
        <button v-if="modelValue && multiple" type="button" class="btn btn-secondary !px-2" :aria-label="t('keys.removeRouteGroup')" @click="remove(index)">×</button>
      </div>
      <div v-if="modelValue && (multiple || route.cooldown_seconds > 0)" class="mt-2 grid grid-cols-1 gap-2 sm:grid-cols-3">
        <label v-if="modelValue.strategy === 'priority_weighted'" class="text-xs">{{ t('keys.routePriority') }}<input class="input mt-1 w-full" type="number" min="1" max="1000000" :value="route.priority" @input="update(index, 'priority', Number(($event.target as HTMLInputElement).value))" /></label>
        <label v-if="modelValue.strategy === 'priority_weighted'" class="text-xs">{{ t('keys.routeWeight') }}<input class="input mt-1 w-full" type="number" min="1" max="1000000" :value="route.weight" @input="update(index, 'weight', Number(($event.target as HTMLInputElement).value))" /></label>
        <label class="text-xs">{{ t('keys.routeCooldown') }}<input class="input mt-1 w-full" type="number" min="0" max="86400" :value="route.cooldown_seconds" @input="update(index, 'cooldown_seconds', Number(($event.target as HTMLInputElement).value))" /></label>
      </div>
    </div>
    <template v-if="modelValue">
      <Select
        v-if="current.routes.length < 20 && addOptions.length"
        data-testid="routing-add"
        :model-value="null"
        :options="addOptions"
        :aria-label="t('keys.addRouteGroup')"
        :searchable="true"
        match-trigger-width
        @update:model-value="add(Number($event))"
      >
        <template #selected>
          <span class="flex items-center gap-1.5 font-medium text-primary-700 dark:text-primary-300">
            <Icon name="plus" size="sm" />{{ t('keys.addRouteGroup') }}
          </span>
        </template>
        <template #option="{ option }">
          <RoutingGroupOption :group="option as RoutingGroupChoice" />
        </template>
      </Select>
      <p v-else-if="!selectable.length" class="input-hint" role="status">{{ t(loading ? 'common.loading' : 'common.noGroupsAvailable') }}</p>
      <p v-else-if="current.routes.length >= 20" class="input-hint" role="status">{{ t('keys.routingLimitReached') }}</p>
      <button v-else-if="remaining.length" type="button" class="btn btn-secondary text-sm" @click="selectProvider('')">
        {{ t('keys.routingShowRemaining') }}
      </button>
      <label v-if="multiple" class="flex items-center gap-2 text-sm"><input type="checkbox" :checked="modelValue.failover" data-testid="routing-failover" @change="emit('update:modelValue', { ...cloneGroupRouting(current), failover: ($event.target as HTMLInputElement).checked })" />{{ t('keys.routingFailover') }}</label>
    </template>
  </fieldset>
</template>

<script setup lang="ts">
import { computed, ref, useId, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import PlatformIcon from '@/components/common/PlatformIcon.vue'
import Select from '@/components/common/Select.vue'
import Icon from '@/components/icons/Icon.vue'
import RoutingGroupOption from './RoutingGroupOption.vue'
import type { RoutingGroupChoice } from './RoutingGroupOption.vue'
import { platformDisplayName } from '@/constants/platformCatalog'
import type { ApiKeyGroupRoute, ApiKeyGroupRouting } from '@/types'
import { getKeyGroupProvider, KEY_GROUP_PROVIDERS, KEY_GROUP_PROVIDER_ICONS, type KeyGroupProvider } from '@/utils/keyGroupProviders'
import { cloneGroupRouting } from '@/utils/keyGroupRouting'
import { platformBadgeLightClass } from '@/utils/platformColors'

const props = defineProps<{
  creating?: boolean
  loading?: boolean
  modelValue: ApiKeyGroupRouting | null
  legacy: ApiKeyGroupRouting
  groups: RoutingGroupChoice[]
}>()
const emit = defineEmits<{ 'update:modelValue': [value: ApiKeyGroupRouting] }>()
const { t } = useI18n()
const current = computed(() => props.modelValue ?? props.legacy)
const multiple = computed(() => current.value.routes.length > 1)
const providerLabelId = useId()
// Undefined means no choice yet; an explicit "All" must survive pricing refreshes.
const providerFilter = ref<KeyGroupProvider | '' | undefined>(undefined)
const platformFilter = ref('')
const selectable = computed(() => props.groups.filter(group => !group.disabled))
const draftCandidates = computed(() => {
  if (!props.creating || !multiple.value) return selectable.value
  const reserved = new Set(current.value.routes.slice(0, -1).map(route => route.group_id))
  return selectable.value.filter(group => !reserved.has(group.value))
})
const availableProviders = computed(() => new Set(draftCandidates.value.map(group => getKeyGroupProvider(group.platform ?? ''))))
const platforms = computed(() => [...new Set(draftCandidates.value.filter(matchesProvider)
  .map(group => group.platform).filter((platform): platform is string => !!platform))])
const filteredGroups = computed(() => selectable.value.filter(matchesFilters))
const selectedIds = computed(() => new Set(current.value.routes.map(route => route.group_id)))
const singleDraft = computed(() => {
  const route = current.value.routes[0]
  return props.creating && props.modelValue && !multiple.value && route?.enabled && !route.cooldown_seconds &&
    filteredGroups.value.some(group => group.value === route.group_id) ? route : null
})
const query = ref('')
watch([providerFilter, platformFilter, () => !!singleDraft.value, () => filteredGroups.value.length > 4], () => { query.value = '' })
const visibleGroups = computed(() => {
  const term = query.value.trim().toLowerCase()
  return term ? filteredGroups.value.filter(group =>
    group.label.toLowerCase().includes(term) || group.description?.toLowerCase().includes(term)) : filteredGroups.value
})
const remaining = computed(() => selectable.value.filter(group => !selectedIds.value.has(group.value)))
const addOptions = computed(() => {
  const matches = remaining.value.filter(matchesFilters)
  // Provider changes replace the last draft row; adding must still offer other providers.
  return props.creating && current.value.routes.length > 0
    ? [...matches, ...remaining.value.filter(group => !matchesFilters(group))]
    : matches
})

if (props.creating && current.value.routes.length === 1) {
  alignDraftProvider(current.value.routes[0].group_id)
}

watch(availableProviders, available => {
  if (providerFilter.value !== '' && (!providerFilter.value || !available.has(providerFilter.value))) {
    providerFilter.value = props.creating ? KEY_GROUP_PROVIDERS.find(provider => available.has(provider)) : ''
    platformFilter.value = ''
  }
  if (props.creating && props.modelValue && !current.value.routes.length && addOptions.value.length) {
    add(addOptions.value[0].value)
  }
}, { immediate: true })
watch(platforms, available => {
  if (platformFilter.value && !available.includes(platformFilter.value)) platformFilter.value = ''
})

function selectProvider(provider: KeyGroupProvider | '') {
  if (provider && provider === providerFilter.value) return
  providerFilter.value = provider
  platformFilter.value = ''
  if (provider) syncDraftGroup()
}
function selectPlatform(platform: string) {
  platformFilter.value = platform
  if (platform) syncDraftGroup()
}
function syncDraftGroup() {
  const index = current.value.routes.length - 1
  if (!props.creating || !props.modelValue || index < 0) return
  const id = current.value.routes[index].group_id
  if (filteredGroups.value.some(group => group.value === id)) return
  const next = remaining.value.find(matchesFilters)
  if (next) update(index, 'group_id', next.value)
}
function alignDraftProvider(id: number) {
  const group = selectable.value.find(option => option.value === id)
  if (!group) return
  providerFilter.value = getKeyGroupProvider(group.platform ?? '')
  platformFilter.value = ''
}
function matchesProvider(group: RoutingGroupChoice) {
  return !providerFilter.value || getKeyGroupProvider(group.platform ?? '') === providerFilter.value
}
function matchesFilters(group: RoutingGroupChoice) {
  return matchesProvider(group) && (!platformFilter.value || group.platform === platformFilter.value)
}
function platformLabel(platform: string) {
  return platform === 'composite' ? t('keys.routingCompositePlatform') : platformDisplayName(platform)
}
function optionsFor(id: number): RoutingGroupChoice[] {
  // Keep this row's selection visible even when it is outside the filter.
  const options = props.groups.filter(group => group.value === id ||
    (matchesFilters(group) && !selectedIds.value.has(group.value)))
  if (!options.some(group => group.value === id)) {
    options.unshift({ value: id, label: `#${id}`, disabled: true })
  }
  return options
}
function chooseStrategy(event: Event) {
  const strategy = (event.target as HTMLSelectElement).value as ApiKeyGroupRouting['strategy']
  if (strategy !== 'lowest_rate' && strategy !== 'priority_weighted') return
  emit('update:modelValue', { ...cloneGroupRouting(current.value), strategy })
}
function update<K extends keyof ApiKeyGroupRoute>(index: number, field: K, value: ApiKeyGroupRoute[K]) {
  if (!props.modelValue) return
  const next = cloneGroupRouting(current.value)
  next.routes[index][field] = value
  emit('update:modelValue', next)
}
function remove(index: number) {
  const next = cloneGroupRouting(current.value)
  next.routes.splice(index, 1)
  if (props.creating && index === next.routes.length && index > 0) alignDraftProvider(next.routes[index - 1].group_id)
  emit('update:modelValue', next)
}
function add(id: number) {
  const group = addOptions.value.find(option => option.value === id)
  if (!props.modelValue || !group || current.value.routes.length >= 20) return
  if (props.creating && !matchesFilters(group)) alignDraftProvider(id)
  const next = cloneGroupRouting(current.value)
  next.routes.push({ group_id: id, priority: 1, weight: 1, enabled: true, cooldown_seconds: 0 })
  emit('update:modelValue', next)
}
</script>
