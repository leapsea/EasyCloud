<script setup lang="ts">
import PageHeader from '@/components/PageHeader.vue'
import { useI18n } from 'vue-i18n'
import { Building2, Plus, UserRound, X } from 'lucide-vue-next'
import { computed, onMounted, ref, watch } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { adminApi, type Grant, type Group, type User } from '@/api/admin'
import { useToast } from '@/stores/toast'
import Modal from '@/components/Modal.vue'
import FolderPicker from '@/features/files/FolderPicker.vue'
import { formatTime } from '@/components/format'
import DataTable from '@/components/table/DataTable.vue'
import { timeValue, useTable } from '@/components/table/useTable'
const { t } = useI18n()

const toast = useToast()
const route = useRoute()
const router = useRouter()
const grants = ref<Grant[]>([])
const users = ref<User[]>([])
const groups = ref<Group[]>([])
const filter = computed(() => ({ type: route.query.subjectType as string | undefined, id: route.query.subjectId as string | undefined }))

async function load() {
  try {
    const [g, u, gr] = await Promise.all([adminApi.grants(filter.value.type, filter.value.id), adminApi.users(), adminApi.groups()])
    grants.value = g.items; users.value = u.items; groups.value = gr.items
  } catch (e) { toast.error(e) }
}
onMounted(load)
watch(() => route.fullPath, load)

function subjectLabel(g: { subjectType: string; subjectId: string }) {
  if (g.subjectType === 'user') {
    const u = users.value.find((x) => x.id === g.subjectId)
    return u ? `${u.displayName} (${u.username})` : t('grants.deletedUser')
  }
  return groups.value.find((x) => x.id === g.subjectId)?.name ?? t('grants.deletedGroup')
}
const filterLabel = computed(() => filter.value.type ? subjectLabel({ subjectType: filter.value.type, subjectId: filter.value.id! }) : '')

const table = useTable<Grant>('grants', [
  { key: 'folder', label: 'grants.col.folder', value: (g) => g.path },
  { key: 'perm', label: 'grants.col.perm', width: 128, value: (g) => g.perm },
  { key: 'time', label: 'audit.col.time', width: 168, value: (g) => timeValue(g.createdAt), from: 'md' },
  { key: 'actions', width: 112, fixed: true },
], { sort: { key: 'folder', asc: true } })
// 按授权对象分组（用户在前、部门在后），表头排序作用于各组内部。
const grouped = computed(() => {
  const m = new Map<string, { key: string; type: string; label: string; items: Grant[] }>()
  for (const g of grants.value) {
    const key = `${g.subjectType}:${g.subjectId}`
    if (!m.has(key)) m.set(key, { key, type: g.subjectType, label: subjectLabel(g), items: [] })
    m.get(key)!.items.push(g)
  }
  const list = [...m.values()]
  list.forEach((x) => { x.items = table.sorted(x.items) })
  return list.sort((a, b) => (a.type === b.type ? a.label.localeCompare(b.label) : a.type === 'user' ? -1 : 1))
})

const newOpen = ref(false)
const pickerOpen = ref(false)
const form = ref({ subject: '', path: '/', perm: 'rw' })
function startNew() {
  form.value = { subject: filter.value.type ? `${filter.value.type}:${filter.value.id}` : '', path: '/share', perm: 'rw' }
  newOpen.value = true
}
async function create() {
  const [subjectType, subjectId] = form.value.subject.split(':')
  try {
    await adminApi.createGrant({ subjectType, subjectId, path: form.value.path, perm: form.value.perm })
    toast.success(t('toast.grantAdded'), t('toast.grantAddedD')); newOpen.value = false; load()
  } catch (e) { toast.error(e) }
}
async function del(g: Grant) {
  try { await adminApi.deleteGrant(g.id); toast.success(t('toast.grantRevoked'), t('toast.grantRevokedD')); load() } catch (e) { toast.error(e) }
}
const isHome = (g: Grant) => g.subjectType === 'user' && g.path === `/user/${users.value.find((u) => u.id === g.subjectId)?.username}`
</script>

<template>
  <section class="flex h-full flex-col">
    <PageHeader :title="$t('nav.grants')" :subtitle="filterLabel ? '' : $t('grants.subtitle')">
      <span v-if="filterLabel" class="flex min-w-0 items-center gap-1 rounded-full bg-[var(--surface-sunken)] py-0.5 pl-2.5 pr-1 text-xs">
        <span class="truncate">{{ filterLabel }}</span>
        <button class="muted rounded-full p-0.5 hover:text-[var(--text)]" :aria-label="$t('grants.clearFilter')" @click="router.push('/admin/grants')"><X class="h-3 w-3" /></button></span>
      <template #actions><button class="btn btn-primary" @click="startNew"><Plus class="h-4 w-4" />{{ $t('grants.new') }}</button></template>
    </PageHeader>
    <div class="card min-h-0 flex-1 overflow-auto">
      <p v-if="!grants.length" class="muted p-10 text-center text-sm">{{ $t('grants.none') }}</p>
      <DataTable v-else :table="table">
        <tbody v-for="grp in grouped" :key="grp.key">
          <tr class="border-b border-[var(--border)] bg-[var(--surface-sunken)]">
            <td :colspan="table.visible.value.length" class="px-4 py-2 font-medium">
              <span class="inline-flex items-center gap-1.5"><Building2 v-if="grp.type === 'group'" class="h-4 w-4 text-brand-600" :stroke-width="1.75" /><UserRound v-else class="h-4 w-4 text-[var(--text-muted)]" :stroke-width="1.75" />{{ grp.label }}<span class="muted text-xs font-normal">· {{ grp.items.length }}</span></span>
            </td>
          </tr>
          <tr v-for="g in grp.items" :key="g.id" class="border-b border-[var(--border)] last:border-0">
            <td class="truncate py-2.5 pl-9 pr-4 font-mono text-xs" :title="g.path">
              <RouterLink class="hover:underline" :to="{ path: '/files', query: { path: g.path } }">{{ g.path }}</RouterLink>
              <span v-if="isHome(g)" class="muted ml-1 font-sans">({{ $t('quota.personal') }})</span>
            </td>
            <td class="px-2 text-center"><span class="badge" :class="g.perm === 'rw' ? 'badge-success' : 'badge-warning'">{{ g.perm === 'rw' ? $t('grants.rw') : $t('files.readOnly') }}</span></td>
            <td class="muted hidden truncate px-2 text-center text-xs tabular-nums md:table-cell">{{ formatTime(g.createdAt) }}</td>
            <td class="px-4 text-right"><button class="btn btn-danger btn-sm" @click="del(g)">{{ $t('grants.revoke') }}</button></td>
          </tr>
        </tbody>
      </DataTable>
    </div>

    <Modal v-model:open="newOpen" :title="$t('grants.new')" wide>
      <form class="grid gap-4" @submit.prevent="create">
        <label class="field">{{ $t('grants.col.subject') }}
          <select v-model="form.subject" class="input">
            <option value="" disabled>{{ $t('grants.pickSubject') }}</option>
            <optgroup :label="$t('users.col.groups')"><option v-for="g in groups" :key="g.id" :value="`group:${g.id}`">{{ g.name }}</option></optgroup>
            <optgroup :label="$t('nav.users')"><option v-for="u in users.filter((x) => x.role !== 'admin')" :key="u.id" :value="`user:${u.id}`">{{ u.displayName }} ({{ u.username }})</option></optgroup>
          </select>
        </label>
        <label class="field">{{ $t('grants.col.folder') }}
          <div class="flex gap-2"><input v-model="form.path" class="input font-mono" /><button type="button" class="btn" @click="pickerOpen = true">{{ $t('grants.pick') }}</button></div>
        </label>
        <fieldset class="text-sm">
          <legend>{{ $t('grants.col.perm') }}</legend>
          <div class="mt-1 flex gap-4">
            <label class="flex items-center gap-1"><input v-model="form.perm" type="radio" value="rw" />{{ $t('grants.rw') }}</label>
            <label class="flex items-center gap-1"><input v-model="form.perm" type="radio" value="r" />{{ $t('files.readOnly') }}</label>
          </div>
        </fieldset>
      </form>
      <template #footer>
        <button class="btn" @click="newOpen = false">{{ $t('common.cancel') }}</button>
        <button class="btn btn-primary" :disabled="!form.subject || !form.path" @click="create">{{ $t('grants.grant') }}</button>
      </template>
    </Modal>
    <FolderPicker v-model:open="pickerOpen" :title="$t('grants.pickTitle')" :start="form.path" :confirm-text="$t('grants.pickConfirm')" @pick="(d) => (form.path = d)" />
  </section>
</template>
