<template>
  <div v-if="siteKey" class="turnstile-wrapper relative">
    <div
      v-if="loading"
      role="status"
      class="absolute inset-0 flex items-center justify-center rounded-lg border border-gray-200 bg-gray-50 text-sm text-gray-500 dark:border-dark-600 dark:bg-dark-700 dark:text-gray-400"
    >
      {{ t('auth.captchaLoading') }}
    </div>
    <div ref="containerRef" class="turnstile-container"></div>
    <button
      v-if="retryVisible"
      type="button"
      data-testid="turnstile-retry"
      class="mt-1 text-sm text-primary-600 underline dark:text-primary-400"
      @click="initialize"
    >
      {{ t('auth.retryCaptcha') }}
    </button>
  </div>
</template>

<script setup lang="ts">
import { ref, onMounted, onUnmounted, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { loadTurnstile } from '@/utils/turnstile'

const props = withDefaults(
  defineProps<{
    siteKey: string
    theme?: 'light' | 'dark' | 'auto'
    size?: 'normal' | 'compact' | 'flexible'
  }>(),
  {
    theme: 'auto',
    size: 'flexible'
  }
)

const emit = defineEmits<{
  (e: 'verify', token: string): void
  (e: 'expire'): void
  (e: 'error'): void
}>()

const { t } = useI18n()
const loading = ref(true)
const containerRef = ref<HTMLElement | null>(null)
const widgetId = ref<string | null>(null)
const retryVisible = ref(false)
let attempt = 0
let retryTimer: ReturnType<typeof setTimeout> | undefined

function removeWidget() {
  clearTimeout(retryTimer)
  if (widgetId.value !== null) {
    try {
      window.turnstile?.remove(widgetId.value)
    } catch {
      // The SDK may already have disposed the frame.
    }
    widgetId.value = null
  }
}

async function initialize() {
  const current = ++attempt
  removeWidget()
  retryVisible.value = false
  loading.value = true
  if (!props.siteKey) return
  const failed = () => {
    if (current !== attempt) return
    loading.value = false
    retryVisible.value = true
    emit('error')
  }
  try {
    await loadTurnstile()
    if (current !== attempt || !containerRef.value) return
    if (!window.turnstile) return failed()
    // A blocked iframe may never fire a callback. Offer recovery without
    // interrupting an interactive challenge or counting it as verified.
    retryTimer = setTimeout(() => { retryVisible.value = true }, 20000)
    widgetId.value = window.turnstile.render(containerRef.value, {
      sitekey: props.siteKey,
      callback: token => {
        if (current !== attempt) return
        clearTimeout(retryTimer)
        retryVisible.value = false
        emit('verify', token)
      },
      'expired-callback': () => {
        if (current !== attempt) return
        retryVisible.value = true
        emit('expire')
      },
      'error-callback': failed,
      theme: props.theme,
      size: props.size
    })
    loading.value = false
  } catch {
    failed()
  }
}

function reset() {
  if (window.turnstile && widgetId.value !== null && !retryVisible.value) {
    window.turnstile.reset(widgetId.value)
    clearTimeout(retryTimer)
    retryTimer = setTimeout(() => { retryVisible.value = true }, 20000)
  } else {
    void initialize()
  }
}

defineExpose({ reset })
onMounted(initialize)
watch(() => props.siteKey, initialize, { flush: 'post' })
onUnmounted(() => {
  attempt++
  removeWidget()
})
</script>

<style scoped>
.turnstile-wrapper {
  width: 100%;
}

.turnstile-container {
  width: 100%;
  min-height: 65px;
}

/* Make the Turnstile iframe fill the container width */
.turnstile-container :deep(iframe) {
  width: 100% !important;
}
</style>
