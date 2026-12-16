<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref, shallowRef, watch, watchEffect } from 'vue'
import { useI18n } from 'vue-i18n'
import { flowLayout, type Journey, type StageProps } from '../../lib/liveFlow'
import { clientDisplayName } from '../../lib/liveTopologyGraph'
import { isEdgeHighlighted } from '../../lib/liveTopologyLayout'
import { GATEWAY_CORE_ID, TOPO_COLUMNS, type TopoNode, type GatewayModuleKey } from '../../types/liveTopology'
import { externalEdges } from '../../lib/flowFlight'
import { GATEWAY_STATIONS } from '../../lib/gatewayTrace'
import type { Projection } from '../../lib/flowProjection'
import FlowProcess from './FlowProcess.vue'
import FlowCamera from './FlowCamera.vue'
import FlowTrace from './FlowTrace.vue'
import TopologyCanvas from './TopologyCanvas.vue'
import FlowInspector from './FlowInspector.vue'
import FlowLinks from './FlowLinks.vue'

const props = defineProps<StageProps>()
const emit = defineEmits<{ replay: []; 'select-node': [node: TopoNode | null]; 'select-module': [key: GatewayModuleKey] }>()
const { t } = useI18n()
const unavailable = ref(typeof WebGL2RenderingContext === 'undefined')
const spatial = ref(!unavailable.value)
const ready = ref(false)
const canvas = ref<HTMLCanvasElement>()
const plot = ref<HTMLElement>()
const size = ref({ width: 960, height: 640 })
const projection = shallowRef<Projection>()
function pin(id: string) {
  const p = projection.value?.anchors.get(id)
  if (!p || (projection.value?.focus && !id.startsWith('station:') && id !== GATEWAY_CORE_ID)) return { display: 'none' }
  const core = id === GATEWAY_CORE_ID
  const size = Math.max(44, p.size * (id.startsWith('station:') ? 1.65 : 2))
  return {
    left: p.x + 'px', top: p.y + 'px', width: (core ? 108 : size) + 'px', height: (core ? 28 : size) + 'px',
    '--label-width': p.width + 'px', '--radius': p.size + 'px',
    zIndex: Math.round((1 - p.depth) * 1000000),
  }
}
const detail = ref('')
const layout = computed(() => flowLayout(props.graph, size.value.width, size.value.height))
const names = computed(() => new Map(layout.value.points.map(node => {
  if (node.id === GATEWAY_CORE_ID) return [node.id, t('liveTopology.gateway.title')]
  if (node.column === 'client' && !node.isAggregate) {
    return [node.id, node.label === 'unknown' ? t('liveTopology.client.unknown') : clientDisplayName(node.label)]
  }
  return [node.id, node.label]
})))
const label = (id: string) => names.value.get(id) ?? id
const focusEdges = computed(() => {
  const related = layout.value.links.filter(l => [l.id, l.from, l.to].includes(detail.value))
  return related.length ? related.map(l => l.id) : props.highlightEdges
})
const illuminated = computed(() => {
  const ids = new Set(focusEdges.value)
  return new Set(layout.value.links.filter(l => isEdgeHighlighted(ids, l.id, l.sourceIds))
    .flatMap(l => [l.from, l.to]))
})
const spawns = shallowRef<{ id: string; edgeKey: string; status: string; isProbe: boolean }[]>([])
const played = new WeakMap<Journey, string>()
watchEffect(() => {
  if (spatial.value || !props.live || !props.journeys.length) {
    spawns.value = []
    return
  }
  // A new lifecycle event for one request must not replay its whole batch.
  const added = props.journeys.flatMap(j => {
    const trace = props.lookupTrace?.(j.id) ?? j.trace
    const status = trace?.status ?? j.status
    const edges = externalEdges({ ...j, trace })
    const signature = JSON.stringify([status, edges])
    if (played.get(j) === signature) return []
    played.set(j, signature)
    return edges.map(edgeKey => ({ id: j.id + '|' + edgeKey, edgeKey, status, isProbe: j.isProbe }))
  })
  if (added.length) spawns.value = added
})
let opener: Element | null = null
function inspect(id: string) {
  if (!detail.value) opener = document.activeElement
  detail.value = id
}
function close() {
  detail.value = ''
  if (opener instanceof HTMLElement || opener instanceof SVGElement) opener.focus({ preventScroll: true })
  opener = null
}
function select(node: TopoNode | null) {
  close()
  emit('select-node', node)
}
function moduleDetail(key: GatewayModuleKey) {
  emit('select-module', key)
  inspect('module:' + key)
}
watch(() => props.selectedRequestId, id => { if (id) close() })
watch(layout, ({ points, links }) => {
  const id = detail.value
  if (id && id !== 'links' && !/^(module|station|rail):/.test(id) &&
    !points.some(n => n.id === id) && !links.some(l => l.id === id)) close()
})

let scene: ReturnType<typeof import('../../lib/threeFlow').createFlowScene> | undefined
let observer: ResizeObserver | undefined
function measure() {
  if (plot.value) size.value = { width: plot.value.clientWidth || 960, height: plot.value.clientHeight || 640 }
}
function fallback() {
  unavailable.value = true
  spatial.value = false
}
function release() {
  scene?.dispose()
  scene = undefined
  projection.value = undefined
  ready.value = false
}
let pending: StageProps['journeys'] | undefined = props.journeys
let disposed = false
async function mountScene() {
  release()
  const el = canvas.value
  if (!el) { pending = undefined; return }
  try {
    const { createFlowScene } = await import('../../lib/threeFlow')
    if (disposed || canvas.value !== el) return
    scene = createFlowScene(el, value => { projection.value = value })
    scene.update(layout.value, focusEdges.value)
    ready.value = true
    if (props.live && pending) scene.play(pending)
    pending = undefined
  } catch (error) {
    if (disposed || canvas.value !== el) return
    console.warn('3D topology unavailable', error)
    fallback()
  }
}
onMounted(() => {
  measure()
  if (typeof ResizeObserver !== 'undefined') {
    observer = new ResizeObserver(measure)
    observer.observe(plot.value!)
  } else window.addEventListener('resize', measure)
})
watch(canvas, mountScene, { flush: 'post' })
watch([layout, focusEdges], () => scene?.update(layout.value, focusEdges.value))
watch(() => props.live, () => { pending = undefined; scene?.reset() })
watch(() => props.journeys, journeys => {
  if (!journeys.length) { pending = undefined; scene?.reset(); return }
  if (!props.live || !spatial.value) return
  if (scene) scene.play(journeys)
  else pending = journeys
})
watchEffect(() => {
  // Track the new batch, then subscribe to the individual request entries
  // until the animation is replaced or the stream disconnects.
  if (ready.value && props.journeys.length && props.lookupTrace) scene?.refresh(props.lookupTrace)
}, { flush: 'post' })
onBeforeUnmount(() => {
  disposed = true
  observer?.disconnect()
  window.removeEventListener('resize', measure)
  release()
})
</script>

<template>
  <section class="flow-stage" :class="{ plane: !spatial }" :aria-label="t('liveTopology.flow.title')" @keydown.esc="close">
    <header class="flow-bar">
      <strong>{{ t('liveTopology.flow.title') }}</strong>
      <span class="hint">{{ t('liveTopology.flow.hint') }}</span>
      <button type="button" class="links" @click="inspect('links')">{{ t('liveTopology.flow.links') }} · {{ layout.links.length + (spatial ? GATEWAY_STATIONS.length - 1 : 0) }}</button>
      <div class="switch">
        <button type="button" :disabled="unavailable" :aria-pressed="spatial" @click="spatial = true">3D</button>
        <button type="button" :aria-pressed="!spatial" @click="spatial = false">2D</button>
      </div>
    </header>
    <div v-if="unavailable" class="fallback" role="status">{{ t('liveTopology.flow.fallback') }}</div>
    <div ref="plot" class="plot">
      <div v-if="spatial" class="space" tabindex="0" role="group" :aria-label="t('liveTopology.flow.orbit')" @click="select(null)">
        <canvas ref="canvas" aria-hidden="true" :data-ready="ready" @webglcontextlost.prevent="fallback" />
        <FlowLinks v-if="projection" :projection="projection" @rail="inspect" :links="projection.focus ? [] : layout.links" :label="label" :selected="detail" @inspect="inspect($event.id)" />
        <span v-if="!layout.links.length && !projection?.focus" class="empty">{{ t('liveTopology.panel.empty') }}</span>
        <div v-if="!projection?.focus" class="legend">
          <span v-for="column in TOPO_COLUMNS" :key="column" :class="column">{{ t(`liveTopology.column.${column}`) }}</span>
        </div>
        <button v-for="(station, i) in GATEWAY_STATIONS" :key="station" class="device station" type="button"
          :class="{ lit: detail === 'station:' + i, observed: trace?.steps.some(s => s.station === station) }"
          :style="pin('station:' + i)" :data-station="station" :title="t(`liveTopology.flow.${station}`)"
          @click.stop="inspect('station:' + i)">
          <span class="name">{{ t(`liveTopology.flow.${station}`) }}</span>
        </button>
        <button v-for="point in layout.points" :key="point.id"
          class="device" :class="[point.column, { lit: illuminated.has(point.id) || detail === point.id }]"
          :data-flow-node="point.id" type="button"
          :style="pin(point.id)"
          :aria-label="label(point.id) + ' · ' + t('liveTopology.node.requests', { n: point.metric.requests })"
          :title="label(point.id)" @click.stop="inspect(point.id)">
          <span class="name"><i v-if="point.column === 'provider'" :class="point.health" />{{ label(point.id) }}</span>
          <span class="count">{{ point.metric.requests }}<b v-if="point.metric.inFlight && point.column !== 'gateway'"> · {{ point.metric.inFlight }} ↻</b></span>
        </button>
      </div>
      <TopologyCanvas v-else :live="live" :graph="graph" :spawns="spawns" :highlight-edges="focusEdges"
        :selected-node-id="selectedNodeId" :selected-module="selectedModule" :gateway-stats="gatewayStats"
        :plugins="plugins" :queue-depth="queueDepth" :selection="selection"
        :direct-measured="directMeasured" :local-provider-codes="localProviderCodes"
        @select-node="select" @select-module="moduleDetail" @inspect="inspect" />
      <FlowInspector v-if="detail" :id="detail" :layout="layout" :stage="props" :spatial="spatial" :label="label"
        @close="close" @inspect="inspect" @filter="select" />
    </div>
    <FlowProcess v-if="spatial && projection?.focus" :trace="trace" @inspect="inspect" />
    <FlowTrace v-if="trace && spatial" :trace="trace" :live="live" @replay="emit('replay')" @inspect="inspect" />
    <FlowCamera v-if="spatial" :focus="projection?.focus" :zoom="projection?.zoom"
      @move="scene?.move($event)" @home="scene?.home($event)" />
    <footer v-if="spatial">
      <span>↓ {{ t('liveTopology.lane.toProvider') }}</span>
      <span>↑ {{ t('liveTopology.lane.fromProvider') }}</span>
      <small>{{ t('liveTopology.flow.timing') }}</small>
    </footer>
  </section>
</template>

<style scoped>
.flow-stage {
  display: flex; flex: 1; flex-direction: column; min-height: 665px;
  overflow: hidden; border-radius: 14px; background: var(--kx-flow-surface); color: var(--kx-flow-text);
  border: 1px solid var(--kx-flow-edge); font-size: 12px;
}
.flow-stage.plane { min-height: 892px; }
.flow-bar, footer, .switch { display: flex; align-items: center; gap: 8px; }
.flow-bar { min-height: 44px; padding: 4px 12px; border-bottom: 1px solid var(--kx-flow-edge); }
.flow-bar strong { font-size: 14px; white-space: nowrap; }
.hint, small { color: var(--kx-flow-muted); font-size: 11px; }
.links { margin-inline-start: auto; }
button { font: inherit; border: 0; background: transparent; color: inherit; cursor: pointer; }
button:focus-visible { outline: 2px solid var(--kx-flow-outbound); outline-offset: -2px; }
.flow-bar button { border-radius: 6px; min-height: 32px; padding-inline: 8px; white-space: nowrap; }
.switch { gap: 0; background: var(--kx-flow-control); border-radius: 6px; }
.switch [aria-pressed=true] { color: var(--kx-flow-surface); background: var(--kx-flow-outbound); font-weight: 700; }
.switch :disabled { cursor: default; opacity: .5; }
.fallback { padding: 4px 12px; }
.plot { position: relative; display: flex; flex-direction: column; flex: 1; min-height: 0; color: var(--kx-text); }
.space {
  position: absolute; inset: 0; overflow: clip; cursor: grab; touch-action: none; user-select: none; color: var(--kx-flow-text); isolation: isolate; direction: ltr;
  background:
    radial-gradient(ellipse at 50% 39%, var(--kx-flow-glow), transparent 54%),
    linear-gradient(170deg, var(--kx-flow-surface), var(--kx-flow-center) 55%, var(--kx-flow-surface));
}
canvas { display: block; width: 100%; height: 100%; }
.empty { position: absolute; left: 50%; top: 15%; transform: translate(-50%, -50%); color: var(--kx-flow-muted); }
.space.grabbing, .space.grabbing * { cursor: grabbing; }
.legend {
  display: flex; position: absolute; top: 10px; left: 12px; gap: 14px;
  pointer-events: none; font-size: 11px; color: var(--kx-flow-muted);
}
.legend span::before {
  content: ''; display: inline-block; width: 7px; height: 7px;
  margin-right: 5px; border-radius: 50%; background: var(--kx-flow-outbound);
}
.legend .gateway::before { background: var(--kx-flow-text); }
.legend .model::before { background: var(--kx-flow-model); }
.legend .provider::before { background: var(--kx-flow-inbound); }
.device {
  position: absolute; transform: translate(-50%, -50%); padding: 0; border-radius: 50%;
}
.device :is(.name,.count) {
  position: absolute; left: 50%; transform: translateX(-50%);
  background: var(--kx-flow-label); max-width: var(--label-width); box-sizing: border-box; white-space: nowrap;
}
.name {
  top: calc(50% + var(--radius) * .75); padding: 2px 5px; border-radius: 5px;
  overflow: hidden; text-overflow: ellipsis; font-weight: 600;
}
.station .name { top: calc(50% + var(--radius) * .8); color: var(--kx-flow-outbound); }
.station.observed .name { color: var(--kx-flow-inbound); }
.device.gateway {
  display: flex; gap: 4px; align-items: center; justify-content: center;
  background: var(--kx-flow-control); border: 1px solid var(--kx-flow-edge); border-radius: 8px;
}
.device.gateway :is(.name,.count) { position: static; transform: none; background: none; padding: 0; }
.device.gateway .name { color: var(--kx-flow-text); }
.station .name { padding-inline: 3px; }
.legend { text-shadow: 0 0 6px var(--kx-flow-surface); }
.name i { display: inline-block; width: 6px; height: 6px; margin-right: 4px; border-radius: 50%; background: var(--kx-flow-muted); }
.name .healthy { background: var(--kx-flow-inbound); }
.name .down { background: var(--kx-flow-danger); }
.name .warning { background: var(--kx-flow-warning); }
.count { top: calc(50% + var(--radius) * .75 + 19px); color: var(--kx-flow-muted); font: 11px/14px monospace; padding: 0 4px; border-radius: 4px; }
.count b { color: var(--kx-flow-outbound); }
.device:is(:hover,:focus-visible,.lit) .name { color: var(--kx-flow-selected); box-shadow: 0 0 0 1px var(--kx-flow-selected); }
footer { gap: 12px; flex-wrap: wrap; padding: 8px 12px; font-size: 11px; border-top: 1px solid var(--kx-flow-edge); }
footer span { color: var(--kx-flow-outbound); }
footer span + span { color: var(--kx-flow-inbound); }
footer small { margin-inline-start: auto; }
@media (max-width: 768px) {
  .flow-stage { min-height: 732px; }
  .hint { display: none; }
  .flow-bar { padding-inline: 4px; }
  .flow-bar button { padding-inline: 8px; min-height: 40px; }
  .flow-bar strong { font-size: 12px; white-space: normal; }
  .legend { left: 6px; gap: 8px; }
  .device { font-size: 11px; }
  footer { gap: 4px 12px; }
  footer small { margin-inline-start: 0; }
}
</style>
