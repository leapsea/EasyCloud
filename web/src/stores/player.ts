import { defineStore } from 'pinia'
import { computed, ref } from 'vue'
import type { FileEntry } from '@/api/files'
import { mediaKind } from '@/components/fileKinds'

/**
 * 全局播放状态：影片与音乐共用一个播放列表，同一时刻只播放其中一项。
 * 两个播放器都挂在应用层（App.vue），最小化或切换页面时播放不中断。
 * 循环针对整个列表；列表只有一条时即为单曲循环（由媒体元素原生 loop 实现）。
 */
export const usePlayer = defineStore('player', () => {
  const items = ref<FileEntry[]>([])
  const index = ref(0)
  const minimized = ref(false)
  const loop = ref(true)

  const entry = computed<FileEntry | null>(() => items.value[index.value] ?? null)
  const kind = computed(() => (entry.value ? mediaKind(entry.value.mime) : null))
  const multiple = computed(() => items.value.length > 1)
  const loopOne = computed(() => loop.value && items.value.length === 1)

  /** 直接播放（双击 / 打开）：清空原列表，只保留这一条并循环。 */
  function play(e: FileEntry) {
    items.value = [e]
    index.value = 0
    loop.value = true
    minimized.value = false
  }
  /**
   * 追加到列表末尾，跳过非媒体文件和已在列表中的条目，返回实际新增数量。
   * 列表原本为空时以最小化状态开始播放，不打断当前浏览。
   */
  function add(list: FileEntry[]): number {
    const known = new Set(items.value.map((x) => x.path))
    const fresh = list.filter((x) => !x.isDir && mediaKind(x.mime) && !known.has(x.path))
    if (!fresh.length) return 0
    if (!items.value.length) { index.value = 0; loop.value = true; minimized.value = true }
    items.value = [...items.value, ...fresh]
    return fresh.length
  }
  function jump(i: number) { if (i >= 0 && i < items.value.length) index.value = i }
  function step(d: number) {
    const n = items.value.length
    if (n > 1) index.value = (index.value + d + n) % n
  }
  const next = () => step(1)
  const prev = () => step(-1)
  /** 当前项自然播完：循环关闭时停在最后一条。 */
  function ended() { if (loop.value || index.value < items.value.length - 1) next() }
  /** 移除一条；移除的是当前项时由后一条接替，列表清空则关闭播放器。 */
  function remove(i: number) {
    if (i < 0 || i >= items.value.length) return
    const rest = items.value.filter((_, x) => x !== i)
    if (!rest.length) { close(); return }
    if (i < index.value) index.value--
    else if (index.value >= rest.length) index.value = 0
    items.value = rest
  }
  function close() { items.value = []; index.value = 0; minimized.value = false }

  return { items, index, minimized, loop, entry, kind, multiple, loopOne, play, add, jump, next, prev, ended, remove, close }
})
