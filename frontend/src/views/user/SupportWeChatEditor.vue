<template>
  <BaseDialog :show="true" :title="t('support.qr.editor')" width="wide" :show-close-button="!saving" :close-on-escape="!saving" @close="close">
    <p v-if="loading" class="py-12 text-center text-sm">{{ t('common.loading') }}</p>
    <div v-else-if="history" class="grid gap-6 py-1 text-sm md:grid-cols-[minmax(0,1fr)_minmax(260px,40%)] md:gap-8">
      <div class="min-w-0 space-y-6">
        <div class="rounded-xl border border-gray-200 bg-gray-50 p-3 dark:border-dark-600 dark:bg-dark-900/60">
          <button v-if="history.current" type="button" class="flex w-full items-center gap-3 text-left" @click="zoom = groupQRSource(history.current)">
            <img :src="groupQRSource(history.current)" :alt="t('support.qr.current')" class="h-14 w-10 rounded object-contain">
            <span class="flex-1">
              <span class="font-semibold">{{ t('support.qr.current') }}</span>
              <span class="ml-2 inline-block rounded px-1.5 py-0.5 text-xs" :class="currentExpired ? 'bg-orange-100 text-orange-800' : 'bg-emerald-100 text-emerald-800'">{{ t(currentExpired ? 'support.qr.expired' : 'support.qr.live') }}</span>
              <span class="mt-1 block text-xs text-gray-500 dark:text-dark-300">{{ t('support.qr.until', { date: history.current.expires_on }) }}</span>
            </span>
            <Icon name="eye" size="sm" class="shrink-0 text-gray-500" />
          </button>
          <span v-else>{{ t('support.qr.empty') }}</span>
        </div>
        <section>
          <div class="mb-3 flex items-center justify-between">
            <h4 class="font-semibold">{{ t('support.qr.new') }}</h4>
            <button v-if="file" type="button" class="qr-action" :disabled="saving" @click="clearFile">{{ t('support.qr.remove') }}</button>
          </div>
          <input ref="picker" type="file" hidden accept="image/png,image/jpeg" @change="onPick">
          <button type="button" class="flex w-full flex-col items-center gap-2 rounded-xl border border-dashed border-primary-300 bg-primary-50/40 px-3 py-6 text-center transition hover:border-primary-500 dark:border-primary-700 dark:bg-primary-900/10" :class="{ 'ring-2 ring-primary-400': dragging }" :disabled="saving" @click="picker?.click()" @dragover.prevent="dragging = true" @dragleave="dragging = false" @drop.prevent="onDrop">
            <span class="rounded-xl bg-primary-100 p-2.5 text-primary-600 dark:bg-primary-900 dark:text-primary-200"><Icon name="upload" size="lg" /></span>
            <span><span class="qr-action mr-1 font-semibold">{{ t(file ? 'support.qr.reselect' : 'support.qr.select') }}</span>{{ t('support.qr.drop') }}</span>
            <span class="text-xs leading-5 text-gray-500 dark:text-dark-300">{{ t('support.qr.paste') }}</span>
          </button>
          <div class="mt-2 min-h-5 text-xs" aria-live="polite">
            <p v-if="checking">{{ t('support.qr.checking') }}</p>
            <p v-else-if="imageError" class="text-red-600 dark:text-red-400">{{ imageError }}</p>
            <div v-else-if="file" class="flex flex-wrap items-center gap-2 text-emerald-700 dark:text-emerald-300">
              <Icon name="checkCircle" size="xs" />{{ t('support.qr.verified') }}
              <span class="text-gray-500 dark:text-dark-300">{{ dimensions }} · {{ Math.ceil(file.size / 1024) }} KB</span>
            </div>
          </div>
        </section>
        <section class="space-y-2">
          <div class="flex flex-wrap items-center justify-between gap-1">
            <label for="support-qr-date" class="font-semibold">{{ t('support.qr.expires') }}</label>
            <button type="button" class="qr-action" :disabled="saving" @click="expiresOn = daysFromToday(7)">{{ t('support.qr.week') }}</button>
          </div>
          <input id="support-qr-date" v-model="expiresOn" type="date" required :min="daysFromToday(1)" :disabled="saving" class="input w-full min-w-0">
          <p class="text-xs leading-5 text-gray-500 dark:text-dark-300">{{ t('support.qr.verifyDate') }}<br>
            <span :class="{ 'text-red-600': !validDate }">{{ validDate ? t('support.qr.hide', { date: expiresOn }) : t('support.qr.invalidDate') }}</span>
          </p>
        </section>
      </div>
      <section class="flex min-w-0 flex-col">
        <div class="mb-3 flex items-center justify-between">
          <h4 class="font-semibold">{{ t('support.qr.preview') }}</h4>
          <button v-if="preview" type="button" class="qr-action" @click="zoom = preview">{{ t('support.qr.enlarge') }}</button>
        </div>
        <div class="flex min-h-40 flex-1 items-center justify-center rounded-xl border border-gray-100 bg-gray-50 p-3 dark:border-dark-600 dark:bg-dark-900/60">
          <button v-if="preview" type="button" class="cursor-zoom-in" :aria-label="t('support.qr.enlarge')" @click="zoom = preview">
            <img :src="preview" :alt="t('support.qr.preview')" class="mx-auto max-h-[470px] w-full max-w-[292px] rounded-md object-contain">
          </button>
          <p v-else class="px-4 text-center text-xs leading-5 text-gray-500 dark:text-dark-300">{{ t('support.qr.previewHint') }}</p>
        </div>
      </section>
    </div>
    <div v-if="error" role="alert" class="mt-2 flex flex-wrap items-center gap-3 text-sm text-red-600 dark:text-red-400">{{ error }}
      <button v-if="!history || conflict" type="button" class="qr-action" @click="load">{{ t('support.qr.retry') }}</button>
    </div>
    <template #footer>
      <button v-if="history?.previous" class="qr-action mr-auto" type="button" :disabled="saving || conflict || checking" @click="confirming = true">{{ t('support.qr.restore') }}</button>
      <button type="button" class="btn btn-secondary" :disabled="saving" @click="close">{{ t('common.cancel') }}</button>
      <button type="button" class="btn btn-primary" :disabled="!file || !validDate || checking || saving || loading || conflict" @click="save(false)">{{ t(saving ? 'support.qr.saving' : 'support.qr.publish') }}</button>
    </template>
  </BaseDialog>
  <BaseDialog :show="Boolean(zoom)" :title="t('support.wechatGroupTitle')" :close-on-click-outside="true" @close="zoom = ''">
    <img v-if="zoom" :src="zoom" :alt="t('support.wechatGroupQrAlt')" class="mx-auto max-h-[72vh] max-w-full object-contain">
  </BaseDialog>
  <ConfirmDialog v-if="history?.previous" :show="confirming" :title="t('support.qr.restore')" :message="t(previousExpired ? 'support.qr.restoreExpired' : 'support.qr.restoreConfirm', { date: history.previous.expires_on })" :confirm-text="t('support.qr.confirm')" @cancel="confirming = false" @confirm="save(true)">
    <img :src="groupQRSource(history.previous)" :alt="t('support.qr.restore')" class="mx-auto max-h-[42vh] max-w-full object-contain">
  </ConfirmDialog>
</template>

<script setup lang="ts">
import { computed, onMounted, onUnmounted, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { groupQRSource, supportQR, type SupportQRHistory } from '@/api/support'
import BaseDialog from '@/components/common/BaseDialog.vue'
import ConfirmDialog from '@/components/common/ConfirmDialog.vue'
import Icon from '@/components/icons/Icon.vue'
import { useAppStore } from '@/stores/app'

const emit = defineEmits<{ close: [] }>()
const { t } = useI18n()
const app = useAppStore()
const loading = ref(true)
const saving = ref(false)
const history = ref<SupportQRHistory>()
const conflict = ref(false)
const confirming = ref(false)
const dragging = ref(false)
const checking = ref(false)
const picker = ref<HTMLInputElement>()
const file = ref<File>()
const preview = ref('')
const dimensions = ref('')
const zoom = ref('')
const expiresOn = ref('')
const today = ref('')
const error = ref('')
const imageError = ref('')
const currentExpired = computed(() => (history.value?.current?.expires_on || '') <= today.value)
const previousExpired = computed(() => (history.value?.previous?.expires_on || '') <= today.value)
const validDate = computed(() => /^\d{4}-\d{2}-\d{2}$/.test(expiresOn.value) && expiresOn.value > today.value)
let selection = 0

function daysFromToday(days: number) {
  if (!today.value) return ''
  const date = new Date(today.value + 'T00:00:00Z')
  date.setUTCDate(date.getUTCDate() + days)
  return date.toISOString().slice(0, 10)
}

async function load() {
  loading.value = true
  error.value = ''
  clearFile()
  try {
    history.value = await supportQR.history()
    // Server sends Beijing time with the +08:00 offset.
    today.value = history.value.server_time.slice(0, 10)
    expiresOn.value = daysFromToday(7)
    conflict.value = false
  } catch {
    history.value = undefined
    error.value = t('support.qr.loadFailed')
  } finally {
    loading.value = false
  }
}

function clearFile() {
  selection++
  checking.value = false
  imageError.value = ''
  file.value = undefined
  if (preview.value) URL.revokeObjectURL(preview.value)
  preview.value = ''
}

async function inspect(input?: File) {
  if (!input || saving.value || confirming.value || !history.value || conflict.value) return
  clearFile()
  if (input.size > 2 * 1024 * 1024) {
    imageError.value = t('support.qr.tooLarge')
    return
  }
  const id = selection
  checking.value = true
  let bitmap: ImageBitmap | undefined
  try {
    const bytes = new Uint8Array(await input.slice(0, 8).arrayBuffer())
    const jpeg = bytes[0] === 255 && bytes[1] === 216 && bytes[2] === 255
    const png = [137,80,78,71,13,10,26,10].every((v, i) => bytes[i] === v)
    if (!jpeg && !png) throw new Error('format')
    const blob = input.slice(0, input.size, jpeg ? 'image/jpeg' : 'image/png')
    bitmap = await createImageBitmap(blob)
    const { width, height } = bitmap
    if (width > 8192 || height > 8192 || width * height > 8000000) {
      if (id === selection) imageError.value = t('support.qr.tooManyPixels')
      return
    }
    const { default: jsQR } = await import('jsqr')
    if (id !== selection) return
    const canvas = document.createElement('canvas')
    canvas.width = width
    canvas.height = height
    const ctx = canvas.getContext('2d')
    if (!ctx) throw new Error('canvas')
    ctx.drawImage(bitmap, 0, 0)
    const decoded = jsQR(ctx.getImageData(0, 0, width, height).data, width, height, { inversionAttempts: 'attemptBoth' })
    if (!decoded || !/^https?:\/\/weixin\.qq\.com\/g\/[A-Za-z0-9_-]+$/.test(decoded.data)) throw new Error('invite')
    dimensions.value = `${width} × ${height}`
    preview.value = URL.createObjectURL(blob)
    file.value = input
  } catch {
    if (id === selection) imageError.value = t('support.qr.invalid')
  } finally {
    bitmap?.close()
    if (id === selection) checking.value = false
  }
}

function onPick(event: Event) {
  const input = event.target as HTMLInputElement
  void inspect(input.files?.[0])
  input.value = ''
}
function onDrop(event: DragEvent) {
  dragging.value = false
  void inspect(event.dataTransfer?.files[0])
}
function onPaste(event: ClipboardEvent) {
  const pasted = event.clipboardData?.files[0]
  if (pasted && !zoom.value && !confirming.value) {
    event.preventDefault()
    void inspect(pasted)
  }
}
function close() {
  if (!saving.value) emit('close')
}
async function save(restore: boolean) {
  if (!history.value || conflict.value || saving.value || checking.value || loading.value) return
  if (!restore && (!file.value || !validDate.value)) return
  confirming.value = false
  saving.value = true
  error.value = ''
  try {
    const { revision } = history.value
    if (restore) await supportQR.restore(revision)
    else if (file.value) await supportQR.publish(revision, file.value, expiresOn.value)
    app.showSuccess(t(restore ? 'support.qr.restored' : 'support.qr.published'))
    emit('close')
  } catch (cause) {
    const { status, reason } = cause as { status?: number, reason?: string }
    conflict.value = status === 409
    if (conflict.value) error.value = t('support.qr.conflict')
    else if (reason === 'SUPPORT_QR_DATE') error.value = t('support.qr.invalidDate')
    else if (reason === 'SUPPORT_QR_INVALID') error.value = t('support.qr.invalid')
    else error.value = t('support.qr.saveFailed')
  } finally {
    saving.value = false
  }
}
onMounted(() => {
  void load()
  document.addEventListener('paste', onPaste)
})
onUnmounted(() => {
  clearFile()
  document.removeEventListener('paste', onPaste)
})
</script>

<style scoped>
.qr-action {
  @apply text-xs font-medium text-primary-600 hover:underline disabled:opacity-50 dark:text-primary-300;
}
</style>
