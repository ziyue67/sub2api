<template>
  <fieldset class="space-y-3" data-testid="key-group-routing">
    <legend class="input-label">{{ t('keys.unifiedRouting') }}</legend>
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
      <div class="grid grid-cols-2 gap-2 sm:grid-cols-4">
        <button
          v-for="provider in KEY_GROUP_PROVIDERS"
          :key="provider"
          type="button"
          class="relative flex min-w-0 flex-col items-center justify-center gap-2 rounded-xl border px-2 py-3 text-center text-sm font-semibold text-gray-800 transition-colors focus-visible:outline focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-primary-500 enabled:hover:border-primary-500 disabled:cursor-not-allowed disabled:opacity-40 dark:text-gray-100"
          :class="providerFilter === provider
            ? 'border-primary-500 bg-primary-50/60 ring-1 ring-primary-500 dark:bg-primary-500/10'
            : 'border-gray-200 bg-white dark:border-dark-600 dark:bg-dark-800'"
          :aria-pressed="providerFilter === provider"
          :disabled="!availableProviders.has(provider)"
          :data-testid="`routing-provider-${provider}`"
          @click="selectProvider(provider)"
        >
          <span class="flex items-center gap-1.5" aria-hidden="true">
            <span
              v-for="platform in KEY_GROUP_PROVIDER_ICONS[provider]"
              :key="platform"
              class="flex h-8 w-8 items-center justify-center rounded-lg"
              :class="platformBadgeLightClass(platform)"
            >
              <PlatformIcon :platform="platform" size="lg" />
            </span>
          </span>
          <span>{{ t(`keys.providers.${provider}`) }}</span>
          <span
            v-if="providerFilter === provider"
            class="absolute right-1.5 top-1.5 flex h-4 w-4 items-center justify-center rounded-full bg-primary-600 text-white"
            aria-hidden="true"
          >
            <Icon name="check" size="xs" :stroke-width="3" />
          </span>
        </button>
      </div>
    </div>
    <label class="block text-sm font-medium">
      {{ t('keys.routingPlatform') }}
      <select v-model="platformFilter" class="input mt-1 w-full" data-testid="routing-platform">
        <option value="">{{ t('keys.routingAllPlatforms') }}</option>
        <option v-for="platform in platforms" :key="platform" :value="platform">{{ platformLabel(platform) }}</option>
      </select>
    </label>
    <p class="input-hint">{{ t('keys.routingPlatformHint') }}</p>
    <label class="block text-sm">
      {{ t('keys.routingStrategy') }}
      <select class="input mt-1 w-full" :value="modelValue?.strategy ?? 'legacy'" data-testid="routing-strategy" @change="chooseStrategy">
        <option v-if="!modelValue" value="legacy">{{ t('keys.routingLegacy') }}</option>
        <option value="lowest_rate">{{ t('keys.routingLowestRate') }}</option>
        <option value="priority_weighted">{{ t('keys.routingPriorityWeighted') }}</option>
      </select>
    </label>
    <p class="input-hint">{{ !modelValue ? t('keys.routingLegacyHint') : t('keys.routingUnifiedHint') }}</p>
    <div v-for="(route, index) in current.routes" :key="index" class="rounded-lg border border-gray-200 p-3 dark:border-dark-600" data-testid="routing-row">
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
        <button v-if="modelValue" type="button" class="btn btn-secondary !px-2" :aria-label="t('keys.removeRouteGroup')" @click="remove(index)">×</button>
      </div>
      <div v-if="modelValue" class="mt-2 grid grid-cols-1 gap-2 sm:grid-cols-3">
        <label v-if="modelValue.strategy === 'priority_weighted'" class="text-xs">{{ t('keys.routePriority') }}<input class="input mt-1 w-full" type="number" min="1" max="1000000" :value="route.priority" @input="update(index, 'priority', Number(($event.target as HTMLInputElement).value))" /></label>
        <label v-if="modelValue.strategy === 'priority_weighted'" class="text-xs">{{ t('keys.routeWeight') }}<input class="input mt-1 w-full" type="number" min="1" max="1000000" :value="route.weight" @input="update(index, 'weight', Number(($event.target as HTMLInputElement).value))" /></label>
        <label class="text-xs">{{ t('keys.routeCooldown') }}<input class="input mt-1 w-full" type="number" min="0" max="86400" :value="route.cooldown_seconds" @input="update(index, 'cooldown_seconds', Number(($event.target as HTMLInputElement).value))" /></label>
      </div>
    </div>
    <template v-if="modelValue">
      <button type="button" class="btn btn-secondary text-sm" :disabled="!unusedGroup || current.routes.length >= 20" data-testid="routing-add" @click="add">{{ t('keys.addRouteGroup') }}</button>
      <label class="flex items-center gap-2 text-sm"><input type="checkbox" :checked="modelValue.failover" data-testid="routing-failover" @change="emit('update:modelValue', { ...cloneGroupRouting(current), failover: ($event.target as HTMLInputElement).checked })" />{{ t('keys.routingFailover') }}</label>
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
  modelValue: ApiKeyGroupRouting | null
  legacy: ApiKeyGroupRouting
  groups: RoutingGroupChoice[]
}>()
const emit = defineEmits<{ 'update:modelValue': [value: ApiKeyGroupRouting] }>()
const { t } = useI18n()
const current = computed(() => props.modelValue ?? props.legacy)
const providerLabelId = useId()
const providerFilter = ref<KeyGroupProvider | ''>('')
const platformFilter = ref('')
const availableProviders = computed(() => new Set(props.groups.map(group => getKeyGroupProvider(group.platform ?? ''))))
const platforms = computed(() => [...new Set(props.groups.filter(matchesProvider)
  .map(group => group.platform).filter((platform): platform is string => !!platform))])
const filteredGroups = computed(() => props.groups.filter(matchesFilters))
const unusedGroup = computed(() => filteredGroups.value.find(group => !current.value.routes.some(route => route.group_id === group.value)))

watch(availableProviders, available => {
  if (providerFilter.value && !available.has(providerFilter.value)) selectProvider('')
})
watch(platforms, available => {
  if (platformFilter.value && !available.includes(platformFilter.value)) platformFilter.value = ''
})

function selectProvider(provider: KeyGroupProvider | '') {
  if (provider && provider === providerFilter.value) return
  providerFilter.value = provider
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
  // Filtering changes additions only, never the submitted routing policy.
  const options = props.groups.filter(group => group.value === id ||
    (matchesFilters(group) && !current.value.routes.some(route => route.group_id === group.value)))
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
  emit('update:modelValue', next)
}
function add() {
  if (!unusedGroup.value || current.value.routes.length >= 20) return
  const next = cloneGroupRouting(current.value)
  next.routes.push({ group_id: unusedGroup.value.value, priority: 1, weight: 1, enabled: true, cooldown_seconds: 0 })
  emit('update:modelValue', next)
}
</script>
