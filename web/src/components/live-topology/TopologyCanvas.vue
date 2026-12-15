<script setup lang="ts">
// TopologyCanvas.vue — 实时拓扑画布（2026-10-17 改版：上→下 + 网关核心大方块）
//
// 分层渲染（方案 §5.1）：
//   · Canvas 2D —— 链路曲线、流动基底、请求粒子、节点光环（每帧重绘）
//   · DOM 覆盖层 —— 节点卡片 + 网关核心大方块（文字清晰、可聚焦、i18n、无障碍）
//
// 三条硬纪律（沿用 2026-10-16 轮）：
//  1. 时间基准用 dt(ms)，不用帧数 —— 掉帧时速度不变；
//  2. prefers-reduced-motion 时关掉流动与粒子，改静态密度点，信息不丢；
//  3. 页面不可见暂停 rAF；ResizeObserver / getContext 缺失时安静降级。

import { computed, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import {
  bezierPoint,
  computeLayout,
  edgeWidth,
  isEdgeHighlighted,
  MIN_LAYOUT_HEIGHT,
  MIN_LAYOUT_WIDTH,
  particleRadius,
} from '../../lib/liveTopologyLayout'
import { ParticlePool } from '../../lib/liveTopologyParticles'
import type { ParticleSpawn } from '../../lib/liveTopologyParticles'
import type { TopoGraph } from '../../lib/liveTopologyGraph'
import { clientDisplayName } from '../../lib/liveTopologyGraph'
// 2026-12-08：移除 truncateNodeLabel import，不再需要缩写功能
// import { truncateNodeLabel } from '../../lib/liveTopologyTextTruncate'
import {
  GATEWAY_CORE_ID,
  type GatewayCoreBox,
  type GatewayModuleKey,
  type ModelSelectionStats,
  type TopoLayoutEdge,
  type TopoLayoutNode,
  type TopoNode,
  type TopoPluginChip,
} from '../../types/liveTopology'
import FlowLinks from './FlowLinks.vue'
import GatewayCoreBoxView from './GatewayCoreBox.vue'

const props = defineProps<{
  graph: TopoGraph
  live?: boolean
  /** 由上层按最新一批请求算好的粒子投放清单。 */
  spawns?: ParticleSpawn[]
  /** 高亮链路（点面板条目时）：命中的边不降透明度。 */
  highlightEdges?: string[]
  selectedNodeId?: string
  gatewayStats?: Record<GatewayModuleKey, { count: number; errors: number }>
  /** 当前聚焦的网关内部模块（纯视觉高亮，不改变过滤子集）。 */
  selectedModule?: GatewayModuleKey | null
  /** 在用插件清单（网关大方块插件带）。 */
  plugins?: TopoPluginChip[]
  /** 转发队列深度（存储转发带徽标；null = 未上报）。 */
  queueDepth?: number | null
  /** 选路扇出统计（大方块选路扇出带）。 */
  selection?: ModelSelectionStats | null
  /** 内部直连分桶是否完成测量（false = 大方块标注「未测量」）。 */
  directMeasured?: boolean
  /** 内部直连供应商 code 集合（providers.kind='local'）；供应端节点卡据此挂直连徽标。 */
  localProviderCodes?: ReadonlySet<string>
}>()

const emit = defineEmits<{
  /** node=null = 点了空白区（画布背景）：上层清除点选态与点选带来的过滤。 */
  (e: 'select-node', node: TopoNode | null): void
  (e: 'select-module', key: GatewayModuleKey): void
  (e: 'inspect', id: string): void
}>()

const { t } = useI18n()

const wrapRef = ref<HTMLElement | null>(null)
const canvasRef = ref<HTMLCanvasElement | null>(null)
const size = ref({ width: 960, height: 640 })
const hoveredId = ref<string | null>(null)

const pool = new ParticlePool()
const lastFrameAt = ref(0)
let raf = 0
let resizeObserver: ResizeObserver | null = null

const reduced = ref(false)
const prefersReducedMotion = computed(() => reduced.value || props.live === false)
const active = ref(!document.hidden)

const layout = computed(() =>
  computeLayout({ nodes: props.graph.nodes, edges: props.graph.edges, width: size.value.width, height: size.value.height }),
)

const gatewayBox = computed<GatewayCoreBox>(() => layout.value.gateway)
const gatewayStats = computed(() => props.gatewayStats ?? ({} as Record<GatewayModuleKey, { count: number; errors: number }>))

const edgeByKey = computed(() => new Map(layout.value.edges.map((e) => [e.id, e])))

const palette = ref({
  success: '#3ecf8e', primary: '#5b8cff', warning: '#e0a53a', danger: '#f07167',
  muted: '#8b9bb0', border: '#2a3544', surface: '#1a222d',
})

function readPalette() {
  const styles = getComputedStyle(document.documentElement)
  const get = (name: string, fallback: string) => styles.getPropertyValue(name).trim() || fallback
  palette.value = {
    success: get('--kx-success', palette.value.success),
    primary: get('--kx-primary', palette.value.primary),
    warning: get('--kx-warning', palette.value.warning),
    danger: get('--kx-danger', palette.value.danger),
    muted: get('--kx-muted', palette.value.muted),
    border: get('--kx-border', palette.value.border),
    surface: get('--kx-surface', palette.value.surface),
  }
}

function statusColor(status?: string): string {
  switch (status) {
    case 'success': return palette.value.success
    case 'failure': return palette.value.danger
    case 'rate_limited': return palette.value.warning
    case 'in_progress': return palette.value.primary
    default: return palette.value.muted
  }
}

/**
 * 协议配色（2026-10-18 owner 要求：连线按协议标注/着色）。
 * 常见协议钉固定色（运维形成色彩记忆），未知协议按稳定哈希落进
 * 备选色板 —— 同一协议永远同色，刷新/重排不变。
 */
const KNOWN_PROTOCOL_COLORS: Record<string, string> = {
  openai: '#3aa981',
  anthropic: '#e08c3a',
  gemini: '#5b8cff',
  'openai-responses': '#2dd4bf',
}
const FALLBACK_PROTOCOL_COLORS = ['#5b8cff', '#e0a53a', '#b48cff', '#2dd4bf', '#f07167', '#7ba7c9']

function protocolColor(name: string): string {
  const known = KNOWN_PROTOCOL_COLORS[name.toLowerCase()]
  if (known) return known
  let hash = 5381
  for (let i = 0; i < name.length; i += 1) hash = ((hash * 33) ^ name.charCodeAt(i)) >>> 0
  return FALLBACK_PROTOCOL_COLORS[hash % FALLBACK_PROTOCOL_COLORS.length]
}

/** 协议 chip 投放清单：挂在 client→gateway 边中点（小字标注 + 协议色）。 */
/** 协议 chip 投放清单：挂在 client→gateway 边上（小字标注 + 协议色）。
 *  同一条边最多两个协议时**沿路径错开**（t=0.42/0.58）—— 审计轮抓到
 *  两个 chip 同锚 t=0.45 会完全重叠，夹具里每客户端单协议所以肉眼没暴露。 */
const CHIP_T_POSITIONS = [0.42, 0.58] as const
const protocolChips = computed(() => {
  const out: Array<{ id: string; x: number; y: number; name: string; count: number; color: string }> = []
  for (const edge of layout.value.edges) {
    if (edge.to !== GATEWAY_CORE_ID || !edge.from.startsWith('client:')) continue
    if (!edge.protocolCounts) continue
    const ranked = Object.entries(edge.protocolCounts)
      .sort((a, b) => b[1] - a[1] || a[0].localeCompare(b[0]))
      .slice(0, 2)
    ranked.forEach(([name, count], i) => {
      const p = bezierOn(edge.path, CHIP_T_POSITIONS[i] ?? 0.42, 0)
      out.push({ id: `${edge.id}#${name}`, x: p.x, y: p.y, name, count, color: protocolColor(name) })
    })
  }
  return out
})

function healthColor(node: TopoNode): string {
  switch (node.health) {
    case 'healthy': return palette.value.success
    case 'warning': return palette.value.warning
    case 'down': return palette.value.danger
    default: return palette.value.muted
  }
}

function bezierOn(path: Array<{ x: number; y: number }>, t: number, lateral: number): { x: number; y: number } {
  return bezierPoint(path, t, lateral)
}

function context2d(canvas: HTMLCanvasElement): CanvasRenderingContext2D | null {
  try {
    return canvas.getContext('2d')
  } catch {
    return null
  }
}

function drawEdge(ctx: CanvasRenderingContext2D, edgeKey: string, dimmed: boolean, nowMs: number) {
  const edge = edgeByKey.value.get(edgeKey)
  if (!edge) return
  const [p0, p1, p2, p3] = edge.path
  ctx.save()
  ctx.globalAlpha = dimmed ? 0.12 : 0.9
  ctx.lineWidth = edgeWidth(edge.requests)
  if (edge.requests > 0) {
    // 客户端→网关边按**主导协议**着色（owner 2026-10-18：连线要能看出
    // 协议）；失败红优先于协议色 —— 故障信息比协议归属更重要。
    const protoDominant =
      edge.to === GATEWAY_CORE_ID && edge.from.startsWith('client:') && edge.protocolCounts
        ? Object.entries(edge.protocolCounts).sort((a, b) => b[1] - a[1] || a[0].localeCompare(b[0]))[0]?.[0]
        : undefined
    if (edge.failure > 0) ctx.strokeStyle = palette.value.danger
    else if (protoDominant) ctx.strokeStyle = protocolColor(protoDominant)
    else ctx.strokeStyle = statusColor(edge.lastStatus)
  } else {
    // 没流量 ≠ 故障：中性细虚线
    ctx.strokeStyle = palette.value.border
    ctx.setLineDash([4, 5])
  }
  ctx.beginPath()
  ctx.moveTo(p0.x, p0.y)
  ctx.bezierCurveTo(p1.x, p1.y, p2.x, p2.y, p3.x, p3.y)
  ctx.stroke()
  ctx.restore()

  if (edge.requests > 0 && !prefersReducedMotion.value) {
    // 流光按流量分级：流量越大流得越快、线越亮 —— 「主干道 vs 小路」
    // 一眼可辨（SigNoz service map 同款语义：密度/速度编码流量）。
    const speed = Math.max(12, 34 - Math.log2(edge.requests + 1) * 5)
    ctx.save()
    ctx.globalAlpha = dimmed ? 0.06 : 0.35 + Math.min(0.3, Math.log10(edge.requests + 1) * 0.12)
    ctx.strokeStyle = statusColor(edge.lastStatus)
    ctx.lineWidth = 1.2 + Math.min(1.1, Math.log10(edge.requests + 1) * 0.34)
    ctx.setLineDash([6, 10])
    // ★ 负 offset = 虚线图案沿路径**正方向**移动，与粒子流向一致
    //   （原先正值 offset 流光逆着数据流走，方向感是反的）。
    ctx.lineDashOffset = -((nowMs / speed) % 16)
    ctx.beginPath()
    ctx.moveTo(p0.x, p0.y)
    ctx.bezierCurveTo(p1.x, p1.y, p2.x, p2.y, p3.x, p3.y)
    ctx.stroke()
    ctx.restore()
  }
}

function drawNodeGlow(ctx: CanvasRenderingContext2D, node: TopoLayoutNode, time: number, dimmed: boolean) {
  const color = healthColor(node)
  const cx = node.x + node.w / 2
  const cy = node.y + node.h / 2
  ctx.save()
  ctx.globalAlpha = dimmed ? 0.15 : 1

  if (node.column === 'provider' && node.metric.inFlight > 0) {
    const base = 14 + Math.min(22, node.metric.inFlight * 3)
    const pulse = prefersReducedMotion.value ? 0 : Math.sin(time / 420) * 3
    ctx.beginPath()
    ctx.arc(cx, node.y - 5, base + pulse, 0, Math.PI * 2)
    ctx.strokeStyle = node.health === 'down' ? palette.value.danger : palette.value.primary
    ctx.globalAlpha = dimmed ? 0.1 : 0.45
    ctx.lineWidth = 1.4
    ctx.stroke()
  }

  ctx.beginPath()
  ctx.arc(node.x + 10, cy, 4, 0, Math.PI * 2)
  if (node.health === 'unknown') {
    ctx.strokeStyle = color
    ctx.lineWidth = 1.6
    ctx.stroke()
  } else {
    ctx.fillStyle = color
    ctx.fill()
  }
  ctx.restore()
}

// ── 到达闪光（2026-10-28 live 页动效轮）──────────────────────────
// ParticlePool.step() 一直返回「本轮到达终点的粒子」，但此前从未被接线 ——
// 粒子飞到终点就无声消失，「请求落地」这个事件在图上没有任何表达。
// 到达环 = 一次按状态着色的扩散涟漪（成功绿 / 失败红 / 限流黄），
// 挂在边的**终点**上：模型边到达 = token 已交付，供应边到达 = 上游已回包。
interface ArrivalRing {
  edgeKey: string
  status: string
  ageMs: number
}
const RING_LIFE_MS = 460
const RING_CAP = 24
const rings: ArrivalRing[] = []

function drawArrivalRings(ctx: CanvasRenderingContext2D) {
  if (prefersReducedMotion.value) return
  for (const ring of rings) {
    const edge = edgeByKey.value.get(ring.edgeKey)
    if (!edge) continue
    const end = edge.path[3]
    const k = ring.ageMs / RING_LIFE_MS
    const color = statusColor(ring.status)
    ctx.save()
    ctx.globalAlpha = (1 - k) * 0.75
    ctx.strokeStyle = color
    ctx.lineWidth = 2 - k * 1.2
    ctx.beginPath()
    ctx.arc(end.x, end.y, 3 + k * 13, 0, Math.PI * 2)
    ctx.stroke()
    if (k < 0.4) {
      ctx.globalAlpha = (1 - k / 0.4) * 0.55
      ctx.fillStyle = color
      ctx.beginPath()
      ctx.arc(end.x, end.y, 2.2, 0, Math.PI * 2)
      ctx.fill()
    }
    ctx.restore()
  }
}

function render(nowMs: number) {
  const canvas = canvasRef.value
  if (!canvas) return
  const ctx = context2d(canvas)
  if (!ctx) return
  const dpr = window.devicePixelRatio || 1
  const { width, height } = size.value
  if (canvas.width !== width * dpr || canvas.height !== height * dpr) {
    canvas.width = Math.floor(width * dpr)
    canvas.height = Math.floor(height * dpr)
    canvas.style.width = `${width}px`
    canvas.style.height = `${height}px`
  }
  ctx.setTransform(dpr, 0, 0, dpr, 0, 0)
  ctx.clearRect(0, 0, width, height)

  const highlight = new Set(props.highlightEdges ?? [])

  // 高亮按**原始 edge id** 匹配（见 isEdgeHighlighted 的注释）：窄屏折叠后
  // 布局边 id 变了，只比 id 的话折叠一发生高亮就静默失效。
  const isHighlighted = (edgeId: string, sourceIds?: readonly string[]) =>
    isEdgeHighlighted(highlight, edgeId, sourceIds)

  for (const edge of layout.value.edges) {
    drawEdge(ctx, edge.id, highlight.size > 0 && !isHighlighted(edge.id, edge.sourceIds), nowMs)
  }

  // reduced-motion 替代表达：每条有流量的链路一个静态密度点
  if (prefersReducedMotion.value) {
    for (const edge of layout.value.edges) {
      if (edge.requests <= 0) continue
      const p = bezierOn(edge.path, 0.5, 0)
      ctx.save()
      ctx.globalAlpha = highlight.size > 0 && !isHighlighted(edge.id, edge.sourceIds) ? 0.15 : 0.8
      ctx.fillStyle = statusColor(edge.lastStatus)
      ctx.beginPath()
      ctx.arc(p.x, p.y, Math.min(6, 2 + Math.log10(edge.requests + 1) * 1.6), 0, Math.PI * 2)
      ctx.fill()
      ctx.restore()
    }
  } else {
    for (const particle of pool.list()) {
      const edge = edgeByKey.value.get(particle.edgeKey)
      if (!edge) continue
      const color = statusColor(particle.status)
      const radius = particleRadius(particle.tokens)
      // 拖尾：沿路径反向取 3 个采样点，渐小渐淡 —— 流动的方向感
      //（「数据正在从 A 流向 B」这件事，拖尾比一颗孤点直观得多）。
      for (let k = 3; k >= 1; k--) {
        const tt = particle.t - k * 0.045
        if (tt <= 0) continue
        const tp = bezierOn(edge.path, tt, particle.lateral * (1 - k * 0.12))
        ctx.save()
        ctx.globalAlpha = Math.max(0, 1 - particle.t * 0.35) * (0.4 / k)
        ctx.fillStyle = color
        ctx.beginPath()
        ctx.arc(tp.x, tp.y, Math.max(0.8, radius * (1 - k * 0.18)), 0, Math.PI * 2)
        ctx.fill()
        ctx.restore()
      }
      const p = bezierOn(edge.path, particle.t, particle.lateral)
      ctx.save()
      ctx.globalAlpha = Math.max(0.25, 1 - particle.t * 0.35)
      ctx.shadowBlur = 10
      ctx.shadowColor = color
      ctx.fillStyle = color
      ctx.beginPath()
      ctx.arc(p.x, p.y, radius, 0, Math.PI * 2)
      ctx.fill()
      if (particle.isProbe) {
        ctx.shadowBlur = 0
        ctx.strokeStyle = '#ffffff'
        ctx.lineWidth = 1
        ctx.stroke()
      }
      ctx.restore()
    }
    drawArrivalRings(ctx)
  }

  for (const node of layout.value.nodes) {
    drawNodeGlow(ctx, node, nowMs, Boolean(hoveredId.value && hoveredId.value !== node.id && !isRelated(node.id)))
  }
}

function isRelated(id: string): boolean {
  if (!hoveredId.value) return false
  // 关联判断同时看布局边 id 与其**原始** id：折叠后布局边 id 形如
  // `x->model:folded:8`，而 hover 到的可能是未折叠的另一侧，只比 id 会漏。
  return layout.value.edges.some((e) => {
    const ids = [e.from, e.to, ...(e.sourceIds ?? [])]
    return ids.some(
      (v) => v.includes(`${hoveredId.value}->`) || v.includes(`->${hoveredId.value}`),
    )
  }) || id === hoveredId.value
}

function frame(nowMs: number) {
  raf = requestAnimationFrame(frame)
  if (!active.value) {
    lastFrameAt.value = nowMs
    return
  }
  const last = lastFrameAt.value || nowMs
  const dt = Math.min(120, nowMs - last)
  lastFrameAt.value = nowMs
  // ★ 接住 step() 的返回值（此前一直被丢弃）：到达终点 = 「请求落地」
  //   这个事件，用一次扩散环表达（见 drawArrivalRings）。
  for (const arrived of pool.step(dt)) {
    if (rings.length >= RING_CAP) rings.shift()
    rings.push({ edgeKey: arrived.edgeKey, status: arrived.status, ageMs: 0 })
  }
  if (rings.length) {
    for (const ring of rings) ring.ageMs += dt
    while (rings.length && rings[0].ageMs >= RING_LIFE_MS) rings.shift()
  }
  render(nowMs)
}

function measure() {
  const el = wrapRef.value
  if (!el) return
  const rect = el.getBoundingClientRect()
  // 用容器真实尺寸。早先这里强制 `Math.max(640, …)`，而 `.topo-canvas` 是
  // `overflow:hidden` —— 窄屏时画布画到 640 宽，右侧那截（480 视口下 113px）
  // 直接被裁掉，大方块右边和每行末尾的卡永远看不见。**下限大于容器就是丢信息**。
  size.value = {
    width: Math.max(MIN_LAYOUT_WIDTH, Math.floor(rect.width)),
    height: Math.max(MIN_LAYOUT_HEIGHT, Math.floor(rect.height)),
  }
}

function clearMotion() {
  pool.clear()
  rings.length = 0
}
watch(prefersReducedMotion, clearMotion)
function onVisibility() {
  clearMotion()
  active.value = !document.hidden
  if (!document.hidden) lastFrameAt.value = 0
}

function watchTheme() {
  const observer = new MutationObserver(() => readPalette())
  observer.observe(document.documentElement, { attributes: true, attributeFilter: ['data-theme', 'class', 'style'] })
  onBeforeUnmount(() => observer.disconnect())
}

watch(
  () => props.spawns,
  (list) => {
    if (!list?.length) return clearMotion()
    if (prefersReducedMotion.value || document.hidden) return
    for (const spawn of list) {
      const link = layout.value.edges.find(e => e.sourceIds.includes(spawn.edgeKey))
      if (link) pool.spawn({ ...spawn, edgeKey: link.id })
    }
  },
  { deep: false },
)

onMounted(() => {
  readPalette()
  watchTheme()
  measure()
  const mq = window.matchMedia('(prefers-reduced-motion: reduce)')
  reduced.value = mq.matches
  const onMq = (e: MediaQueryListEvent) => {
    reduced.value = e.matches
  }
  mq.addEventListener('change', onMq)
  if (typeof ResizeObserver !== 'undefined') {
    resizeObserver = new ResizeObserver(() => measure())
    if (wrapRef.value) resizeObserver.observe(wrapRef.value)
  } else {
    window.addEventListener('resize', measure)
  }
  document.addEventListener('visibilitychange', onVisibility)
  raf = requestAnimationFrame(frame)
  onBeforeUnmount(() => {
    mq.removeEventListener('change', onMq)
    resizeObserver?.disconnect()
    window.removeEventListener('resize', measure)
    document.removeEventListener('visibilitychange', onVisibility)
    cancelAnimationFrame(raf)
    pool.clear()
    rings.length = 0
  })
})

// 纵向流程下的层标签复用既有的 column.* 键（不另造 layer.* ——
// 同一语义两份 key 必然漂移）。网关层由大方块自带标题，不进这组标签。
const layerLabels = computed(() => [
  { id: 'client', label: t('liveTopology.column.client'), y: layout.value.rowY.client },
  { id: 'provider', label: t('liveTopology.column.provider'), y: layout.value.rowY.provider },
  { id: 'model', label: t('liveTopology.column.model'), y: layout.value.rowY.model },
])

/**
 * 节点的无障碍标签。
 * 早先只有 `${label} ${requests}` —— 一个 `down` 节点读出来完全没有故障信息，
 * 而聚合节点（label 就是 `+7`）读出来是「+7 123」，纯属噪音。
 * 现在把健康态说清楚，聚合节点只报数量。
 */
function nodeLabel(node: TopoNode): string {
  if (node.isAggregate) {
    return t('liveTopology.node.aggregate', { n: node.metric.requests })
  }
  const label = node.column === 'client' ? displayLabel(node) : node.label
  const health = t(`liveTopology.health.${node.health}`)
  return `${label} · ${health} · ${t('liveTopology.node.requests', { n: node.metric.requests })}`
}

/** 客户端卡片显示名（owner 2026-10-18 更易懂）：identity 键 → 品牌写法；
 *  兜底键 unknown → 「未知客户端」。非 client 列原样。 */
function displayLabel(node: TopoNode): string {
  if (node.label === 'unknown') return t('liveTopology.client.unknown')
  return clientDisplayName(node.label)
}

/** 获取节点的显示标签（2026-12-08 回退缩写：显示完整名称）。
 *  移除之前的文本压缩策略，让模型和供应商节点显示完整名称以提高可读性。
 *  左右列宽已调窄，中央拓扑区域已扩大，可容纳更长的完整名称。 */
function getTruncatedLabel(node: TopoNode): string {
  const fullLabel = node.column === 'client' ? displayLabel(node) : node.label
  // 2026-12-08：移除对模型和供应商节点的缩写，显示完整名称
  // if (node.column === 'model' || node.column === 'provider') {
  //   return truncateNodeLabel(fullLabel, node.column)
  // }
  return fullLabel
}

/** 生成节点的 tooltip 内容（显示完整信息）。 */
function getNodeTitle(node: TopoNode): string {
  const parts: string[] = []
  
  // 完整名称
  const fullLabel = node.column === 'client' ? displayLabel(node) : node.label
  parts.push(fullLabel)
  
  // 副标题
  const subLine = node.column === 'client' ? clientSubLine(node) : node.sub
  if (subLine) {
    parts.push(subLine)
  }
  
  // 健康状态
  if (node.health) {
    const healthText = t(`liveTopology.health.${node.health}`)
    parts.push(healthText)
  }
  
  // 请求统计
  parts.push(t('liveTopology.node.requests', { n: node.metric.requests }))
  
  // 进行中的请求
  if (node.metric.inFlight) {
    parts.push(`${t('liveTopology.stats.inFlight')}: ${node.metric.inFlight}`)
  }
  
  return parts.join(' · ')
}

/** 客户端卡片的副行（owner 2026-10-18 更易懂）：`类型 · 主导协议`
 *  —— 协议来自该客户端→网关边上的分布（与连线 chip 同源）。 */
function clientSubLine(node: TopoNode): string {
  const parts: string[] = []
  if (node.sub) parts.push(node.sub)
  const edge = edgeByKey.value.get(`${node.id}->${GATEWAY_CORE_ID}`)
  const dominant = edge?.protocolCounts
    ? Object.entries(edge.protocolCounts).sort((a, b) => b[1] - a[1] || a[0].localeCompare(b[0]))[0]?.[0]
    : undefined
  if (dominant) parts.push(dominant)
  return parts.join(' · ')
}

/** 供应端节点是否内部直连（providers.kind='local'：本地托管推理服务，
 *  网关直连内网端点）。图上与云端供应商区分表达（2026-10-28 选路层轮）。 */
function isDirectProvider(node: TopoNode): boolean {
  if (node.column !== 'provider' || !node.providerCode) return false
  return props.localProviderCodes?.has(node.providerCode) ?? false
}

function onNodeEnter(id: string) {
  hoveredId.value = id
}
function onNodeLeave() {
  hoveredId.value = null
}

function onNodeClick(node: TopoNode, event: { stopPropagation(): void }) {
  // 节点点击不许冒泡成「空白区点击」—— 根容器的空白处理器会把上层
  // 刚按这个节点设好的过滤立刻清掉（点选与清空必须在源头分开）。
  // 参数放宽成结构类型：click 与键盘 Enter（KeyboardEvent）两条路都要拦。
  event.stopPropagation()
  emit('select-node', node)
  emit('inspect', node.id)
}

/** 空白区（画布背景 / 没有节点的链路区域）= 取消点选：emit null，
 *  上层（LiveTopologyView）据此清除点选态与点选带来的过滤。
 *  网关大方块与协议 chip 各自拦在自己那层（.stop / pointer-events:none），
 *  点到它们不算「空白」。 */
function labelOf(id: string) {
  const node = layout.value.nodes.find(n => n.id === id)
  return node ? getTruncatedLabel(node) : t('liveTopology.gateway.title')
}

function onBlankClick() {
  emit('select-node', null)
}
</script>

<template>
  <div ref="wrapRef" class="topo-canvas" :class="{ 'is-degraded': !active }" @click="onBlankClick">
    <canvas ref="canvasRef" class="topo-canvas__layer" aria-hidden="true" />
    <FlowLinks :links="layout.edges" :label="labelOf" @inspect="emit('inspect', $event.id)" />
    <div class="topo-canvas__layers" aria-hidden="true">
      <span
        v-for="layer in layerLabels"
        :key="layer.id"
        class="topo-canvas__layer-label"
        :style="{ top: `${layer.y}px` }"
      >{{ layer.label }}</span>
    </div>
    <!-- 协议小字 chip：client→gateway 边上「协议 ×条数」（owner 2026-10-18）。 -->
    <div class="topo-canvas__chips" aria-hidden="true">
      <span
        v-for="chip in protocolChips"
        :key="chip.id"
        class="topo-canvas__chip"
        :data-testid="`proto-chip-${chip.name}`"
        :style="{ left: `${chip.x}px`, top: `${chip.y}px`, borderColor: chip.color, color: chip.color }"
      >{{ chip.name }} ×{{ chip.count }}</span>
    </div>
    <!-- 网关大方块不是空白：点它 = 模块聚焦（上层 .stop 拦住，不许冒泡成清空点选）。 -->
    <GatewayCoreBoxView
      :box="gatewayBox"
      :stats="gatewayStats"
      :selected="selectedModule"
      :plugins="plugins"
      :queue-depth="queueDepth"
      :selection="selection"
      :direct-measured="directMeasured"
      @click.stop="!($event.target as Element).closest('button') && emit('inspect', GATEWAY_CORE_ID)"
      @select-module="emit('select-module', $event)"
    />
    <ul class="topo-canvas__nodes">
      <li
        v-for="node in layout.nodes"
        :key="node.id"
        class="topo-node"
        :class="[
          `is-${node.health}`,
          { 'is-selected': node.id === selectedNodeId, 'is-dimmed': hoveredId && hoveredId !== node.id && !isRelated(node.id), 'is-model': node.column === 'model' },
        ]"
        :style="{ left: `${node.x}px`, top: `${node.y}px`, width: `${node.w}px`, height: `${node.h}px` }"
        :title="getNodeTitle(node)"
        tabindex="0"
        role="button"
        :aria-label="nodeLabel(node)"
        @mouseenter="onNodeEnter(node.id)"
        @mouseleave="onNodeLeave"
        @focus="onNodeEnter(node.id)"
        @blur="onNodeLeave"
        @click="onNodeClick(node, $event)"
        @keydown.enter.prevent="onNodeClick(node, $event)"
        @keydown.space.prevent="onNodeClick(node, $event)"
      >
        <span class="topo-node__label">{{ getTruncatedLabel(node) }}</span>
        <span v-if="node.column === 'client' ? clientSubLine(node) : node.sub" class="topo-node__sub">
          {{ node.column === 'client' ? clientSubLine(node) : node.sub }}
        </span>
        <span v-if="isDirectProvider(node)" class="topo-node__direct" :data-testid="`topo-direct-${node.providerCode}`">
          {{ t('liveTopology.provider.direct') }}
        </span>
        <span class="topo-node__metric">{{ node.metric.requests }}<i v-if="node.metric.inFlight">·{{ node.metric.inFlight }}↻</i></span>
      </li>
    </ul>
  </div>
</template>

<style scoped>
.topo-canvas {
  position: relative;
  width: 100%;
  /* stage 列（flex column：画布 + 路由决策时间线）里的一员：用 flex 占满
     剩余高度，而不是 height:100%（百分比会把时间线挤到容器外 —— 2026-10-28
     桌面栅格行收进视口后 stage 高度变为有限值，两种写法从此分道）。
     
     ★ 2026-11-23 第十九轮调整：用户要求间隔至少 30+，增加间距。
     客户端↔网关核心 40px，网关核心↔模型 120px，画布高度提升到 820px。 */
  flex: 1 1 auto;
  min-height: 820px;
  overflow: hidden;
  background:
    radial-gradient(circle at 1px 1px, color-mix(in srgb, var(--kx-border) 60%, transparent) 1px, transparent 0) 0 0 / 22px 22px,
    var(--kx-surface);
}

.topo-canvas.is-degraded {
  filter: saturate(0.55);
}

.topo-canvas__layer {
  position: absolute;
  inset: 0;
}

.topo-canvas__layers {
  position: absolute;
  inset: 0;
  pointer-events: none;
}

.topo-canvas__layer-label {
  position: absolute;
  left: 10px;
  transform: translateY(-50%);
  font-size: 11px;
  color: var(--kx-muted);
  letter-spacing: 0.08em;
}

.topo-canvas__chips {
  position: absolute;
  inset: 0;
  pointer-events: none;
}

.topo-canvas__chip {
  position: absolute;
  transform: translate(-50%, -50%);
  padding: 0 4px;
  border: 1px solid;
  border-radius: 999px;
  font-size: 11px;
  line-height: 16px;
  white-space: nowrap;
  background: color-mix(in srgb, var(--kx-surface) 82%, transparent);
  font-variant-numeric: tabular-nums;
}

.topo-canvas__nodes {
  position: absolute;
  inset: 0;
  margin: 0;
  padding: 0;
  list-style: none;
  /* 容器必须对点击透明（2026-10-29 空白清空轮真机实测）：inset:0 的覆盖层
     会把整个画布的点击都拦在自己身上 —— 网关大方块与模块格子的鼠标点击
     从此全部失效（elementFromPoint 实测大方块中心落在本层）。容器放行，
     只有节点卡自己接收指针事件；空白点击则落到画布根（清除点选）。 */
  pointer-events: none;
}

.topo-node {
  pointer-events: auto;
  position: absolute;
  display: flex;
  flex-direction: column;
  justify-content: center;
  gap: 1px;
  padding: 4px 8px 4px 16px;
  border: 1px solid var(--kx-border);
  border-radius: 10px;
  background: color-mix(in srgb, var(--kx-surface) 88%, transparent);
  cursor: pointer;
  transition: opacity 160ms var(--kx-motion-ease-out), transform 160ms var(--kx-motion-ease-out);
  overflow: hidden;
}

.topo-node.is-dimmed {
  opacity: 0.25;
}

.topo-node.is-selected {
  outline: 2px solid var(--kx-primary);
  outline-offset: 1px;
}

.topo-node.is-down {
  border-color: var(--kx-danger);
}

.topo-node.is-warning {
  border-color: var(--kx-warning);
}

.topo-node__label {
  font-size: var(--kx-font-sm, 12px);
  font-weight: 600;
  color: var(--kx-text);
  white-space: nowrap;
  overflow: hidden;
  text-overflow: ellipsis;
}

/* 2026-11-23 第十四轮：模型节点标签允许换行，限制最大宽度约 10 字符（120px）。
   模型名称可能很长，允许换行显示以提升可读性。 */
/* 2026-12-08 第二阶段优化：宽度收窄后调整 max-width: 126px → 86px */
.topo-node.is-model .topo-node__label {
  white-space: normal;
  word-break: break-word;
  overflow-wrap: break-word;
  max-width: 86px; /* NODE_W (110) - padding (24) ≈ 86px，约 7 个中文字符或 12 个英文字符 */
  line-height: 1.3;
}

.topo-node__sub {
  font-size: 11px;
  color: var(--kx-muted);
  white-space: nowrap;
  overflow: hidden;
  text-overflow: ellipsis;
}

/* 内部直连徽标（2026-10-28 选路层轮）：本地托管供应商（kind='local'）
   的供应端节点卡右上角小徽标 —— 与云端供应商的区分不靠猜。 */
.topo-node__direct {
  position: absolute;
  top: 2px;
  right: 4px;
  padding: 0 4px;
  border-radius: 999px;
  font-size: 11px;
  line-height: 14px;
  color: var(--kx-primary);
  border: 1px solid color-mix(in srgb, var(--kx-primary) 45%, var(--kx-border));
  background: color-mix(in srgb, var(--kx-surface) 82%, transparent);
  white-space: nowrap;
}

.topo-node__metric {
  position: absolute;
  right: 6px;
  bottom: 4px;
  font-size: 11px;
  color: var(--kx-primary);
}

@media (prefers-reduced-motion: reduce) {
  .topo-node {
    transition: none;
  }
}
</style>
