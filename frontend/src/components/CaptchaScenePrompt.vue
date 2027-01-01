<script setup lang="ts">
import { computed, onBeforeUnmount, ref, watch } from 'vue'
import { useRoute } from 'vue-router'
import { useI18n } from 'vue-i18n'
import { useAppStore } from '@/stores/app'
import { setupCaptchaPrompt, type Rule, type Scene, type Provider } from '@/utils/captchaScenes'
import CaptchaChallenge from '@/components/CaptchaChallenge.vue'

const { t } = useI18n()
const app = useAppStore()
const route = useRoute()
const cfg = computed(() => app.cachedPublicSettings)
const name = ref<Scene>()
const rule = ref<Rule>()
const chosen = ref<Provider>('turnstile')
const busy = ref(false)
const failed = ref(false)
const generation = ref(0)
const cf = ref('')
const challenge = ref<InstanceType<typeof CaptchaChallenge>>()
const active = computed(() => rule.value?.mode === 'any' ? [chosen.value] : rule.value?.providers ?? [])
let pending: {resolve:(value:string)=>void; reject:(error:Error)=>void; cleanup:()=>void} | undefined

const unavailable = computed(() => active.value.some(provider => {
  if (provider === 'turnstile') return !cfg.value?.turnstile_site_key
  if (provider === 'tencent') return !cfg.value?.tencent_captcha_app_id
  return !cfg.value?.aliyun_captcha_scene_id || !cfg.value?.aliyun_captcha_prefix
}))

function reloadChallenge() {
  generation.value++
  cf.value = ''
  failed.value = false
  busy.value = false
}

function onFailure() {
  cf.value = ''
  failed.value = true
}

function finish(answer?:string) {
  const current = pending
  pending = undefined
  current?.cleanup()
  if (answer) current?.resolve(answer)
  else current?.reject(new Error(t('common.cancel')))
  name.value = undefined
  rule.value = undefined
  reloadChallenge()
}
function cancel(){ finish() }
watch(() => route.fullPath, cancel)
watch(() => cfg.value?.captcha_scenes, cancel)
setupCaptchaPrompt(async (scene,signal) => {
  if (!cfg.value && !await app.fetchPublicSettings()) throw new Error(t('auth.captchaPrompt.unavailable'))
  const raw = cfg.value?.captcha_scenes
  if (!raw) return ''
  const selected: Rule = JSON.parse(raw)[scene]
  if (!selected.enabled) return ''
  if (pending || signal?.aborted || !selected.providers.length) throw new Error(t('auth.captchaPrompt.unavailable'))
  name.value = scene
  rule.value = selected
  chosen.value = selected.providers[0]
  return new Promise<string>((resolve,reject) => {
    pending = {resolve,reject,cleanup:()=>signal?.removeEventListener('abort',cancel)}
    signal?.addEventListener('abort',cancel,{once:true})
  })
})
onBeforeUnmount(() => { setupCaptchaPrompt(); cancel() })

async function submit(){
  const session = pending
  if (!session || busy.value || unavailable.value || failed.value) return
  const attempt = generation.value
  busy.value = true
  failed.value = false
  try {
    const answer: Record<string,string> = {}
    if (active.value.includes('tencent') || active.value.includes('aliyun')) {
      const result = await challenge.value?.verifyAction()
      if (pending !== session || generation.value !== attempt || failed.value || !result) return
      if (active.value.includes('tencent')) {
        answer.ticket = result.token
        answer.rand = result.randstr
      } else answer.ali = result.token
    }
    if (active.value.includes('turnstile')) {
      if (!cf.value) { failed.value=true; return }
      answer.cf = cf.value
    }
    finish(btoa(String.fromCharCode(...new TextEncoder().encode(JSON.stringify(answer)))))
  } catch {
    if (pending === session && generation.value === attempt) onFailure()
  } finally {
    if (pending === session && generation.value === attempt) busy.value = false
  }
}
</script>
<template>
  <Teleport to="body">
    <div v-if="name && rule && cfg" class="fixed inset-0 z-[10500] flex items-center justify-center bg-black/45 p-2" @keydown.esc="cancel">
      <section role="dialog" aria-modal="true" aria-labelledby="scene-title" class="max-h-[92dvh] w-full max-w-sm overflow-y-auto rounded-lg bg-white p-3 text-gray-900 shadow-xl dark:bg-dark-800 dark:text-gray-100 sm:p-5">
        <h3 id="scene-title" class="mb-3 font-semibold">{{ t('auth.captchaPrompt.scenes.' + name) }} · {{ t('auth.captchaPrompt.verify') }}</h3>
        <div class="mb-4 flex flex-wrap gap-3 text-sm">
          <label v-for="p in rule.providers" :key="p" class="inline-flex items-center gap-1">
            <input v-if="rule.mode==='any' && rule.providers.length>1" v-model="chosen" :disabled="busy" type="radio" :value="p" @change="reloadChallenge" />
            {{ t('auth.captchaPrompt.' + p) }}
          </label>
        </div>
        <CaptchaChallenge v-if="!unavailable" :key="generation" ref="challenge"
          :turnstile-enabled="active.includes('turnstile')" :turnstile-site-key="cfg.turnstile_site_key || ''"
          :tencent-enabled="active.includes('tencent')" :tencent-app-id="cfg.tencent_captcha_app_id || ''"
          :tencent-region="cfg.tencent_captcha_region"
          :aliyun-enabled="active.includes('aliyun')" :aliyun-scene-id="cfg.aliyun_captcha_scene_id"
          :aliyun-prefix="cfg.aliyun_captcha_prefix" :aliyun-region="cfg.aliyun_captcha_region"
          @verify="token => {cf=token;failed=false}" @expire="onFailure" @error="onFailure" />
        <p v-if="unavailable || failed" role="alert" class="my-2 text-sm text-red-600">
          {{ t(unavailable ? 'auth.captchaPrompt.unavailable' : 'auth.captchaPrompt.retry') }}
        </p>
        <div class="mt-4 flex justify-end gap-2">
          <button type="button" class="btn btn-secondary" @click="cancel">{{ t('common.cancel') }}</button>
          <button v-if="failed && !unavailable" type="button" class="btn btn-primary" @click="reloadChallenge">
            {{ t('auth.captchaPrompt.reload') }}
          </button>
          <button v-else type="button" class="btn btn-primary"
            :disabled="unavailable || busy || (active.includes('turnstile') && !cf)" @click="submit">
            {{ t(busy ? 'auth.captchaVerifying' : 'auth.captchaPrompt.verify') }}
          </button>
        </div>
      </section>
    </div>
  </Teleport>
</template>
