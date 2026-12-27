<script setup lang="ts">
import HeadCell from './HeadCell.vue'
import type { Column, Table } from './useTable'

// 与文件管理同款表头的普通表格；默认插槽放 <tbody>，外层容器负责滚动。
const props = defineProps<{ table: Table }>()
function ariaSort(c: Column<any>) {
  if (!props.table.sortable(c)) return undefined
  const s = props.table.sort.value
  return s?.key !== c.key ? 'none' : s.asc ? 'ascending' : 'descending'
}
</script>

<template>
  <table class="w-full table-fixed text-sm" :style="{ minWidth: `${table.minWidth.value}px` }">
    <colgroup>
      <col v-for="c in table.visible.value" :key="c.key" :style="c.width === undefined ? undefined : { width: `${table.widths.value[c.key]}px` }" />
    </colgroup>
    <!-- 底边用内阴影：合并边框的表格里，吸顶表头的 border 会随内容滚走 -->
    <thead class="col-header muted sticky top-0 z-[2] select-none bg-[var(--surface-muted)] text-xs">
      <tr class="h-9">
        <th v-for="c in table.visible.value" :key="c.key" scope="col" class="px-2 font-normal shadow-[inset_0_-1px_0_var(--border)]" :aria-sort="ariaSort(c)">
          <HeadCell :table="table" :column="c" />
        </th>
      </tr>
    </thead>
    <slot />
  </table>
</template>
