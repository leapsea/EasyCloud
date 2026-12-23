<script setup lang="ts">
import { onBeforeUnmount } from 'vue'
import VideoPlayer from '@/features/files/VideoPlayer.vue'
import type { FileEntry } from '@/api/files'
import { mediaSource } from '@/features/files/mediaSource'
import { usePlayer } from '@/stores/player'

/**
 * 应用级影片播放器，与 GlobalAudio 共用播放列表。放在应用层而不是各页面内，
 * 这样切换页面后列表仍能在音乐和影片之间连续播放。
 */
const player = usePlayer()
function download(e: FileEntry) {
  const a = document.createElement('a')
  a.href = mediaSource.value.url(e.path)
  a.download = e.name
  a.click()
}
onBeforeUnmount(() => player.close()) // 退出登录时停止播放
</script>

<template>
  <VideoPlayer :entry="player.kind === 'video' ? player.entry : null" @close="player.close()" @download="download" />
</template>
