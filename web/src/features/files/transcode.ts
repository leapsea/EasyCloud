import { shallowRef } from 'vue'
import type { FileEntry, MediaSourceInfo } from '@/api/files'
import { mediaKind } from '@/components/fileKinds'

/** 正在设置转码参数的视频；对话框挂在应用层（App.vue），文件列表和播放器都能打开。 */
export const transcodeTarget = shallowRef<FileEntry[]>([])
export const videosOf = (es: FileEntry[]) => es.filter((e) => !e.isDir && mediaKind(e.mime) === 'video')
export const openTranscode = (es: FileEntry[]) => { transcodeTarget.value = videosOf(es) }

const AUDIO_OK = new Set(['aac', 'mp3', 'opus', 'vorbis', 'flac'])
// 需要问浏览器的编码：能否播放取决于系统解码器。
const VIDEO_PROBE: Record<string, (tenBit: boolean) => string> = {
  hevc: (ten) => (ten ? 'video/mp4; codecs="hvc1.2.4.L120.B0"' : 'video/mp4; codecs="hvc1.1.6.L120.B0"'),
  av1: (ten) => (ten ? 'video/mp4; codecs="av01.0.08M.10"' : 'video/mp4; codecs="av01.0.08M.08"'),
  vp9: (ten) => (ten ? 'video/webm; codecs="vp09.02.40.10"' : 'video/webm; codecs="vp9"'),
  vp8: () => 'video/webm; codecs="vp8"',
}
const AUDIO_PROBE: Record<string, string> = { ac3: 'audio/mp4; codecs="ac-3"', eac3: 'audio/mp4; codecs="ec-3"' }

/**
 * 浏览器能否解码该视频的画面和声音。只判断编码：音轨不支持时浏览器往往不报错而是静音播放，
 * 等不到 error 事件，必须事先判断；容器不支持则会报错，由播放器在出错后改用实时转码。
 */
export function decodable(s: MediaSourceInfo): boolean {
  const can = (type: string) => document.createElement('video').canPlayType(type) !== ''
  const ten = /1[02](le|be)$/.test(s.pixFmt)
  const video = s.videoCodec === 'h264' ? /^(yuvj?420p|nv12)$/.test(s.pixFmt) : !!VIDEO_PROBE[s.videoCodec] && can(VIDEO_PROBE[s.videoCodec](ten))
  const a = s.audioCodec
  return video && (!a || AUDIO_OK.has(a) || a.startsWith('pcm_') || (!!AUDIO_PROBE[a] && can(AUDIO_PROBE[a])))
}
