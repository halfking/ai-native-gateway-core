<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { Close, FullScreen } from '@element-plus/icons-vue'

defineProps<{ unavailable: boolean; links: number }>()
const spatial = defineModel<boolean>('spatial', { required: true })
const emit = defineEmits<{ links: [] }>()
const { t } = useI18n()
const stage = ref<HTMLElement>()
const control = ref<HTMLButtonElement>()
const native = ref(false)
const viewport = ref(false)
const expanded = computed(() => native.value || viewport.value)
const label = computed(() => t(expanded.value ? 'liveTopology.fullscreen.exit' : 'liveTopology.fullscreen.enter'))
let busy = false

function sync() {
  native.value = document.fullscreenElement === stage.value
}
function onKey(event: KeyboardEvent) {
  if (viewport.value && event.key === 'Escape' && !event.defaultPrevented) {
    viewport.value = false
    control.value?.focus({ preventScroll: true })
  }
}
function keepFocus(event: FocusEvent) {
  if (viewport.value && event.target instanceof Node && !stage.value?.contains(event.target)) {
    control.value?.focus({ preventScroll: true })
  }
}
async function toggle() {
  const el = stage.value
  if (!el || busy) return
  if (viewport.value) { viewport.value = false; return }
  busy = true
  try {
    if (document.fullscreenElement === el) await document.exitFullscreen()
    else if (el.requestFullscreen && document.fullscreenEnabled !== false) await el.requestFullscreen()
    else viewport.value = true
  } catch {
    // Embedded browsers can expose the API but deny the request.
    if (stage.value === el && !document.fullscreenElement) viewport.value = true
  } finally {
    busy = false
  }
}
onMounted(() => {
  document.addEventListener('fullscreenchange', sync)
  document.addEventListener('keydown', onKey)
  document.addEventListener('focusin', keepFocus)
})
onBeforeUnmount(() => {
  document.removeEventListener('fullscreenchange', sync)
  document.removeEventListener('keydown', onKey)
  document.removeEventListener('focusin', keepFocus)
  if (stage.value && stage.value === document.fullscreenElement) void document.exitFullscreen().catch(() => {})
})
</script>

<template>
  <section ref="stage" class="flow-stage" :aria-label="t('liveTopology.flow.title')"
    :class="{ plane: !spatial, 'is-fullscreen': expanded, 'viewport-fullscreen': viewport }">
    <header class="flow-bar">
      <strong>{{ t(spatial ? 'liveTopology.flow.factory' : 'liveTopology.flow.title') }}</strong>
      <span class="hint">{{ t('liveTopology.flow.hint') }}</span>
      <button type="button" class="links" @click="emit('links')">{{ t('liveTopology.flow.links') }} · {{ links }}</button>
      <div class="switch">
        <button type="button" :disabled="unavailable" :aria-pressed="spatial" @click="spatial = true">3D</button>
        <button type="button" :aria-pressed="!spatial" @click="spatial = false">2D</button>
      </div>
      <button ref="control" type="button" class="expand" data-flow-fullscreen :data-testid="expanded ? 'fullscreen-exit' : 'fullscreen-enter'"
        :aria-label="label" :title="label" :aria-pressed="expanded" @click="toggle">
        <Close v-if="expanded" aria-hidden="true" /><FullScreen v-else aria-hidden="true" />
        <span>{{ label }}</span>
      </button>
    </header>
    <slot />
  </section>
</template>

<style scoped>
.flow-stage {
  display: flex; flex: 1; flex-direction: column; min-height: 665px;
  overflow: hidden; border-radius: 14px; background: var(--kx-flow-surface); color: var(--kx-flow-text);
  border: 1px solid var(--kx-flow-edge); font-size: 12px;
}
.plane { min-height: 980px; --plot-min: 910px; }
.plane :slotted(.plot) { padding-top: 90px; }
.flow-bar, .switch, .expand { display: flex; align-items: center; gap: 8px; }
.flow-bar { min-height: 44px; padding: 4px 12px; border-bottom: 1px solid var(--kx-flow-edge); flex: none; }
.flow-bar strong { font-size: 14px; white-space: nowrap; overflow: hidden; text-overflow: ellipsis; }
.hint { color: var(--kx-flow-muted); font-size: 11px; }
.links { margin-inline-start: auto; }
button {
  font: inherit; color: inherit; background: transparent; border: 0; cursor: pointer;
  border-radius: 6px; min-height: 34px; padding-inline: 8px; white-space: nowrap;
}
button:focus-visible { outline: 2px solid var(--kx-flow-outbound); outline-offset: -2px; }
.switch, .expand { gap: 0; background: var(--kx-flow-control); border-radius: 6px; }
.switch [aria-pressed=true], .expand:hover { color: var(--kx-flow-surface); background: var(--kx-flow-outbound); font-weight: 700; }
.switch :disabled { cursor: default; opacity: .5; }
.expand { gap: 6px; justify-content: center; color: var(--kx-flow-outbound); }
.expand svg { width: 16px; height: 16px; }
.flow-stage.is-fullscreen {
  box-sizing: border-box; width: 100%; height: 100dvh; min-height: 0;
  border: 0; border-radius: 0; overflow: auto; overscroll-behavior: contain;
  padding: env(safe-area-inset-top) env(safe-area-inset-right) env(safe-area-inset-bottom) env(safe-area-inset-left);
}
.is-fullscreen:not(.plane) { --plot-min: 440px; }
.is-fullscreen .flow-bar { position: sticky; top: 0; z-index: 10; background: var(--kx-flow-surface); }
.viewport-fullscreen { position: fixed; inset: 0; z-index: 3000; }
:global(html:has(.flow-stage.viewport-fullscreen)) { overflow: hidden; }
@media (max-width: 768px) {
  .hint, .expand span { display: none; }
  .flow-bar { padding-inline: 4px; gap: 4px; }
  button { min-height: 40px; min-width: 40px; }
  .flow-bar strong { font-size: 12px; }
}
/* Give the scene the second row on landscape phones. The view controls
   share the first row with the mode switch, above the live canvas. */
@media (min-width: 640px) and (max-height: 540px) {
  .flow-stage.is-fullscreen:not(.plane) {
    display: grid; grid-template-columns: auto minmax(0, 1fr);
    grid-template-rows: auto minmax(265px, 1fr); --plot-min: 265px;
  }
  .is-fullscreen:not(.plane) > :deep(*) { grid-column: 1 / -1; }
  .is-fullscreen:not(.plane) .flow-bar { grid-column: 2; grid-row: 1; padding-block: 0; }
  .is-fullscreen:not(.plane) :deep(.camera) {
    grid-column: 1; grid-row: 1; padding-block: 0; border-top: 0; position: sticky; top: 0;
    background: var(--kx-flow-surface); z-index: 10;
  }
  .is-fullscreen:not(.plane) :deep(:is(.mouse,.touch,footer,.monitor .track,.monitor .request,.station .name b)) { display: none; }
  .is-fullscreen:not(.plane) .flow-bar :is(strong,.hint,.expand span) { display: none; }
  .is-fullscreen :deep(.services button) { min-height: 44px; padding-block: 1px; }
  .is-fullscreen :deep(.docks) { --card-height: 44px; top: 4px; }
  .is-fullscreen :deep(.docks .summary) { width: 26%; display: flex; padding: 4px; gap: 5px; }
  .is-fullscreen :deep(.summary :is(.strip,.hint)) { display: none; }
  .is-fullscreen :deep(.summary .total) { font-size: 15px; }
  .is-fullscreen :deep(.monitor) { width: 42%; top: 4px; display: block; }
  .is-fullscreen :deep(.monitor .motion) { max-width: 100%; }
}
</style>
