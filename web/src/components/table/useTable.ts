import { computed, ref, watch, type Ref } from 'vue'
import { useMediaQuery } from '@vueuse/core'

/**
 * 全站列表共用的表头行为：点击排序、拖动调整列宽（双击恢复默认）。
 * 未设 width 的那一列为弹性列，占满剩余宽度；列宽按表格记在浏览器本地。
 */
export interface SortState { key: string; asc: boolean }
type SortValue = string | number | null | undefined

export interface Column<T> {
  key: string
  /** 表头文案的 i18n 键；text 为无需翻译的固定文案 */
  label?: string
  text?: string
  /** 默认列宽（px，含单元格内边距）；省略即弹性列 */
  width?: number
  max?: number
  /** 640px 以下的宽度，仅用于 fixed 列（如按钮收成图标后） */
  narrow?: number
  /** 排序取值；空值始终排在最后 */
  value?: (row: T) => SortValue
  /** 由服务端排序的列：没有 value，但表头可点 */
  sortable?: boolean
  /** 不提供拖动手柄（如操作列） */
  fixed?: boolean
  /** 屏幕达到该断点才显示，单元格须用对应的 sm:/md:table-cell */
  from?: 'sm' | 'md'
}

interface Options<T> {
  /** 初始排序；null 表示保持服务端返回的顺序。传入 ref 则由外部持有 */
  sort?: SortState | null | Ref<SortState | null>
  /** 不受排序方向影响的分组序号，如文件夹始终在前 */
  group?: (row: T) => number
  storageKey?: string
  /** 弹性列的最小宽度，窗口再窄则横向滚动 */
  flexMin?: number
}

const COL_MIN = 64
const COL_MAX = 420
const collator = new Intl.Collator('zh-CN', { numeric: true })
const isEmpty = (v: SortValue) => v === null || v === undefined || Number.isNaN(v)

/** 时间列的排序值；缺失或无效时间按空值处理。 */
export const timeValue = (iso?: string) => (iso ? Date.parse(iso) : null)

export function useTable<T>(id: string, columns: Column<T>[], opts: Options<T> = {}) {
  const storageKey = opts.storageKey ?? `ec.cols.${id}`
  const flexMin = opts.flexMin ?? 160

  // ---- 列宽 ----
  const clamp = (c: Column<T>, w: number) => Math.round(Math.min(c.max ?? COL_MAX, Math.max(COL_MIN, w)))
  function readWidths() {
    let saved: Record<string, unknown> = {}
    try { saved = JSON.parse(localStorage.getItem(storageKey) ?? '{}') ?? {} } catch { /* 隐私模式或数据损坏 */ }
    const out: Record<string, number> = {}
    for (const c of columns) {
      if (c.width === undefined) continue
      const w = saved[c.key]
      out[c.key] = !c.fixed && typeof w === 'number' && Number.isFinite(w) ? clamp(c, w) : c.width
    }
    return out
  }
  const widths = ref(readWidths())
  watch(widths, (w) => {
    const save = Object.fromEntries(columns.filter((c) => c.width !== undefined && !c.fixed).map((c) => [c.key, w[c.key]]))
    try { localStorage.setItem(storageKey, JSON.stringify(save)) } catch { /* 隐私模式 */ }
  }, { deep: true })

  const flexIndex = columns.findIndex((c) => c.width === undefined)
  /** 手柄位于靠近弹性列的一侧，拖动时分隔线始终跟随指针。 */
  function handle(c: Column<T>): 'start' | 'end' | null {
    if (c.width === undefined || c.fixed) return null
    return columns.indexOf(c) < flexIndex ? 'end' : 'start'
  }
  function startResize(ev: PointerEvent, c: Column<T>) {
    ev.preventDefault()
    const startX = ev.clientX, startW = widths.value[c.key], dir = handle(c) === 'end' ? 1 : -1
    const el = ev.target as HTMLElement
    el.setPointerCapture(ev.pointerId)
    document.body.classList.add('col-resizing')
    const move = (e: PointerEvent) => { widths.value[c.key] = clamp(c, startW + dir * (e.clientX - startX)) }
    const up = () => {
      el.removeEventListener('pointermove', move)
      el.removeEventListener('pointerup', up)
      el.removeEventListener('pointercancel', up)
      document.body.classList.remove('col-resizing')
    }
    el.addEventListener('pointermove', move)
    el.addEventListener('pointerup', up)
    el.addEventListener('pointercancel', up)
  }
  function resetWidth(c: Column<T>) { widths.value[c.key] = c.width! }

  const sm = useMediaQuery('(min-width: 640px)')
  const md = useMediaQuery('(min-width: 768px)')
  const widthOf = (c: Column<T>): number | undefined => (!sm.value && c.fixed && c.narrow ? c.narrow : widths.value[c.key])
  const visible = computed(() => columns.filter((c) => !c.from || (c.from === 'sm' ? sm.value : md.value)))
  const minWidth = computed(() => visible.value.reduce((a, c) => a + (widthOf(c) ?? flexMin), 0))

  // ---- 排序 ----
  const given = opts.sort
  const sort = (given && 'value' in given ? given : ref(given ?? null)) as Ref<SortState | null>
  const sortable = (c: Column<T>) => !!c.value || !!c.sortable
  function setSort(key: string) {
    sort.value = { key, asc: sort.value?.key === key ? !sort.value.asc : true }
  }
  /** 返回排好序的新数组；每行只取一次排序值，长列表也不会反复解析时间。 */
  function sorted(list: readonly T[]): T[] {
    const s = sort.value
    const value = columns.find((c) => c.key === s?.key)?.value
    if (!opts.group && !value) return [...list]
    const sign = s?.asc ? 1 : -1
    return list
      .map((row) => ({ row, g: opts.group?.(row) ?? 0, v: value?.(row) }))
      .sort((a, b) => {
        if (a.g !== b.g) return a.g - b.g
        if (!value) return 0
        const [ea, eb] = [isEmpty(a.v), isEmpty(b.v)]
        if (ea || eb) return Number(ea) - Number(eb)
        if (a.v === b.v) return 0
        const c = typeof a.v === 'number' && typeof b.v === 'number' ? (a.v < b.v ? -1 : 1) : collator.compare(String(a.v), String(b.v))
        return c * sign
      })
      .map((x) => x.row)
  }

  return { visible, widthOf, minWidth, handle, startResize, resetWidth, sort, sortable, setSort, sorted }
}

export type Table<T = any> = ReturnType<typeof useTable<T>>
