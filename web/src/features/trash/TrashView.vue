<script setup lang="ts">
import PageHeader from '@/components/PageHeader.vue'
import { useI18n } from 'vue-i18n'
import FileIcon from '@/components/FileIcon.vue'
import { computed, onMounted, ref } from 'vue'
import { trashApi, type TrashItem } from '@/api/files'
import { useToast } from '@/stores/toast'
import Modal from '@/components/Modal.vue'
import { formatSize, formatTime } from '@/components/format'
import DataTable from '@/components/table/DataTable.vue'
import { timeValue, useTable } from '@/components/table/useTable'
const { t } = useI18n()

const toast = useToast()
const items = ref<TrashItem[]>([])
const loading = ref(true)
const emptyOpen = ref(false)
const purgeTarget = ref<TrashItem | null>(null)

async function load() {
  loading.value = true
  try { items.value = (await trashApi.list()).items } catch (e) { toast.error(e) } finally { loading.value = false }
}
onMounted(load)

async function restore(i: TrashItem) {
  try {
    const { path } = await trashApi.restore(i.id, 'rename')
    toast.success(t('toast.trashRestored'), path)
    items.value = items.value.filter((x) => x.id !== i.id)
  } catch (e) { toast.error(e) }
}
async function purge() {
  const i = purgeTarget.value
  if (!i) return
  try { await trashApi.purge(i.id); items.value = items.value.filter((x) => x.id !== i.id); toast.success(t('toast.trashPurged'), t('toast.trashPurgedD')) } catch (e) { toast.error(e) }
  purgeTarget.value = null
}
async function empty() {
  try { const { purged } = await trashApi.empty(); toast.success(t('toast.trashEmptied'), t('toast.trashEmptiedD', { n: purged })); items.value = [] } catch (e) { toast.error(e) }
  emptyOpen.value = false
}
function daysLeft(i: TrashItem) { return Math.max(0, Math.ceil((+new Date(i.expireAt) - Date.now()) / 86_400_000)) }
const name = (p: string) => p.split('/').pop() || p
const table = useTable<TrashItem>('trash', [
  { key: 'name', label: 'files.col.name', value: (i) => name(i.originPath) },
  { key: 'size', label: 'files.col.size', width: 104, value: (i) => (i.isDir ? null : i.size), from: 'sm' },
  { key: 'deleted', label: 'trash.col.deleted', width: 168, value: (i) => timeValue(i.deletedAt), from: 'md' },
  { key: 'remaining', label: 'trash.col.remaining', width: 112, value: (i) => timeValue(i.expireAt), from: 'md' },
  { key: 'actions', width: 248, fixed: true },
], { sort: { key: 'deleted', asc: false } })
const rows = computed(() => table.sorted(items.value))
</script>

<template>
  <section class="flex h-full flex-col">
    <PageHeader :title="$t('nav.trash')" :subtitle="$t('trash.subtitle')">
      <template #actions><button class="btn btn-danger" :disabled="!items.length" @click="emptyOpen = true">{{ $t('trash.empty') }}</button></template>
    </PageHeader>
    <div class="card min-h-0 flex-1 overflow-auto">
      <p v-if="!loading && !items.length" class="muted p-10 text-center text-sm">{{ $t('trash.isEmpty') }}</p>
      <DataTable v-if="items.length" :table="table">
        <TransitionGroup name="list" tag="tbody">
          <tr v-for="i in rows" :key="i.id" class="border-b border-[var(--border)] last:border-0 hover:bg-[var(--surface-muted)]">
            <td class="px-4 py-2.5">
              <div class="flex items-center gap-3">
                <FileIcon :entry="{ isDir: i.isDir, name: i.originPath }" :size="20" />
                <div class="min-w-0 flex-1">
                  <p class="truncate font-medium" :title="name(i.originPath)">{{ name(i.originPath) }}</p>
                  <!-- 窄屏隐藏了时间列，信息并入第二行 -->
                  <p class="muted truncate text-xs md:hidden">{{ $t('trash.meta', { path: i.originPath, time: formatTime(i.deletedAt), days: daysLeft(i) }) }}</p>
                  <p class="muted hidden truncate text-xs md:block" :title="i.originPath">{{ i.originPath }}</p>
                </div>
              </div>
            </td>
            <td class="muted hidden truncate px-2 text-center tabular-nums sm:table-cell">{{ i.isDir ? '—' : formatSize(i.size) }}</td>
            <td class="muted hidden truncate px-2 text-center tabular-nums md:table-cell">{{ formatTime(i.deletedAt) }}</td>
            <td class="muted hidden truncate px-2 text-center tabular-nums md:table-cell">{{ $t('trash.daysLeft', { n: daysLeft(i) }) }}</td>
            <td class="whitespace-nowrap px-4 text-right">
              <button class="btn btn-sm" @click="restore(i)">{{ $t('trash.restore') }}</button>
              <button class="btn btn-danger btn-sm ml-1" @click="purgeTarget = i">{{ $t('trash.purge') }}</button>
            </td>
          </tr>
        </TransitionGroup>
      </DataTable>
    </div>
    <Modal v-model:open="emptyOpen" :title="$t('trash.empty')" :description="$t('trash.emptyDesc')">
      <template #footer>
        <button class="btn" @click="emptyOpen = false">{{ $t('common.cancel') }}</button>
        <button class="btn btn-danger-solid" @click="empty">{{ $t('trash.purgeAll') }}</button>
      </template>
    </Modal>
    <Modal :open="!!purgeTarget" @update:open="(v) => { if (!v) purgeTarget = null }" :title="$t('trash.purge')" :description="$t('trash.purgeDesc', { name: purgeTarget ? name(purgeTarget.originPath) : '' })">
      <template #footer>
        <button class="btn" @click="purgeTarget = null">{{ $t('common.cancel') }}</button>
        <button class="btn btn-danger-solid" @click="purge">{{ $t('trash.purge') }}</button>
      </template>
    </Modal>
  </section>
</template>
