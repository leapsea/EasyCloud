<script setup lang="ts">
import { computed } from 'vue'
import { ArrowDown, ArrowUp } from 'lucide-vue-next'
import type { Column, Table } from './useTable'

// 单个表头单元格的内容：排序按钮 + 列宽手柄。文件管理的虚拟列表与普通表格共用。
const props = defineProps<{ table: Table; column: Column<any> }>()
const sort = computed(() => props.table.sort.value)
const edge = computed(() => props.table.handle(props.column))
</script>

<template>
  <div class="relative flex min-w-0 justify-center">
    <span
      v-if="edge" class="col-resizer" :class="edge === 'end' && 'col-resizer-end'" :title="$t('files.resizeCol')"
      @pointerdown="table.startResize($event, column)" @dblclick="table.resetWidth(column)"
    />
    <button v-if="table.sortable(column)" type="button" class="flex w-full min-w-0 items-center justify-center gap-1 hover:text-[var(--text)]" @click="table.setSort(column.key)">
      <span class="truncate">{{ column.label ? $t(column.label) : column.text }}</span>
      <!-- 箭头始终占位，切换排序时表头不跳动 -->
      <span class="inline-flex h-3 w-3 shrink-0 items-center" aria-hidden="true">
        <component :is="sort.asc ? ArrowUp : ArrowDown" v-if="sort?.key === column.key" class="h-3 w-3" />
      </span>
    </button>
    <span v-else class="truncate">{{ column.label ? $t(column.label) : column.text }}</span>
  </div>
</template>
