<script setup lang="ts">
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'
import { resultKey, type Cue } from '../../lib/factoryPlayback'
import { GATEWAY_STATIONS, type GatewayTrace } from '../../lib/gatewayTrace'

const props = defineProps<{ id: string; trace?: GatewayTrace; selected: boolean; cue?: Cue }>()
const emit = defineEmits<{ inspect: [id: string] }>()
const { t } = useI18n()
const outcome = computed(() => props.trace && resultKey(props.trace))
const direction = computed(() => {
  const cue = props.cue
  if (!cue || cue.stopped) return ''
  return cue.returning ? 'inbound' : cue.retry ? 'retryPath' : 'outbound'
})
</script>

<template>
  <section class="monitor" :class="outcome" :aria-label="t('liveTopology.flow.factory')" data-factory-monitor>
    <div v-if="trace && outcome" class="readout">
      <span class="request" :title="id">{{ t(selected ? 'liveTopology.flow.selected' : 'liveTopology.flow.latest') }} · <bdi>{{ id.length > 18 ? "…" + id.slice(-10) : id }}</bdi></span>
      <strong :data-outcome="outcome">{{ t(`liveTopology.flow.${outcome}`) }}</strong>
      <span v-if="trace.latencyMs != null" class="time">{{ trace.latencyMs }} ms</span>
    </div>
    <div v-else>{{ t('liveTopology.flow.replayHint') }}</div>
    <div class="track">
      <button v-for="(station, i) of GATEWAY_STATIONS" :key="station" type="button" :data-step="station"
        :class="{ active: cue?.station === i, observed: trace?.steps.some(s => s.station === station), blocked: trace?.stopStation === station }"
        :title="t(`liveTopology.flow.${station}`)" :aria-label="t(`liveTopology.flow.${station}`)"
        @click="emit('inspect', 'station:' + i)" />
    </div>
    <div class="motion" :class="{ returning: cue?.returning }">
      <template v-if="direction">
        {{ cue?.returning || cue?.retry ? '←' : '→' }} {{ t(`liveTopology.flow.${direction}`) }}
        <template v-if="cue && cue.station >= 0"> · {{ t(`liveTopology.flow.${GATEWAY_STATIONS[cue.station]}`) }}</template>
      </template>
      <template v-else-if="trace?.stopStation">{{ t(`liveTopology.flow.${trace.stopStation}`) }} · {{ t('liveTopology.flow.inbound') }} ↩</template>
      <template v-else-if="trace">{{ t(trace.steps.length ? 'liveTopology.flow.observed' : 'liveTopology.flow.noTrace') }}<span v-if="trace.steps.length"> · {{ trace.steps.length }}</span></template>
      <template v-else>{{ t('liveTopology.flow.schematic') }}</template>
    </div>
  </section>
</template>

<style scoped>
.monitor {
  --signal: var(--kx-flow-outbound); pointer-events: none;
  position: absolute; z-index: 1; top: 13px; left: 50%; transform: translateX(-50%);
  width: min(420px, calc(100% - 504px)); text-align: center; font-variant-numeric: tabular-nums;
  color: var(--kx-flow-muted); font-size: 12px; line-height: 18px;
}
.delivered { --signal: var(--kx-flow-inbound); }
.limitedHere, .limitedUpstream, .limitedUnknown { --signal: var(--kx-flow-warning); }
.budgetBlocked, .ingressFull, .loopBlocked, .blockedHere, .returningError { --signal: var(--kx-flow-danger); }
.readout, .track { display: flex; align-items: center; justify-content: center; gap: 12px; }
.readout > *, .motion { overflow: hidden; white-space: nowrap; text-overflow: ellipsis; }
.request { font-size: 11px; }
strong { color: var(--signal); flex-shrink: 0; max-width: 78%; font-size: 14px; }
.time { color: var(--kx-flow-text); flex: none; }
.track { gap: 5px; direction: ltr; }
button { pointer-events: auto; flex: 1; padding: 0; border: 0; cursor: pointer; height: 26px; background: none; }
button::after { display: block; content: ''; height: 4px; border-radius: 2px; background: var(--kx-flow-edge); }
.observed::after { background: var(--kx-flow-outbound); }
.blocked::after { background: var(--signal); }
.active::after, button:hover::after, button:focus-visible::after { background: var(--kx-flow-text); box-shadow: 0 0 12px var(--signal); }
.returning { color: var(--signal); }
@container (width < 768px) {
  .monitor { width: calc(100% - 16px); top: 66px; display: flex; align-items: center; justify-content: center; gap: 10px; font-size: 11px; }
  .readout { min-width: 0; gap: 6px; }
  .track, .request { display: none; }
  .readout strong { font-size: 12px; }
  .motion { max-width: 48%; }
}
@media (height > 540px) {
  @container (min-width: 768px) {
    .monitor.compact {
      top: 6px; width: min(570px, calc(100% - 404px));
      display: grid; grid-template-columns: minmax(0, 1fr) auto; column-gap: 10px;
    }
    .compact .track { grid-column: 1 / -1; grid-row: 2; }
    .compact .motion { max-width: 210px; }
  }
}
@media (max-height: 540px) {
  .monitor { width: 94%; top: 54px; display: flex; justify-content: center; gap: 10px; }
  .motion { max-width: 42%; }
  .track, .request { display: none; }
}
</style>
