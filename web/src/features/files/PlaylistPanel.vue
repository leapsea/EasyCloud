<script setup lang="ts">
import { Film, Music, X } from 'lucide-vue-next'
import { mediaKind } from '@/components/fileKinds'
import { usePlayer } from '@/stores/player'

/**
 * 播放列表：点击切换，可逐条移除。音乐播放器（随主题）和影片播放器（深色）共用，
 * 颜色都从 currentColor 派生，无需区分主题。
 */
const player = usePlayer()
</script>

<template>
  <ul class="overflow-y-auto overscroll-contain" :aria-label="$t('player.playlist')">
    <li
      v-for="(e, i) in player.items" :key="e.path"
      class="flex items-center rounded-md hover:bg-current/10" :class="i === player.index && 'bg-current/5'"
    >
      <button
        class="flex min-w-0 flex-1 items-center gap-2 rounded-md px-2 py-1.5 text-left text-[13px] outline-none focus-visible:ring-2 focus-visible:ring-brand-500 active:opacity-70"
        :class="i === player.index && 'font-semibold'" :aria-current="i === player.index || undefined" :title="e.name" @click="player.jump(i)"
      >
        <component :is="mediaKind(e.mime) === 'video' ? Film : Music" class="h-3.5 w-3.5 shrink-0" :class="i === player.index ? 'text-brand-500' : 'opacity-60'" />
        <span class="truncate">{{ e.name }}</span>
      </button>
      <button
        class="flex h-7 w-7 shrink-0 items-center justify-center rounded-md opacity-60 outline-none hover:opacity-100 focus-visible:opacity-100 focus-visible:ring-2 focus-visible:ring-brand-500 active:opacity-40"
        :title="$t('player.removeFromPlaylist')" :aria-label="$t('player.removeFromPlaylist')" @click="player.remove(i)"
      ><X class="h-3.5 w-3.5" /></button>
    </li>
  </ul>
</template>
