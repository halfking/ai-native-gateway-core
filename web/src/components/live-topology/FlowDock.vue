<script setup lang="ts">
import { computed, ref, useId, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { ArrowDown, Connection, Guide, Monitor } from '@element-plus/icons-vue'
import type { ActionEvent } from '../../composables/liveStreamStore'
import type { PanelEntry } from '../../composables/useLiveTopology'
import type { DockSummary } from '../../composables/useLiveStats'
import { admissionReason } from '../../lib/gatewayTrace'
import { isIdleMarker } from '../../lib/liveStreamIdle'
import RoutingDecisionTimeline from './RoutingDecisionTimeline.vue'

type Side = 'left' | 'right'
type Drawer = Side | 'routing'
const props = withDefaults(defineProps<{
  clients: PanelEntry[]; providers: PanelEntry[]; decisions?: ActionEvent[]; width: number
  /** 统计区间口径摘要（5m/1h/day）：提供时替代由 SSE 明细现算的总数/状态。 */
  clientSummary?: DockSummary
  providerSummary?: DockSummary
}>(), { decisions: () => [] })
const emit = defineEmits<{ collapse: [side: Side] }>()
const { t } = useI18n()
const id = useId()
const expanded = ref<Drawer[]>([])
const narrow = computed(() => props.width < 768)

function collapse(side: Drawer) {
  expanded.value = expanded.value.filter(s => s !== side)
  if (side !== 'routing') emit('collapse', side)
}

function toggle(side: Drawer) {
  if (expanded.value.includes(side)) return collapse(side)
  // Client requests and routing share the left drawer. On phones all three share it.
  const current = expanded.value.find(open => narrow.value || (open !== 'right' && side !== 'right'))
  if (current) collapse(current)
  expanded.value.push(side)
}

function escape(event: KeyboardEvent, side: Drawer) {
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
  return { side, title, total: String(total), detail, icon: client ? Monitor : Connection, status, metrics: metrics.filter(m => m.n), hint: metrics.find(m => m.key === status)!.text }
}

/** 统计区间摘要 → 卡片形状。总数、状态与分段都来自 useLiveStats（与统计面板同源）。 */
function fromSummary(side: Side, value: DockSummary, client: boolean) {
  return {
    side,
    title: value.title || (client ? t('liveTopology.panel.clients') : t('liveTopology.panel.providers')),
    total: value.totalText,
    detail: value.detail,
    icon: client ? Monitor : Connection,
    status: value.status,
    metrics: value.metrics,
    hint: value.hint,
  }
}

const cards = computed(() => {
  const title = t('liveTopology.decision.title')
  const total = props.decisions.length
  const detail = [title, t('liveTopology.panel.total', { n: total })].join(' · ')
  return [
    props.clientSummary ? fromSummary('left', props.clientSummary, true) : summary('left', props.clients),
    { side: 'routing' as const, title, total: String(total), detail, icon: Guide, status: '', metrics: [], hint: '' },
    props.providerSummary ? fromSummary('right', props.providerSummary, false) : summary('right', props.providers),
  ]
})
</script>

<template>
  <div class="docks" :class="{ narrow }">
    <div v-for="card in cards" :key="card.side" :class="card.side" @keydown.esc="escape($event, card.side)">
      <button type="button" class="summary" :data-testid="'flow-dock-' + card.side"
        :aria-expanded="expanded.includes(card.side)" :aria-controls="id + '-' + card.side"
        :aria-label="card.detail"
        :title="expanded.includes(card.side) ? t('liveTopology.flow.collapseList') : t('liveTopology.flow.expandList')"
        @click="toggle(card.side)">
        <component :is="card.icon" class="icon" aria-hidden="true" />
        <span class="title">{{ card.title }}</span>
        <ArrowDown class="caret" aria-hidden="true" />
        <span class="readout">
          <strong class="total">{{ card.total }}</strong>
          <span v-if="card.side !== 'routing'" class="hint" :class="card.status">{{ card.hint }}</span>
        </span>
        <span v-if="card.side !== 'routing'" class="strip" aria-hidden="true">
          <i v-for="m in card.metrics" :key="m.key" :class="m.key" :style="{ flexGrow: m.n }" />
        </span>
      </button>
      <div v-show="expanded.includes(card.side)" :id="id + '-' + card.side" class="drawer" :class="'live-topology__' + card.side">
        <RoutingDecisionTimeline v-if="card.side === 'routing'" embedded :decisions="decisions" />
        <slot v-else :name="card.side" />
      </div>
    </div>
  </div>
</template>

<style scoped>
.docks {
  --card-height: 56px;
  --drawer-top: calc(var(--card-height) + 6px);
  position: absolute;
  inset: 6px;
  z-index: 2;
  pointer-events: none;
}
.left { --accent: var(--kx-flow-outbound); }
.routing { --accent: var(--kx-flow-model); }
.right { --accent: var(--kx-flow-inbound); }
.left > *, .routing .drawer { left: 0; }
.routing .summary { left: 50%; transform: translateX(-50%); }
.right > * { right: 0; }
.summary {
  position: absolute;
  top: 0;
  display: grid;
  grid-template-columns: minmax(0, 1fr) 14px;
  grid-template-rows: 16px 18px 3px;
  align-items: center;
  gap: 3px 4px;
  width: min(180px, calc((100% - 12px) / 3));
  height: var(--card-height);
  box-sizing: border-box;
  padding: 5px 6px;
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
.icon { display: none; width: 16px; height: 16px; color: var(--accent); }
.caret { width: 14px; height: 14px; color: var(--kx-flow-muted); }
.summary[aria-expanded=true] .caret { transform: rotate(180deg); }
.title, .hint { white-space: nowrap; overflow: hidden; text-overflow: ellipsis; }
.title { font-size: 12px; font-weight: 600; }
.readout { grid-column: 1 / -1; display: flex; align-items: center; justify-content: space-between; gap: 6px; }
.total { font-size: 18px; line-height: 1; }
.hint { font-size: 11px; }
.strip { display: flex; grid-column: 1 / -1; height: 3px; border-radius: 3px; background: var(--kx-flow-edge); overflow: hidden; }
.strip i { background: currentColor; }
.success { color: var(--kx-flow-inbound); }
.inProgress { color: var(--kx-flow-outbound); }
.failure, .blockedHere { color: var(--kx-flow-danger); }
.rateLimited { color: var(--kx-flow-warning); }
.unavailable { color: var(--kx-flow-warning); }
.loading { color: var(--kx-flow-muted); }
.drawer {
  position: absolute;
  top: var(--drawer-top);
  width: min(364px, 100%);
  height: min(580px, 68dvh, calc(100% - var(--drawer-top)));
  pointer-events: auto;
  box-shadow: var(--kx-shadow-md);
  border-radius: 12px;
}
.routing .drawer {
  display: flex;
  flex-direction: column;
  height: auto;
  max-height: min(580px, 68dvh, calc(100% - var(--drawer-top)));
}
.drawer :deep(.cp), .drawer :deep(.pp), .drawer :deep(.zoom) { box-sizing: border-box; }
.drawer :deep(.cp__error), .drawer :deep(.pp__error) { overflow-wrap: anywhere; }
@media (height > 540px) {
  .docks:not(.narrow) { --card-height: 70px; --routing-height: 42px; inset: 8px 10px; }
  .docks:not(.narrow) .summary {
    grid-template-columns: 16px minmax(0, 1fr) 14px;
    grid-template-rows: 18px 24px 3px;
    gap: 4px 6px;
    padding: 7px 10px;
  }
  .docks:not(.narrow) .icon { display: block; }
  .docks:not(.narrow) .routing .summary {
    left: 0; top: var(--drawer-top); transform: none;
    display: flex; height: var(--routing-height);
  }
  .docks:not(.narrow) .routing .title { flex: 1; }
  .docks:not(.narrow) .routing .caret { order: 1; }
  .docks:not(.narrow) :is(.left, .routing) .drawer {
    --drawer-top: calc(var(--card-height) + var(--routing-height) + 12px);
  }
}
@media (max-height: 540px) {
  .docks { --card-height: 44px; top: 4px; }
  .summary { grid-template-rows: 16px 16px; padding-block: 3px; }
  .total { font-size: 16px; }
  .strip { display: none; }
}
</style>
