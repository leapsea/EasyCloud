<script setup lang="ts">
import AudioPlayer from '@/features/files/AudioPlayer.vue'
import type { PreviewKind } from './preview'
import { trackLabel, useSubtitles } from '@/features/files/useSubtitles'
import TextViewer from '@/components/TextViewer.vue'
import { isPdf } from '@/components/fileKinds'

// The built-in online preview of one shared file (plugins open in PluginViewer).
const props = defineProps<{ kind: Exclude<PreviewKind, 'plugin'>; url: string; path: string; name: string; size?: number; mime?: string }>()

// 字幕交给浏览器自带的控制条选择；地址只在被选中时才会请求。
const subtitles = useSubtitles(() => (props.kind === 'video' ? props.path : ''))

// Videos start playing; where the browser refuses playback with sound, they
// start muted and the native controls offer unmuting.
function autoplay(e: Event) {
  const v = e.target as HTMLVideoElement
  v.play().catch(() => { v.muted = true; v.play().catch(() => {}) })
}
</script>

<template>
  <img v-if="kind === 'image'" :src="url" :alt="name" class="mx-auto max-h-[70vh] max-w-full rounded-lg object-contain" />
  <video
    v-else-if="kind === 'video'" :src="url" controls playsinline preload="metadata"
    class="mx-auto max-h-[70vh] w-full rounded-lg bg-black" @loadedmetadata="autoplay"
  >
    <track
      v-for="(s, i) in subtitles.list.value" :key="s.index" kind="subtitles" :src="subtitles.url(s.index)"
      :srclang="s.language" :label="trackLabel(s, i)" :default="s.index === subtitles.selected.value"
    />
  </video>
  <AudioPlayer v-else-if="kind === 'audio'" :src="url" :name="name" />
  <!-- PDFs need the browser's viewer (not allowed in a sandboxed frame); text is read in chunks. -->
  <iframe v-else-if="isPdf(name, mime)" :src="url" :title="name" class="h-[70vh] w-full rounded-lg border border-[var(--border)] bg-white" />
  <TextViewer v-else :url="url" :size="size ?? 0" class="h-[70vh] w-full rounded-lg border border-[var(--border)]" />
</template>
