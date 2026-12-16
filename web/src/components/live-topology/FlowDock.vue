<script setup lang="ts">
import { computed, ref, useId, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { ArrowDown, Connection, Monitor } from '@element-plus/icons-vue'
import type { PanelEntry } from '../../composables/useLiveTopology'
import { admissionReason } from '../../lib/gatewayTrace'
import { isIdleMarker } from '../../lib/liveStreamIdle'

type Side = 'left' | 'right'
const props = defineProps<{ clients: PanelEntry[]; providers: PanelEntry[]; width: number }>()
const emit = defineEmits<{ collapse: [side: Side] }>()
const { t } = useI18n()
const id = useId()
const expanded = ref<Side[]>([])
const narrow = computed(() => props.width < 768)

function collapse(side: Side) {
  expanded.value = expanded.value.filter(s => s !== side)
  emit('collapse', side)
}

function toggle(side: Side) {
  if (expanded.value.includes(side)) return collapse(side)
  if (narrow.value && expanded.value.length) collapse(expanded.value[0])
  expanded.value.push(side)
}

function escape(event: KeyboardEvent, side: Side) {
  if (!expanded.value.includes(side)) return
  event.stopPropagation()
  collapse(side)
  const group = event.currentTarget as HTMLElement
  group.querySelector('button')?.focus({ preventScroll: true })
}

// Keep the most recently opened drawer when leaving fullscreen or narrowing the plot.
watch(narrow, compact => {
  if (compact && expanded.value.length > 1) collapse(expanded.value[0])
})

function summary(side: Side, entries: PanelEntry[]) {
  const client = side === 'left'
  const counts = { success: 0, inProgress: 0, failure: 0, rateLimited: 0, blockedHere: 0 }
  for (const entry of entries) {
    if (isIdleMarker(entry)) continue
    if (entry.status === 'success') counts.success++
    else if ((entry.status === 'rate_limited' || entry.status === 'failure') && admissionReason(entry.errorKind ?? '')) counts.blockedHere++
    else if (entry.status === 'failure') counts.failure++
    else if (entry.status === 'rate_limited') counts.rateLimited++
    else counts.inProgress++
  }
  const metrics = Object.entries(counts).map(([key, n]) => {
    const label = key === 'blockedHere' ? t('liveTopology.flow.blockedHere') : t(`liveTopology.filter.${key}`)
    return { key, n, text: label + ' ' + n }
  })
  const total = metrics.reduce((sum, m) => sum + m.n, 0)
  const title = client ? t('liveTopology.panel.clients') : t('liveTopology.panel.providers')
  const status = client && counts.inProgress ? 'inProgress' : counts.blockedHere ? 'blockedHere'
    : counts.failure ? 'failure' : counts.rateLimited ? 'rateLimited' : client ? 'inProgress' : 'success'
  const detail = [title, t('liveTopology.panel.total', { n: total }), ...metrics.map(m => m.text)].join(' · ')
  return { side, title, total, detail, status, metrics: metrics.filter(m => m.n), hint: metrics.find(m => m.key === status)!.text }
}
const cards = computed(() => [summary('left', props.clients), summary('right', props.providers)])
</script>

<template>
  <div class="docks" :class="{ narrow }">
    <div v-for="card in cards" :key="card.side" :class="card.side" @keydown.esc="escape($event, card.side)">
      <button type="button" class="summary" :data-testid="'flow-dock-' + card.side"
        :aria-expanded="expanded.includes(card.side)" :aria-controls="id + '-' + card.side"
        :aria-label="card.detail"
        :title="expanded.includes(card.side) ? t('liveTopology.flow.collapseList') : t('liveTopology.flow.expandList')"
        @click="toggle(card.side)">
        <component :is="card.side === 'left' ? Monitor : Connection" class="icon" aria-hidden="true" />
        <span class="title">{{ card.title }}</span>
        <ArrowDown class="caret" aria-hidden="true" />
        <span class="readout">
          <strong class="total">{{ card.total }}</strong>
          <span class="hint" :class="card.status">{{ card.hint }}</span>
        </span>
        <span class="strip" aria-hidden="true">
          <i v-for="m in card.metrics" :key="m.key" :class="m.key" :style="{ flexGrow: m.n }" />
        </span>
      </button>
      <div v-show="expanded.includes(card.side)" :id="id + '-' + card.side" class="drawer" :class="'live-topology__' + card.side">
        <slot :name="card.side" />
      </div>
    </div>
  </div>
</template>

<style scoped>
.docks {
  --card-height: 70px;
  position: absolute;
  inset: 10px 12px 12px;
  z-index: 2;
  pointer-events: none;
}
.left { --accent: var(--kx-flow-outbound); }
.right { --accent: var(--kx-flow-inbound); }
.left > * { left: 0; }
.right > * { right: 0; }
.summary {
  position: absolute;
  top: 0;
  display: grid;
  grid-template-columns: 16px minmax(0, 1fr) 14px;
  grid-template-rows: 18px 24px 3px;
  align-items: center;
  gap: 4px 6px;
  width: min(228px, calc(50% - 4px));
  height: var(--card-height);
  box-sizing: border-box;
  padding: 7px 12px;
  border: 1px solid color-mix(in srgb, var(--accent) 28%, var(--kx-flow-edge));
  border-radius: 12px;
  background: linear-gradient(115deg, color-mix(in srgb, var(--accent) 8%, var(--kx-flow-label)), var(--kx-flow-label));
  backdrop-filter: blur(12px);
  color: var(--kx-flow-text);
  text-align: start;
  font: inherit;
  font-variant-numeric: tabular-nums;
  pointer-events: auto;
  cursor: pointer;
}
.summary:hover, .summary[aria-expanded=true] { border-color: var(--accent); }
.summary:focus-visible { outline: 2px solid var(--kx-flow-selected); outline-offset: 2px; }
.icon { width: 16px; height: 16px; color: var(--accent); }
.caret { width: 14px; height: 14px; color: var(--kx-flow-muted); }
.summary[aria-expanded=true] .caret { transform: rotate(180deg); }
.title, .hint { white-space: nowrap; overflow: hidden; text-overflow: ellipsis; }
.title { font-size: 12px; font-weight: 600; }
.readout { grid-column: 1 / -1; display: flex; align-items: center; justify-content: space-between; gap: 6px; }
.total { font-size: 22px; line-height: 1; }
.hint { font-size: 11px; }
.strip { display: flex; grid-column: 1 / -1; height: 3px; border-radius: 3px; background: var(--kx-flow-edge); overflow: hidden; }
.strip i { background: currentColor; }
.success { color: var(--kx-flow-inbound); }
.inProgress { color: var(--kx-flow-outbound); }
.failure, .blockedHere { color: var(--kx-flow-danger); }
.rateLimited { color: var(--kx-flow-warning); }
.drawer {
  position: absolute;
  top: calc(var(--card-height) + 8px);
  width: min(364px, 100%);
  height: min(580px, 68dvh, calc(100% - var(--card-height) - 8px));
  pointer-events: auto;
  box-shadow: var(--kx-shadow-md);
  border-radius: 12px;
}
.drawer :deep(.cp), .drawer :deep(.pp), .drawer :deep(.zoom) { box-sizing: border-box; }
.drawer :deep(.cp__error), .drawer :deep(.pp__error) { overflow-wrap: anywhere; }
.narrow { inset-inline: 6px; --card-height: 66px; }
.narrow .summary { padding: 5px 8px; column-gap: 4px; }
.narrow .total { font-size: 18px; }
</style>
