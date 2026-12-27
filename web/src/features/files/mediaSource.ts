import { shallowRef } from 'vue'
import { filesApi, type FileEntry, type Tracks, type TranscodeInfo } from '@/api/files'

/**
 * Where the app-wide players (GlobalAudio / GlobalVideo) read media from.
 * Signed in it is the user's files; the public share page swaps in the share's
 * own URLs, so both places use the same players.
 */
export interface MediaSource {
  /** Prefix for per-file state kept in localStorage (resume positions). */
  key: string
  url: (path: string, inline?: boolean) => string
  /** Folder listing, used to find lyrics next to a track. */
  list: (dir: string) => Promise<FileEntry[]>
  /** Server-side playback analysis and fixed stream; absent where not offered. */
  playback?: (path: string) => Promise<{ fixed: boolean; reasons: string[] }>
  streamUrl?: (path: string) => string
  /** Live transcoding for videos the browser cannot decode; not offered on public shares (anonymous CPU load). */
  live?: { info: (path: string) => Promise<TranscodeInfo>; url: (path: string, audio?: number) => string }
  /** 音轨与字幕轨列表，以及某条字幕的 WebVTT 地址。 */
  tracks?: { list: (path: string) => Promise<Tracks>; subtitleUrl: (path: string, track: number) => string }
}

const tabId = Math.random().toString(36).slice(2)
export const appSource: MediaSource = {
  key: '',
  url: (path, inline) => filesApi.downloadUrl(path, inline),
  list: async (dir) => (await filesApi.list(dir)).entries,
  playback: (path) => filesApi.playback(path),
  streamUrl: (path) => filesApi.streamUrl(path),
  live: { info: (path) => filesApi.transcodeInfo(path), url: (path, audio) => filesApi.hlsUrl(path, tabId, audio) },
  tracks: { list: (path) => filesApi.tracks(path), subtitleUrl: (path, track) => filesApi.subtitleUrl(path, track) },
}

export const mediaSource = shallowRef<MediaSource>(appSource)
