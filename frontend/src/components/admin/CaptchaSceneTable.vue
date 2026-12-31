<script setup lang="ts">
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'
import { defaultRules, providers, scenes, type Provider, type Rules, type Scene } from '@/utils/captchaScenes'

const props=withDefaults(defineProps<{modelValue?:string; active:Provider[]; probe?:boolean}>(), {modelValue:'',probe:false})
const emit=defineEmits<{ 'update:modelValue':[value:string] }>()
const {t}=useI18n()
const rows = computed<Rules>(() => {
  if (!props.modelValue) return defaultRules(props.active, props.probe)
  const rules: Rules = JSON.parse(props.modelValue)
  for (const name of scenes) rules[name].providers ??= []
  return rules
})
function update(name:Scene,field:'enabled'|'mode'|'providers',provider?:Provider){
  const row={...rows.value[name]}
  if(field==='enabled'){
    row.enabled=!row.enabled
    if(row.enabled && !row.providers.length) row.providers=props.active.slice(0,1)
  } else if(field==='mode'){
    row.mode=row.mode==='all'?'any':'all'
  } else if(provider){
    row.providers=row.providers.includes(provider) ? row.providers.filter(p=>p!==provider):[...row.providers,provider]
  }
  emit('update:modelValue',JSON.stringify({...rows.value,[name]:row}))
}
</script>
<template>
  <div class="mb-6">
    <h4 class="mb-2 font-medium">{{ t('admin.settings.captcha.uses') }}</h4>
    <div class="divide-y divide-gray-100 border-y border-gray-200 dark:divide-dark-700 dark:border-dark-700">
      <div v-for="name in scenes" :key="name" class="flex flex-wrap items-center gap-x-4 gap-y-2 py-3 text-sm">
        <label class="flex min-w-32 flex-1 items-center gap-2">
          <input type="checkbox" :checked="rows[name].enabled" @change="update(name,'enabled')" />
          {{ t('admin.settings.captcha.scenes.'+name) }}
        </label>
        <div class="order-last flex w-full flex-wrap gap-3 lg:order-none lg:w-auto">
          <label v-for="p in providers" :key="p" class="flex items-center gap-1.5" :class="{'opacity-50':!rows[name].enabled || !active.includes(p)}">
            <input type="checkbox" :checked="rows[name].providers.includes(p)" :disabled="!rows[name].enabled || (!active.includes(p) && !rows[name].providers.includes(p))"
              :aria-label="t('admin.settings.captcha.scenes.'+name)+' '+t('admin.settings.captcha.'+p)" @change="update(name,'providers',p)" />
            {{ t('admin.settings.captcha.'+p) }}
          </label>
        </div>
        <select class="rounded-md border border-gray-200 bg-transparent px-2 py-1.5 dark:border-dark-600 dark:bg-dark-800" :disabled="!rows[name].enabled"
          :aria-label="t('admin.settings.captcha.scenes.'+name)" :value="rows[name].mode" @change="update(name,'mode')">
          <option value="all">{{t('admin.settings.captcha.all')}}</option>
          <option value="any">{{t('admin.settings.captcha.any')}}</option>
        </select>
        <span v-if="rows[name].enabled && (!rows[name].providers.length || rows[name].providers.some(p=>!active.includes(p)))" class="order-last w-full text-xs text-amber-600">
          {{t('admin.settings.captcha.missingProvider')}}
        </span>
      </div>
    </div>
  </div>
</template>
