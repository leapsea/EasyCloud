<script setup lang="ts">
import { computed, nextTick, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import {
  AudioLines, Airplay, Captions, Cast, Copy, Download, FileVideo, Keyboard, LoaderCircle, FileCog, Maximize, Maximize2, Minimize, Minus, PictureInPicture2,
  Check, ListVideo, Pause, Play, Repeat, RotateCcw, Save, SkipBack, SkipForward, Square, TriangleAlert, Volume1, Volume2, VolumeX, X,
} from 'lucide-vue-next'
import type { FileEntry } from '@/api/files'
import { mediaSource } from './mediaSource'
import { attachLive, type LiveLevel, type LivePlayer } from './liveHls'
import { decodable, openTranscode } from './transcode'
import { refDebounced } from '@vueuse/core'
import { useModalLayer } from '@/components/modalStack'
import { usePlayer } from '@/stores/player'
import { useTasks } from '@/stores/tasks'
import { useToast } from '@/stores/toast'
import { useMiniDrag } from './miniDrag'
import { useSeek } from './seek'
import { preferredAudio, trackLabel, useSubtitles } from './useSubtitles'
import PlaylistPanel from './PlaylistPanel.vue'

// Video viewer. The picture fills the window; the title bar and the control bar
// float over it and fade out when the pointer leaves or rests (a "clean screen").
// Menus render inline, never in a portal, so they still show in fullscreen.
const props = defineProps<{ entry: FileEntry | null }>()
const emit = defineEmits<{ close: []; download: [e: FileEntry] }>()
const { t } = useI18n()
const player = usePlayer()

const open = computed(() => !!props.entry)
// The server says whether a video needs a playback fix (e.g. B-frames without
// composition offsets, which browsers present out of order) and then streams a
// fixed virtual copy; the file itself is never changed. If the fixed stream
// fails for any reason, the player falls back to the original once.
const src = ref('')
const probing = ref(false)
const fixes = ref<string[]>([])
let probeSeq = 0
async function choose(path: string) {
  const seq = ++probeSeq
  probing.value = true; src.value = ''; fixes.value = []
  stopLive(); canLive.value = false
  audio.value = undefined; resumeAt = undefined; directOk = false; autoAudio = false
  const { playback, live: transcoder } = mediaSource.value
  // Either analysis may be unavailable (no ffmpeg, a public share): play the original then.
  const [fix, info] = await Promise.all([playback?.(path).catch(() => null), transcoder?.info(path).catch(() => null), subtitles.ready()])
  if (seq !== probeSeq) return
  canLive.value = !!info
  directOk = !info || decodable(info.source)
  if (info && !directOk) { probing.value = false; live.value = true; return }
  const fixed = !!fix?.fixed
  fixes.value = fix?.reasons ?? []
  // 默认音轨（英语）不在第一条时，原文件放出来的是别的语言，改由服务器转码。
  const want = preferredAudio(audioTracks.value)
  if (info && want > 0) {
    audio.value = audioTracks.value[want].index
    autoAudio = true
    probing.value = false; live.value = true
    return
  }
  src.value = fixed && mediaSource.value.streamUrl ? mediaSource.value.streamUrl(path) : mediaSource.value.url(path, true)
  probing.value = false
}
// 自动选的音轨转不出来（名额占满等）时退回原文件，宁可语言不对也要能播放。
function fallBack(): boolean {
  const path = props.entry?.path
  if (!autoAudio || !directOk || !path) return false
  autoAudio = false
  resumeAt = current.value || undefined
  stopLive()
  audio.value = undefined
  error.value = ''; waiting.value = true
  src.value = fixes.value.length && mediaSource.value.streamUrl ? mediaSource.value.streamUrl(path) : mediaSource.value.url(path, true)
  toast.info(t('player.audioFallback'), t('player.audioFallbackD'))
  return true
}

// ---------- audio tracks ----------
// 浏览器只播放第一条音轨且无法切换，选其他音轨时改用实时转码（只在能转码的场合提供）。
const audio = ref<number>() // 选中的流序号；undefined 表示第一条
let directOk = false // 原文件能否直接播放
let autoAudio = false // 当前的实时转码是为默认音轨自动开启的
let resumeAt: number | undefined // 切换音轨后接着放的位置
function setAudio(i: number) {
  menu.value = ''
  // 只有第一条音轨能直接播放原文件，其余都要指定给转码器。
  const next = i === 0 && directOk ? undefined : audioTracks.value[i].index
  const path = props.entry?.path
  if (i === audioAt.value || !path) return
  autoAudio = false // 手动选择的音轨失败时如实报错
  resumeAt = current.value
  savePosition()
  stopLive()
  audio.value = next
  error.value = ''; waiting.value = true; src.value = ''
  if (next === undefined && directOk) {
    const fixed = !!fixes.value.length && !!mediaSource.value.streamUrl
    src.value = fixed ? mediaSource.value.streamUrl!(path) : mediaSource.value.url(path, true)
  } else live.value = true
  flash(trackLabel(audioTracks.value[i], i))
}
// 正在播放的音轨：未指定时，直接播放是第一条，实时转码是服务器的默认（英语优先）。
const audioAt = computed(() => {
  if (audio.value !== undefined) return Math.max(0, audioTracks.value.findIndex((a) => a.index === audio.value))
  return live.value ? preferredAudio(audioTracks.value) : 0
})

// ---------- subtitles ----------
const subtitles = useSubtitles(() => props.entry?.path ?? '', { remember: true })
const audioTracks = computed(() => subtitles.audio.value)

// ---------- live transcoding ----------
// Codecs this browser cannot decode (HEVC, DTS, ...) and containers it rejects
// (many MKV) play through the server's transcoder instead; no file is written.
const canLive = ref(false) // the server can transcode this video
const live = ref(false)
const levels = ref<LiveLevel[]>([])
const quality = ref(0) // current level id (640, 1080, 1440)
const preferred = ref(0) // the user's last choice, remembered per browser
let livePlayer: LivePlayer | undefined
let liveSeq = 0
function stopLive() {
  liveSeq++
  livePlayer?.destroy()
  livePlayer = undefined
  live.value = false; levels.value = []
}
async function startLive(v: HTMLVideoElement, path: string) {
  const seq = ++liveSeq
  try {
    const p = await attachLive(v, mediaSource.value.live!.url(path, audio.value), {
      start: resumeAt ?? positions()[mediaSource.value.key + path] ?? 0, prefer: preferred.value,
      onLevels: (l, at) => { if (seq === liveSeq) { levels.value = l; quality.value = at } },
      onError: (e) => { if (seq === liveSeq && !fallBack()) { error.value = e; waiting.value = false } },
    })
    if (seq === liveSeq) livePlayer = p
    else p.destroy()
  } catch { if (seq === liveSeq && !fallBack()) { error.value = 'network'; waiting.value = false } } // the player chunk did not load
}
const levelName = (id: number) => (id === 1440 ? '2K' : `${id}p`)
function setQuality(id: number) {
  quality.value = id; preferred.value = id
  livePlayer?.setLevel(id)
  savePrefs()
  flash(levelName(id))
}
function convert() { if (props.entry) openTranscode([props.entry]) }

const fixTip = computed(() => fixes.value.map((r) => t(`player.fix.${r}`)).join(' '))

// Save the fixed version next to the original as "<name>-fix.<ext>" (a server
// task: the copy can be gigabytes; progress shows in the task panel).
const tasks = useTasks()
const toast = useToast()
// Save state per video path: 'saving' until the task ends, then 'saved'; a
// failed task clears it so the button can be used again.
const saveState = ref<Record<string, 'saving' | 'saved'>>({})
const offTask = tasks.onFinished((tk) => {
  const p = tk.kind === 'videofix' ? tk.params.sources[0] : ''
  if (!p || !saveState.value[p]) return
  if (tk.status === 'done') saveState.value = { ...saveState.value, [p]: 'saved' }
  else { const { [p]: _, ...rest } = saveState.value; saveState.value = rest }
})
onBeforeUnmount(offTask)
const saveLabel = computed(() => {
  const st = props.entry ? saveState.value[props.entry.path] : undefined
  return st === 'saving' ? t('player.saving') : st === 'saved' ? t('player.saved') : t('player.saveFixed')
})
const fixedName = computed(() => {
  const n = props.entry?.name ?? ''
  const dot = n.lastIndexOf('.')
  return dot > 0 ? `${n.slice(0, dot)}-fix${n.slice(dot)}` : `${n}-fix`
})
async function saveFixed() {
  const e = props.entry
  if (!e) return
  try {
    saveState.value = { ...saveState.value, [e.path]: 'saving' }
    await tasks.create('videofix', [e.path])
    toast.info(t('toast.videoSaving'), t('toast.videoSavingD', { name: fixedName.value }))
  } catch (err) {
    const { [e.path]: _, ...rest } = saveState.value
    saveState.value = rest
    toast.error(err)
  }
}

// Window states: centred, maximized (fills the viewport) or minimized (a small
// player in the corner without the backdrop, so the page stays usable). Only
// the frame's classes change between them: the <video> element is never
// recreated, so playback continues.
// Minimized is shared with the audio player, so moving to the next item keeps it.
const mini = computed({ get: () => player.minimized, set: (v) => { player.minimized = v } })
const titleId = 'video-player-title'
// Minimized, the picture itself is the drag handle (its controls still work).
const box = ref<HTMLElement>()
const { style: miniStyle, dragging: moving, onPointerDown: onDragStart } = useMiniDrag(box, () => mini.value)

const layer = useModalLayer() // only the full-size player is a modal layer
watch(() => open.value && !mini.value, (o) => (o ? layer.push() : layer.pop()), { immediate: true })
onBeforeUnmount(layer.pop)
const z = computed(() => 40 + Math.max(0, layer.depth.value) * 10)

const stage = ref<HTMLElement>()
const video = ref<HTMLVideoElement>()
const seeker = useSeek(() => video.value)
const bar = ref<HTMLElement>()

// ---------- playback state ----------
const paused = ref(true)
const waiting = ref(true)
const ended = ref(false)
// Every seek reports "waiting" for a moment. The spinner only appears when it
// lasts, so quick seeks do not keep adding and removing a layer over the video.
const SPINNER_DELAY = 300
const buffering = refDebounced(waiting, SPINNER_DELAY)
const current = ref(0)
const duration = ref(0)
const buffered = ref(0)
const volume = ref(1)
const muted = ref(false)
const rate = ref(1)
const error = ref<'codec' | 'network' | 'busy' | ''>('')
const errorText = computed(() => t({ codec: 'player.errorCodec', network: 'player.errorNetwork', busy: 'player.errorBusy' }[error.value || 'codec']))

// Volume, mute and speed are remembered per browser.
const PREF_KEY = 'ec.player'
function loadPrefs() {
  try {
    const p = JSON.parse(localStorage.getItem(PREF_KEY) ?? '{}')
    if (typeof p.volume === 'number') volume.value = Math.min(1, Math.max(0, p.volume))
    if (typeof p.muted === 'boolean') muted.value = p.muted
    if (typeof p.rate === 'number' && RATES.includes(p.rate)) rate.value = p.rate
    if (typeof p.quality === 'number') preferred.value = p.quality
  } catch { /* defaults */ }
}
function savePrefs() {
  try { localStorage.setItem(PREF_KEY, JSON.stringify({ volume: volume.value, muted: muted.value, rate: rate.value, quality: preferred.value })) } catch { /* private mode */ }
}

// Where each video was left off (most recent 100), to resume on reopen.
const POS_KEY = 'ec.player.pos'
function positions(): Record<string, number> {
  try { return JSON.parse(localStorage.getItem(POS_KEY) ?? '{}') } catch { return {} }
}
// path: the video being left, when props.entry already points at the next item.
function savePosition(path = props.entry?.path) {
  const v = video.value
  if (!path || !v || !duration.value) return
  const all = positions()
  path = mediaSource.value.key + path
  delete all[path]
  // Nothing worth resuming near either end.
  const at = seeker.target() // where a seek still waiting its turn would land
  if (at > 10 && at < duration.value - 10) all[path] = Math.floor(at)
  const keys = Object.keys(all)
  for (const k of keys.slice(0, Math.max(0, keys.length - 100))) delete all[k]
  try { localStorage.setItem(POS_KEY, JSON.stringify(all)) } catch { /* private mode */ }
}

const RATES = [0.5, 0.75, 1, 1.25, 1.5, 2, 3, 5]
const SHORTCUTS: [string, string][] = [
  ['Space / K', 'player.keys.play'], ['← →', 'player.keys.seek5'], ['J  L', 'player.keys.seek10'], ['↑ ↓', 'player.keys.volume'],
  ['M', 'player.keys.mute'], ['F', 'player.keys.fullscreen'], ['<  >', 'player.keys.speed'], ['0 – 9', 'player.keys.jump'], ['Esc', 'player.keys.esc'],
]

function onLoaded() {
  const v = video.value!
  duration.value = v.duration || 0
  v.volume = volume.value
  v.muted = muted.value
  v.playbackRate = rate.value
  const at = resumeAt ?? (props.entry ? positions()[mediaSource.value.key + props.entry.path] : undefined)
  resumeAt = undefined
  if (at && at < duration.value - 10) {
    v.currentTime = at
    flash(t('player.resumed', { t: fmt(at) }))
  }
  if ('mediaSession' in navigator && props.entry) navigator.mediaSession.metadata = new MediaMetadata({ title: props.entry.name })
  autoplay(v)
}

// Opening a video plays it. Browsers may refuse playback with sound that is
// not tied to a click (Safari by default): then it plays muted with an
// "unmute" button, and that automatic mute is not saved as a preference.
const autoMuted = ref(false)
function autoplay(v: HTMLVideoElement) {
  v.play().catch((e: DOMException) => {
    if (e?.name !== 'NotAllowedError' || v.muted) return
    autoMuted.value = true
    v.muted = true
    v.play().catch(() => { autoMuted.value = false; v.muted = muted.value })
  })
}
function unmuteAuto() {
  const v = video.value
  autoMuted.value = false
  if (!v) return
  v.muted = false
  if (v.volume === 0) v.volume = 0.5
}
let lastSave = 0
function onTime() {
  const v = video.value
  if (!v) return // last event of an element already replaced by the next item
  if (!dragging.value && seeker.pending.value === null) current.value = v.currentTime
  if (Date.now() - lastSave > 5000) { lastSave = Date.now(); savePosition() }
}
function onProgress() {
  const v = video.value
  if (!v) return
  for (let i = v.buffered.length - 1; i >= 0; i--) {
    if (v.buffered.start(i) <= v.currentTime + 0.5) { buffered.value = v.buffered.end(i); return }
  }
}
function onError() {
  if (fixes.value.length && props.entry) { // fixed stream failed: retry with the original
    fixes.value = []
    src.value = mediaSource.value.url(props.entry.path, true)
    return
  }
  const code = video.value?.error?.code
  if (live.value && livePlayer && !livePlayer.native) return // hls.js recovers by itself or reports a final error
  if (!live.value && canLive.value && code !== MediaError.MEDIA_ERR_NETWORK) {
    savePosition()
    src.value = ''; waiting.value = true
    live.value = true // a fresh <video> (see its key) is attached to the transcoder
    return
  }
  if (live.value && fallBack()) return // 系统播放器（iPhone）的错误只在这里出现
  error.value = code === MediaError.MEDIA_ERR_NETWORK ? 'network' : 'codec'
  waiting.value = false
}
function onVolume() {
  const v = video.value!
  if (autoMuted.value && v.muted) return // the automatic mute is not the user's choice
  autoMuted.value = false
  volume.value = v.volume
  muted.value = v.muted
  savePrefs()
}

function onEnded() {
  ended.value = true
  paused.value = true
  savePosition()
  player.ended() // next in the playlist; a single looped video never gets here
}

// ---------- actions ----------
function togglePlay() {
  const v = video.value
  if (!v || error.value) return
  if (v.paused || v.ended) v.play().catch(() => { /* autoplay refused: stay paused */ })
  else v.pause()
}
function seek(to: number) {
  const v = video.value
  if (!v || !duration.value) return
  const at = Math.min(duration.value, Math.max(0, to))
  seeker.to(at)
  current.value = at // shown right away, even while the seek waits its turn
}
function seekBy(d: number) {
  seek(seeker.target() + d)
  flash(d > 0 ? t('player.forward', { n: d }) : t('player.back', { n: -d }))
}
function setVolume(x: number) {
  const v = video.value
  if (!v) return
  v.volume = Math.min(1, Math.max(0, Math.round(x * 100) / 100))
  v.muted = v.volume === 0
}
function toggleMute() {
  const v = video.value
  if (!v) return
  if (v.muted && v.volume === 0) v.volume = 0.5
  v.muted = !v.muted
}
function setRate(r: number) {
  rate.value = r
  if (video.value) video.value.playbackRate = r
  savePrefs()
  flash(r === 1 ? t('player.normalSpeed') : t('player.speedIs', { n: r }))
}
function close() {
  savePosition()
  emit('close')
}
// A click outside the player minimizes it (as the audio player does); playback
// goes on. An open menu takes that click first.
function onBackdrop() {
  if (menu.value) { menu.value = ''; return }
  mini.value = true
}
// Double-click: fullscreen for the full player, back to full size for the mini one.
function onDblClick() {
  if (mini.value) mini.value = false
  else toggleFullscreen()
}

// ---------- window, fullscreen, picture-in-picture, casting ----------
const maximized = ref(false)
const fullscreen = ref(false)
const pipSupported = typeof document !== 'undefined' && 'pictureInPictureEnabled' in document && document.pictureInPictureEnabled
const castAvailable = ref(false)
const castKind = ref<'airplay' | 'cast'>('cast')

function onFsChange() { fullscreen.value = !!stage.value && document.fullscreenElement === stage.value }
function toggleFullscreen() {
  if (document.fullscreenElement) { document.exitFullscreen().catch(() => {}); return }
  const el = stage.value as (HTMLElement & { webkitRequestFullscreen?: () => void }) | undefined
  if (el?.requestFullscreen) el.requestFullscreen().catch(() => {})
  else (video.value as HTMLVideoElement & { webkitEnterFullscreen?: () => void })?.webkitEnterFullscreen?.() // iOS Safari
}
// Native picture-in-picture (where supported). The page-side player shrinks to
// the corner meanwhile instead of leaving a large black "playing elsewhere" box.
async function pip() {
  const v = video.value
  if (!v) return
  try {
    if (document.pictureInPictureElement) await document.exitPictureInPicture()
    else { await v.requestPictureInPicture(); mini.value = true }
  } catch { /* not allowed right now */ }
}
type CastVideo = HTMLVideoElement & {
  remote?: { watchAvailability(cb: (a: boolean) => void): Promise<number>; prompt(): Promise<void> }
  webkitShowPlaybackTargetPicker?: () => void
}
function watchCast(v: CastVideo) {
  if ('WebKitPlaybackTargetAvailabilityEvent' in window) {
    castKind.value = 'airplay'
    v.addEventListener('webkitplaybacktargetavailabilitychanged', (e) => {
      castAvailable.value = (e as Event & { availability?: string }).availability === 'available'
    })
  } else if (v.remote) {
    v.remote.watchAvailability((a) => (castAvailable.value = a)).catch(() => (castAvailable.value = false))
  }
}
function cast() {
  const v = video.value as CastVideo | undefined
  if (!v) return
  if (v.webkitShowPlaybackTargetPicker) v.webkitShowPlaybackTargetPicker()
  else v.remote?.prompt().catch(() => {})
}

// ---------- auto-hiding chrome ----------
const hovering = ref(false)
const idle = ref(false)
const menu = ref<'' | 'quality' | 'speed' | 'keys' | 'list' | 'audio' | 'subtitle'>('')
const dragging = ref(false)
// Keyboard use also reveals the bars (e.g. to see where a seek landed), but only
// until the next idle timeout, so a pointer outside the player still means clean.
const keyActive = ref(false)
let idleTimer: number | undefined
let lastPointer = 'mouse'
function poke() {
  idle.value = false
  clearTimeout(idleTimer)
  idleTimer = window.setTimeout(() => { idle.value = true; keyActive.value = false }, 2500)
}
// Shown while the pointer is over the player and moving (or the video is paused);
// hidden as soon as it leaves. Open menus, scrubbing and errors keep it up.
const chrome = computed(() => !!menu.value || dragging.value || !!error.value || (keyActive.value && !idle.value) || (hovering.value && (!idle.value || paused.value)))
function onPointerMove(e: PointerEvent) {
  lastPointer = e.pointerType
  if (e.pointerType === 'mouse') { hovering.value = true; poke() }
}
// A click without movement is activity too (e.g. clicking play while still).
function onPointerDown(e: PointerEvent) {
  lastPointer = e.pointerType
  if (e.pointerType === 'mouse') { hovering.value = true; poke() }
}
function onPointerLeave(e: PointerEvent) {
  if (e.pointerType === 'mouse') hovering.value = false
}
function onStageClick() {
  // On touch screens the first tap only reveals the controls.
  if (lastPointer !== 'mouse' && !chrome.value) { hovering.value = true; poke(); return }
  if (menu.value) { menu.value = ''; return }
  togglePlay()
}

// ---------- progress bar ----------
const hoverX = ref<number | null>(null)
const scrub = ref(0)
const shown = computed(() => (dragging.value ? scrub.value : current.value))
const pct = (s: number) => (duration.value ? `${Math.min(100, (s / duration.value) * 100)}%` : '0%')
function fracAt(e: PointerEvent) {
  const r = bar.value!.getBoundingClientRect()
  return Math.min(1, Math.max(0, (e.clientX - r.left) / r.width))
}
function barDown(e: PointerEvent) {
  if (!duration.value) return
  bar.value!.setPointerCapture(e.pointerId)
  dragging.value = true
  scrub.value = fracAt(e) * duration.value
}
function barMove(e: PointerEvent) {
  hoverX.value = fracAt(e)
  if (dragging.value) scrub.value = fracAt(e) * duration.value
}
function barUp() {
  if (!dragging.value) return
  dragging.value = false
  seek(scrub.value)
}

// ---------- on-screen feedback ----------
const osd = ref('')
let osdTimer: number | undefined
function flash(text: string) {
  osd.value = text
  clearTimeout(osdTimer)
  osdTimer = window.setTimeout(() => (osd.value = ''), 1000)
}

// ---------- keyboard ----------
function onKey(e: KeyboardEvent) {
  if ((e.target as HTMLElement).tagName === 'INPUT' || e.metaKey || e.ctrlKey || e.altKey) return
  const v = video.value
  if (!v) return
  const k = e.key.toLowerCase()
  let handled = true
  if (k === ' ' || k === 'k') togglePlay()
  else if (k === 'arrowleft') seekBy(-5)
  else if (k === 'arrowright') seekBy(5)
  else if (k === 'j') seekBy(-10)
  else if (k === 'l') seekBy(10)
  else if (k === 'arrowup') { setVolume(v.volume + 0.1); flash(t('player.volumeIs', { n: Math.round(v.volume * 100) })) }
  else if (k === 'arrowdown') { setVolume(v.volume - 0.1); flash(v.muted ? t('player.muted') : t('player.volumeIs', { n: Math.round(v.volume * 100) })) }
  else if (k === 'm') { toggleMute(); flash(v.muted ? t('player.muted') : t('player.volumeIs', { n: Math.round(v.volume * 100) })) }
  else if (k === 'f') toggleFullscreen()
  else if (e.key === '>' || e.key === '<') {
    const i = RATES.indexOf(rate.value) + (e.key === '>' ? 1 : -1)
    if (i >= 0 && i < RATES.length) setRate(RATES[i])
  } else if (/^[0-9]$/.test(k)) seek((Number(k) / 10) * duration.value)
  else handled = false
  if (handled) { e.preventDefault(); keyActive.value = true; poke() }
}
// Esc first closes a menu or leaves fullscreen (the browser does that), then the
// full-size player. A minimized player stays until closed or expanded.
function onDocKey(e: KeyboardEvent) {
  if (e.key !== 'Escape' || !open.value) return
  if (menu.value) { menu.value = ''; e.preventDefault(); return }
  if (document.fullscreenElement || mini.value) return
  e.preventDefault()
  close()
}
const frame = computed(() => mini.value
  ? 'aspect-video touch-none rounded-xl ring-1 ring-white/15'
  : maximized.value ? 'inset-0' : 'left-1/2 top-1/2 aspect-video -translate-x-1/2 -translate-y-1/2 rounded-xl')
const frameStyle = computed(() => ({
  zIndex: mini.value ? 35 : z.value + 1, // the mini player sits below dialogs (z 40+) opened over the page
  ...(mini.value ? miniStyle.value : {}),
  width: mini.value ? 'min(380px, calc(100vw - 2rem))' : maximized.value ? undefined : 'min(94vw, 1120px, calc(86vh * 16 / 9))',
}))

// ---------- lifecycle ----------
watch(video, (v) => {
  if (!v) return
  if (live.value && props.entry) startLive(v, props.entry.path)
  else watchCast(v as CastVideo) // a transcoded stream cannot be handed to a cast device
})
watch(() => props.entry?.path, (p, old) => {
  if (old) savePosition(old)
  seeker.reset()
  if (!p) { probeSeq++; stopLive(); return }
  error.value = ''; waiting.value = true; ended.value = false; paused.value = true
  current.value = 0; duration.value = 0; buffered.value = 0; menu.value = ''; osd.value = ''
  hovering.value = true; poke()
  choose(p)
  // Minimized, the page keeps the focus (e.g. when the playlist moves on).
  if (!mini.value) nextTick(() => stage.value?.focus())
})
onMounted(() => {
  loadPrefs()
  document.addEventListener('fullscreenchange', onFsChange)
  document.addEventListener('keydown', onDocKey)
})
onBeforeUnmount(() => {
  savePosition()
  stopLive()
  document.removeEventListener('fullscreenchange', onFsChange)
  document.removeEventListener('keydown', onDocKey)
  clearTimeout(idleTimer); clearTimeout(osdTimer)
})

function fmt(s: number) {
  if (!Number.isFinite(s) || s < 0) s = 0
  const h = Math.floor(s / 3600), m = Math.floor((s % 3600) / 60), sec = Math.floor(s % 60)
  const mm = h ? String(m).padStart(2, '0') : String(m)
  return `${h ? h + ':' : ''}${mm}:${String(sec).padStart(2, '0')}`
}
const volIcon = computed(() => (muted.value || volume.value === 0 ? VolumeX : volume.value < 0.5 ? Volume1 : Volume2))
const icon = 'flex h-9 w-9 shrink-0 items-center justify-center rounded-md text-white/90 transition-colors hover:bg-white/15 hover:text-white focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-white/60'
</script>

<template>
  <Teleport to="body">
    <template v-if="open">
      <!-- A plain layer rather than a dialog component: switching between modal
           (full size) and non-modal (minimized) must not remount the <video>.
           Opening animates; closing is instant (no leave animation to wait for). -->
      <div v-if="!mini" class="vp-overlay fixed inset-0 bg-black/70 backdrop-blur-[2px]" :style="{ zIndex: z }" @click="onBackdrop" />
      <div
        ref="box" role="dialog" :aria-modal="mini ? undefined : 'true'" :aria-labelledby="titleId"
        class="vp-content fixed overflow-hidden bg-black shadow-[0_32px_80px_-12px_rgb(0_0_0/0.6)] outline-none"
        :class="frame" :style="frameStyle" @pointerdown="onDragStart"
      >
          <div
            ref="stage" tabindex="-1"
            class="relative h-full w-full select-none bg-black text-white outline-none"
            :class="moving ? 'cursor-grabbing' : hovering && !chrome ? 'cursor-none' : mini && 'cursor-grab'"
            @pointermove="onPointerMove" @pointerdown="onPointerDown" @pointerleave="onPointerLeave" @keydown="onKey"
          >
            <video
              v-if="entry && (src || live)" ref="video" :key="entry.path + (live ? '#live' + (audio ?? '') : '')" :src="live ? undefined : src" :loop="player.loopOne" playsinline preload="metadata"
              class="absolute inset-0 h-full w-full object-contain" :class="chrome && !mini && 'vp-cues-up'"
              @click="onStageClick" @dblclick="onDblClick"
              @loadedmetadata="onLoaded" @durationchange="duration = video?.duration || 0" @timeupdate="onTime" @progress="onProgress"
              @play="paused = false; ended = false" @pause="paused = true; savePosition()" @playing="waiting = false"
              @seeked="seeker.settled" @waiting="waiting = true" @canplay="waiting = false" @ended="onEnded"
              @volumechange="onVolume" @error="onError"
            >
              <!-- 只挂载选中的字幕：服务器首次提取要读完整个文件。 -->
              <track
                v-if="subtitles.current.value" :key="subtitles.current.value.index" :ref="subtitles.attach" kind="subtitles"
                :src="subtitles.url(subtitles.current.value.index)" :srclang="subtitles.current.value.language" default
                @load="subtitles.loaded" @error="subtitles.failed"
              />
            </video>
            <!-- Autoplay had to start muted (browser policy): one click restores sound. -->
            <button
              v-if="autoMuted && !mini"
              class="absolute left-1/2 top-16 z-10 flex -translate-x-1/2 items-center gap-2 rounded-full bg-black/70 px-4 py-2 text-sm text-white shadow-lg ring-1 ring-white/15 backdrop-blur hover:bg-black/85"
              @click.stop="unmuteAuto" @pointerdown.stop
            >
              <VolumeX class="h-4 w-4" />{{ $t('player.tapUnmute') }}
            </button>

            <!-- Centre: buffering, play / replay, or why it cannot play. -->
            <!-- One grid cell: a fading-out button never pushes the message aside. -->
            <div class="pointer-events-none absolute inset-0 grid place-items-center [&>*]:col-start-1 [&>*]:row-start-1">
              <div v-if="error" class="pointer-events-auto flex max-w-sm flex-col items-center gap-3 px-6 text-center">
                <TriangleAlert class="h-10 w-10 text-amber-400" :stroke-width="1.5" />
                <p class="text-sm leading-6 text-white/90">{{ errorText }}</p>
                <div class="flex gap-2">
                  <button class="btn btn-sm" @click="entry && emit('download', entry)"><Download class="h-4 w-4" />{{ $t('common.download') }}</button>
                  <button v-if="canLive" class="btn btn-sm" @click="convert"><FileCog class="h-4 w-4" />{{ $t('transcode.menu') }}</button>
                </div>
              </div>
              <div v-else-if="probing || (waiting && buffering && !paused)" class="flex flex-col items-center gap-3">
                <LoaderCircle class="h-11 w-11 animate-spin text-white/80" :stroke-width="1.5" />
                <p v-if="probing" class="text-xs text-white/60">{{ $t('player.analyzing') }}</p>
              </div>
              <Transition name="fade">
                <button
                  v-if="!error && !probing && !(waiting && !paused) && paused && chrome"
                  class="pointer-events-auto flex h-16 w-16 items-center justify-center rounded-full bg-black/55 transition-transform hover:scale-105"
                  :aria-label="ended ? $t('player.replay') : $t('player.play')" @click="togglePlay"
                >
                  <RotateCcw v-if="ended" class="h-7 w-7" />
                  <Play v-else class="ml-1 h-7 w-7" fill="currentColor" />
                </button>
              </Transition>
            </div>

            <Transition name="fade">
              <div v-if="osd" class="pointer-events-none absolute left-1/2 top-16 -translate-x-1/2 rounded-full bg-black/70 px-4 py-1.5 text-[13px] tabular-nums">{{ osd }}</div>
            </Transition>

            <!-- Title bar -->
            <div
              class="absolute inset-x-0 top-0 flex h-14 items-start gap-2 bg-gradient-to-b from-black/75 via-black/35 to-transparent px-3 pt-2.5 transition-opacity duration-300"
              :class="chrome ? 'opacity-100' : 'pointer-events-none opacity-0'"
              @click.self="onStageClick" @dblclick.self="onDblClick"
            >
              <FileVideo class="mt-2 h-4 w-4 shrink-0 text-white/80" :stroke-width="1.75" />
              <h2 :id="titleId" class="mt-1.5 min-w-0 truncate text-sm font-medium leading-6 text-white/95" :title="entry?.name">{{ entry?.name }}</h2>
              <span
                v-if="fixes.includes('ctts') && !mini" class="mt-2 shrink-0 cursor-help rounded-full bg-white/15 px-2 py-0.5 text-[11px] leading-4 text-white/85"
                :title="fixTip" tabindex="0" :aria-label="fixTip"
              >{{ $t('player.fixedBadge') }}</span>
              <button
                v-if="fixes.includes('ctts') && !mini"
                class="mt-1.5 flex h-6 shrink-0 items-center gap-1 rounded-full bg-white/15 px-2.5 text-[11px] text-white/90 transition-colors hover:bg-white/25 disabled:cursor-default disabled:opacity-50"
                :disabled="!!(entry && saveState[entry.path])" :title="$t('player.saveFixedTip', { name: fixedName })" @click="saveFixed"
              ><Check v-if="entry && saveState[entry.path] === 'saved'" class="h-3.5 w-3.5" /><Save v-else class="h-3.5 w-3.5" />{{ saveLabel }}</button>
              <template v-if="live && !mini">
                <span class="mt-2 shrink-0 cursor-help rounded-full bg-white/15 px-2 py-0.5 text-[11px] leading-4 text-white/85" :title="$t('player.liveTip')" tabindex="0" :aria-label="$t('player.liveTip')">{{ $t('player.liveBadge') }}</span>
                <button
                  class="mt-1.5 flex h-6 shrink-0 items-center gap-1 rounded-full bg-white/15 px-2.5 text-[11px] text-white/90 transition-colors hover:bg-white/25"
                  :title="$t('player.convertTip')" @click="convert"
                ><FileCog class="h-3.5 w-3.5" />{{ $t('transcode.menu') }}</button>
              </template>
              <span class="flex-1" />
              <template v-if="!mini">
                <button :class="icon" :title="$t('common.download')" :aria-label="$t('common.download')" @click="entry && emit('download', entry)"><Download class="h-[18px] w-[18px]" /></button>
                <button v-if="!fullscreen" :class="icon" :title="$t('player.minimize')" :aria-label="$t('player.minimize')" @click="mini = true"><Minus class="h-[18px] w-[18px]" /></button>
              </template>
              <button v-else :class="icon" :title="$t('player.expand')" :aria-label="$t('player.expand')" @click="mini = false"><Maximize2 class="h-4 w-4" /></button>
              <button v-if="!fullscreen && !mini" :class="icon" :title="maximized ? $t('player.restore') : $t('player.maximize')" :aria-label="maximized ? $t('player.restore') : $t('player.maximize')" @click="maximized = !maximized">
                <Copy v-if="maximized" class="h-4 w-4 -scale-x-100" /><Square v-else class="h-4 w-4" />
              </button>
              <button :class="icon" :title="$t('common.close')" :aria-label="$t('common.close')" @click="close"><X class="h-5 w-5" /></button>
            </div>

            <!-- Control bar -->
            <div
              class="absolute inset-x-0 bottom-0 bg-gradient-to-t from-black/80 via-black/40 to-transparent px-3 pb-2 pt-10 transition-opacity duration-300"
              :class="chrome ? 'opacity-100' : 'pointer-events-none opacity-0'"
              @click.self="onStageClick" @dblclick.self="onDblClick"
            >
              <!-- Progress: buffered, played, hover preview time; drag to scrub. -->
              <div
                ref="bar" class="group/bar relative mx-1 flex h-4 cursor-pointer items-center touch-none"
                role="slider" :aria-label="$t('player.progress')" :aria-valuemin="0" :aria-valuemax="Math.round(duration)" :aria-valuenow="Math.round(shown)" :aria-valuetext="fmt(shown)"
                @pointerdown="barDown" @pointermove="barMove" @pointerup="barUp" @pointercancel="barUp" @pointerleave="hoverX = null"
              >
                <div class="relative h-1 w-full overflow-hidden rounded-full bg-white/25 transition-[height] group-hover/bar:h-1.5" :class="dragging && '!h-1.5'">
                  <div class="absolute inset-y-0 left-0 bg-white/35" :style="{ width: pct(buffered) }" />
                  <div class="absolute inset-y-0 left-0 bg-brand-500" :style="{ width: pct(shown) }" />
                </div>
                <div
                  class="absolute h-3.5 w-3.5 -translate-x-1/2 rounded-full bg-white shadow transition-transform group-hover/bar:scale-100"
                  :class="dragging ? 'scale-100' : 'scale-0'" :style="{ left: pct(shown) }"
                />
                <div
                  v-if="(hoverX !== null || dragging) && duration"
                  class="pointer-events-none absolute bottom-5 -translate-x-1/2 rounded bg-black/80 px-1.5 py-0.5 text-xs tabular-nums"
                  :style="{ left: dragging ? pct(scrub) : `${(hoverX ?? 0) * 100}%` }"
                >{{ fmt(dragging ? scrub : (hoverX ?? 0) * duration) }}</div>
              </div>

              <div class="mt-1 flex items-center gap-1">
                <button :class="icon" :title="paused ? $t('player.play') : $t('player.pause')" :aria-label="paused ? $t('player.play') : $t('player.pause')" @click="togglePlay">
                  <Play v-if="paused" class="h-5 w-5" fill="currentColor" /><Pause v-else class="h-5 w-5" fill="currentColor" />
                </button>
                <template v-if="player.multiple">
                  <button :class="icon" :title="$t('player.prev')" :aria-label="$t('player.prev')" @click="player.prev()"><SkipBack class="h-5 w-5" /></button>
                  <button :class="icon" :title="$t('player.next')" :aria-label="$t('player.next')" @click="player.next()"><SkipForward class="h-5 w-5" /></button>
                </template>
                <div class="group/vol flex items-center">
                  <button :class="icon" :title="muted ? $t('player.unmute') : $t('player.mute')" :aria-label="muted ? $t('player.unmute') : $t('player.mute')" @click="toggleMute">
                    <component :is="volIcon" class="h-5 w-5" />
                  </button>
                  <input
                    v-if="!mini" type="range" min="0" max="1" step="0.01" :value="muted ? 0 : volume" :aria-label="$t('player.volume')"
                    class="h-1 w-0 cursor-pointer accent-white opacity-0 transition-all duration-200 group-hover/vol:mr-2 group-hover/vol:w-20 group-hover/vol:opacity-100 focus-visible:mr-2 focus-visible:w-20 focus-visible:opacity-100"
                    @input="setVolume(Number(($event.target as HTMLInputElement).value))"
                  />
                </div>
                <span class="ml-1 text-[13px] tabular-nums text-white/90">{{ fmt(shown) }} <span class="text-white/50">/ {{ fmt(duration) }}</span></span>

                <div class="ml-auto flex items-center gap-1">
                  <!-- Speed, loop and shortcuts sit directly on the bar; their lists open upwards. -->
                  <template v-if="!mini">
                  <div v-if="live && levels.length" class="relative">
                    <button
                      class="flex h-9 min-w-12 items-center justify-center rounded-md px-2 text-[13px] font-medium tabular-nums text-white/90 transition-colors hover:bg-white/15 hover:text-white focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-white/60"
                      :class="menu === 'quality' && 'bg-white/15'"
                      :title="$t('player.quality')" :aria-label="$t('player.quality')" :aria-expanded="menu === 'quality'" @click.stop="menu = menu === 'quality' ? '' : 'quality'"
                    >{{ levelName(quality) }}</button>
                    <div v-if="menu === 'quality'" class="absolute bottom-11 z-10 overflow-hidden rounded-xl bg-neutral-900/90 py-1.5 text-[13px] shadow-xl ring-1 ring-white/10 backdrop-blur-md left-1/2 w-28 -translate-x-1/2" role="menu" @click.stop>
                      <button
                        v-for="l in [...levels].reverse()" :key="l.id" role="menuitemradio" :aria-checked="l.id === quality"
                        class="flex w-full items-center justify-center px-3 py-1.5 tabular-nums hover:bg-white/10" :class="l.id === quality && 'font-semibold text-brand-300'"
                        @click="setQuality(l.id); menu = ''"
                      >{{ levelName(l.id) }}</button>
                    </div>
                  </div>
                  <div v-if="canLive && audioTracks.length > 1" class="relative">
                    <button
                      :class="[icon, menu === 'audio' && 'bg-white/15', audio !== undefined && '!text-brand-300']"
                      :title="$t('player.audioTrack')" :aria-label="$t('player.audioTrack')" :aria-expanded="menu === 'audio'" @click.stop="menu = menu === 'audio' ? '' : 'audio'"
                    ><AudioLines class="h-5 w-5" /></button>
                    <div v-if="menu === 'audio'" class="absolute bottom-11 left-1/2 z-10 max-h-64 w-56 -translate-x-1/2 overflow-y-auto rounded-xl bg-neutral-900/90 py-1.5 text-[13px] shadow-xl ring-1 ring-white/10 backdrop-blur-md" role="menu" @click.stop>
                      <button
                        v-for="(a, i) in audioTracks" :key="a.index" role="menuitemradio" :aria-checked="i === audioAt"
                        class="flex w-full items-center gap-2 px-3 py-1.5 text-left hover:bg-white/10" :class="i === audioAt && 'font-semibold text-brand-300'" @click="setAudio(i)"
                      ><span class="min-w-0 flex-1 truncate">{{ trackLabel(a, i) }}</span><span class="shrink-0 text-[11px] text-white/50">{{ a.codec.toUpperCase() }}</span></button>
                      <p class="px-3 pt-1 text-[11px] leading-4 text-white/50">{{ $t('player.audioTrackHint') }}</p>
                    </div>
                  </div>
                  <div v-if="subtitles.list.value.length || subtitles.graphic.value" class="relative">
                    <button
                      :class="[icon, menu === 'subtitle' && 'bg-white/15', subtitles.current.value && '!text-brand-300']"
                      :title="$t('player.subtitles')" :aria-label="$t('player.subtitles')" :aria-expanded="menu === 'subtitle'" @click.stop="menu = menu === 'subtitle' ? '' : 'subtitle'"
                    >
                      <LoaderCircle v-if="subtitles.loading.value" class="h-5 w-5 animate-spin" /><Captions v-else class="h-5 w-5" />
                    </button>
                    <div v-if="menu === 'subtitle'" class="absolute bottom-11 left-1/2 z-10 max-h-64 w-56 -translate-x-1/2 overflow-y-auto rounded-xl bg-neutral-900/90 py-1.5 text-[13px] shadow-xl ring-1 ring-white/10 backdrop-blur-md" role="menu" @click.stop>
                      <button
                        role="menuitemradio" :aria-checked="!subtitles.current.value"
                        class="flex w-full items-center gap-2 px-3 py-1.5 text-left hover:bg-white/10" :class="!subtitles.current.value && 'font-semibold text-brand-300'" @click="subtitles.choose(undefined); menu = ''"
                      >{{ $t('player.subtitlesOff') }}</button>
                      <button
                        v-for="(s, i) in subtitles.list.value" :key="s.index" role="menuitemradio" :aria-checked="s.index === subtitles.selected.value"
                        class="flex w-full items-center gap-2 px-3 py-1.5 text-left hover:bg-white/10" :class="s.index === subtitles.selected.value && 'font-semibold text-brand-300'" @click="subtitles.choose(s.index); menu = ''"
                      ><span class="min-w-0 flex-1 truncate">{{ trackLabel(s, i) }}</span></button>
                      <p v-if="subtitles.error.value" class="px-3 pt-1 text-[11px] leading-4 text-amber-300">{{ $t('player.subtitlesFailed') }}</p>
                      <p v-if="subtitles.graphic.value" class="px-3 pt-1 text-[11px] leading-4 text-white/50">{{ $t('player.subtitlesGraphic', { n: subtitles.graphic.value }) }}</p>
                    </div>
                  </div>
                  <div class="relative">
                    <button
                      class="flex h-9 min-w-12 items-center justify-center rounded-md px-2 text-[13px] font-medium tabular-nums text-white/90 transition-colors hover:bg-white/15 hover:text-white focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-white/60"
                      :class="[menu === 'speed' && 'bg-white/15', rate !== 1 && 'text-brand-300']"
                      :title="$t('player.speed')" :aria-label="$t('player.speed')" :aria-expanded="menu === 'speed'" @click.stop="menu = menu === 'speed' ? '' : 'speed'"
                    >{{ rate === 1 ? $t('player.speedShort') : rate + '×' }}</button>
                    <div v-if="menu === 'speed'" class="absolute bottom-11 z-10 overflow-hidden rounded-xl bg-neutral-900/90 py-1.5 text-[13px] shadow-xl ring-1 ring-white/10 backdrop-blur-md left-1/2 w-28 -translate-x-1/2" role="menu" @click.stop>
                      <button
                        v-for="r in [...RATES].reverse()" :key="r" role="menuitemradio" :aria-checked="r === rate"
                        class="flex w-full items-center justify-center px-3 py-1.5 tabular-nums hover:bg-white/10" :class="r === rate && 'font-semibold text-brand-300'"
                        @click="setRate(r); menu = ''"
                      >{{ r === 1 ? $t('player.normal') : r + '×' }}</button>
                    </div>
                  </div>
                  <button
                    :class="[icon, player.loop && '!text-brand-300 bg-white/10']" role="switch" :aria-checked="player.loop"
                    :title="player.loop ? $t('player.loopOn') : $t('player.loop')" :aria-label="$t('player.loop')"
                    @click="player.loop = !player.loop; flash(player.loop ? $t('player.loopOn') : $t('player.loopOff'))"
                  ><Repeat class="h-5 w-5" /></button>
                  <div class="relative">
                    <button
                      :class="[icon, menu === 'list' && 'bg-white/15']" :title="$t('player.playlist')" :aria-label="$t('player.playlist')"
                      :aria-expanded="menu === 'list'" @click.stop="menu = menu === 'list' ? '' : 'list'"
                    ><ListVideo class="h-5 w-5" /></button>
                    <div v-if="menu === 'list'" class="absolute bottom-11 right-0 z-10 w-64 rounded-xl bg-neutral-900/90 p-1 shadow-xl ring-1 ring-white/10 backdrop-blur-md" @click.stop>
                      <PlaylistPanel class="max-h-56" />
                    </div>
                  </div>
                  </template>
                  <button v-if="castAvailable && !mini && !live" :class="icon" :title="$t('player.cast')" :aria-label="$t('player.cast')" @click="cast">
                    <Airplay v-if="castKind === 'airplay'" class="h-5 w-5" /><Cast v-else class="h-5 w-5" />
                  </button>
                  <div v-if="!mini" class="relative hidden sm:block">
                    <button
                      :class="[icon, menu === 'keys' && 'bg-white/15']" :title="$t('player.shortcutsTitle')" :aria-label="$t('player.shortcutsTitle')"
                      :aria-expanded="menu === 'keys'" @click.stop="menu = menu === 'keys' ? '' : 'keys'"
                    ><Keyboard class="h-5 w-5" /></button>
                    <div v-if="menu === 'keys'" class="absolute bottom-11 z-10 overflow-hidden rounded-xl bg-neutral-900/90 py-1.5 text-[13px] shadow-xl ring-1 ring-white/10 backdrop-blur-md right-0 w-64 px-1" @click.stop>
                      <p class="px-2.5 pb-1.5 pt-1 text-xs font-medium text-white/60">{{ $t('player.shortcutsTitle') }}</p>
                      <div v-for="[k, label] in SHORTCUTS" :key="k" class="flex items-center gap-3 px-2.5 py-1">
                        <kbd class="min-w-14 rounded bg-white/10 px-1.5 py-0.5 text-center font-sans text-[11px] text-white/90">{{ k }}</kbd>
                        <span class="text-white/80">{{ $t(label) }}</span>
                      </div>
                    </div>
                  </div>
                  <button v-if="pipSupported" :class="icon" :title="$t('player.pip')" :aria-label="$t('player.pip')" @click="pip"><PictureInPicture2 class="h-5 w-5" /></button>
                  <button :class="icon" :title="fullscreen ? $t('player.exitFullscreen') : $t('player.fullscreen')" :aria-label="fullscreen ? $t('player.exitFullscreen') : $t('player.fullscreen')" @click="toggleFullscreen">
                    <Minimize v-if="fullscreen" class="h-5 w-5" /><Maximize v-else class="h-5 w-5" />
                  </button>
                </div>
              </div>
            </div>
          </div>
      </div>
    </template>
  </Teleport>
</template>

<style>
.vp-overlay { animation: vp-fade-in 0.18s ease-out; }
.vp-content { animation: vp-zoom-in 0.2s cubic-bezier(0.16, 1, 0.3, 1); }
@keyframes vp-fade-in { from { opacity: 0; } }
@keyframes vp-zoom-in { from { opacity: 0; scale: 0.97; } }
@media (prefers-reduced-motion: reduce) {
  .vp-overlay, .vp-content { animation: none; }
}
/* 控制栏显示时把字幕抬到它上方（Firefox 不支持该伪元素，保持默认位置）。 */
.vp-cues-up::-webkit-media-text-track-container { transform: translateY(-4.5rem); }
</style>
