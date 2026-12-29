<script setup lang="ts">
import { computed, onBeforeUnmount, reactive, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { Files, LoaderCircle } from 'lucide-vue-next'
import { filesApi, type FileEntry } from '@/api/files'
import FileIcon from '@/components/FileIcon.vue'
import { formatSize } from '@/components/format'

// 多选时的详情：合计大小，以及每一项各占多少。
const props = defineProps<{ entries: FileEntry[] }>()
const { t, locale } = useI18n()

const CONCURRENCY = 4 // 同时统计的文件夹数，避免一次选中很多时压垮服务端
const MAX_ROWS = 200 // 明细最多渲染的行数；合计始终包含全部

type Usage = { bytes: number; files: number }
// 已统计的文件夹；null 表示统计失败。增减选中项时只请求新增的部分。
const usages = reactive(new Map<string, Usage | null>())
const running = new Set<string>()
let closed = false
onBeforeUnmount(() => { closed = true })

const folders = computed(() => props.entries.filter((e) => e.isDir))
const pending = computed(() => folders.value.filter((e) => !usages.has(e.path)))

// 每次都从当前选中项里取下一个，已取消选中的文件夹不再请求。
async function work() {
  const next = pending.value.find((e) => !running.has(e.path))
  if (closed || !next || running.size >= CONCURRENCY) return
  running.add(next.path)
  const u = await filesApi.usage(next.path).catch(() => null)
  running.delete(next.path)
  usages.set(next.path, u)
  work()
}
watch(() => folders.value.map((e) => e.path).join('\n'), () => { for (let i = 0; i < CONCURRENCY; i++) work() }, { immediate: true })

const num = (n: number) => n.toLocaleString(locale.value)
const failed = computed(() => folders.value.filter((e) => usages.get(e.path) === null).length)
const total = computed(() => props.entries.reduce((sum, e) => {
  const u = e.isDir ? usages.get(e.path) : { bytes: e.size, files: 1 }
  return u ? { bytes: sum.bytes + u.bytes, files: sum.files + u.files } : sum
}, { bytes: 0, files: 0 }))
const kinds = computed(() => {
  const d = folders.value.length, f = props.entries.length - d
  return [d && t('details.folders', { n: num(d) }), f && t('details.files', { n: num(f) })].filter(Boolean).join(t('details.listSep'))
})
function sizeOf(e: FileEntry) {
  if (!e.isDir) return formatSize(e.size)
  const u = usages.get(e.path)
  return u ? formatSize(u.bytes) : u === null ? '—' : '…'
}
</script>

<template>
  <div class="flex flex-col items-center gap-3 border-b border-[var(--border)] px-4 pb-4 pt-5">
    <div class="flex h-36 w-full items-center justify-center rounded-lg bg-[var(--surface-muted)]">
      <Files class="h-14 w-14 text-[var(--text-muted)]" :stroke-width="1.25" aria-hidden="true" />
    </div>
    <p class="text-center text-sm font-medium leading-5">{{ $t('details.selected', { n: num(entries.length) }) }}</p>
  </div>
  <section class="border-b border-[var(--border)] px-4 py-3">
    <h3 class="mb-2 text-xs font-medium text-[var(--text-muted)]">{{ $t('details.basic') }}</h3>
    <dl class="grid grid-cols-[5.5rem_1fr] gap-x-3 gap-y-1.5 text-[13px]">
      <dt class="text-[var(--text-muted)]">{{ $t('details.type') }}</dt>
      <dd class="min-w-0 break-words tabular-nums">{{ kinds }}</dd>
      <dt class="text-[var(--text-muted)]">{{ $t('details.totalSize') }}</dt>
      <dd class="min-w-0 break-words tabular-nums">
        <span v-if="pending.length" class="flex items-center gap-1.5"><LoaderCircle class="h-3.5 w-3.5 animate-spin text-[var(--text-muted)]" />{{ $t('details.calculating') }}</span>
        <template v-else>{{ formatSize(total.bytes) }}<span v-if="failed" class="block text-xs text-[var(--text-muted)]">{{ $t('details.sizeFailed', { n: num(failed) }) }}</span></template>
      </dd>
      <template v-if="folders.length && !pending.length">
        <dt class="text-[var(--text-muted)]">{{ $t('details.contains') }}</dt>
        <dd class="min-w-0 break-words tabular-nums">{{ $t('details.files', { n: num(total.files) }) }}</dd>
      </template>
    </dl>
  </section>
  <section class="px-4 py-3">
    <h3 class="mb-2 text-xs font-medium text-[var(--text-muted)]">{{ $t('details.items') }}</h3>
    <ul class="space-y-1.5 text-[13px]">
      <li v-for="e in entries.slice(0, MAX_ROWS)" :key="e.path" class="flex items-center gap-2">
        <FileIcon :entry="e" :size="16" />
        <span class="min-w-0 flex-1 truncate" :title="e.name">{{ e.name }}</span>
        <span class="shrink-0 tabular-nums text-[var(--text-muted)]">{{ sizeOf(e) }}</span>
      </li>
    </ul>
    <p v-if="entries.length > MAX_ROWS" class="muted mt-2 text-xs">{{ $t('details.moreItems', { n: num(entries.length - MAX_ROWS) }) }}</p>
  </section>
</template>
