<template>
  <article class="card overflow-hidden" data-testid="support-wechat-group">
    <div class="flex items-center gap-2 border-b border-gray-100 px-5 py-4 dark:border-dark-700">
      <div class="flex h-10 w-10 shrink-0 items-center justify-center rounded-lg bg-emerald-50 text-emerald-600 dark:bg-emerald-900/25 dark:text-emerald-300">
        <Icon name="users" size="md" />
      </div>
      <h3 class="text-sm font-semibold text-gray-900 dark:text-white">{{ t('support.wechatGroupTitle') }}</h3>
      <button v-if="auth.isAdmin" type="button" class="ml-auto inline-flex shrink-0 items-center gap-1 text-xs font-medium text-primary-600 hover:underline dark:text-primary-300" @click="editing = true">
        <Icon name="edit" size="xs" />{{ t('support.qr.change') }}
      </button>
    </div>
    <template v-if="current">
      <div class="bg-gray-50 p-5 dark:bg-dark-800/60">
        <button type="button" class="mx-auto block w-full max-w-[292px] cursor-zoom-in" :aria-label="t('support.qr.enlarge')" @click="zoom = true">
          <img :src="groupQRSource(current)" :alt="t('support.wechatGroupQrAlt')" class="w-full object-contain">
        </button>
      </div>
      <p class="px-5 py-4 text-center text-xs leading-5 text-gray-500 dark:text-dark-400">{{ t('support.wechatGroupHint') }}</p>
      <BaseDialog :show="zoom" :title="t('support.wechatGroupTitle')" :close-on-click-outside="true" @close="zoom = false">
        <img :src="groupQRSource(current)" :alt="t('support.wechatGroupQrAlt')" class="mx-auto max-h-[72vh] max-w-full object-contain">
      </BaseDialog>
    </template>
    <div v-else class="space-y-3 bg-gray-50 px-4 py-8 text-center text-sm dark:bg-dark-800/60" aria-live="polite">
      <p v-if="loading">{{ t('common.loading') }}</p>
      <template v-else>
        <p class="font-semibold text-gray-900 dark:text-white">{{ t(expired ? 'support.qr.expiredTitle' : 'support.qr.unavailable') }}</p>
        <p class="text-xs text-gray-500 dark:text-dark-300">{{ t('support.qr.fallback') }}</p>
        <button type="button" class="text-primary-600 hover:underline dark:text-primary-300" @click="copyWeChat">{{ t('support.qr.copy') }}</button>
        <button v-if="failed" type="button" class="ml-4 text-primary-600 dark:text-primary-300" @click="reload">{{ t('support.qr.retry') }}</button>
      </template>
    </div>
    <SupportWeChatEditor v-if="auth.isAdmin && editing" @close="closeEditor" />
  </article>
</template>

<script setup lang="ts">
import { defineAsyncComponent, onMounted, onUnmounted, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { groupQRSource, supportQR, type GroupQR } from '@/api/support'
import BaseDialog from '@/components/common/BaseDialog.vue'
import Icon from '@/components/icons/Icon.vue'
import { useClipboard } from '@/composables/useClipboard'
import { SUPPORT_CONTACT } from '@/config/support'
import { useAuthStore } from '@/stores/auth'

const SupportWeChatEditor = defineAsyncComponent(() => import('./SupportWeChatEditor.vue'))
const auth = useAuthStore()
const { t } = useI18n()
const { copyToClipboard } = useClipboard()
const editing = ref(false)
const zoom = ref(false)
const current = ref<GroupQR | null>(null)
const expired = ref(false)
const loading = ref(true)
const failed = ref(false)
let timer: ReturnType<typeof setTimeout> | undefined
let request = 0

function copyWeChat() {
  return copyToClipboard(SUPPORT_CONTACT.wechat, t('support.copied', { label: t('support.wechat') }))
}

function hideExpired() {
  current.value = null
  zoom.value = false
  expired.value = true
}

async function reload() {
  const id = ++request
  const start = Date.now()
  try {
    const view = await supportQR.get()
    if (id !== request) return
    clearTimeout(timer)
    failed.value = false
    expired.value = view.expired
    current.value = view.current
    if (!view.current) {
      zoom.value = false
      return
    }
    // Use server time even if the client's timezone or clock is wrong.
    const until = Date.parse(view.current.expires_on + 'T00:00:00+08:00')
    const remaining = until - Date.parse(view.server_time) - (Date.now() - start)
    if (!(remaining > 0)) hideExpired()
    else timer = setTimeout(remaining > 2147483647 ? reload : hideExpired, Math.min(remaining, 2147483647))
  } catch {
    if (id !== request) return
    failed.value = true
    current.value = null
    zoom.value = false
  } finally {
    if (id === request) loading.value = false
  }
}
function closeEditor() {
  editing.value = false
  void reload()
}
function refreshVisible() {
  if (!document.hidden && !editing.value) void reload()
}
onMounted(() => {
  void reload()
  document.addEventListener('visibilitychange', refreshVisible)
  window.addEventListener('pageshow', refreshVisible)
})
onUnmounted(() => {
  ++request
  clearTimeout(timer)
  document.removeEventListener('visibilitychange', refreshVisible)
  window.removeEventListener('pageshow', refreshVisible)
})
</script>
