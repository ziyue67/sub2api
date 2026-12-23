<template>
  <span v-if="value != null" class="plaza-formula">
    <span class="plaza-basis">{{ formatPlazaPrice(value, scale, 'credit', display) }} × {{ Number(rate.toPrecision(12)) }} = </span><strong>{{ formatPlazaPrice(value * rate, scale, 'credit', display) }}</strong>
  </span>
  <template v-else>-</template>
</template>

<script setup lang="ts">
import { formatPlazaPrice, type PlazaPriceDisplay } from '@/utils/plazaCurrency'

defineProps<{
  value: number | null | undefined
  rate: number
  scale: number
  display?: PlazaPriceDisplay
}>()
</script>

<style scoped>
.plaza-formula { font-variant-numeric: tabular-nums; overflow-wrap: anywhere; }
.plaza-basis { font-weight: 400; opacity: .82; }
.plaza-formula strong { font-weight: 700; @apply text-primary-700 dark:text-primary-300; }
</style>
