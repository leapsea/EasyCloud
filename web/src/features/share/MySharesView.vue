<script setup lang="ts">
import { copyText as clipCopy } from '@/components/clipboard'
import PageHeader from '@/components/PageHeader.vue'
import { useI18n } from 'vue-i18n'
import { Lock } from 'lucide-vue-next'
import FileIcon from '@/components/FileIcon.vue'
import { computed, onMounted, ref } from 'vue'
import { useRoute } from 'vue-router'
import { shareApi, type Share } from '@/api/share'
import { useToast } from '@/stores/toast'
import { formatTime, parentPath } from '@/components/format'
import DataTable from '@/components/table/DataTable.vue'
import { timeValue, useTable } from '@/components/table/useTable'
const { t } = useI18n()

const toast = useToast()
const route = useRoute()
const all = computed(() => route.path.startsWith('/admin'))
const items = ref<Share[]>([])
async function load() {
  try { items.value = (await (all.value ? shareApi.all() : shareApi.mine())).items } catch (e) { toast.error(e) }
}
onMounted(load)
function state(s: Share) {
  if (s.expireAt && new Date(s.expireAt) < new Date()) return 'expired'
  if (s.maxDownloads && s.downloads >= s.maxDownloads) return 'exhausted'
  return 'active'
}
// 初始不指定排序：保持服务端的「最新创建在前」。永久有效视为到期最晚。
const table = useTable<Share>('shares', [
  { key: 'file', label: 'shares.col.file', value: (s) => s.path.split('/').pop() },
  { key: 'status', label: 'shares.col.status', width: 112, value: (s) => ['active', 'exhausted', 'expired'].indexOf(state(s)) },
  { key: 'downloads', label: 'shares.col.downloads', width: 112, value: (s) => s.downloads },
  { key: 'expires', label: 'shares.col.expires', width: 168, value: (s) => (s.expireAt ? timeValue(s.expireAt) : Infinity), from: 'md' },
  { key: 'actions', width: 208, fixed: true },
])
const rows = computed(() => table.sorted(items.value))
// 文件夹直接打开，文件打开其所在目录。
const folderOf = (s: Share) => ({ path: '/files', query: { path: s.isDir ? s.path : parentPath(s.path) } })
async function copy(s: Share) {
  try { await clipCopy(`${location.origin}/s/${s.id}`); toast.success(t('toast.shareLinkCopied'), t('toast.shareLinkCopiedD')) } catch { toast.warn(t('toast.copyFailed'), t('toast.copyFailedD')) }
}
async function revoke(s: Share) {
  try { await shareApi.remove(s.id); toast.success(t('toast.shareRevoked'), t('toast.shareRevokedD')); load() } catch (e) { toast.error(e) }
}
</script>

<template>
  <section class="flex h-full flex-col">
    <PageHeader :title="all ? $t('nav.allShares') : $t('nav.shares')" />
    <div class="card min-h-0 flex-1 overflow-auto">
      <p v-if="!items.length" class="muted p-10 text-center text-sm">{{ $t('shares.none') }}</p>
      <DataTable v-else :table="table">
        <tbody>
          <tr v-for="s in rows" :key="s.id" class="border-b border-[var(--border)] last:border-0">
            <td class="px-4 py-2.5">
              <p class="flex items-center gap-2"><FileIcon :entry="{ isDir: s.isDir, name: s.path }" /><span class="truncate" :title="s.path">{{ s.path.split('/').pop() }}</span><Lock v-if="s.hasPassword" class="h-3.5 w-3.5 shrink-0 text-[var(--text-muted)]" :aria-label="$t('shares.hasCode')" /></p>
              <RouterLink class="muted block w-fit max-w-full truncate font-mono text-xs hover:text-[var(--text)] hover:underline" :to="folderOf(s)" :title="$t(s.isDir ? 'shares.openFolder' : 'details.openLocation')">{{ s.path }}</RouterLink>
            </td>
            <td class="px-2 text-center"><span class="badge" :class="state(s) === 'active' && 'badge-success'">{{ $t(`shares.state.${state(s)}`) }}</span></td>
            <td class="truncate px-2 text-center tabular-nums">{{ s.downloads }}{{ s.maxDownloads ? ` / ${s.maxDownloads}` : '' }}</td>
            <td class="muted hidden truncate px-2 text-center text-xs tabular-nums md:table-cell">{{ s.expireAt ? formatTime(s.expireAt) : $t('shares.never') }}</td>
            <td class="whitespace-nowrap px-4 text-right">
              <button class="btn btn-sm" @click="copy(s)">{{ $t('shares.copyLink') }}</button>
              <button class="btn btn-danger btn-sm ml-1" @click="revoke(s)">{{ $t('shares.revoke') }}</button>
            </td>
          </tr>
        </tbody>
      </DataTable>
    </div>
  </section>
</template>
