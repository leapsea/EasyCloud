import { computed, ref, watch, type ComponentPublicInstance } from 'vue'
import type { Track } from '@/api/files'
import { mediaSource } from './mediaSource'
import { pickByLanguage } from './subtitlePick'

/** 与服务器一致的默认音轨：第一条英语正片音轨，没有时取第一条。 */
export function preferredAudio(tracks: Track[]): number {
  return Math.max(0, tracks.findIndex((t) => t.language?.split(/[-_]/)[0] === 'en' && !/commentary/i.test(t.title ?? '')))
}

/** 轨道在菜单里的名称：原片标题优先，否则用当前界面语言的语种名。 */
export function trackLabel(t: Track, i: number): string {
  if (t.title) return t.language ? `${languageName(t.language)} · ${t.title}` : t.title
  return t.language ? languageName(t.language) : `#${i + 1}`
}

function languageName(code: string): string {
  try {
    return new Intl.DisplayNames([document.documentElement.lang || navigator.language], { type: 'language' }).of(code) ?? code
  } catch { return code } // 非标准代码
}

const PREF_KEY = 'ec.player.sub'
// 只记语言；旧版本存下的 {"off":true} 没有语言字段，读到时等同于没有偏好。
type Pref = { language?: string; title?: string }
function readPref(): Pref | null {
  try { return JSON.parse(localStorage.getItem(PREF_KEY) ?? 'null') } catch { return null }
}

/**
 * 一个视频的字幕与音轨：列出音轨和文本字幕，记录当前选择。
 * 默认打开浏览器语言的字幕；remember 为真时手动选择过的语言优先。“关闭”只对当前视频生效。
 */
export function useSubtitles(path: () => string, o: { remember?: boolean } = {}) {
  const list = ref<Track[]>([])
  const audio = ref<Track[]>([])
  const graphic = ref(0) // 图形字幕的数量，浏览器无法显示
  const selected = ref<number>() // 流序号
  const loading = ref(false)
  const error = ref(false)
  let seq = 0
  let loaded: Promise<void> = Promise.resolve()

  watch(path, (p) => { loaded = load(p) }, { immediate: true })

  async function load(p: string) {
    const my = ++seq
    list.value = []; audio.value = []; graphic.value = 0; selected.value = undefined; loading.value = false; error.value = false
    const api = mediaSource.value.tracks
    if (!p || !api) return
    const r = await api.list(p).catch(() => null) // 服务器没有 ffmpeg 时不提供字幕
    if (my !== seq || !r) return
    audio.value = r.audio
    list.value = r.subtitles.filter((s) => s.text)
    graphic.value = r.subtitles.length - list.value.length
    if (o.remember) choose(preferred()?.index, false)
    else selected.value = byBrowser()?.index
  }

  const byBrowser = () => pickByLanguage(list.value, navigator.languages)

  function preferred(): Track | undefined {
    const pref = readPref()
    // 记住关闭的写法：if (pref && 'off' in pref) return undefined
    const same = pref && (list.value.find((s) => s.language === pref.language && s.title === pref.title)
      ?? (pref.language ? pickByLanguage(list.value, [pref.language]) : undefined))
    // 跟随文件默认标记的写法：return same ?? list.value.find((s) => s.default)
    return same ?? byBrowser()
  }

  function choose(index: number | undefined, save = true) {
    selected.value = index
    loading.value = index !== undefined
    error.value = false
    if (!save) return
    const t = list.value.find((s) => s.index === index)
    if (!t) return // 关闭不记忆，也不覆盖之前选过的语言
    const pref: Pref = { language: t.language, title: t.title }
    try { localStorage.setItem(PREF_KEY, JSON.stringify(pref)) } catch { /* private mode */ }
  }

  /** 挂载 <track> 后显示它，并关掉浏览器自带识别出的内嵌字幕，避免叠在一起。 */
  function attach(el: Element | ComponentPublicInstance | null) {
    if (!(el instanceof HTMLTrackElement)) return
    const video = el.parentElement as HTMLVideoElement | null
    for (const t of Array.from(video?.textTracks ?? [])) t.mode = t === el.track ? 'showing' : 'disabled'
    el.track.mode = 'showing'
  }

  return {
    /** 当前视频的轨道列表到达（或确认拿不到）时完成。 */
    ready: () => loaded,
    list, audio, graphic, selected, loading, error, choose, attach,
    current: computed(() => list.value.find((s) => s.index === selected.value)),
    url: (index: number) => mediaSource.value.tracks!.subtitleUrl(path(), index),
    loaded: () => { loading.value = false },
    failed: () => { loading.value = false; error.value = true },
  }
}
