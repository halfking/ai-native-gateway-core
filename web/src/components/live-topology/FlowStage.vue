<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { flowLayout, type StageProps } from '../../lib/liveFlow'
import { clientDisplayName } from '../../lib/liveTopologyGraph'
import { isEdgeHighlighted } from '../../lib/liveTopologyLayout'
import { GATEWAY_CORE_ID, TOPO_COLUMNS, type TopoNode, type GatewayModuleKey } from '../../types/liveTopology'
import TopologyCanvas from './TopologyCanvas.vue'
import FlowInspector from './FlowInspector.vue'
import FlowLinks from './FlowLinks.vue'

const props = defineProps<StageProps>()
const emit = defineEmits<{ 'select-node': [node: TopoNode | null]; 'select-module': [key: GatewayModuleKey] }>()
const { t } = useI18n()
const unavailable = ref(typeof WebGL2RenderingContext === 'undefined')
const spatial = ref(!unavailable.value)
const ready = ref(false)
const canvas = ref<HTMLCanvasElement>()
const plot = ref<HTMLElement>()
const size = ref({ width: 960, height: 640 })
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
const spawns = computed(() => props.journeys.flatMap(j => j.edges.map(edgeKey => ({
  id: j.id + '|' + edgeKey, edgeKey, status: j.status, isProbe: j.isProbe,
}))))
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
  if (id && id !== 'links' && !id.startsWith('module:') &&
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
  ready.value = false
}
let pending: StageProps['journeys'] | undefined
let disposed = false
async function mountScene() {
  release()
  const el = canvas.value
  if (!el) { pending = undefined; return }
  try {
    const { createFlowScene } = await import('../../lib/threeFlow')
    if (disposed || canvas.value !== el) return
    scene = createFlowScene(el)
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
      <button type="button" class="links" @click="inspect('links')">{{ t('liveTopology.flow.links') }} · {{ layout.links.length }}</button>
      <div class="switch">
        <button type="button" :disabled="unavailable" :aria-pressed="spatial" @click="spatial = true">3D</button>
        <button type="button" :aria-pressed="!spatial" @click="spatial = false">2D</button>
      </div>
    </header>
    <div v-if="unavailable" class="fallback" role="status">{{ t('liveTopology.flow.fallback') }}</div>
    <div ref="plot" class="plot">
      <div v-if="spatial" class="space" @click="select(null)">
        <canvas ref="canvas" aria-hidden="true" :data-ready="ready" @webglcontextlost.prevent="fallback" />
        <FlowLinks :links="layout.links" :label="label" :selected="detail" @inspect="inspect($event.id)" />
        <span v-if="!layout.links.length" class="empty">{{ t('liveTopology.panel.empty') }}</span>
        <span v-for="(column, i) in TOPO_COLUMNS" :key="column" class="row-label"
          :style="{ top: [1, 25, 52, 78][i] + '%' }">
          <b>0{{ i + 1 }}</b> {{ t(`liveTopology.column.${column}`) }}
        </span>
        <button v-for="point in layout.points" :key="point.id"
          class="device" :class="[point.column, { lit: illuminated.has(point.id) || detail === point.id }]"
          :data-flow-node="point.id" type="button"
          :style="{ left: point.x + 'px', top: point.y + 'px', width: point.width + 'px' }"
          :aria-label="label(point.id) + ' · ' + t('liveTopology.node.requests', { n: point.metric.requests })"
          :title="label(point.id)" @click.stop="inspect(point.id)">
          <span class="name"><i v-if="point.column === 'provider'" :class="point.health" />{{ label(point.id) }}</span>
          <span class="count">{{ point.metric.requests }}<b v-if="point.metric.inFlight"> · {{ point.metric.inFlight }} ↻</b></span>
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
    <footer v-if="spatial">
      <span>↓ {{ t('liveTopology.lane.toProvider') }}</span>
      <span>↑ {{ t('liveTopology.lane.fromProvider') }}</span>
      <small>{{ t('liveTopology.flow.timing') }}</small>
    </footer>
  </section>
</template>
