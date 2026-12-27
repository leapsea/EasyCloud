<script setup lang="ts">
/** 匿名网盘的后台设置：开关、访问地址、空间占用与各项限制。 */
import { computed, onMounted, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { useRouter } from 'vue-router'
import { Copy, ExternalLink, FolderOpen, TriangleAlert } from 'lucide-vue-next'
import PageHeader from '@/components/PageHeader.vue'
import FolderPicker from '@/features/files/FolderPicker.vue'
import { ANONYMOUS_PAGE, anonymousApi, anonymousUrl, type AnonymousConfig, type AnonymousStatus } from '@/api/anonymous'
import { copyText } from '@/components/clipboard'
import { formatSize } from '@/components/format'
import { useToast } from '@/stores/toast'

const { t } = useI18n()
const toast = useToast()
const router = useRouter()
const MB = 1024 ** 2
const GB = 1024 ** 3
const status = ref<AnonymousStatus | null>(null)
const form = ref({ path: '', totalGB: 0, fileMB: 0, days: 0 })
const saving = ref(false)
const picking = ref(false)

function show(s: AnonymousStatus) {
  status.value = s
  form.value = { path: s.path, totalGB: +(s.totalSize / GB).toPrecision(8), fileMB: +(s.maxFileSize / MB).toPrecision(8), days: s.retentionDays }
}
onMounted(async () => { try { show(await anonymousApi.get()) } catch (e) { toast.error(e) } })

const valid = computed(() => {
  const { path, totalGB, fileMB, days } = form.value
  return path.trim() !== '' && Number.isFinite(totalGB) && totalGB > 0 && Number.isFinite(fileMB) && fileMB >= 0 && Number.isInteger(days) && days >= 0 && days <= 3650
})
const percent = computed(() => (status.value ? Math.min(100, (status.value.usedBytes / status.value.totalSize) * 100) : 0))

async function put(c: AnonymousConfig) {
  saving.value = true
  try { return await anonymousApi.set(c) } catch (e) { toast.error(e) } finally { saving.value = false }
}
// 开关只改变启用状态，不顺带提交表单里尚未保存的数值。
async function toggle() {
  const { path, totalSize, maxFileSize, retentionDays, enabled } = status.value!
  const s = await put({ path, totalSize, maxFileSize, retentionDays, enabled: !enabled })
  if (!s) return
  status.value = s
  if (s.enabled) toast.success(t('anonymous.on'), t('anonymous.onD'))
  else toast.info(t('anonymous.off'), t('anonymous.offD'))
}
async function save() {
  const { path, totalGB, fileMB, days } = form.value
  const s = await put({ enabled: status.value!.enabled, path: path.trim(), totalSize: Math.round(totalGB * GB), maxFileSize: Math.round(fileMB * MB), retentionDays: days })
  if (s) { show(s); toast.success(t('toast.saved'), t('toast.settingSavedD')) }
}
// 目录可能已被手动删除：跳转前先确保它存在，否则文件页会提示资源不存在。
const opening = ref(false)
async function manage() {
  opening.value = true
  try {
    const { path } = await anonymousApi.openFolder()
    await router.push({ path: '/files', query: { path } })
  } catch (e) { toast.error(e) } finally { opening.value = false }
}
async function copy() {
  try { await copyText(anonymousUrl()); toast.success(t('toast.copied'), t('toast.copiedD')) } catch { toast.warn(t('toast.copyFailed'), t('toast.copyFailedD')) }
}
</script>

<template>
  <section>
    <PageHeader :title="$t('nav.anonymous')" :subtitle="$t('anonymous.subtitle')" />
    <!-- 标题栏通栏，与其他页面对齐；窄表单居中，两侧均匀留白 -->
    <div v-if="status" class="mx-auto flex w-full max-w-2xl flex-col gap-3">
      <div class="card p-4">
        <div class="flex items-center gap-3">
          <div class="min-w-0 flex-1">
            <p class="font-medium">{{ $t('anonymous.enable') }}</p>
            <p class="muted mt-0.5 text-xs">{{ $t('anonymous.enableHelp') }}</p>
          </div>
          <button
            role="switch" :aria-checked="status.enabled" :aria-label="$t('anonymous.enable')" :disabled="saving"
            class="relative h-5 w-9 shrink-0 rounded-full transition-colors disabled:opacity-50" :class="status.enabled ? 'bg-brand-600' : 'bg-[var(--border)]'"
            @click="toggle"
          ><span class="absolute top-0.5 h-4 w-4 rounded-full bg-white shadow transition-[left]" :class="status.enabled ? 'left-[18px]' : 'left-0.5'" /></button>
        </div>
        <div v-if="status.enabled" class="mt-3 flex flex-wrap items-center gap-2">
          <code class="min-w-0 select-all truncate rounded bg-[var(--surface-sunken)] px-2 py-1 text-xs">{{ anonymousUrl() }}</code>
          <button class="btn btn-sm" @click="copy"><Copy class="h-3.5 w-3.5" />{{ $t('common.copy') }}</button>
          <a class="btn btn-sm" :href="ANONYMOUS_PAGE" target="_blank" rel="noopener"><ExternalLink class="h-3.5 w-3.5" />{{ $t('anonymous.open') }}</a>
        </div>
      </div>

      <div class="card p-4">
        <div class="flex items-center gap-3">
          <p class="min-w-0 flex-1 text-sm">
            <span class="font-medium">{{ $t('anonymous.used', { used: formatSize(status.usedBytes), total: formatSize(status.totalSize) }) }}</span>
            <span class="muted"> · {{ $t('anonymous.files', { n: status.files }) }}</span>
          </p>
          <button type="button" class="btn btn-sm" :disabled="!status.enabled || opening" @click="manage"><FolderOpen class="h-3.5 w-3.5" />{{ $t('anonymous.manage') }}</button>
        </div>
        <div class="mt-2 h-1.5 overflow-hidden rounded bg-[var(--border)]">
          <div class="h-full" :class="percent > 90 ? 'bg-red-500' : 'bg-brand-500'" :style="{ width: `${percent}%` }" />
        </div>
      </div>

      <form class="card flex flex-col gap-4 p-4" @submit.prevent="save">
        <div>
          <label for="anon-path" class="font-medium">{{ $t('anonymous.location') }}</label>
          <p class="muted mt-0.5 text-xs">{{ $t('anonymous.locationHelp') }}</p>
          <div class="mt-2 flex items-center gap-2">
            <input id="anon-path" v-model="form.path" required class="input min-w-0 flex-1 font-mono" />
            <button class="btn" type="button" @click="picking = true"><FolderOpen class="h-4 w-4" />{{ $t('anonymous.browse') }}</button>
          </div>
        </div>
        <div>
          <label for="anon-total" class="font-medium">{{ $t('anonymous.total') }}</label>
          <p class="muted mt-0.5 text-xs">{{ $t('anonymous.totalHelp') }}</p>
          <div class="mt-2 flex items-center gap-2"><input id="anon-total" v-model.number="form.totalGB" type="number" min="0" step="any" required class="input !w-40" /><span class="muted text-sm">GB</span></div>
        </div>
        <div>
          <label for="anon-file" class="font-medium">{{ $t('anonymous.file') }}</label>
          <p class="muted mt-0.5 text-xs">{{ $t('anonymous.fileHelp') }}</p>
          <div class="mt-2 flex items-center gap-2"><input id="anon-file" v-model.number="form.fileMB" type="number" min="0" step="any" required class="input !w-40" /><span class="muted text-sm">MB</span></div>
        </div>
        <div>
          <label for="anon-days" class="font-medium">{{ $t('anonymous.days') }}</label>
          <p class="mt-0.5 flex items-start gap-1 text-xs text-[var(--text-muted)]"><TriangleAlert class="mt-px h-3.5 w-3.5 shrink-0 text-amber-600" />{{ $t('anonymous.daysHelp') }}</p>
          <div class="mt-2 flex items-center gap-2"><input id="anon-days" v-model.number="form.days" type="number" min="0" max="3650" step="1" required class="input !w-40" /><span class="muted text-sm">{{ $t('settings.unitDays') }}</span></div>
        </div>
        <button class="btn btn-primary self-end" type="submit" :disabled="saving || !valid">{{ $t('common.save') }}</button>
      </form>
      <FolderPicker v-model:open="picking" :title="$t('anonymous.location')" :start="form.path" :confirm-text="$t('grants.pickConfirm')" :exclude="['/user']" @pick="(d) => (form.path = d)" />
    </div>
  </section>
</template>
