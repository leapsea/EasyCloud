import { onScopeDispose, ref } from 'vue'

// Safari（含 iOS 上的所有浏览器）每次跳转都会清空并重建视频画面队列。实测全屏播放时
// 密集跳转后，macOS 的显示管线可能停止响应，整机随之卡死。网页无法修复系统问题，
// 只能降低跳转频率：上一次完成后留出间隔，让新画面先稳定显示。
const IS_WEBKIT = typeof navigator !== 'undefined' && navigator.vendor.startsWith('Apple')
const SETTLE_MS = IS_WEBKIT ? 250 : 0
// 断网等情况下 seeked 可能迟迟不来；超过该时间允许改跳到新目标，避免操作一直无响应。
const STALL_MS = 8000

/**
 * 合并媒体跳转：同一时刻最多执行一次，期间的新请求只保留最新目标。
 * 空闲时立即执行，因此单次操作没有延迟；连续操作的最终位置与逐次跳转相同。
 * 使用方需在媒体元素的 seeked 事件中调用 settled，并在更换媒体时调用 reset。
 */
export function useSeek(media: () => HTMLMediaElement | undefined) {
  /** 尚未执行的目标时间；不为 null 时界面应显示它，而不是元素的当前时间。 */
  const pending = ref<number | null>(null)
  let issuedAt = -Infinity
  let settledAt = -Infinity
  let timer: ReturnType<typeof setTimeout> | undefined

  function flush() {
    clearTimeout(timer)
    const m = media()
    if (pending.value === null || !m) return
    const now = performance.now()
    // seeking 也涵盖系统媒体控件、循环播放等并非由这里发起的跳转。
    const wait = m.seeking ? issuedAt + STALL_MS - now : settledAt + SETTLE_MS - now
    if (wait > 0) { timer = setTimeout(flush, wait); return }
    const to = pending.value
    pending.value = null
    issuedAt = now
    m.currentTime = to
  }
  /** 跳转到指定时间（秒）。 */
  function to(time: number) { pending.value = time; flush() }
  /** 最终会到达的时间，相对跳转以此为基准，连按的步长才会累加。 */
  function target() { return pending.value ?? media()?.currentTime ?? 0 }
  /** 媒体元素触发 seeked 时调用。 */
  function settled() { settledAt = performance.now(); flush() }
  /** 放弃未执行的跳转（更换媒体或卸载时）。 */
  function reset() {
    clearTimeout(timer)
    pending.value = null
    issuedAt = settledAt = -Infinity
  }
  onScopeDispose(reset)

  return { pending, to, target, settled, reset }
}
