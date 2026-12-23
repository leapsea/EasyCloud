import { ref, watch } from 'vue'
import type { FileEntry } from '@/api/files'
import { mediaSource } from './mediaSource'
import { parentPath } from '@/components/format'

export interface LyricLine { time: number; text: string }
/** synced 为 false 时是没有时间轴的纯文本歌词，只展示、不跟随播放。 */
export interface Lyrics { synced: boolean; lines: LyricLine[] }

// 同一首歌存在多种字幕时的优先级。
const EXTS = ['lrc', 'srt', 'vtt']
const MAX_BYTES = 2 * 1024 * 1024 // 超过此大小的不是正常的歌词文件

/**
 * 在同目录条目中挑选歌词文件，匹配时忽略大小写：
 * song.lrc / song.mp3.lrc 优先，其次是带语言后缀的 song.zh-CN.lrc。
 */
export function pickLyricFile(name: string, entries: FileEntry[]): FileEntry | null {
  const full = name.toLowerCase()
  const stem = full.replace(/\.[^.]+$/, '')
  let best: FileEntry | null = null
  let bestScore = Infinity
  for (const e of entries) {
    const m = /^(.+)\.([^.]+)$/.exec(e.name.toLowerCase())
    const ext = m ? EXTS.indexOf(m[2]) : -1
    if (!m || ext < 0 || e.isDir || e.size > MAX_BYTES) continue
    const base = m[1]
    const tagged = base.startsWith(stem + '.') && /^[a-z]{2,3}(-[a-z0-9]+)?$/.test(base.slice(stem.length + 1))
    const rank = base === stem ? 0 : base === full ? 1 : tagged ? 2 : -1
    if (rank < 0) continue
    const score = rank * EXTS.length + ext
    if (score < bestScore) { best = e; bestScore = score }
  }
  return best
}

/** 解码歌词：识别 BOM，其次 UTF-8；不是合法 UTF-8 时按 GB18030（中文 LRC 的常见编码）。 */
export function decodeLyrics(buf: ArrayBuffer): string {
  const b = new Uint8Array(buf)
  if (b[0] === 0xff && b[1] === 0xfe) return new TextDecoder('utf-16le').decode(b)
  if (b[0] === 0xfe && b[1] === 0xff) return new TextDecoder('utf-16be').decode(b)
  try { return new TextDecoder('utf-8', { fatal: true }).decode(b) } catch { return new TextDecoder('gb18030').decode(b) }
}

// 按时间排序；同一时间的多行（原文 + 译文）合并成一句。
function toSynced(lines: LyricLine[]): Lyrics {
  const out: LyricLine[] = []
  for (const l of [...lines].sort((a, b) => a.time - b.time)) {
    const last = out[out.length - 1]
    if (last && last.time === l.time) last.text = [last.text, l.text].filter(Boolean).join('\n')
    else out.push({ ...l })
  }
  return { synced: true, lines: out }
}

function parseLrc(text: string): Lyrics {
  const timed: LyricLine[] = []
  const plain: string[] = []
  let offset = 0 // 秒；LRC 约定正值表示歌词提前显示
  for (const raw of text.split(/\r\n|\r|\n/)) {
    const line = raw.trim()
    const off = /^\[offset:\s*([+-]?\d+)\s*\]$/i.exec(line)
    if (off) { offset = Number(off[1]) / 1000; continue }
    if (/^\[[a-z#]+:.*\]$/i.test(line)) continue // [ti:] [ar:] 等元数据
    const tags = /^(?:\[\d+:\d{1,2}(?:[.:]\d{1,3})?\]\s*)+/.exec(line)
    if (!tags) { if (line) plain.push(line); continue }
    // 增强 LRC 的逐字时间戳只影响逐字高亮，展示时去掉。
    const body = line.slice(tags[0].length).replace(/<\d+:\d{1,2}(?:[.:]\d{1,3})?>/g, '').trim()
    for (const m of tags[0].matchAll(/\[(\d+):(\d{1,2})(?:[.:](\d{1,3}))?\]/g)) {
      timed.push({ time: Number(m[1]) * 60 + Number(m[2]) + Number(`0.${m[3] ?? 0}`), text: body })
    }
  }
  if (!timed.length) return { synced: false, lines: plain.map((t) => ({ time: 0, text: t })) }
  return toSynced(timed.map((l) => ({ ...l, time: Math.max(0, l.time - offset) })))
}

// SRT 与 WebVTT 结构相同：时间行之后是文本，直到空行；VTT 可省略小时。
function parseCues(text: string): Lyrics {
  const out: LyricLine[] = []
  for (const block of text.replace(/\r\n?/g, '\n').split(/\n[ \t]*\n/)) {
    const rows = block.split('\n')
    const at = rows.findIndex((r) => r.includes('-->'))
    const m = at < 0 ? null : /(?:(\d+):)?(\d{1,2}):(\d{1,2})[.,](\d{1,3})\s*-->/.exec(rows[at])
    if (!m) continue
    const body = rows.slice(at + 1).map((r) => r.replace(/<[^>]*>|\{\\[^}]*\}/g, '').trim()).filter(Boolean).join('\n')
    if (body) out.push({ time: Number(m[1] ?? 0) * 3600 + Number(m[2]) * 60 + Number(m[3]) + Number(`0.${m[4]}`), text: body })
  }
  return toSynced(out)
}

/** 解析歌词文本；没有可展示的文字时返回 null。 */
export function parseLyrics(name: string, text: string): Lyrics | null {
  const body = text.replace(/^﻿/, '')
  const r = /\.lrc$/i.test(name) ? parseLrc(body) : parseCues(body)
  return r.lines.some((l) => l.text) ? r : null
}

/**
 * 加载当前音乐的同名歌词。先列目录再下载命中的文件，而不是逐个试探文件名：
 * 下载接口会写审计日志，试探会产生大量无效请求。
 * 歌词是附加内容，任何失败都按“没有歌词”处理，不影响播放。
 */
export function useLyrics(track: () => FileEntry | null) {
  const lyrics = ref<Lyrics | null>(null)
  const loading = ref(false)
  watch(() => track()?.path, async (path, _old, onCleanup) => {
    const ctl = new AbortController()
    onCleanup(() => ctl.abort()) // 快速切歌时，旧请求不能覆盖新歌词
    lyrics.value = null
    loading.value = !!path
    const e = track()
    if (!e) return
    let found: Lyrics | null = null
    try {
      const src = mediaSource.value
      const entries = await src.list(parentPath(e.path))
      const file = pickLyricFile(e.name, entries)
      if (file && !ctl.signal.aborted) {
        const res = await fetch(src.url(file.path, true), { credentials: 'same-origin', signal: ctl.signal })
        if (res.ok) found = parseLyrics(file.name, decodeLyrics(await res.arrayBuffer()))
      }
    } catch { /* 视为没有歌词 */ }
    if (ctl.signal.aborted) return
    lyrics.value = found
    loading.value = false
  }, { immediate: true })
  return { lyrics, loading }
}
