<script setup lang="ts">
/**
 * 匿名网盘的上传区：按钮选择文件，或把文件拖到页面任意位置。
 * 上传到当前浏览的文件夹；进度沿用应用内的传输面板。
 */
import { onBeforeUnmount, onMounted, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { Info, Upload } from 'lucide-vue-next'
import { ANONYMOUS_UPLOAD, type AnonymousUploadInfo } from '@/api/anonymous'
import { takeEntries, walk } from '@/features/files/dropEntries'
import TransferButton from '@/features/upload/TransferButton.vue'
import UploadPanel from '@/features/upload/UploadPanel.vue'
import { useUploads } from '@/stores/upload'
import { useToast } from '@/stores/toast'
import { formatSize } from '@/components/format'

const props = defineProps<{ info: AnonymousUploadInfo; dir: string }>()
const emit = defineEmits<{ uploaded: [] }>()
const { t } = useI18n()
const uploads = useUploads()
const toast = useToast()
const input = ref<HTMLInputElement>()

function add(files: File[]) {
  if (files.length) uploads.add(files, props.dir, { endpoint: ANONYMOUS_UPLOAD, chunkSize: props.info.chunkSize })
}
function onPick(ev: Event) {
  const el = ev.target as HTMLInputElement
  add([...(el.files ?? [])])
  el.value = '' // 允许再次选择同一个文件
}

// 拖放监听整个窗口；depth 抵消经过子元素时成对触发的 enter/leave。
const dragging = ref(false)
let depth = 0
const hasFiles = (ev: DragEvent) => !!ev.dataTransfer?.types.includes('Files')
function onEnter(ev: DragEvent) { if (hasFiles(ev)) { depth++; dragging.value = true } }
function onOver(ev: DragEvent) { if (hasFiles(ev)) ev.preventDefault() }
function onLeave(ev: DragEvent) { if (hasFiles(ev) && --depth <= 0) { depth = 0; dragging.value = false } }
async function onDrop(ev: DragEvent) {
  if (!hasFiles(ev)) return
  ev.preventDefault()
  depth = 0
  dragging.value = false
  const entries = takeEntries(ev.dataTransfer) // 必须在 await 之前取出
  if (!entries) { add([...(ev.dataTransfer?.files ?? [])]); return }
  // 访客不能建文件夹：跳过文件夹并说明，其余文件照常上传。
  if (entries.some((e) => e.isDirectory)) toast.warn(t('anonymous.noFolders'), t('anonymous.noFoldersD'))
  try { add((await walk(entries.filter((e) => e.isFile))).files.map((f) => f.file)) } catch (e) { toast.error(e) }
}

const off = uploads.onFinished(() => emit('uploaded'))
onMounted(() => {
  window.addEventListener('dragenter', onEnter)
  window.addEventListener('dragover', onOver)
  window.addEventListener('dragleave', onLeave)
  window.addEventListener('drop', onDrop)
})
onBeforeUnmount(() => {
  off()
  window.removeEventListener('dragenter', onEnter)
  window.removeEventListener('dragover', onOver)
  window.removeEventListener('dragleave', onLeave)
  window.removeEventListener('drop', onDrop)
})
</script>

<template>
  <div class="min-w-0 flex-1">
    <p class="flex items-center gap-1.5 text-sm font-medium"><Info class="h-4 w-4 shrink-0 text-brand-600" />{{ $t('anonymous.publicNotice') }}</p>
    <p class="muted mt-0.5 text-xs">
      {{ $t('anonymous.used', { used: formatSize(info.usedBytes), total: formatSize(info.totalSize) }) }}
      <template v-if="info.maxFileSize"> · {{ $t('anonymous.maxFile', { size: formatSize(info.maxFileSize) }) }}</template>
      <template v-if="info.retentionDays"> · {{ $t('anonymous.expires', { n: info.retentionDays }) }}</template>
    </p>
  </div>
  <TransferButton />
  <button class="btn btn-primary" @click="input?.click()"><Upload class="h-4 w-4" />{{ $t('files.upload') }}</button>
  <input ref="input" type="file" multiple class="hidden" @change="onPick" />
  <Teleport to="body">
    <div v-if="dragging" class="pointer-events-none fixed inset-3 z-40 flex items-center justify-center rounded-2xl border-2 border-dashed border-brand-600 bg-brand-50/80 text-lg font-medium text-brand-700">{{ $t('anonymous.dropHere') }}</div>
    <UploadPanel />
  </Teleport>
</template>
