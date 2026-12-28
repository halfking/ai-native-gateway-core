<script setup lang="ts">
import { computed, onMounted, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { Close } from '@element-plus/icons-vue'
import FlowTrace from './FlowTrace.vue'
import MemoraQueue from './MemoraQueue.vue'
import { branchLabel, serviceKeys, serviceStation, type Service } from '../../lib/factoryServices'
import { GATEWAY_STATIONS } from '../../lib/gatewayTrace'
import type { FlowLayout, StageProps } from '../../lib/liveFlow'
import { GATEWAY_CORE_ID, GATEWAY_MODULES, type TopoNode } from '../../types/liveTopology'

const props = defineProps<{
  id: string
  service?: Service
  layout: FlowLayout
  stage: StageProps
  spatial: boolean
  label: (id: string) => string
}>()
const emit = defineEmits<{ inspect: [id: string]; close: []; filter: [node: TopoNode]; 'toggle-probe': [] }>()
const { t } = useI18n()
const panel = ref<HTMLElement>()
const node = computed(() => props.layout.points.find(p => p.id === props.id))
const link = computed(() => props.layout.links.find(l => l.id === props.id))
const moduleKey = computed(() => GATEWAY_MODULES.find(m => 'module:' + m.key === props.id)?.key)
const stat = computed(() => moduleKey.value && props.stage.gatewayStats?.[moduleKey.value])
const gateway = computed(() => node.value?.id === GATEWAY_CORE_ID)
const related = computed(() => props.layout.links.filter(l => l.from === props.id || l.to === props.id))
const metrics = computed(() => link.value ?? node.value?.metric)
const stations = computed(() => {
  const [kind, index] = props.id.split(':')
  if (kind !== 'rail' && kind !== 'station') return []
  return GATEWAY_STATIONS.slice(Number(index), Number(index) + (kind === 'rail' ? 2 : 1))
})
const title = computed(() => {
  if (props.service) return t(`liveTopology.service.${props.service.key}`)
  if (stations.value.length) return stations.value.map(key => t(`liveTopology.flow.${key}`)).join(' → ')
  if (link.value) return props.label(link.value.from) + ' → ' + props.label(link.value.to)
  if (moduleKey.value) return t(`liveTopology.gateway.${moduleKey.value}`)
  if (node.value) return props.label(node.value.id)
  return t('liveTopology.flow.links')
})
const modes = ['auto', 'direct', 'explicit'] as const
function focusPanel() {
  if (!panel.value) return
  panel.value.scrollTop = 0
  panel.value.focus({ preventScroll: true })
  panel.value.scrollIntoView?.({ block: 'nearest' })
}
onMounted(focusPanel)
watch(() => props.id, focusPanel, { flush: 'post' })
</script>

<template>
  <aside ref="panel" tabindex="-1" role="dialog" data-flow-detail :aria-label="title"
    @keydown.esc.stop.prevent="emit('close')" @click.stop>
    <header>
      <strong>{{ title }}</strong>
      <button type="button" :aria-label="t('liveTopology.zoom.close')" @click="emit('close')"><Close /></button>
    </header>
    <template v-if="service">
      <p>{{ t(`liveTopology.service.${service.key}Info`) }}</p>
      <dl v-if="service.key !== 'probe' || stage.showProbe">
        <dt>{{ service.key === 'probe' ? t('liveTopology.service.origin') : t('liveTopology.service.request') }}</dt>
        <dd>{{ service.reading || t('liveTopology.service.unknown') }}</dd>
        <template v-if="service.key === 'intent' && stage.trace?.services?.confidence != null">
          <dt>{{ t('liveTopology.service.confidence') }}</dt><dd>{{ Math.round(stage.trace.services.confidence * 100) }}%</dd>
        </template>
        <template v-if="service.key === 'probe' && stage.trace?.services?.probe?.attempt != null">
          <dt>{{ t('liveTopology.service.attempt') }}</dt><dd>{{ stage.trace.services.probe.attempt }}</dd>
        </template>
        <template v-if="service.key === 'analysis' && stage.trace?.services?.source">
          <dt>{{ t('liveStageTree.detail.field.errorSource') }}</dt><dd>{{ t(`liveTopology.service.${stage.trace.services.source}`) }}</dd>
        </template>
      </dl>
      <strong>{{ t('liveTopology.service.window') }}</strong>
      <dl>
        <dt>{{ t(`liveTopology.service.${service.metric}`) }}</dt>
        <dd>{{ service.count ?? service.reading ?? '—' }}</dd>
        <template v-for="item of (service.key === 'intent' ? stage.selection?.autoTasks : [])" :key="item.type">
          <dt>{{ item.type }}</dt><dd>{{ item.count }}</dd>
        </template>
      </dl>
      <button v-if="service.key === 'probe'" type="button" data-service-probes role="switch" :aria-checked="!!stage.showProbe"
        @click="emit('toggle-probe')">{{ t('liveTopology.filter.showProbe') }} <b>{{ stage.showProbe ? '✓' : '○' }}</b></button>
      <MemoraQueue v-if="service.key === 'memora'" />
      <button v-if="spatial && service.station" type="button" class="jump" @click="emit('inspect', 'station:' + GATEWAY_STATIONS.indexOf(service.station))">
        {{ t(`liveTopology.flow.${service.station}`) }} ›
      </button>
    </template>
    <template v-if="stations.length">
      <section v-for="key of stations" :key="key">
        <strong v-if="stations.length > 1">{{ t(`liveTopology.flow.${key}`) }}</strong>
        <p>{{ t(key === 'security' && stage.trace?.localBypass ? 'liveTopology.flow.localBypass' : `liveTopology.flow.${key}Info`) }}</p>
        <FlowTrace v-if="stage.trace" :trace="stage.trace" :station="key" />
        <p v-if="key === 'queue' && stage.queueDepth != null">{{ t('liveTopology.lane.queue', { n: stage.queueDepth }) }}</p>
      </section>
      <button type="button" @click="emit('inspect', GATEWAY_CORE_ID)">{{ t('liveTopology.flow.inspectGateway') }}</button>
    </template>
    <template v-if="metrics">
      <p v-if="node && !gateway">
        {{ t(`liveTopology.column.${node.column}`) }} · {{ node.isAggregate ? t('liveTopology.node.aggregate', { n: node.metric.requests }) : node.sub }}
        {{ !node.isAggregate ? t(`liveTopology.health.${node.health}`) : '' }}
        {{ node.providerCode && stage.localProviderCodes?.has(node.providerCode) ? t('liveTopology.provider.direct') : '' }}
      </p>
      <dl>
        <dt>{{ t('liveTopology.stats.requests') }}</dt><dd>{{ metrics.requests }}</dd>
        <dt>{{ t('liveTopology.stats.failures') }}</dt><dd>{{ metrics.failure }}</dd>
        <template v-if="node">
          <dt>{{ t('liveTopology.stats.inFlight') }}</dt><dd>{{ node.metric.inFlight }}</dd>
          <dt>Tokens</dt><dd>{{ node.metric.tokens.toLocaleString() }}</dd>
        </template>
        <template v-if="gateway && stage.queueDepth != null">
          <dt>{{ t('liveTopology.stats.queue') }}</dt><dd>{{ stage.queueDepth }}</dd>
        </template>
        <template v-if="metrics.lastLatencyMs != null && !node?.isAggregate && (!link || link.sourceIds.length === 1)">
          <dt>{{ t('liveTopology.flow.latency') }}</dt><dd>{{ metrics.lastLatencyMs }} ms</dd>
        </template>
        <template v-for="(count, name) in link?.protocolCounts" :key="name">
          <dt>{{ name }}</dt><dd>{{ count }}</dd>
        </template>
      </dl>
    </template>
    <button v-if="spatial && node && !gateway && !node.isAggregate" type="button" class="filter" @click="emit('filter', node)">
      {{ t('liveTopology.flow.filter') }}
    </button>
    <template v-if="moduleKey">
      <dl>
        <dt>{{ t('liveTopology.flow.hits') }}</dt><dd>{{ stat?.count ?? '—' }}</dd>
        <dt>{{ t('liveTopology.stats.failures') }}</dt><dd>{{ moduleKey === 'errorRecord' ? stat?.errors : '—' }}</dd>
        <template v-if="moduleKey === 'modelSelect' && stage.selection">
          <template v-for="mode in modes" :key="mode">
            <dt>{{ t(`liveTopology.selection.${mode}`) }}</dt>
            <dd>{{ mode === 'direct' && !stage.directMeasured ? '—' : stage.selection[mode] }}</dd>
          </template>
        </template>
      </dl>
      <button type="button" @click="emit('inspect', GATEWAY_CORE_ID)">← {{ t('liveTopology.gateway.title') }}</button>
    </template>
    <template v-if="gateway">
      <div v-if="spatial" class="modules">
        <button v-for="(key, i) of GATEWAY_STATIONS" :key="key" type="button" @click="emit('inspect', 'station:' + i)">
          {{ i + 1 }} · {{ t(`liveTopology.flow.${key}`) }}
        </button>
      </div>
      <div class="modules">
        <button v-for="m in GATEWAY_MODULES" :key="m.key" type="button" :data-module="m.key"
          @click="emit('inspect', 'module:' + m.key)">
          {{ t(`liveTopology.gateway.${m.key}`) }} <b>{{ stage.gatewayStats?.[m.key]?.count ?? '—' }}</b>
        </button>
      </div>
      <p v-for="p in stage.plugins" :key="p.id">{{ p.name }} · {{ p.direction }} · {{ p.status }}</p>
    </template>
    <div v-if="id === 'links' || related.length || (gateway && spatial)" class="links">
      <strong>{{ t('liveTopology.flow.links') }}</strong>
      <template v-if="spatial && (gateway || id === 'links')">
        <button v-for="(key, i) of GATEWAY_STATIONS.slice(1)" :key="key" type="button"
          :data-rail-item="i" @click="emit('inspect', 'rail:' + i)">
          {{ t(`liveTopology.flow.${GATEWAY_STATIONS[i]}`) }} → {{ t(`liveTopology.flow.${key}`) }}
        </button>
        <button v-for="key in serviceKeys" :key="key" type="button" :data-branch-item="key" @click="emit('inspect', 'service:' + key)">
          {{ branchLabel(key, serviceStation(key, stage.trace), t) }}
        </button>
      </template>
      <button v-for="l in id === 'links' ? layout.links : related" :key="l.id" type="button" @click="emit('inspect', l.id)">
        {{ label(l.from) }} → {{ label(l.to) }} <b>{{ l.requests }}</b>
      </button>
    </div>
    <button v-if="link || stations.length > 1" type="button" @click="emit('inspect', 'links')">← {{ t('liveTopology.flow.links') }}</button>
    <p v-if="id === 'links' && !layout.links.length">{{ t('liveTopology.panel.empty') }}</p>
  </aside>
</template>

<style scoped>
aside {
  position: absolute; z-index: 4; top: 50%; inset-inline-end: 10px;
  transform: translateY(-50%); width: min(345px, calc(100% - 20px));
  max-height: min(80%, 60dvh); overflow: auto; overscroll-behavior: contain;
  padding: var(--kx-space-3); box-sizing: border-box;
  border-radius: 14px; color: var(--kx-text); background: var(--kx-surface);
  box-shadow: var(--kx-shadow-md); font-size: 13px; overflow-wrap: anywhere;
}
header, button { display: flex; justify-content: space-between; align-items: center; gap: 8px; }
header { position: sticky; top: -12px; padding-block: 4px; background: var(--kx-surface); }
header strong { font-size: var(--kx-text-lg); }
button {
  font: inherit; text-align: start; cursor: pointer; border: 1px solid var(--kx-border); border-radius: 7px;
  background: transparent; color: inherit; min-height: 38px; padding: 4px 8px;
}
header button svg { width: 18px; height: 18px; }
header button { font-size: 20px; border: 0; min-width: 38px; justify-content: center; }
button:hover, button:focus-visible, b { color: var(--kx-primary); }
button:hover, .filter { border-color: var(--kx-primary); }
dl { display: grid; grid-template-columns: 1fr auto; gap: 8px; }
dd { margin: 0; text-align: end; font-variant-numeric: tabular-nums; }
dt, p { color: var(--kx-muted); }
.jump { margin-block-start: 10px; }
.modules, .links { display: grid; gap: 4px; margin-top: 8px; }
.modules { grid-template-columns: repeat(2, minmax(0, 1fr)); }
@media (pointer: coarse) { button { min-height: 44px; } }
</style>
