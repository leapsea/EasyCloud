<script setup lang="ts">
import { ChevronLeft, ChevronRight, Download, FlipHorizontal2, RotateCcw, RotateCw, Scan, X, ZoomIn, ZoomOut } from 'lucide-vue-next'
import { computed, onBeforeUnmount, onMounted, reactive, ref, watch } from 'vue'
import { useResizeObserver } from '@vueuse/core'
import { filesApi, type FileEntry } from '@/api/files'
import { formatSize } from '@/components/format'

const props = defineProps<{ images: FileEntry[]; start: number | null }>()
const emit = defineEmits<{ close: []; download: [e: FileEntry] }>()
const idx = ref(0)
const original = ref(false)
const loaded = ref(false)
const THUMB = 1024 // longest side of the preview image the server renders
watch(() => props.start, (s) => { if (s !== null) { idx.value = s; original.value = false } }, { immediate: true })
const cur = computed(() => (props.start === null ? null : props.images[idx.value]))
const src = computed(() => {
  const e = cur.value
  if (!e) return ''
  return original.value || !e.thumb ? filesApi.downloadUrl(e.path, true) : `/api/files/thumb?size=${THUMB}&path=${encodeURIComponent(e.path)}`
})

// ---- geometry ----
// The image is laid out at its "fit" box (whole image visible, never enlarged
// past its real size) and every zoom, pan, rotation and flip is one CSS
// transform on top. The box is computed from the original's dimensions, so
// switching between the preview and the original does not move the image.
const stage = ref<HTMLElement>()
const box = reactive({ w: 0, h: 0 })      // stage size
const natural = reactive({ w: 0, h: 0 })  // original pixel size (from the listing, else the loaded image)
const view = reactive({ scale: 1, x: 0, y: 0, rot: 0, flip: false })
useResizeObserver(stage, ([e]) => { box.w = e.contentRect.width; box.h = e.contentRect.height })

const rotated = computed(() => view.rot % 180 !== 0)
// Untransformed size of the image element: the original fitted into the stage.
const base = computed(() => {
  const { w, h } = natural
  if (!w || !h || !box.w || !box.h) return { w: 0, h: 0 }
  const k = Math.min(1, box.w / w, box.h / h)
  return { w: w * k, h: h * k }
})
// The scale at which the (possibly rotated) image fits the stage.
const fitScale = computed(() => {
  const { w, h } = base.value
  if (!w || !rotated.value) return 1
  return Math.min(1, box.w / h, box.h / w)
})
const actualScale = computed(() => (base.value.w ? natural.w / base.value.w : 1)) // 1 image pixel = 1 CSS pixel
const percent = computed(() => Math.round((view.scale / actualScale.value) * 100))
const minScale = computed(() => Math.min(fitScale.value, actualScale.value) * 0.2)
const maxScale = computed(() => Math.max(fitScale.value * 4, actualScale.value * 8))
const zoomed = computed(() => view.scale > fitScale.value + 1e-3)

function resetView() {
  view.scale = fitScale.value
  view.x = view.y = 0
}
watch(cur, (e) => {
  loaded.value = false
  natural.w = e?.width ?? 0
  natural.h = e?.height ?? 0
  view.rot = 0
  view.flip = false
  view.scale = 1
  view.x = view.y = 0
})
function onLoad(ev: Event) {
  const img = ev.target as HTMLImageElement
  // Dimensions missing from the listing: take them from the image. A preview
  // gives the right aspect ratio but too few pixels, so the original, once it
  // loads, replaces them (keeping the on-screen size the same).
  if (!cur.value?.width && (!natural.w || original.value) && img.naturalWidth !== natural.w) {
    const shown = base.value.w * view.scale
    natural.w = img.naturalWidth
    natural.h = img.naturalHeight
    if (shown && base.value.w) view.scale = shown / base.value.w
  }
  loaded.value = true
}

// Zoom to `next` keeping the stage point (px, py) — relative to the centre — still.
function zoomTo(next: number, px = 0, py = 0) {
  next = Math.min(maxScale.value, Math.max(minScale.value, next))
  const k = next / view.scale
  view.x = px - (px - view.x) * k
  view.y = py - (py - view.y) * k
  view.scale = next
  if (next <= fitScale.value + 1e-3) { view.x = view.y = 0 }
}
const zoomBy = (f: number) => zoomTo(view.scale * f)
const actualSize = () => { zoomTo(actualScale.value); view.x = view.y = 0 }
function rotate(d: number) {
  const wasFit = !zoomed.value
  if (view.flip) d = -d // mirrored, so turning the other way looks like the button says
  view.rot = (view.rot + d + 360) % 360
  if (wasFit) resetView()
}

// Beyond the preview's resolution, switch to the original so zooming in
// shows real detail instead of a blurred thumbnail.
watch(() => view.scale, (s) => {
  const e = cur.value
  if (!e?.thumb || original.value) return
  const shownPx = Math.max(base.value.w, base.value.h) * s * (window.devicePixelRatio || 1)
  if (shownPx > THUMB * 1.05) original.value = true
})

function stagePoint(ev: { clientX: number; clientY: number }) {
  const r = stage.value!.getBoundingClientRect()
  return { x: ev.clientX - r.left - r.width / 2, y: ev.clientY - r.top - r.height / 2 }
}
function onWheel(ev: WheelEvent) {
  ev.preventDefault()
  const p = stagePoint(ev)
  // Trackpad pinch arrives as ctrl+wheel with small deltas; a mouse wheel notch is ~100.
  const f = Math.exp(-ev.deltaY * (ev.ctrlKey ? 0.01 : 0.002))
  zoomTo(view.scale * f, p.x, p.y)
}
function onDblClick(ev: MouseEvent) {
  const p = stagePoint(ev)
  if (zoomed.value) resetView()
  else zoomTo(Math.max(actualScale.value, fitScale.value * 2), p.x, p.y)
}

// Drag to pan (when zoomed), two fingers to pinch.
const pointers = new Map<number, { x: number; y: number }>()
let moved = false
let pinch: { dist: number; scale: number } | null = null
function onPointerDown(ev: PointerEvent) {
  if (ev.button !== 0 || (ev.target as HTMLElement).closest('button')) return
  pointers.set(ev.pointerId, { x: ev.clientX, y: ev.clientY })
  stage.value?.setPointerCapture(ev.pointerId)
  moved = false
  if (pointers.size === 2) {
    const [a, b] = [...pointers.values()]
    pinch = { dist: Math.hypot(a.x - b.x, a.y - b.y), scale: view.scale }
  }
}
function onPointerMove(ev: PointerEvent) {
  const prev = pointers.get(ev.pointerId)
  if (!prev) return
  const dx = ev.clientX - prev.x, dy = ev.clientY - prev.y
  pointers.set(ev.pointerId, { x: ev.clientX, y: ev.clientY })
  if (Math.abs(dx) + Math.abs(dy) > 2) moved = true
  if (pinch && pointers.size === 2) {
    const [a, b] = [...pointers.values()]
    const mid = stagePoint({ clientX: (a.x + b.x) / 2, clientY: (a.y + b.y) / 2 })
    zoomTo(pinch.scale * (Math.hypot(a.x - b.x, a.y - b.y) / pinch.dist), mid.x, mid.y)
  } else if (zoomed.value) {
    view.x += dx
    view.y += dy
  }
}
function onPointerUp(ev: PointerEvent) {
  pointers.delete(ev.pointerId)
  if (pointers.size < 2) pinch = null
}
// A click on the empty backdrop closes, unless it ended a drag.
function onStageClick(ev: MouseEvent) {
  if (!moved && ev.target === stage.value && !zoomed.value) emit('close')
}

function go(d: number) {
  if (!props.images.length) return
  idx.value = (idx.value + d + props.images.length) % props.images.length
  original.value = false
}
function onKey(e: KeyboardEvent) {
  if (props.start === null || e.metaKey || e.ctrlKey || e.altKey) return
  if (e.key === 'ArrowRight') go(1)
  else if (e.key === 'ArrowLeft') go(-1)
  else if (e.key === 'Escape') emit('close')
  else if (e.key === '+' || e.key === '=') zoomBy(1.25)
  else if (e.key === '-') zoomBy(0.8)
  else if (e.key === '0') resetView()
  else if (e.key === '1') actualSize()
  else if (e.key === 'r') rotate(90)
  else if (e.key === 'R') rotate(-90)
  else return
  e.preventDefault()
}
onMounted(() => window.addEventListener('keydown', onKey))
onBeforeUnmount(() => window.removeEventListener('keydown', onKey))
// Preload neighbours for instant paging.
watch(cur, () => {
  for (const d of [1, -1]) {
    const n = props.images[(idx.value + d + props.images.length) % props.images.length]
    if (n?.thumb) new Image().src = `/api/files/thumb?size=${THUMB}&path=${encodeURIComponent(n.path)}`
  }
})

const imgStyle = computed(() => ({
  width: base.value.w ? `${base.value.w}px` : undefined,
  height: base.value.h ? `${base.value.h}px` : undefined,
  // The flip comes before the rotation so it is always left-right on screen.
  transform: `translate(${view.x}px, ${view.y}px) scaleX(${view.flip ? -1 : 1}) rotate(${view.rot}deg) scale(${view.scale})`,
}))
</script>

<template>
  <Teleport to="body">
    <Transition name="fade">
      <div v-if="cur" class="fixed inset-0 z-50 bg-black/90 text-white" role="dialog" aria-modal="true" :aria-label="cur.name">
        <!-- Floats over the image (which uses the whole screen); only its controls take clicks. -->
        <header class="pointer-events-none absolute inset-x-0 top-0 z-10 flex items-center gap-3 bg-gradient-to-b from-black/70 to-transparent px-4 pb-8 pt-3 text-sm [&_button]:pointer-events-auto">
          <span class="min-w-0 flex-1 truncate">{{ cur.name }}</span>
          <span class="text-white/60 tabular-nums">{{ idx + 1 }} / {{ images.length }}</span>
          <span v-if="cur.width" class="hidden text-white/60 sm:inline">{{ cur.width }}×{{ cur.height }} · {{ formatSize(cur.size) }}</span>
          <button v-if="cur.thumb" class="rounded px-2 py-1 hover:bg-white/10" @click="original = !original">{{ original ? $t('lightbox.preview') : $t('lightbox.original') }}</button>
          <button class="inline-flex items-center gap-1 rounded px-2 py-1 hover:bg-white/10" @click="emit('download', cur)"><Download class="h-4 w-4" />{{ $t('common.download') }}</button>
          <button class="rounded px-2 py-1 hover:bg-white/10" :aria-label="$t('common.close')" @click="emit('close')"><X class="h-5 w-5" /></button>
        </header>
        <div
          ref="stage"
          class="absolute inset-0 flex touch-none select-none items-center justify-center overflow-hidden"
          :class="zoomed ? 'cursor-grab active:cursor-grabbing' : ''"
          @click="onStageClick" @dblclick="onDblClick" @wheel="onWheel"
          @pointerdown="onPointerDown" @pointermove="onPointerMove" @pointerup="onPointerUp" @pointercancel="onPointerUp"
        >
          <img
            :src="src" :alt="cur.name" draggable="false"
            class="max-w-none shrink-0 transition-opacity duration-200" :class="[loaded ? 'opacity-100' : 'opacity-0', !base.w && 'max-h-full max-w-full object-contain']"
            :style="imgStyle" @load="onLoad"
          />
          <span v-if="!loaded" class="pointer-events-none absolute text-white/50">{{ $t('common.loading') }}</span>
          <button v-if="images.length > 1" class="absolute left-2 top-1/2 -translate-y-1/2 rounded-full bg-white/10 p-2.5 backdrop-blur hover:bg-white/20" :aria-label="$t('lightbox.prev')" @click="go(-1)"><ChevronLeft class="h-6 w-6" /></button>
          <button v-if="images.length > 1" class="absolute right-2 top-1/2 -translate-y-1/2 rounded-full bg-white/10 p-2.5 backdrop-blur hover:bg-white/20" :aria-label="$t('lightbox.next')" @click="go(1)"><ChevronRight class="h-6 w-6" /></button>

          <!-- Toolbar -->
          <div class="absolute bottom-4 left-1/2 flex -translate-x-1/2 items-center gap-0.5 rounded-full bg-black/60 px-2 py-1 text-sm shadow-lg ring-1 ring-white/10 backdrop-blur" role="toolbar" :aria-label="$t('lightbox.tools')">
            <button class="lb-tool" :title="`${$t('lightbox.zoomOut')} (-)`" :aria-label="$t('lightbox.zoomOut')" :disabled="view.scale <= minScale + 1e-6" @click="zoomBy(0.8)"><ZoomOut class="h-4 w-4" /></button>
            <button class="lb-tool w-14 tabular-nums" :title="`${$t('lightbox.fit')} (0)`" @click="resetView">{{ percent }}%</button>
            <button class="lb-tool" :title="`${$t('lightbox.zoomIn')} (+)`" :aria-label="$t('lightbox.zoomIn')" :disabled="view.scale >= maxScale - 1e-6" @click="zoomBy(1.25)"><ZoomIn class="h-4 w-4" /></button>
            <span class="mx-1 h-4 w-px bg-white/20" />
            <button class="lb-tool" :title="`${$t('lightbox.fit')} (0)`" :aria-label="$t('lightbox.fit')" @click="resetView"><Scan class="h-4 w-4" /></button>
            <button class="lb-tool px-2 text-xs font-medium" :title="`${$t('lightbox.actual')} (1)`" :aria-label="$t('lightbox.actual')" @click="actualSize">1:1</button>
            <span class="mx-1 h-4 w-px bg-white/20" />
            <button class="lb-tool" :title="`${$t('lightbox.rotateLeft')} (Shift+R)`" :aria-label="$t('lightbox.rotateLeft')" @click="rotate(-90)"><RotateCcw class="h-4 w-4" /></button>
            <button class="lb-tool" :title="`${$t('lightbox.rotateRight')} (R)`" :aria-label="$t('lightbox.rotateRight')" @click="rotate(90)"><RotateCw class="h-4 w-4" /></button>
            <button class="lb-tool" :class="view.flip && 'bg-white/15'" :title="$t('lightbox.flip')" :aria-label="$t('lightbox.flip')" :aria-pressed="view.flip" @click="view.flip = !view.flip"><FlipHorizontal2 class="h-4 w-4" /></button>
          </div>
        </div>
      </div>
    </Transition>
  </Teleport>
</template>

<style scoped>
.lb-tool { display: inline-flex; height: 2rem; min-width: 2rem; align-items: center; justify-content: center; border-radius: 9999px; color: rgb(255 255 255 / 0.85); }
.lb-tool:hover:not(:disabled) { background: rgb(255 255 255 / 0.12); color: white; }
.lb-tool:disabled { opacity: 0.35; cursor: default; }
</style>
