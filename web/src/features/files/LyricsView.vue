<script setup lang="ts">
import { computed, nextTick, onMounted, ref, watch } from 'vue'
import type { Lyrics } from './lyrics'

/**
 * 歌词滚动视图：高亮当前句并保持居中。展开的播放器和迷你播放器的歌词浮层共用，
 * 高度由父级决定。
 */
const props = defineProps<{ lyrics: Lyrics; time: number }>()

const box = ref<HTMLElement>()
const active = computed(() => {
  if (!props.lyrics.synced) return -1
  const { lines } = props.lyrics
  let i = lines.length - 1
  while (i >= 0 && lines[i].time > props.time + 0.05) i--
  return i
})

// 用户手动滚动后暂停自动居中一段时间，便于翻看前后文。
const HOLD_MS = 3000
let holdUntil = 0
function hold() { holdUntil = Date.now() + HOLD_MS }
const reduceMotion = window.matchMedia?.('(prefers-reduced-motion: reduce)').matches

// 只滚动歌词容器：scrollIntoView 会连带滚动外层页面。
function center(smooth: boolean) {
  const b = box.value
  if (!b || Date.now() < holdUntil) return
  const el = active.value < 0 ? null : b.querySelector<HTMLElement>(`[data-line="${active.value}"]`)
  const top = el ? el.offsetTop - (b.clientHeight - el.offsetHeight) / 2 : 0
  b.scrollTo({ top, behavior: smooth && !reduceMotion ? 'smooth' : 'auto' })
}
watch(active, () => center(true), { flush: 'post' })
watch(() => props.lyrics, () => { holdUntil = 0; nextTick(() => center(false)) })
onMounted(() => center(false))
</script>

<template>
  <div
    ref="box" tabindex="0" role="region" :aria-label="$t('player.lyrics')"
    class="no-scrollbar relative overflow-y-auto overscroll-contain rounded-lg px-3 py-2 text-center outline-none focus-visible:ring-2 focus-visible:ring-brand-500"
    @wheel.passive="hold" @touchmove.passive="hold"
  >
    <p
      v-for="(l, i) in lyrics.lines" :key="`${l.time}-${i}`" :data-line="i" :aria-current="i === active || undefined"
      class="min-h-6 whitespace-pre-line break-words py-1 text-sm leading-5 transition-colors"
      :class="i === active ? 'font-semibold text-brand-600' : lyrics.synced ? 'text-[var(--text-muted)]' : ''"
    >{{ l.text }}</p>
  </div>
</template>
