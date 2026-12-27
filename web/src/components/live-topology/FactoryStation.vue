<script setup lang="ts">
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'
import { GATEWAY_STATIONS, type GatewayStation, type GatewayTrace } from '../../lib/gatewayTrace'

const props = defineProps<{ station: GatewayStation; trace?: GatewayTrace; running?: boolean; focus?: boolean }>()
const { t } = useI18n()
const steps = computed(() => props.trace?.steps.filter(step => step.station === props.station) ?? [])
const alarm = computed(() => {
  const trace = props.trace
  if (trace?.stopStation === props.station) {
    if (trace.stopReason) return 'flow.' + trace.stopReason
    return trace.limitOrigin ? 'filter.rateLimited' : 'flow.blockedHere'
  }
  if (props.station !== 'upstream' || !trace?.dispatched) return
  if (trace.limitOrigin === 'upstream') return 'filter.rateLimited'
  if (trace.status === 'failure') return 'filter.failure'
})
// Use the latest available measurement for the socket. Full ordered events
// (including repeated attempts) are always available in the inspector.
const reading = computed(() => {
  if (props.station === 'security' && props.trace?.localBypass) return t('liveTopology.flow.localBypass')
  for (const step of steps.value.slice().reverse()) {
    if (step.ttfbMs != null) return 'TTFB ' + step.ttfbMs + ' ms'
    if (step.queueDepth != null) return t('liveTopology.stats.queue') + ' ' + step.queueDepth
    if (step.candidates != null) return t('liveTopology.flow.candidates') + ' ' + step.candidates
    if (step.durationMs != null) {
      const kind = step.action === 'approval_decided' ? 'approval' : step.action === 'injection_scored' ? 'injection' : ''
      return (kind ? t(`liveStageTree.stage.${kind}`) + ' ' : '') + step.durationMs + ' ms'
    }
    if (step.attempt != null) return t('liveTopology.flow.attempts') + ' ' + step.attempt
  }
  return ''
})
</script>

<template>
  <button class="device station" type="button" :data-station="station" :title="t(`liveTopology.flow.${station}`)"
    :class="{ observed: steps.length, running, focus, blocked: alarm, failed: alarm && !trace?.limitOrigin }">
    <span class="name"><b>0{{ GATEWAY_STATIONS.indexOf(station) + 1 }}</b>{{ t(`liveTopology.flow.${station}`) }}</span>
    <span v-if="alarm" class="alarm">{{ t(`liveTopology.${alarm}`) }} ↩</span>
    <span v-else-if="reading" class="reading">{{ reading }}</span>
  </button>
</template>

<style scoped>
.station { --light: var(--kx-flow-outbound); color: var(--light); }
.observed { --light: var(--kx-flow-inbound); }
.blocked { --light: var(--kx-flow-warning); }
.failed { --light: var(--kx-flow-danger); }
.running::before, .blocked::before {
  content: ''; position: absolute; inset: -18%; border-radius: 50%; pointer-events: none;
  background: radial-gradient(ellipse, transparent 33%, color-mix(in srgb, var(--light) 33%, transparent) 50%, transparent 70%);
}
.name, .alarm, .reading {
  position: absolute; left: 50%; transform: translateX(-50%); padding: 3px 6px; font-weight: 600;
  display: block; white-space: nowrap; max-width: var(--label-width, 100%); text-overflow: ellipsis; overflow: hidden;
  border-radius: 5px; background: var(--kx-flow-label); color: var(--light); box-sizing: border-box;
}
.name { top: calc(50% + var(--radius) * .8); }
.name b { margin-right: 5px; font: bold 10px monospace; color: var(--kx-flow-muted); }
.running .name, .blocked .name { box-shadow: 0 0 0 1px var(--light), 0 0 12px color-mix(in srgb, var(--light) 50%, transparent); }
.station:is(:hover,:focus-visible,.lit) .name { color: var(--kx-flow-selected); box-shadow: 0 0 0 1px currentColor; }
.alarm, .reading { bottom: calc(50% + var(--radius) * 1.1); }
.alarm { background: var(--light); color: var(--kx-flow-surface); font-weight: bold; }
.reading { font-size: 11px; font-variant-numeric: tabular-nums; box-shadow: 0 0 0 1px var(--kx-flow-edge); color: var(--kx-flow-text); }
@container (max-width: 1024px) { .station:not(.focus) .reading { display: none; } }
@container (max-width: 768px) { .name b, .reading { display: none; } .name { padding-inline: 3px; } }
</style>
