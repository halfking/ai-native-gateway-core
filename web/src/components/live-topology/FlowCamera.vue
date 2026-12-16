<script setup lang="ts">
import { useI18n } from 'vue-i18n'
import { Aim, Minus, Plus, RefreshLeft, RefreshRight, Refresh } from '@element-plus/icons-vue'
import type { Motion } from '../../lib/flowSpace'

defineProps<{ focus?: boolean; zoom?: number }>()
const emit = defineEmits<{ move: [motion: Motion]; home: [focus: boolean] }>()
const { t } = useI18n()
</script>

<template>
  <div class="camera">
    <button type="button" class="focus" :aria-pressed="!!focus" data-camera="focus" @click="emit('home', !focus)">
      <Aim /> {{ t(focus ? 'liveTopology.flow.overview' : 'liveTopology.flow.focus') }}
    </button>
    <span class="mouse">{{ t('liveTopology.flow.orbit') }}</span>
    <span class="touch">{{ t('liveTopology.flow.touch') }}</span>
    <slot />
    <div class="tools">
      <button type="button" :aria-label="t('liveTopology.flow.turnLeft')" :title="t('liveTopology.flow.turnLeft')"
        data-camera="left" @click="emit('move', { yaw: .32 })"><RefreshLeft /></button>
      <button type="button" :aria-label="t('liveTopology.flow.turnRight')" :title="t('liveTopology.flow.turnRight')"
        data-camera="right" @click="emit('move', { yaw: -.32 })"><RefreshRight /></button>
      <button type="button" :aria-label="t('liveTopology.flow.zoomOut')" :title="t('liveTopology.flow.zoomOut')"
        data-camera="out" @click="emit('move', { zoom: .8 })"><Minus /></button>
      <output>{{ Math.round((zoom ?? 1) * 100) }}%</output>
      <button type="button" :aria-label="t('liveTopology.flow.zoomIn')" :title="t('liveTopology.flow.zoomIn')"
        data-camera="in" @click="emit('move', { zoom: 1.25 })"><Plus /></button>
      <button type="button" :aria-label="t('liveTopology.flow.home')" :title="t('liveTopology.flow.home')"
        data-camera="home" @click="emit('home', false)"><Refresh /></button>
    </div>
  </div>
</template>

<style scoped>
.camera, .tools, button { display: flex; align-items: center; }
.camera { padding: 4px 8px; gap: 12px; font-size: 11px; color: var(--kx-flow-muted); border-top: 1px solid var(--kx-flow-edge); }
.tools, .focus { background: var(--kx-flow-control); border-radius: 8px; }
.tools { margin-inline-start: auto; }
button { justify-content: center; min-width: 34px; height: 34px; border: 0; font: inherit; cursor: pointer; color: var(--kx-flow-text); background: transparent; }
button svg { width: 16px; flex: none; }
button:hover, button:focus-visible { color: var(--kx-flow-selected); }
.focus { gap: 6px; color: var(--kx-flow-outbound); padding-inline: 10px; }
output { min-width: 42px; text-align: center; font-variant-numeric: tabular-nums; }
.touch { display: none; }
@media (pointer: coarse), (max-width: 768px) {
  .camera { gap: 4px; padding-inline: 4px; flex-wrap: wrap; }
  button { min-width: 40px; height: 40px; }
  .mouse { display: none; }
  .touch { display: block; order: 3; text-align: center; width: 100%; }
}
@media (max-width: 480px) {
  .focus svg { display: none; }
  .focus { padding-inline: 5px; }
  output { min-width: 30px; }
}
</style>
