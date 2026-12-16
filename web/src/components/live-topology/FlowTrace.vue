<script setup lang="ts">
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'
import { resultKey } from '../../lib/factoryPlayback'
import { RefreshRight } from '@element-plus/icons-vue'
import { GATEWAY_STATIONS, type GatewayTrace, type GatewayStation } from '../../lib/gatewayTrace'

const props = defineProps<{ trace: GatewayTrace; station?: GatewayStation; live?: boolean }>()
const emit = defineEmits<{ replay: []; inspect: [id: string] }>()
const { t, te } = useI18n()
const steps = computed(() => props.trace.steps.filter(step => !props.station || step.station === props.station))
const aliases: Record<string, string> = {
  arrive: 'requestJourneys.event.request_received', node_switch: 'requestJourneys.event.node_switched',
  model_switch: 'requestJourneys.event.model_switched', upstream_request: 'trace.stage.upstream_request',
  approval_decided: 'liveStageTree.stage.approval', injection_scored: 'liveStageTree.stage.injection',
  sanitize_applied: 'liveStageTree.stage.sanitize', tools_restored: 'liveTopology.flow.toolsRestored',
  reply: 'liveStageTree.stage.reply', no_route: 'liveStageTree.error.kind.no_route',
}
const duration = computed(() => props.trace.latencyMs ?? props.trace.steps.slice().reverse().find(s => s.latencyMs != null)?.latencyMs)
function label(action: string) {
  const key = [aliases[action], 'requestJourneys.event.' + action, 'liveTopology.decision.action.' + action]
    .find(key => key && te(key))
  return key ? t(key) : action
}
</script>

<template>
  <div class="trace" :class="{ nested: station }" data-flow-trace>
    <span v-if="steps.length" class="source">{{ t('liveTopology.flow.observed') }}</span>
    <span v-else class="source">{{ t(station ? 'liveTopology.decision.empty' : 'liveTopology.flow.noTrace') }}</span>
    <div v-if="steps.length || !station || trace.stopStation === station" class="actions">
      <span v-if="!station || station === trace.stopStation" class="result">
        {{ t(`liveTopology.flow.${resultKey(trace)}`) }} <b v-if="duration != null">{{ duration }} ms</b>
      </span>
      <component :is="station ? 'span' : 'button'" v-for="(step, i) of steps" :key="i"
        :type="station ? undefined : 'button'" :class="step.tone" :data-flow-event="step.action"
        @click="emit('inspect', 'station:' + GATEWAY_STATIONS.indexOf(step.station))">
        <span>{{ step.seq ?? i + 1 }} · {{ label(step.action) }}</span>
        <b v-if="station && step.latencyMs != null">{{ step.latencyMs }} ms</b>
        <b v-if="step.durationMs != null">{{ step.durationMs }} ms</b>
        <b v-if="step.ttfbMs != null">TTFB {{ step.ttfbMs }} ms</b>
        <b v-if="step.candidates != null">{{ t('liveTopology.flow.candidates') }} {{ step.candidates }}</b>
        <b v-if="step.weight != null">{{ t('liveTopology.flow.weight') }} {{ step.weight }}</b>
        <b v-if="step.attempt != null">{{ t('liveTopology.flow.attempts') }} {{ step.attempt }}</b>
        <b v-if="step.queueDepth != null">{{ t('liveTopology.stats.queue') }} {{ step.queueDepth }}</b>
      </component>
    </div>
    <button v-if="!station && live" type="button" class="replay" data-flow-replay @click="emit('replay')">
      <RefreshRight /> {{ t('liveTopology.flow.replay') }}
    </button>
  </div>
</template>

<style scoped>
.trace, .actions, .actions > *, .replay { display: flex; align-items: center; gap: 6px; }
.trace { padding: 0 8px; border-top: 1px solid var(--kx-flow-edge); min-height: 42px; }
.source { color: var(--kx-flow-muted); font-size: 11px; flex: none; max-width: 44%; }
.actions { flex: 1; overflow-x: auto; padding-block: 4px; }
.actions > *, button { font: inherit; white-space: nowrap; border: 0; color: inherit; background: transparent; }
.actions > * { padding: 6px; background: var(--kx-flow-control); border-radius: 6px; }
button { cursor: pointer; min-height: 32px; }
button:hover, button:focus-visible { color: var(--kx-flow-selected); }
.actions .success { color: var(--kx-flow-inbound); }
.actions .failure { color: var(--kx-flow-danger); }
.actions .retry { color: var(--kx-flow-warning); }
.replay { margin-inline-start: auto; color: var(--kx-flow-outbound); }
.replay svg { width: 14px; }
.nested { background: var(--kx-flow-surface); border-radius: 8px; padding: 8px; align-items: start; color: var(--kx-flow-text); }
.nested, .nested .actions { flex-direction: column; }
.nested .actions { align-items: stretch; max-width: 100%; }
.nested .actions > * { white-space: normal; flex-wrap: wrap; }
.nested .source { max-width: none; }
</style>
