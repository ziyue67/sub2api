<template>
  <div class="catalog-list divide-y divide-gray-100 rounded-xl border border-gray-200 bg-white dark:divide-dark-700 dark:border-dark-700 dark:bg-dark-800">
    <article v-for="entry in models" :key="entry.name">
      <div class="catalog-head flex items-center gap-1 px-2 sm:px-4">
        <button type="button" class="flex min-w-0 flex-1 items-center gap-2 py-3 text-left sm:gap-3"
          :aria-expanded="expanded === entry.name" @click="toggle(entry.name)">
          <Icon name="chevronDown" size="sm" class="shrink-0 text-gray-400 transition-transform" :class="{ 'rotate-180': expanded === entry.name }" />
          <span class="min-w-0 flex-1">
            <span data-model-name class="block break-words text-sm font-semibold text-gray-900 [overflow-wrap:anywhere] dark:text-white">{{ entry.name }}</span>
            <span class="mt-1 flex flex-wrap items-center gap-2 text-xs text-gray-500 dark:text-dark-300">
              <span v-for="platform in platforms(entry)" :key="platform" :class="platformBadgeLightClass(platform)" class="rounded px-1.5 py-0.5">{{ platformLabel(platform) }}</span>
              <span v-if="entry.offers.some(o => o.model.time_pricing?.periods.length)">{{ t('modelPlaza.catalog.timed') }}</span>
              <span v-if="entry.offers.some(o => o.model.pricing?.intervals?.length)">{{ t('modelPlaza.catalog.tiered') }}</span>
            </span>
          </span>
          <span class="shrink-0 text-right text-xs text-gray-500 dark:text-dark-300">
            <span class="block font-medium">{{ t('modelPlaza.catalog.groups', { count: new Set(entry.offers.map(o => o.group.id)).size }) }}</span>
            <span class="mt-1 block tabular-nums">{{ rateRange(entry) }}</span>
          </span>
        </button>
        <button type="button" class="flex h-11 w-10 shrink-0 items-center justify-center text-gray-500 hover:text-primary-600"
          :title="t('modelPlaza.catalog.copy')" :aria-label="t('modelPlaza.catalog.copy') + ': ' + entry.name" @click="copyToClipboard(entry.name)">
          <Icon name="copy" size="sm" />
        </button>
      </div>
      <div v-if="expanded === entry.name" class="offers divide-y divide-gray-200 bg-gray-50 px-3 dark:divide-dark-700 dark:bg-dark-900 sm:px-5">
        <div v-for="{ group, model, rate } in entry.offers" :key="group.id + ':' + model.platform" class="py-3">
          <div class="offer-line grid items-center gap-3 text-sm">
            <div class="min-w-0 [overflow-wrap:anywhere]">
              <div class="flex flex-wrap items-center gap-2">
                <strong>{{ group.name }}</strong>
                <span class="font-semibold tabular-nums text-primary-600 dark:text-primary-400">{{ rate }}×</span>
              </div>
              <div class="mt-1 text-xs text-gray-500 dark:text-dark-300">
                {{ platformLabel(model.platform || group.platform) }}
                <span v-if="group.description"> · {{ group.description }}</span>
              </div>
            </div>
            <div class="text-xs tabular-nums">
              <template v-if="model.pricing">
                <div class="mb-1 text-gray-500 dark:text-dark-300">{{ t('modelPlaza.catalog.base') }} · {{ unit(model) }}</div>
                <div v-if="model.pricing.billing_mode === BILLING_MODE_TOKEN" class="grid gap-1">
                  <span>{{ t('modelPlaza.catalog.input') }} <PlazaPriceEquation :value="model.pricing.input_price" :rate="rate" :scale="1000000" :display="priceDisplay" /></span>
                  <span>{{ t('modelPlaza.catalog.output') }} <PlazaPriceEquation :value="model.pricing.output_price" :rate="rate" :scale="1000000" :display="priceDisplay" /></span>
                </div>
                <span v-else><PlazaPriceEquation :value="model.pricing.per_request_price" :rate="rate" :scale="1" :display="priceDisplay" /></span>
              </template>
              <span v-else class="text-gray-500">{{ t('modelPlaza.detail.noPricing') }}</span>
            </div>
            <div class="flex flex-wrap items-center justify-between gap-3">
              <button type="button" class="min-h-10 text-xs font-medium hover:underline"
                :aria-expanded="details === group.id + ':' + model.platform" @click="toggleDetails(group.id + ':' + model.platform)">
                {{ details === group.id + ':' + model.platform ? t('modelPlaza.catalog.close') : t('modelPlaza.catalog.detail') }}
              </button>
              <PlazaKeyLink :group-id="group.id" :signed-in="signedIn" />
            </div>
          </div>
          <PlazaGroupSection v-if="details === group.id + ':' + model.platform" class="mt-3" :group="{ ...group, models: [model] }"
            :price-display="priceDisplay" :hide-action="true" />
        </div>
      </div>
    </article>
  </div>
</template>

<script setup lang="ts">
import { ref } from 'vue'
import { useI18n } from 'vue-i18n'
import Icon from '@/components/icons/Icon.vue'
import { useClipboard } from '@/composables/useClipboard'
import { platformBadgeLightClass, platformLabel } from '@/utils/platformColors'
import type { PlazaPriceDisplay } from '@/utils/plazaCurrency'
import PlazaPriceEquation from './PlazaPriceEquation.vue'
import type { PlazaModel } from '@/api/modelPlaza'
import { BILLING_MODE_IMAGE, BILLING_MODE_VIDEO, BILLING_MODE_TOKEN } from '@/constants/channel'
import type { collectModels } from './catalog'
import PlazaGroupSection from './PlazaGroupSection.vue'
import PlazaKeyLink from './PlazaKeyLink.vue'

type Models = ReturnType<typeof collectModels>
defineProps<{ models: Models; priceDisplay?: PlazaPriceDisplay; signedIn: boolean }>()
const { t } = useI18n()
const { copyToClipboard } = useClipboard()
const expanded = ref('')
const details = ref('')

function toggle(name: string) {
  expanded.value = expanded.value === name ? '' : name
  details.value = ''
}

function toggleDetails(key: string) {
  details.value = details.value === key ? '' : key
}

function platforms(entry: Models[number]) {
  return [...new Set(entry.offers.map(o => o.model.platform || o.group.platform))]
}

function rateRange(entry: Models[number]) {
  const rates = entry.offers.filter(o => o.model.pricing).map(o => o.rate)
  if (!rates.length) return t('modelPlaza.detail.noPricing')
  const low = Math.min(...rates)
  const high = Math.max(...rates)
  return low === high ? low + '×' : low + '–' + high + '×'
}

function unit(model: PlazaModel) {
  switch (model.pricing?.billing_mode) {
    case BILLING_MODE_TOKEN: return t('modelPlaza.catalog.million')
    case BILLING_MODE_VIDEO: return t('modelPlaza.table.perSecond')
    case BILLING_MODE_IMAGE: return t('modelPlaza.table.perImage')
    default: return t('modelPlaza.table.perRequest')
  }
}

</script>

<style scoped>
@media (min-width: 960px) {
  .offer-line { grid-template-columns: minmax(0, 1fr) minmax(12rem, 1fr) auto; }
}
.catalog-head:hover { background-color: rgb(128 128 128 / 5%); }
</style>
