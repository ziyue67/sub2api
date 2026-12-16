<template>
  <RouterLink :to="signedIn ? target : { path: '/login', query: { redirect: '/keys?plazaGroup=' + groupId } }"
    class="btn btn-primary flex min-h-10 items-center gap-1 px-3 text-xs">
    <Icon name="plus" size="sm" />
    {{ t(signedIn ? 'modelPlaza.catalog.create' : 'modelPlaza.catalog.login') }}
  </RouterLink>
</template>

<script setup lang="ts">
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'
import Icon from '@/components/icons/Icon.vue'

const props = defineProps<{ groupId: number; signedIn?: boolean }>()
const { t } = useI18n()
const target = computed(() => ({ path: '/keys', query: { plazaGroup: String(props.groupId) } }))
</script>
