<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { ChevronRight, File as FileIco, Folder, LoaderCircle } from 'lucide-vue-next'
import Modal from '@/components/Modal.vue'
import { errorMessage } from '@/api/client'
import { filesApi, type ArchiveItem, type FileEntry } from '@/api/files'
import { formatSize, formatTime } from '@/components/format'

// Browses an archive's table of contents without extracting it. Folders are
// derived from the entry paths (many archives have no explicit folder entries).
const props = defineProps<{ entry: FileEntry | null; canExtractHere: boolean; canExtractTo: boolean }>()
const emit = defineEmits<{ close: []; extractHere: [e: FileEntry]; extractTo: [e: FileEntry]; download: [e: FileEntry] }>()
const { t } = useI18n()

const open = computed({ get: () => !!props.entry, set: (v) => { if (!v) emit('close') } })
const items = ref<ArchiveItem[]>([])
const truncated = ref(false)
const loading = ref(false)
const error = ref('')
const cwd = ref('') // folder inside the archive, '' = top level

watch(() => props.entry, async (e) => {
  items.value = []; truncated.value = false; error.value = ''; cwd.value = ''
  if (!e) return
  loading.value = true
  try {
    const l = await filesApi.archive(e.path)
    if (props.entry !== e) return
    items.value = l.entries; truncated.value = l.truncated
  } catch (err) { error.value = errorMessage(err) } finally { loading.value = false }
}, { immediate: true })

interface Row { name: string; path: string; isDir: boolean; size: number; modTime: string; count: number }
// Folder path -> direct children.
const tree = computed(() => {
  const dirs = new Map<string, Map<string, Row>>([['', new Map()]])
  const ensure = (p: string) => { if (!dirs.has(p)) dirs.set(p, new Map()); return dirs.get(p)! }
  for (const it of items.value) {
    const segs = it.name.split('/').filter(Boolean)
    for (let i = 0; i < segs.length; i++) {
      const parent = segs.slice(0, i).join('/')
      const path = segs.slice(0, i + 1).join('/')
      const last = i === segs.length - 1
      const isDir = !last || it.isDir
      const kids = ensure(parent)
      let row = kids.get(segs[i])
      if (!row) { row = { name: segs[i], path, isDir, size: 0, modTime: '', count: 0 }; kids.set(segs[i], row); if (isDir) ensure(path) }
      if (last) { row.modTime = it.modTime; if (!it.isDir) row.size = it.size }
    }
  }
  for (const [p, kids] of dirs) { if (p) { const segs = p.split('/'); const parent = dirs.get(segs.slice(0, -1).join('/'))?.get(segs[segs.length - 1]); if (parent) parent.count = kids.size } }
  return dirs
})
const rows = computed(() => [...(tree.value.get(cwd.value)?.values() ?? [])].sort((a, b) =>
  a.isDir !== b.isDir ? (a.isDir ? -1 : 1) : a.name.localeCompare(b.name, 'zh-CN', { numeric: true })))
const crumbs = computed(() => {
  const segs = cwd.value.split('/').filter(Boolean)
  return [{ name: props.entry?.name ?? '', path: '' }, ...segs.map((s, i) => ({ name: s, path: segs.slice(0, i + 1).join('/') }))]
})
const stats = computed(() => {
  let files = 0, bytes = 0
  for (const it of items.value) if (!it.isDir) { files++; if (it.size > 0) bytes += it.size }
  return t('archive.stats', { n: files, size: formatSize(bytes) })
})
const validTime = (s: string) => !!s && !s.startsWith('0001-')
</script>

<template>
  <Modal v-model:open="open" :title="entry?.name ?? ''" large>
    <nav class="no-scrollbar flex items-center gap-0.5 overflow-x-auto whitespace-nowrap text-sm" :aria-label="$t('archive.path')">
      <template v-for="(c, i) in crumbs" :key="c.path">
        <ChevronRight v-if="i" class="h-3.5 w-3.5 shrink-0 text-[var(--text-muted)]" />
        <button class="shrink-0 rounded-md px-1.5 py-0.5 outline-none hover:bg-[var(--surface-sunken)] focus-visible:ring-2 focus-visible:ring-brand-500"
          :class="i === crumbs.length - 1 ? 'font-semibold' : 'text-[var(--text-muted)] hover:text-[var(--text)]'" @click="cwd = c.path">{{ c.name }}</button>
      </template>
    </nav>
    <div class="mt-2 h-[52vh] overflow-auto rounded-lg border border-[var(--border)]">
      <div v-if="loading" class="muted flex h-full items-center justify-center gap-2 text-sm"><LoaderCircle class="h-4 w-4 animate-spin" />{{ $t('archive.loading') }}</div>
      <p v-else-if="error" class="flex h-full items-center justify-center px-6 text-center text-sm text-red-600">{{ error }}</p>
      <p v-else-if="!rows.length" class="muted flex h-full items-center justify-center text-sm">{{ $t('archive.empty') }}</p>
      <table v-else class="w-full text-sm">
        <thead class="sticky top-0 bg-[var(--surface)] text-xs text-[var(--text-muted)]">
          <tr class="border-b border-[var(--border)]"><th class="px-3 py-2 text-left font-normal">{{ $t('archive.name') }}</th><th class="w-24 px-3 py-2 text-right font-normal">{{ $t('archive.size') }}</th><th class="hidden w-40 px-3 py-2 text-right font-normal sm:table-cell">{{ $t('archive.modified') }}</th></tr>
        </thead>
        <tbody>
          <tr v-for="r in rows" :key="r.path" class="border-b border-[var(--border)] last:border-0 hover:bg-[var(--surface-muted)]" :class="r.isDir && 'cursor-pointer'"
            :tabindex="r.isDir ? 0 : undefined" @click="r.isDir && (cwd = r.path)" @keydown.enter="r.isDir && (cwd = r.path)">
            <td class="max-w-0 px-3 py-1.5"><span class="flex items-center gap-2"><Folder v-if="r.isDir" class="h-4 w-4 shrink-0 text-amber-500" fill="currentColor" /><FileIco v-else class="h-4 w-4 shrink-0 text-[var(--text-muted)]" /><span class="truncate" :title="r.path">{{ r.name }}</span></span></td>
            <td class="muted px-3 py-1.5 text-right tabular-nums">{{ r.isDir ? $t('archive.items', { n: r.count }) : r.size < 0 ? '—' : formatSize(r.size) }}</td>
            <td class="muted hidden px-3 py-1.5 text-right tabular-nums sm:table-cell">{{ validTime(r.modTime) ? formatTime(r.modTime) : '' }}</td>
          </tr>
        </tbody>
      </table>
    </div>
    <p v-if="!loading && !error" class="muted mt-2 text-xs">{{ stats }}<template v-if="truncated"> · {{ $t('archive.truncated') }}</template></p>
    <template #footer>
      <button class="btn" @click="entry && emit('download', entry)">{{ $t('common.download') }}</button>
      <button v-if="canExtractTo" class="btn" @click="entry && emit('extractTo', entry)">{{ $t('files.extractTo') }}</button>
      <button v-if="canExtractHere" class="btn btn-primary" @click="entry && emit('extractHere', entry)">{{ $t('files.extractHere') }}</button>
    </template>
  </Modal>
</template>
