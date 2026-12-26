import type HlsType from 'hls.js'

/**
 * 用实时转码的多码率列表播放：hls.js 负责取分片，没有 MSE 的浏览器（iPhone）用系统播放器。
 * 清晰度由用户选择而不自动切换：每次切换都要让服务器从当前位置重新转码，自动来回切换反而更卡。
 */
export interface LiveLevel { id: number; height: number }
export type LiveError = 'busy' | 'network' | 'codec'
/** native：由系统播放器解码，错误只会出现在 <video> 的 error 事件里。 */
export interface LivePlayer { native: boolean; setLevel: (id: number) => void; destroy: () => void }

interface Options {
  start: number // 从第几秒开始，避免先转码片头再跳转
  prefer: number // 上次选择的档位；0 表示默认（不超过 1080p 的最高档）
  onLevels: (levels: LiveLevel[], current: number) => void
  onError: (e: LiveError) => void
}

const DEFAULT_MAX = 1080
const SEGMENT_WAIT = 90_000 // 与服务器等待一个分片的上限一致

export async function attachLive(video: HTMLVideoElement, url: string, o: Options): Promise<LivePlayer> {
  const Hls = (await import('hls.js/light')).default as typeof HlsType
  if (!Hls.isSupported()) {
    video.src = url
    return { native: true, setLevel: () => {}, destroy: () => {} }
  }
  const retry = { maxNumRetry: 5, retryDelayMs: 1000, maxRetryDelayMs: 8000 }
  const hls = new Hls({
    autoStartLoad: false,
    maxBufferLength: 60,
    fragLoadPolicy: { default: { maxTimeToFirstByteMs: SEGMENT_WAIT, maxLoadTimeMs: SEGMENT_WAIT * 2, timeoutRetry: { ...retry, maxNumRetry: 2 }, errorRetry: retry } },
  })
  let recovered = false
  const ids: number[] = []
  hls.on(Hls.Events.MANIFEST_PARSED, (_, data) => {
    // 地址形如 …/1080/index.m3u8，倒数第二段就是档位。
    const levels = data.levels.map((l) => ({ id: Number(l.url[0].split('/').at(-2)), height: l.height }))
    ids.push(...levels.map((l) => l.id))
    let at = ids.indexOf(o.prefer)
    if (at < 0) at = Math.max(0, ids.filter((id) => id <= DEFAULT_MAX).length - 1)
    hls.startLevel = at
    hls.loadLevel = at // 指定档位即关闭自动切换
    o.onLevels(levels, ids[at])
    hls.startLoad(o.start)
  })
  hls.on(Hls.Events.ERROR, (_, data) => {
    if (!data.fatal) return
    if (data.type === Hls.ErrorTypes.MEDIA_ERROR && !recovered) { recovered = true; hls.recoverMediaError(); return }
    const code = data.response?.code
    hls.destroy()
    o.onError(code === 503 ? 'busy' : data.type === Hls.ErrorTypes.NETWORK_ERROR && !code ? 'network' : 'codec')
  })
  hls.loadSource(url)
  hls.attachMedia(video)
  return {
    native: false,
    setLevel: (id) => { const i = ids.indexOf(id); if (i >= 0) hls.nextLevel = i },
    destroy: () => hls.destroy(),
  }
}
