<script setup lang="ts">
import { computed, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import type { Service, ServiceKey } from '../../lib/factoryServices'
import { GATEWAY_STATIONS } from '../../lib/gatewayTrace'
import type { Projection } from '../../lib/flowProjection'

const props = defineProps<{
  rows: Service[]
  selected?: ServiceKey
  projection?: Projection
  size: { width: number; height: number }
}>()
const emit = defineEmits<{ inspect: [key: ServiceKey] }>()
const { t } = useI18n()
const hover = ref<ServiceKey>()
const focused = ref<ServiceKey>()
const branch = computed(() => {
  const key = hover.value || focused.value || props.selected
  const row = props.rows.find(item => key ? item.key === key : item.active)
  if (!row?.station || !props.projection) return
  const pin = props.projection.anchors.get('station:' + GATEWAY_STATIONS.indexOf(row.station))
  if (!pin) return
  const { width, height } = props.size
  const start = width * (props.rows.indexOf(row) + .5) / props.rows.length
  const y = pin.y + pin.size
  return { key: row.key, active: row.active, x: pin.x, y,
    d: 'M' + start + ',' + height + ' C' + start + ',' + (height - 76) + ' ' + pin.x + ',' + (y + 68) + ' ' + pin.x + ',' + y }
})
function caption(row: Service) {
  if (row.reading) return row.reading
  return t(`liveTopology.service.${row.metric}`) + ' · ' + (row.count ?? '—')
}
</script>

<template>
  <div class="services">
    <svg v-if="branch" class="lead" :class="[branch.key, { pulse: branch.active }]"
      :width="size.width" :height="size.height" aria-hidden="true">
      <path :d="branch.d" /><circle :cx="branch.x" :cy="branch.y" r="3" />
    </svg>
    <button v-for="row of rows" :key="row.key" type="button" :data-service="row.key" aria-haspopup="dialog"
      :class="[row.key, { pulse: row.active, linked: branch?.key === row.key || selected === row.key }]"
      :title="t(`liveTopology.service.${row.key}`) + ' · ' + caption(row)"
      @mouseenter="hover = row.key" @mouseleave="hover = undefined"
      @focus="focused = row.key" @blur="focused = undefined" @click="emit('inspect', row.key)">
      <svg class="instrument" viewBox="0 0 44 44" aria-hidden="true">
        <path class="rim" d="M22 2 40 12V32L22 42 4 32V12Z" />
        <path v-if="row.key === 'governance'" d="M22 10 32 14V22Q32 29 22 34 12 29 12 22V14Z M17 21l4 4 7-8" />
        <g v-else-if="row.key === 'intent'">
          <path d="M14 22h5c6 0 3-8 10-8 M19 22c6 0 3 8 10 8 M19 22h10" />
          <circle cx="13" cy="22" r="3"/><circle v-for="y of [14,22,30]" :key="y" cx="31" :cy="y" r="2"/>
        </g>
        <g v-else-if="row.key === 'probe'">
          <circle cx="22" cy="22" r="12" /><circle cx="22" cy="22" r="7" opacity=".45" />
          <path class="sweep" d="M22 22 22 10A12 12 0 0 1 33 17Z"/><circle cx="17" cy="28" r="1.5" />
        </g>
        <path v-else-if="row.key === 'analysis'" d="M10 23h6l3-9 5 16 4-10 2 3h4 M14 33h16 M14 11h16" />
        <g v-else>
          <ellipse cx="22" cy="15" rx="10" ry="4" />
          <path d="M12 15v14c0 5 20 5 20 0V15 M12 22c0 5 20 5 20 0" />
        </g>
      </svg>
      <span dir="auto"><strong>{{ t(`liveTopology.service.${row.key}`) }}</strong><small>{{ caption(row) }}</small></span>
    </button>
  </div>
</template>

<style scoped>
.services {
  direction: ltr; display: grid; grid-template-columns: repeat(5, minmax(0, 1fr)); position: relative; flex: none;
  border-top: 1px solid var(--kx-flow-edge); background: var(--kx-flow-surface);
}
.governance { --accent: var(--kx-flow-inbound); }
.intent { --accent: var(--kx-flow-selected); }
.probe { --accent: var(--kx-flow-outbound); }
.analysis { --accent: var(--kx-flow-danger); }
.memora { --accent: color-mix(in srgb, var(--kx-flow-outbound), var(--kx-flow-danger)); }
button {
  display: flex; position: relative; gap: 10px; justify-content: center; align-items: center;
  min-height: 62px; padding: 6px; font: inherit; cursor: pointer; background: transparent; color: var(--kx-flow-text);
  border: 0; border-top: 2px solid transparent;
}
button + button { border-inline-start: 1px solid var(--kx-flow-edge); }
button::before {
  content: ''; width: 26px; height: 2px; position: absolute; top: -2px; background: var(--accent);
  box-shadow: 0 0 10px var(--accent);
}
button:is(:hover,:focus-visible,.linked,.pulse) {
  border-top-color: var(--accent); background: linear-gradient(color-mix(in srgb, var(--accent) 14%, transparent), transparent);
}
span { min-width: 0; text-align: start; }
strong, small { display: block; white-space: nowrap; overflow: hidden; text-overflow: ellipsis; }
small { margin-top: 3px; font-size: 11px; color: var(--kx-flow-muted); font-variant-numeric: tabular-nums; }
svg { stroke: var(--accent); fill: none; stroke-width: 1.8; stroke-linecap: round; stroke-linejoin: round; }
.instrument { width: 36px; height: 36px; flex: none; }
.rim, .sweep { fill: color-mix(in srgb, var(--accent) 14%, transparent); stroke-width: 1; }
.rim { stroke-opacity: .45; }
.lead { position: absolute; bottom: 100%; left: 0; z-index: 1; pointer-events: none; stroke-dasharray: 4 7; opacity: .75; }
.lead circle { fill: var(--accent); stroke: none; }
@media (prefers-reduced-motion: no-preference) {
  .lead.pulse { animation: signal .65s linear infinite; }
  .pulse .instrument { animation: shine .6s ease-in-out alternate infinite; }
  .probe:is(.pulse,.linked) .sweep { transform-origin: center; animation: scan 1.5s linear infinite; }
}
@keyframes signal { to { stroke-dashoffset: -22; } }
@keyframes shine { to { filter: drop-shadow(0 0 5px var(--accent)); } }
@keyframes scan { to { transform: rotate(1turn); } }
@media (max-width: 1024px) {
  button { gap: 5px; }
  .instrument { width: 30px; height: 30px; }
}
@media (max-width: 768px) {
  button { flex-direction: column; gap: 3px; padding: 4px 2px; }
  span { max-width: 100%; text-align: center; font-size: 11px; }
  small { display: none; }
  strong { white-space: normal; overflow-wrap: anywhere; line-height: 1.15; }
  .instrument { width: 26px; height: 26px; }
}
</style>
