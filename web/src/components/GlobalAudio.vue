<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { Captions, Download, ListMusic, LoaderCircle, Maximize2, Minus, Music, Repeat, SkipForward, X } from 'lucide-vue-next'
import AudioPlayer from '@/features/files/AudioPlayer.vue'
import { mediaSource } from '@/features/files/mediaSource'
import { usePlayer } from '@/stores/player'
import { useLyrics } from '@/features/files/lyrics'
import { useMiniDrag } from '@/features/files/miniDrag'
import LyricsView from '@/features/files/LyricsView.vue'
import PlaylistPanel from '@/features/files/PlaylistPanel.vue'

// One audio player for the whole app: a dialog when expanded, a small bar in
// the bottom-right corner when minimized. Both states render the same
// AudioPlayer (and so the same <audio> element), so minimizing, restoring and
// changing pages never interrupt playback. Not a reka Dialog: switching its
// modal state would remount the content and stop the audio.
const { t } = useI18n()
const player = usePlayer()
// The playlist also holds videos (GlobalVideo plays those): only audio shows here.
const track = computed(() => (player.kind === 'audio' ? player.entry : null))
const src = computed(() => (track.value ? mediaSource.value.url(track.value.path, true) : ''))

// The mini bar can be dragged anywhere in the window.
const box = ref<HTMLElement>()
const { style: miniStyle, dragging, spaceAbove, onPointerDown } = useMiniDrag(box, () => player.minimized)
// Lyrics: shown in the dialog when found, and on demand beside the mini bar:
// above it, or below when it was dragged too close to the top.
const POPUP_SPACE = 190 // popup height (h-40 + padding + border) plus its gap
const popupBelow = computed(() => spaceAbove.value < POPUP_SPACE)
const { lyrics, loading: lyricsLoading } = useLyrics(() => track.value)
const time = ref(0)
const lyricsOpen = ref(false)
const lyricsTip = computed(() => lyricsLoading.value ? t('common.loading') : !lyrics.value ? t('player.noLyrics') : lyricsOpen.value ? t('player.hideLyrics') : t('player.showLyrics'))
const listOpen = ref(false)
const miniBtn = 'flex h-7 w-7 shrink-0 items-center justify-center rounded-md text-[var(--text-muted)] outline-none hover:bg-[var(--surface-muted)] hover:text-[var(--text)] focus-visible:ring-2 focus-visible:ring-brand-500 active:opacity-70 disabled:pointer-events-none disabled:opacity-40'

function download() {
  const e = track.value
  if (!e) return
  const a = document.createElement('a')
  a.href = mediaSource.value.url(e.path)
  a.download = e.name
  a.click()
}
// An open menu (e.g. playback speed) takes Escape and outside clicks first:
// they close the menu, not minimize the player.
const menuOpen = () => !!document.querySelector('[role="menu"]')
function onKey(ev: KeyboardEvent) {
  if (ev.key === 'Escape' && track.value && !player.minimized && !menuOpen()) { ev.preventDefault(); player.minimized = true }
}
let menuAtDown = false
function markDown() { menuAtDown = menuOpen() }
function onBackdrop() { if (!menuAtDown) player.minimized = true }
onMounted(() => window.addEventListener('keydown', onKey))
// Unmounted when leaving the signed-in shell (logout): stop for good.
onBeforeUnmount(() => { window.removeEventListener('keydown', onKey); player.close() })
</script>

<template>
  <Teleport to="body">
    <template v-if="track">
      <div v-if="!player.minimized" class="fixed inset-0 z-40 bg-slate-900/40" @pointerdown="markDown" @click="onBackdrop" />
      <!-- Expanded, the dialog itself never scrolls (a scrollbar would cover its
           rounded corners): the header and footer stay put, the playlist gives
           up height first, then the player area scrolls. The mini bar must not
           clip, its lyrics popup sits outside the box. -->
      <div
        ref="box" role="dialog" :aria-label="track.name" :aria-modal="!player.minimized"
        :style="player.minimized ? miniStyle : undefined" @pointerdown="onPointerDown"
        class="fixed z-50 border border-[var(--border)] bg-[var(--surface)] shadow-[var(--shadow-pop)]"
        :class="player.minimized
          ? ['w-[min(22rem,calc(100vw-2rem))] touch-none select-none rounded-xl p-2.5', dragging ? 'cursor-grabbing' : 'cursor-grab']
          : 'left-1/2 top-1/2 w-[min(42rem,calc(100vw-2rem))] -translate-x-1/2 -translate-y-1/2 flex max-h-[calc(100dvh-2rem)] flex-col overflow-hidden rounded-2xl p-5 sm:p-6'"
      >
        <div v-if="!player.minimized" class="mb-4 flex shrink-0 items-start gap-3">
          <h2 class="min-w-0 flex-1 break-all text-base font-semibold leading-6">{{ track.name }}</h2>
          <button
            class="btn btn-sm !px-1.5" :class="player.loop && '!text-brand-600'" role="switch" :aria-checked="player.loop"
            :title="player.loop ? $t('player.loopOn') : $t('player.loopOff')" :aria-label="$t('player.loop')" @click="player.loop = !player.loop"
          ><Repeat class="h-4 w-4" /></button>
          <button
            class="btn btn-sm !px-1.5" :class="listOpen && '!text-brand-600'" :aria-expanded="listOpen"
            :title="$t('player.playlist')" :aria-label="$t('player.playlist')" @click="listOpen = !listOpen"
          ><ListMusic class="h-4 w-4" /></button>
          <button class="btn btn-sm !px-1.5" :title="$t('player.minimize')" :aria-label="$t('player.minimize')" @click="player.minimized = true"><Minus class="h-4 w-4" /></button>
          <button class="btn btn-sm !px-1.5" :title="$t('common.close')" :aria-label="$t('common.close')" @click="player.close()"><X class="h-4 w-4" /></button>
        </div>

        <!-- Lyrics popup of the mini bar. -->
        <div
          v-if="player.minimized && lyricsOpen && lyrics"
          data-no-drag :class="popupBelow ? 'top-full mt-2' : 'bottom-full mb-2'"
          class="absolute right-0 w-full cursor-auto rounded-xl border border-[var(--border)] bg-[var(--surface)] p-1.5 shadow-[var(--shadow-pop)]"
        >
          <LyricsView :lyrics="lyrics" :time="time" class="h-40" />
        </div>

        <div class="flex gap-1" :class="player.minimized ? 'items-center' : 'min-h-0 items-start overflow-y-auto rounded-xl'">
          <div class="min-w-0 flex-1">
            <AudioPlayer
              :src="src" :name="track.name" :mini="player.minimized" :loop="player.loopOne" :playlist="player.multiple"
              @time="time = $event" @ended="player.ended()" @prev="player.prev()" @next="player.next()"
            >
              <template #title>
                <p class="flex items-center gap-1 truncate text-xs font-medium" :title="track.name"><Music class="h-3 w-3 shrink-0 text-brand-600" />{{ track.name }}</p>
              </template>
              <template v-if="lyrics && !player.minimized" #lyrics>
                <LyricsView :lyrics="lyrics" :time="time" class="mt-2 h-32 sm:h-40 [@media(max-height:700px)]:h-24" />
              </template>
            </AudioPlayer>
          </div>
          <template v-if="player.minimized">
            <button v-if="player.multiple" :class="miniBtn" :title="$t('player.next')" :aria-label="$t('player.next')" @click="player.next()"><SkipForward class="h-3.5 w-3.5" /></button>
            <button :class="[miniBtn, lyricsOpen && lyrics && '!text-brand-600']" :disabled="!lyrics" :title="lyricsTip" :aria-label="lyricsTip" :aria-expanded="lyricsOpen && !!lyrics" @click="lyricsOpen = !lyricsOpen">
              <LoaderCircle v-if="lyricsLoading" class="h-3.5 w-3.5 animate-spin" /><Captions v-else class="h-3.5 w-3.5" />
            </button>
            <button class="flex h-7 w-7 shrink-0 items-center justify-center rounded-md text-[var(--text-muted)] hover:bg-[var(--surface-muted)] hover:text-[var(--text)]" :title="$t('player.restore')" :aria-label="$t('player.restore')" @click="player.minimized = false"><Maximize2 class="h-3.5 w-3.5" /></button>
            <button class="flex h-7 w-7 shrink-0 items-center justify-center rounded-md text-[var(--text-muted)] hover:bg-[var(--surface-muted)] hover:text-[var(--text)]" :title="$t('common.close')" :aria-label="$t('common.close')" @click="player.close()"><X class="h-3.5 w-3.5" /></button>
          </template>
        </div>

        <PlaylistPanel v-if="!player.minimized && listOpen" class="mt-3 max-h-40 min-h-16 shrink-[999] pr-1" />

        <div v-if="!player.minimized" class="mt-5 flex shrink-0 flex-wrap items-center justify-end gap-2">
          <p class="muted mr-auto text-xs">{{ $t('player.backgroundHint') }}</p>
          <button class="btn" @click="download"><Download class="h-4 w-4" />{{ $t('common.download') }}</button>
          <button class="btn btn-primary" @click="player.minimized = true"><Minus class="h-4 w-4" />{{ $t('player.minimize') }}</button>
        </div>
      </div>
    </template>
  </Teleport>
</template>
