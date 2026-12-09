import { computed, onBeforeUnmount, ref, watch, watchEffect, type Ref } from 'vue'
import { useElementSize, useWindowSize } from '@vueuse/core'

const MARGIN = 8    // 与窗口边缘的最小距离
const THRESHOLD = 4 // 位移超过该值才算拖拽，否则仍是普通点击

// 以右下角为基准记录位置，窗口缩放时播放器仍贴着原来的角落。
// 音乐与影片共用，列表切换媒体类型时播放器留在原处。
const pos = ref({ right: 16, bottom: 16 })

/** 当前显示中的迷你播放器在视口中的位置（px）；没有迷你播放器时为 null。供其他浮层避让。 */
export const miniRect = ref<{ left: number; right: number; top: number; bottom: number } | null>(null)
let rectOwner: object | null = null

/**
 * 迷你播放器拖拽（鼠标与触屏）。按钮、进度条以及标记 data-no-drag 的区域保持原有操作。
 * 显示位置由 pos 结合窗口和播放器尺寸约束得出，因此窗口变小或换成更大的播放器时也不会跑出屏幕。
 */
export function useMiniDrag(el: Ref<HTMLElement | undefined>, enabled: () => boolean) {
  const { width, height } = useElementSize(el, undefined, { box: 'border-box' })
  const { width: vw, height: vh } = useWindowSize({ includeScrollbar: false })
  const dragging = ref(false)
  // ResizeObserver 要到下一帧才通知；切到迷你状态后立即测量，避免按展开时的大尺寸定位。
  watch([el, enabled], ([box, on]) => {
    if (box && on) { width.value = box.offsetWidth; height.value = box.offsetHeight }
  }, { flush: 'post' })

  const clamp = (v: number, room: number) => Math.max(MARGIN, Math.min(v, room - MARGIN))
  const place = (p: { right: number; bottom: number }) => ({
    right: clamp(p.right, vw.value - width.value),
    bottom: clamp(p.bottom, vh.value - height.value),
  })
  const placed = computed(() => place(pos.value))
  const style = computed(() => ({ right: `${placed.value.right}px`, bottom: `${placed.value.bottom}px` }))
  /** 播放器上方的剩余空间，用于决定浮层向上还是向下展开。 */
  const spaceAbove = computed(() => vh.value - placed.value.bottom - height.value)

  // 音乐和影片各有一个实例，只由正在显示迷你状态的那个发布位置。
  const owner = {}
  const release = () => { if (rectOwner === owner) { rectOwner = null; miniRect.value = null } }
  watchEffect(() => {
    if (enabled() && el.value && width.value > 0) {
      const { right, bottom } = placed.value
      rectOwner = owner
      miniRect.value = { left: vw.value - right - width.value, right: vw.value - right, top: vh.value - bottom - height.value, bottom: vh.value - bottom }
    } else release()
  })

  let stop: (() => void) | undefined
  function onPointerDown(e: PointerEvent) {
    const box = el.value
    if (!box || !enabled() || !e.isPrimary || e.button !== 0) return
    if ((e.target as Element).closest('button, a, input, [role="slider"], [data-no-drag]')) return
    stop?.()
    const from = { ...placed.value, x: e.clientX, y: e.clientY }
    const move = (ev: PointerEvent) => {
      if (ev.pointerId !== e.pointerId) return
      if (!enabled()) { stop?.(); return }
      const dx = ev.clientX - from.x, dy = ev.clientY - from.y
      if (!dragging.value) {
        if (Math.hypot(dx, dy) < THRESHOLD) return
        dragging.value = true
        box.setPointerCapture(e.pointerId) // 指针移出窗口时继续跟随
      }
      pos.value = place({ right: from.right - dx, bottom: from.bottom - dy })
    }
    const end = (ev: PointerEvent) => {
      if (ev.pointerId !== e.pointerId) return
      // 松手后浏览器还会派发 click，拦下它，避免拖动影片时误触播放/暂停。
      if (dragging.value && ev.type === 'pointerup') {
        const swallow = (c: Event) => { c.stopPropagation(); c.preventDefault() }
        window.addEventListener('click', swallow, { capture: true, once: true })
        setTimeout(() => window.removeEventListener('click', swallow, true))
      }
      stop?.()
    }
    stop = () => {
      window.removeEventListener('pointermove', move)
      window.removeEventListener('pointerup', end)
      window.removeEventListener('pointercancel', end)
      dragging.value = false
      stop = undefined
    }
    window.addEventListener('pointermove', move)
    window.addEventListener('pointerup', end)
    window.addEventListener('pointercancel', end)
  }
  onBeforeUnmount(() => { stop?.(); release() })

  return { style, dragging, spaceAbove, onPointerDown }
}
