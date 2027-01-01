<template>
  <div
    v-if="isInternational"
    ref="internationalContainerRef"
    data-testid="tencent-captcha-international-container"
    :class="
      internationalContainerVisible
        ? 'flex min-h-[60px] w-full justify-center'
        : 'pointer-events-none fixed left-1/2 top-0 flex h-[60px] w-[302px] -translate-x-1/2 scale-[0.01] opacity-0'
    "
  />
</template>

<script setup lang="ts">
import { computed, nextTick, onBeforeUnmount, onMounted, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import {
  loadTencentCaptcha,
  normalizeTencentCaptchaRegion,
  type TencentCaptchaProof,
  type TencentCaptchaResult
} from '@/utils/tencentCaptcha'

const { locale } = useI18n()
const props = withDefaults(defineProps<{ appId: string; region?: string }>(), { region: 'cn' })
const isInternational = computed(
  () => normalizeTencentCaptchaRegion(props.region) === 'intl'
)
const internationalContainerRef = ref<HTMLDivElement | null>(null)
const internationalContainerVisible = ref<boolean>(isInternational.value)

let instance: { show(): void; destroy(): void } | null = null
let pending: Promise<TencentCaptchaProof | null> | null = null
let cancelPending: (() => void) | null = null
let activatePending: (() => void) | null = null
let cachedProof: TencentCaptchaProof | null = null
let cachedProofCreatedAt = 0
let isMounted = false

// 腾讯国际站票据官方有效期为 5 分钟，提前 1 分钟放弃缓存，避免提交时刚好过期。
const cachedProofMaxAgeMs = 4 * 60 * 1000
const verificationTimeoutMs = 90_000

function destroyInstance(target = instance): void {
  if (target === instance) instance = null
  try {
    target?.destroy()
  } catch {
    // SDK 清理异常也不能阻塞结算和后续重试。
  }
}

function startVerification(preloading: boolean): Promise<TencentCaptchaProof | null> {
  destroyInstance()
  const region = normalizeTencentCaptchaRegion(props.region)
  internationalContainerVisible.value = region === 'intl'
  pending = new Promise<TencentCaptchaProof | null>((resolve, reject) => {
    const controller = new AbortController()
    const { signal } = controller
    let active = !preloading
    let timer: ReturnType<typeof setTimeout> | undefined
    const finish = (callback: () => void, keepInternationalContainer: boolean = false): void => {
      if (signal.aborted) return
      controller.abort()
      clearTimeout(timer)
      pending = null
      cancelPending = null
      activatePending = null
      if (!keepInternationalContainer) {
        destroyInstance()
        internationalContainerVisible.value = false
      }
      callback()
    }
    const fail = (error: unknown) => finish(() => reject(error))
    const startTimer = (): void => {
      timer = setTimeout(() => fail(new Error('Tencent Captcha verification timed out')), verificationTimeoutMs)
    }
    cancelPending = () => finish(() => resolve(null))
    // 预加载的国际站 checkbox 可能在页面内停留很久，只在用户提交后计时。
    activatePending = () => {
      if (active) return
      active = true
      if (!instance) return
      startTimer()
      void nextTick().then(() => {
        if (!signal.aborted) instance?.show()
      }).catch(fail)
    }

    void nextTick()
      .then(() => loadTencentCaptcha(region, signal))
      .then((TencentCaptcha) => {
        if (signal.aborted) return

        const userLanguage = locale.value.toLowerCase().startsWith('zh') ? 'zh-cn' : 'en'
        const handleResult = (result: TencentCaptchaResult): void => {
          if (signal.aborted) return
          if (result?.ret === 2) {
            finish(() => resolve(null))
            return
          }

          const ticket = typeof result?.ticket === 'string' ? result.ticket.trim() : ''
          const randstr = typeof result?.randstr === 'string' ? result.randstr.trim() : ''
          if (result?.ret !== 0 || !ticket || !randstr || ticket.startsWith('trerror_') || result.errorCode !== undefined) {
            fail(new Error('Tencent Captcha verification failed'))
            return
          }

          // 国际站保留已勾选的控件，避免成功回调后页面出现跳动；登录流程结束时由 reset 清理。
          const proof = { ticket, randstr }
          if (!active) {
            cachedProof = proof
            cachedProofCreatedAt = Date.now()
          }
          finish(() => resolve(proof), region === 'intl')
        }

        let created: InstanceType<typeof TencentCaptcha>
        if (region === 'intl') {
          // 新版国际站先在指定容器内展示 Robot checkbox，用户点击后才弹出挑战。
          // document.body 会把 checkbox 追加到整个页面末尾，在登录页上通常落到视口外，
          // 表现为 SDK 已成功初始化但页面没有任何可见组件。
          const container = internationalContainerRef.value
          if (!container) {
            throw new Error('Tencent Captcha international container is unavailable')
          }
          created = new TencentCaptcha(container, props.appId, handleResult, {
            // 国际站与国内站保持一致：页面加载后显示 Robot checkbox，由用户主动确认。
            enableAutoCheck: false,
            userLanguage,
            type: 'popup'
          })
        } else {
          created = new TencentCaptcha(props.appId, handleResult, { userLanguage })
        }
        // 构造函数也可能同步触发回调，不能把已结束的实例挂回当前验证。
        if (signal.aborted) return destroyInstance(created)
        instance = created
        if (active) startTimer()
        instance.show()
      })
      .catch(fail)
  })
  return pending
}

function verify(): Promise<TencentCaptchaProof | null> {
  if (!isMounted) return Promise.resolve(null)
  if (cachedProof) {
    if (Date.now() - cachedProofCreatedAt >= cachedProofMaxAgeMs) {
      // 过期票据不能再次提交；先同步销毁旧实例，再在本次调用中创建新验证。
      reset(false)
    } else {
      const proof = cachedProof
      cachedProof = null
      cachedProofCreatedAt = 0
      return Promise.resolve(proof)
    }
  }

  if (pending) {
    const verification = pending
    activatePending?.()
    return verification
  }

  return startVerification(false)
}

function preload(): void {
  if (!isInternational.value || pending || cachedProof) return

  // 国际站要求首屏直接展示 checkbox，避免用户点击登录后才看到验证码。
  void startVerification(true).catch(() => undefined)
}

function reset(reinitialize: boolean = true): void {
  cancelPending?.()
  destroyInstance()
  cachedProof = null
  cachedProofCreatedAt = 0
  internationalContainerVisible.value = isInternational.value

  // 国际站的票据一次性使用，登录失败后需要立即创建新的 checkbox，
  // 不能等下一次点击登录才重新初始化。卸载阶段不再启动预加载。
  if (reinitialize && isMounted && isInternational.value) {
    void nextTick().then(() => {
      if (isMounted) preload()
    })
  }
}

onMounted(() => {
  isMounted = true
  preload()
})
onBeforeUnmount(() => {
  isMounted = false
  reset()
})
defineExpose({ verify, reset })
</script>
