<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { LoaderCircle } from 'lucide-vue-next'
import { filesApi, type TranscodeInfo } from '@/api/files'
import { errorMessage } from '@/api/client'
import { useTasks } from '@/stores/tasks'
import { useToast } from '@/stores/toast'
import Modal from '@/components/Modal.vue'
import { transcodeTarget } from './transcode'

/** 后台转码参数。每项默认“与源片相同”；选多个视频时用同一组参数，各建一个任务。 */
const { t } = useI18n()
const tasks = useTasks()
const toast = useToast()

const HEIGHTS = [2160, 1440, 1080, 720, 640, 480]
const VIDEO_MBPS = [40, 20, 12, 8, 5, 3, 2, 1]
const FPS = [60, 30, 24]
const AUDIO_KBPS = [320, 192, 128, 96]

const open = computed({ get: () => transcodeTarget.value.length > 0, set: (o) => { if (!o) transcodeTarget.value = [] } })
const single = computed(() => (transcodeTarget.value.length === 1 ? transcodeTarget.value[0] : null))
const form = ref({ height: 0, video: 0, fps: 0, audio: 0 })
const info = ref<TranscodeInfo | null>(null)
const loading = ref(false)
const failed = ref('')
const busy = ref(false)

let seq = 0
watch(transcodeTarget, async (es) => {
  const my = ++seq
  info.value = null; failed.value = ''; loading.value = false
  if (!es.length) return
  form.value = { height: 0, video: 0, fps: 0, audio: 0 }
  if (es.length > 1) return
  loading.value = true
  try {
    const r = await filesApi.transcodeInfo(es[0].path)
    if (my === seq) info.value = r
  } catch (e) {
    if (my === seq) failed.value = errorMessage(e)
  } finally {
    if (my === seq) loading.value = false
  }
})

// 只列出低于源片的选项：放大或提高码率不会让画面变好。
const src = computed(() => info.value?.source)
const box = computed(() => (src.value ? Math.max(Math.min(src.value.width, src.value.height), (Math.max(src.value.width, src.value.height) * 9) / 16) : Infinity))
const heights = computed(() => HEIGHTS.filter((h) => h < box.value - 1))
const videoRates = computed(() => VIDEO_MBPS.filter((m) => !src.value || m * 1e6 < src.value.videoBitrate))
const fpsList = computed(() => FPS.filter((f) => !src.value || f < src.value.fps - 0.1))
const audioRates = computed(() => AUDIO_KBPS.filter((k) => !src.value?.audioBitrate || k * 1000 < src.value.audioBitrate))

const mbps = (b: number) => (b >= 1e6 ? `${(b / 1e6).toFixed(1)} Mbps` : `${Math.round(b / 1000)} kbps`)
const same = (detail?: string) => (detail ? t('transcode.sameAs', { v: detail }) : t('transcode.same'))
const summary = computed(() => {
  const s = src.value
  return s ? [`${s.width}×${s.height}`, s.videoCodec.toUpperCase(), s.hdr ? 'HDR' : '', s.audioCodec?.toUpperCase()].filter(Boolean).join(' · ') : ''
})
// 画面参数都没改且编码兼容：只换封装。
const remux = computed(() => !!info.value?.copyVideo && !form.value.height && !form.value.video && !form.value.fps)
const outName = computed(() => single.value?.name.replace(/\.[^.]+$/, '') + '.mp4')

async function submit() {
  busy.value = true
  const f = form.value
  const options = { height: f.height, fps: f.fps, videoBitrate: f.video * 1e6, audioBitrate: f.audio * 1000 }
  let created = 0
  try {
    for (const e of transcodeTarget.value) { await tasks.create('transcode', [e.path], undefined, options); created++ }
    transcodeTarget.value = []
  } catch (e) { toast.error(e) } finally {
    busy.value = false
    if (created) toast.info(t('transcode.started'), t('transcode.startedD', { n: created }))
  }
}
</script>

<template>
  <Modal v-model:open="open" :title="$t('transcode.title')" :description="single ? single.name : $t('transcode.nVideos', { n: transcodeTarget.length })" wide>
    <form id="transcode-form" class="grid gap-3" @submit.prevent="submit">
      <p v-if="loading" class="muted flex items-center gap-2 text-sm"><LoaderCircle class="h-4 w-4 animate-spin" />{{ $t('player.analyzing') }}</p>
      <p v-else-if="failed" class="text-sm text-red-600">{{ failed }}</p>
      <template v-else>
        <p v-if="summary" class="muted text-[13px]">{{ $t('transcode.source') }}{{ summary }}</p>
        <div class="grid gap-3 sm:grid-cols-2">
          <label class="field">{{ $t('transcode.resolution') }}
            <select v-model.number="form.height" class="input">
              <option :value="0">{{ same(src && `${src.width}×${src.height}`) }}</option>
              <option v-for="h in heights" :key="h" :value="h">{{ h === 1440 ? '2K (1440p)' : h === 2160 ? '4K (2160p)' : `${h}p` }}</option>
            </select>
          </label>
          <label class="field">{{ $t('transcode.videoBitrate') }}
            <select v-model.number="form.video" class="input">
              <option :value="0">{{ same(src && mbps(src.videoBitrate)) }}</option>
              <option v-for="m in videoRates" :key="m" :value="m">{{ m }} Mbps</option>
            </select>
          </label>
          <label class="field">{{ $t('transcode.fps') }}
            <select v-model.number="form.fps" class="input">
              <option :value="0">{{ same(src && String(Math.round(src.fps * 100) / 100)) }}</option>
              <option v-for="f in fpsList" :key="f" :value="f">{{ f }}</option>
            </select>
          </label>
          <label class="field">{{ $t('transcode.audioBitrate') }}
            <select v-model.number="form.audio" class="input" :disabled="!!src && !src.audioCodec">
              <option :value="0">{{ same(src?.audioBitrate ? mbps(src.audioBitrate) : undefined) }}</option>
              <option v-for="k in audioRates" :key="k" :value="k">{{ k }} kbps</option>
            </select>
          </label>
        </div>
        <p class="rounded-lg bg-[var(--surface-sunken)] px-3 py-2 text-[13px] leading-5">
          {{ single ? (remux ? $t('transcode.willRemux') : $t('transcode.willEncode')) : $t('transcode.willEither') }}
        </p>
        <p class="muted text-xs leading-5">{{ single ? $t('transcode.output', { name: outName }) : $t('transcode.outputMany') }}</p>
      </template>
    </form>
    <template #footer>
      <button class="btn" @click="open = false">{{ $t('common.cancel') }}</button>
      <button class="btn btn-primary" type="submit" form="transcode-form" :disabled="busy || loading || !!failed">{{ $t('transcode.start') }}</button>
    </template>
  </Modal>
</template>
