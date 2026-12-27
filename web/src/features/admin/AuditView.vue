<script setup lang="ts">
import PageHeader from '@/components/PageHeader.vue'
import { useI18n } from 'vue-i18n'
import { onMounted, ref, watch } from 'vue'
import { adminApi, type AuditEntry, type User } from '@/api/admin'
import { useToast } from '@/stores/toast'
import { formatTime } from '@/components/format'
import DataTable from '@/components/table/DataTable.vue'
import { useTable } from '@/components/table/useTable'
const { t } = useI18n()

const toast = useToast()
const items = ref<AuditEntry[]>([])
const users = ref<User[]>([])
const f = ref({ userId: '', action: '', path: '' })
const more = ref(true)
const loading = ref(false)

// 日志分页加载，排序交给服务端，否则只会排到已加载的那几页。
const table = useTable<AuditEntry>('audit', [
  { key: 'time', label: 'audit.col.time', width: 160, sortable: true },
  { key: 'user', label: 'audit.col.user', width: 120, sortable: true },
  { key: 'action', label: 'audit.col.action', width: 144, sortable: true },
  { key: 'path', label: 'audit.col.path', sortable: true },
  { key: 'detail', label: 'audit.col.detail', width: 260, max: 800, sortable: true },
  { key: 'ip', text: 'IP', width: 136, sortable: true },
], { sort: { key: 'time', asc: false } })
watch(table.sort, () => load())

const actionKeys = ['login', 'login.failed', 'password.change', 'file.upload', 'file.download', 'file.mkdir', 'file.rename', 'file.move', 'file.copy', 'file.trash', 'trash.restore', 'trash.purge', 'trash.empty', 'user.create', 'user.update', 'user.delete', 'user.password_reset', 'group.create', 'group.update', 'group.delete', 'grant.create', 'grant.delete', 'share.create', 'share.delete', 'share.download', 'anonymous.update', 'anonymous.download', 'setting.update', 'plugin.install', 'plugin.remove', 'plugin.toggle', 'office.save', 'app_password.create', 'app_password.delete', 'dav.put', 'dav.delete', 'dav.mkcol', 'dav.move', 'dav.copy', 'webdav.create', 'webdav.update', 'webdav.delete', 'webdav.password_reset']
const actionLabel = (k: string) => {
  const key = `audit.action.${k.replace(/\./g, '_')}`
  const v = t(key)
  return v === key ? k : v
}

let seq = 0 // 连续切换条件时，丢弃较早请求的迟到结果
async function load(reset = true) {
  const my = ++seq
  loading.value = true
  try {
    const s = table.sort.value!
    // 默认的时间倒序用 id 游标翻页，期间新增日志不影响结果；其他排序用偏移量，并按 id 去重。
    const newest = s.key === 'time' && !s.asc
    const page = reset ? {} : newest ? { before: items.value[items.value.length - 1]?.id } : { offset: items.value.length }
    const r = await adminApi.audit({ ...f.value, ...(newest ? {} : { sort: s.key, order: s.asc ? 'asc' : 'desc' }), ...page })
    if (my !== seq) return
    const seen = new Set(reset ? [] : items.value.map((x) => x.id))
    items.value = reset ? r.items : [...items.value, ...r.items.filter((x) => !seen.has(x.id))]
    more.value = r.items.length === 100
  } catch (e) { if (my === seq) toast.error(e) } finally { if (my === seq) loading.value = false }
}
onMounted(async () => { users.value = (await adminApi.users().catch(() => ({ items: [] }))).items; load() })
</script>

<template>
  <section class="flex h-full flex-col">
    <PageHeader :title="$t('nav.audit')" />
    <div class="mb-3 flex flex-wrap items-center gap-2">
      <select v-model="f.userId" class="input !w-40 input-sm" @change="load()">
        <option value="">{{ $t('audit.allUsers') }}</option>
        <option v-for="u in users" :key="u.id" :value="u.id">{{ u.username }}</option>
      </select>
      <select v-model="f.action" class="input !w-40 input-sm" @change="load()">
        <option value="">{{ $t('audit.allActions') }}</option>
        <option v-for="k in actionKeys" :key="k" :value="k">{{ actionLabel(k) }}</option>
      </select>
      <input v-model="f.path" class="input !w-56 input-sm" :placeholder="$t('audit.pathPrefix')" @keyup.enter="load()" />
      <button class="btn btn-sm" @click="load()">{{ $t('audit.query') }}</button>
    </div>
    <div class="card min-h-0 flex-1 overflow-auto">
      <DataTable :table="table">
        <tbody>
          <tr v-for="e in items" :key="e.id" class="border-b border-[var(--border)] last:border-0">
            <td class="muted truncate px-2 py-2 text-center text-xs tabular-nums">{{ formatTime(e.at) }}</td>
            <td class="truncate px-2 text-center" :title="e.username">{{ e.username || '—' }}</td>
            <td class="truncate px-2 text-center"><span class="badge" :class="e.action === 'login.failed' && 'badge-danger'">{{ actionLabel(e.action) }}</span></td>
            <td class="truncate px-2 font-mono text-xs" :title="e.path">{{ e.path }}</td>
            <td class="truncate px-2 text-xs" :title="e.detail">{{ e.detail }}</td>
            <td class="muted truncate px-2 text-center text-xs" :title="e.ip">{{ e.ip }}</td>
          </tr>
        </tbody>
      </DataTable>
      <div class="p-3 text-center">
        <button v-if="more" class="btn" :disabled="loading" @click="load(false)">{{ loading ? $t('common.loading') : $t('audit.more') }}</button>
        <p v-else-if="!items.length" class="muted text-sm">{{ $t('audit.none') }}</p>
      </div>
    </div>
  </section>
</template>
