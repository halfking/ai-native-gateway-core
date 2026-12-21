<script setup lang="ts">
// LiveTopologyView.vue — 实时拓扑新首页（2026-10-17 改版：上→下 + 网关核心整体）
//
// 与旧首页并存：`/` 与 `/dashboard` 一行未改，本页是新增的 `/live`。
// 分工：泳道页（/dashboard?tab=stream）看**逐条精确**，本页看**当下态势**。
//
// 版面（维护者 2026-10-17 拍板；2026-10-28 头部统计轮；2026-12-21 统计分栏轮；
//      2026-12-21 图内两侧轮）：
//   标题行  实时拓扑 + 连接态 + 统计口径行（UTC 日桶 / 水位 / 直查窗口）
//   下一行  客户端 / 供应商 / 模型 / 节点 四维多选过滤（同维 OR、跨维 AND）
//           + 统计条件（5分钟/1小时/当天 + 明细折叠）+ 总计（靠右，常驻可见）
//   主区    中央网关工厂图占满整行（客户端 → 网关核心 → 模型 → 供应端节点）
//   图内浮层 左上为客户端请求、右上为供应商响应（FlowDock）；左列「统计·客户端」、
//           右列「统计·模型 / 统计·供应商」（FlowStatsDock）与请求卡同族。
//           所有浮层绝对定位在 plot 内，不参与图的行高；<1024px 统计浮层默认收起。
//   数据口径 请求/响应卡与三张统计卡的总数、状态都取统计区间（5m/1h/day），
//           不再从 SSE 实时缓冲现算；「客户端请求 / 供应商响应」抽屉里的逐条明细
//           仍是实时列表（页脚标「实时明细 N 条」），与区间总数区分开。
//
// 统计口径与取数统一由 useLiveStats 提供（与 /live2 的 StatsPanel 同一份实现），
// 明细三组与图、顶部过滤、左右请求面板收敛到同一过滤子集。
//
// 点选联动（owner 2026-10-29）：3D 详情中选择筛选或在 2D 直接点节点 ⇒ 左右
// 两栏自动收敛到该节点（写入同一份 filters，与 URL 双向同步）；再点同一个
// 节点 = 取消该维过滤；点画布空白区 = 三个维度全部失效，恢复完整数据。
// 网关大方块的模块点选仍是纯视觉聚焦，不参与过滤。
//
// **关键约束**：图、统计明细、左右两栏必须收敛到同一个
// 过滤子集，否则用户会看到「图里没有、右栏却有」的矛盾画面。

import { computed, nextTick, onMounted, onUnmounted, ref, shallowRef, watch, type ComponentPublicInstance, type ComputedRef } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { useI18n } from 'vue-i18n'
import { useLiveStream } from '../composables/useLiveStream'
import { connectionRef, initialDataReceivedRef, requestsRef, redisHealthyRef as redisHealthy, redisErrorRef as redisError, liveDataRevision, setLiveStreamWantProbe } from '../composables/liveStreamStore'
import { useLiveTopology, type PanelEntry } from '../composables/useLiveTopology'
import { newJourneys, type Journey } from '../lib/liveFlow'
import { gatewayTrace, type GatewayTrace } from '../lib/gatewayTrace'
import { externalEdges } from '../lib/flowFlight'
import { openRequestDetailPage } from '../utils/openRequestDetailPage'
import { isIdleMarker } from '../lib/liveStreamIdle'
import FlowDock from '../components/live-topology/FlowDock.vue'
import FlowStatsDock from '../components/live-topology/FlowStatsDock.vue'
import FlowStage from '../components/live-topology/FlowStage.vue'
import ClientRequestPanel from '../components/live-topology/ClientRequestPanel.vue'
import ProviderResponsePanel from '../components/live-topology/ProviderResponsePanel.vue'
import LiveStatsControls from '../components/live-topology/LiveStatsControls.vue'
import LiveStatsTotals from '../components/live-topology/LiveStatsTotals.vue'
import { useLiveStats } from '../composables/useLiveStats'
import LiveTopologyFilterBar from '../components/live-topology/LiveTopologyFilterBar.vue'
import RequestZoomPanel from '../components/live-topology/RequestZoomPanel.vue'
import type { GatewayModuleKey, TopoNode } from '../types/liveTopology'
import { DEFAULT_TOPO_FILTERS, type TopoFilters } from '../types/liveTopology'
import { isHiddenNavPath } from '../config/navHidden'

const { t } = useI18n()
const route = useRoute()
const router = useRouter()

const props = defineProps<{ preview?: boolean }>()
// A local fixture must never subscribe to live traffic or be overwritten by a reconnect.
const { connection, initialDataReceived } = import.meta.env.DEV && props.preview
  ? { connection: connectionRef, initialDataReceived: initialDataReceivedRef }
  : useLiveStream()
const topo = useLiveTopology()

/** 统计跟随客户端/供应商/模型过滤（多选时取第一项，其余靠过滤后收敛）。
 *  2026-12-21 /live 版面轮：统计改成「条件并入标题下一行、总计放该行右侧、
 *  明细三组分列中央网关工厂图两侧」的版面，数据与口径由 useLiveStats 统一
 *  提供（与 /live2 的 StatsPanel 同一份实现）。窄屏（<1024）明细默认收起，
 *  避免堆叠的明细把中央图挤出首屏；桌面默认展开。 */
const activeClient = computed(() => topo.filters.value.clients[0] ?? '')
const activeProvider = computed(() => topo.filters.value.providers[0] ?? '')
const activeModel = computed(() => topo.filters.value.models[0] ?? '')
const stats = useLiveStats({
  activeClient,
  activeProvider,
  activeModel,
  dataRevision: liveDataRevision,
  defaultCollapsed: () => typeof window !== 'undefined' && window.innerWidth < 1024,
})
const statsCollapsed = stats.collapsed
const statsNote = stats.noteText
const statsIntervalLabel = stats.intervalLabel
const statsClientDock = stats.clientDockSummary
const statsProviderDock = stats.providerDockSummary
const statsDockSummaries = stats.statsDockSummaries

// 2026-11-25（owner 指令）：阶段树菜单暂时隐藏 ⇒ /live 顶栏的页内入口与菜单
// 同口径一并撤下（直达 /live2 路由保留）。复用 navHidden 路径清单作为唯一判据：
// 将来从清单里移除 /live2，菜单与本入口会**同时**恢复，不会出现「菜单藏了、
// 页内入口还开着」的口径分叉。
const showStageTreeEntry = !isHiddenNavPath('/live2')

const selectedNodeId = ref<string | null>(null)
const selectedRequestId = ref<string | null>(null)

/** 点行弹出的内联摘要浮层（两步交互第一步：先摘要，后全景）。
 *  side 记录浮层归属哪一列（2026-10-28 owner 口径）：点左栏请求 → 浮层
 *  弹在左栏、点右栏请求 → 弹在右栏 —— 摘要跟着点击侧走，不跨屏搬运。 */
const zoomEntry = ref<PanelEntry | null>(null)
const zoomSide = ref<'left' | 'right'>('right')
function onCollapse(side: 'left' | 'right') {
  if (zoomSide.value === side) zoomEntry.value = null
}

/** 摘要浮层组件引用（左右两处共用一名：两处 v-if 互斥，同时最多存在一个）。 */
const zoomPanelRef = ref<ComponentPublicInstance | null>(null)
// Lifecycle frames can arrive after the request without changing the graph.
// Cache by request so animation frames reuse the same snapshot until its data changes.
const traces = new Map<string, ComputedRef<GatewayTrace | undefined>>()
function lookupTrace(id: string) {
  let trace = traces.get(id)
  if (!trace) {
    const request = computed(() => topo.requestById.value.get(id))
    trace = computed(() => request.value && gatewayTrace(request.value, topo.decisionsFor(id)))
    traces.set(id, trace)
    if (traces.size > 128) traces.delete(traces.keys().next().value!)
  }
  return trace.value
}
const latestRequestId = computed(() => topo.clientRequests.value.find(entry => !isIdleMarker(entry))?.requestId)
const selectedTrace = computed(() => selectedRequestId.value ? lookupTrace(selectedRequestId.value) : undefined)
const highlightEdges = computed(() => {
  if (selectedRequestId.value) {
    return externalEdges({
      edges: topo.edgePathFor(selectedRequestId.value),
      trace: selectedTrace.value,
      status: selectedTrace.value?.status ?? 'in_progress',
    })
  }
  const id = selectedNodeId.value
  return id ? topo.graph.value.edges.filter(e => e.from === id || e.to === id).map(e => e.id) : []
})
watch(topo.requestById, visible => {
  const id = selectedRequestId.value
  if (!id) return
  if (!visible.has(id)) {
    selectedRequestId.value = null
    zoomEntry.value = null
  } else if (zoomEntry.value?.requestId === id) {
    zoomEntry.value = topo.panelEntryFor(id)
  }
})
const journeys = shallowRef<Journey[]>([])
/** 点网关模块 → 高亮该格（纯视觉聚焦，不改变过滤子集）。 */
const selectedModule = ref<GatewayModuleKey | null>(null)

/** 多选值在 URL 里是逗号分隔串（可分享、可刷新恢复）。 */
function parseList(value: unknown): string[] {
  const raw = Array.isArray(value) ? value.join(',') : typeof value === 'string' ? value : ''
  return [...new Set(raw.split(',').map((s) => s.trim()).filter(Boolean))]
}

function joinList(list: readonly string[]): string {
  return list.join(',')
}

/** URL ↔ 过滤态双向同步（与既有 ?tab= 契约不冲突）。
 *  两个数据开关只在「打开」（非默认）时进 URL：probe=1 / invalid=1 ——
 *  默认链接不带参数 = 默认隐藏，分享出去的链接语义与页面一致。 */
function syncFromQuery() {
  const q = route.query
  const windowMs = Number(q.window ?? '')
  topo.filters.value = {
    clients: parseList(q.client),
    providers: parseList(q.provider),
    models: parseList(q.model),
    nodes: parseList(q.node),
    status: typeof q.status === 'string' ? (q.status as never) : '',
    windowMs: Number.isFinite(windowMs) && windowMs > 0 ? windowMs : DEFAULT_TOPO_FILTERS.windowMs,
    showProbe: q.probe === '1',
    showInvalidNodes: q.invalid === '1',
  }
}

function syncToQuery() {
  const f = topo.filters.value
  const query: Record<string, string> = {}
  if (f.providers.length) query.provider = joinList(f.providers)
  if (f.clients.length) query.client = joinList(f.clients)
  if (f.models.length) query.model = joinList(f.models)
  if (f.nodes.length) query.node = joinList(f.nodes)
  if (f.status) query.status = f.status
  if (f.windowMs !== DEFAULT_TOPO_FILTERS.windowMs) query.window = String(f.windowMs)
  if (f.showProbe) query.probe = '1'
  if (f.showInvalidNodes) query.invalid = '1'
  void router.replace({ query })
}

watch(() => route.query, syncFromQuery, { deep: true })
watch(topo.filters, syncToQuery, { deep: true })
// 探测频道订阅读侧：拓扑页「显示探测」必须驱动 ?probe=1，否则物理隔离开启后
// 探测 tile 根本不进业务 SSE；离开本页时强制退订，避免泳道页残留污染。
watch(
  () => topo.filters.value.showProbe,
  (want) => setLiveStreamWantProbe(!!want),
  { immediate: true },
)
onMounted(syncFromQuery)
onUnmounted(() => setLiveStreamWantProbe(false))

const connectionTone = computed(() => {
  if (connection.value === 'open') return 'is-open'
  if (connection.value === 'connecting' || connection.value === 'reconnecting') return 'is-connecting'
  return 'is-down'
})

const isEmptyByFilter = computed(() => topo.filteredOut.value)

/** 转发队列深度：queue 快照没上报（未接线）时传 null，存储带隐藏徽标。 */
const queueDepth = computed(() => {
  const q = topo.queue.value
  if (!q?.pipeline) return null
  return q.pipeline.depth
})

// 在用插件清单（网关大方块插件带）。挂载时拉一次 —— 插件集合只在
// 启动/安装时变化，不值得轮询；失败 = degraded 提示 chip（不冒充空）。
// 内部直连供应商清单（kind='local'）同批拉：选路扇出带的「直连」分桶
// 与供应端节点的直连徽标都吃它；失败 = 扇出带标注「未测量」。
onMounted(() => {
  void topo.loadPlugins()
  void topo.loadLocalProviders()
})

const live = computed(() => connection.value === 'open' && initialDataReceived.value)
const seen = new Map<string, string>()

// Even when two filters share the same edge, an old flight belongs to its original subset.
watch(() => JSON.stringify(topo.filters.value), () => { journeys.value = [] })
watch([topo.requestById, live], ([visible, connected]) => {
  if (!connected) {
    journeys.value = []
    return
  }
  const batch = newJourneys(requestsRef.value, seen, visible)
  if (batch.length && !document.hidden) {
    journeys.value = batch.map(journey => ({ ...journey, trace: lookupTrace(journey.id) }))
  }
}, { immediate: true })

function onSelectNode(node: TopoNode | null) {
  zoomEntry.value = null
  selectedRequestId.value = null
  selectedNodeId.value = node?.id ?? null
  if (!node) {
    // 空白区 = 点选失效：四个内容维度全部恢复不过滤（owner 2026-10-29 口径：
    // 「点空白重新显示完整的数据」——nodes 维与点选写入的三维同族，URL/顶栏
    // 带进来的 node 过滤不清的话「完整数据」不成立；审计轮判据钉住）。
    // status / 窗口 / 数据开关不属于「点选」这件事，不动 —— 那是顶部
    // 「清除」按钮的职责。
    topo.filters.value.clients = []
    topo.filters.value.providers = []
    topo.filters.value.models = []
    topo.filters.value.nodes = []
    return
  }
  applyNodeFilter(node)
}

/** 画布点节点 ⇒ 把对应维度收敛为该节点（再点同一个 = 取消该维过滤）。
 *  供应端节点 id（`cred:<id>` / `pcode:<code>`）本身就是 providers 维度的
 *  合法值 —— matchesFilters 对该维度同时比对 provider_code 与节点键。
 *  聚合节点（「+N」）不是任何真实键：高亮可以，过滤不行（设了必是空集）。 */
function applyNodeFilter(node: TopoNode) {
  if (node.isAggregate) return
  if (node.id.startsWith('client:')) {
    topo.filters.value.clients = toggleSingle(topo.filters.value.clients, node.id.slice('client:'.length))
  } else if (node.column === 'provider') {
    topo.filters.value.providers = toggleSingle(topo.filters.value.providers, node.id)
  } else if (node.id.startsWith('model:')) {
    topo.filters.value.models = toggleSingle(topo.filters.value.models, node.id.slice('model:'.length))
  }
}

/** 单值切换：已收敛到该值 → 清空（取消）；否则收敛为该值（替换，不叠加 ——
 *  图上点的是「这一个节点」，不是「往多选里再加一项」）。 */
function toggleSingle(list: readonly string[], value: string): string[] {
  return list.length === 1 && list[0] === value ? [] : [value]
}

const replayVersion = ref(0)
function replaySelected() {
  const id = selectedRequestId.value
  if (!id) return
  const req = topo.requestById.value.get(id)
  const edges = topo.edgePathFor(id)
  if (!req || !edges.length) return
  replayVersion.value++
  journeys.value = [{ id, edges, status: req.status ?? 'in_progress', isProbe: !!req.is_probe, trace: selectedTrace.value }]
}

/**
 * 点面板行 = 「弹出这条请求的摘要」（两步交互的第一步，owner 2026-10-27 口径）。
 *
 * 2026-10-23 曾把点行改成直接开全页详情（跳过摘要）；属主实测后要求改回
 * 旧版两步流：点行 → 内联摘要浮层（本页不跳转、不开新窗，拓扑图仍在视野）；
 * 浮层里的「查看全景」（onOpenPage）才开新窗展示整个请求详情。
 *
 * 2026-10-28：浮层归属列 = 点击的那一列（side 由模板按面板传死，不进面板
 * 组件 —— 面板不知道自己在屏幕哪边，知道的是布局）。
 */
function onZoomRequest(entry: PanelEntry, side: 'left' | 'right') {
  // Idle heartbeats have no request detail — still allow muted zoom summary,
  // but never navigate as if this were a real request id.
  zoomEntry.value = entry
  zoomSide.value = side
  // Both panels emit zoom. Listening to the client's additional select-request would play it twice.
  if (isIdleMarker(entry)) return
  selectedRequestId.value = entry.requestId
  selectedNodeId.value = null
  replaySelected()
}

/** 浮层出现后保证它落在视野内（2026-11-01 量具盲区轮）。浮层锚在列的
 *  bottom 角；在「列高=内容高」的布局形态（如 <1024 整页滚动档的某些
 *  窗口形状）下，锚点可能离点击点很远 —— 用户点行了却「什么都没弹出」。
 *  block:'nearest' 在已可见时是 no-op，不打扰健康的桌面布局；
 *  这条是把「点行 = 看得见摘要」从偶然成立变成结构成立。 */
watch([() => zoomEntry.value?.requestId, zoomSide], async () => {
  if (!zoomEntry.value) return
  await nextTick()
  ;(zoomPanelRef.value?.$el as HTMLElement | undefined)?.scrollIntoView({ block: 'nearest' })
})

/** 「查看全景」（浮层按钮 / 面板行 ↗）：全页详情开新窗。
 *  与站内其余入口（RequestLogsView / DashboardViewV2 / DispatchWaterfallView …）
 *  共用同一个 openRequestDetailPage。 */
function onOpenPage(entry: PanelEntry) {
  if (!entry.requestId || isIdleMarker(entry)) return
  openRequestDetailPage(entry.requestId, undefined, router)
}

/** 点网关模块 = 纯视觉聚焦（再点一次取消）。**不改过滤子集**：那会让人
 *  以为这个模块在筛数据，而它只是主链路/旁路的一个格子。 */
function onSelectModule(key: GatewayModuleKey) {
  selectedModule.value = selectedModule.value === key ? null : key
}

function clearFilters() {
  topo.filters.value = { ...DEFAULT_TOPO_FILTERS, windowMs: topo.filters.value.windowMs }
}

/** 共享过滤栏的局部改写（2026-11-16 抽出过滤栏后新增）。 */
function onFilterPatch(patch: Partial<TopoFilters>) {
  topo.filters.value = { ...topo.filters.value, ...patch }
}

const decisions = computed(() => {
  const current = selectedRequestId.value || latestRequestId.value
  return current ? topo.decisionsFor(current) : []
})

/** 摘要浮层里的路由决策时间线（与左侧 timeline 同一份数据源）。 */
const zoomDecisions = computed(() => (zoomEntry.value ? topo.decisionsFor(zoomEntry.value.requestId) : []))

function onSelectClient(key: string) {
  const list = topo.filters.value.clients
  const next = list.includes(key) ? list.filter((c) => c !== key) : [...list, key]
  topo.filters.value.clients = next
}

function onSelectProvider(code: string) {
  const list = topo.filters.value.providers
  const next = list.includes(code) ? list.filter((c) => c !== code) : [...list, code]
  topo.filters.value.providers = next
}

function onSelectModel(model: string) {
  const list = topo.filters.value.models
  const next = list.includes(model) ? list.filter((m) => m !== model) : [...list, model]
  topo.filters.value.models = next
}
</script>

<template>
  <div class="live-topology" :class="{ 'is-stats-collapsed': statsCollapsed }">
    <header class="live-topology__bar">
      <h2 class="live-topology__title">{{ t('liveTopology.title') }}</h2>
      <span class="live-topology__conn" :class="connectionTone">
        {{ t(`liveTopology.conn.${connection}`) }}
      </span>
      <span v-if="!redisHealthy" class="live-topology__redis">{{ redisError || t('liveTopology.redisDown') }}</span>

      <!-- 入口：请求阶段树（live2）—— owner 2026-11-16「加入到系统的实时拓扑页」。
           放在顶栏与过滤栏同层：过滤条件已经常驻顶层，两个实时页的入口互见。
           2026-11-17（owner「打开功能」轮）：入口恢复（此前随菜单一并暂时撤下）。
           2026-11-25（owner 指令）：阶段树菜单暂时隐藏（navHidden 清单）⇒
           页内入口与菜单口径一致，一并撤下；直达 /live2 路由保留。 -->
      <router-link
        v-if="showStageTreeEntry"
        class="live-topology__stagetree"
        to="/live2"
        data-testid="live-stage-tree-link"
        :title="t('liveStageTree.title')"
      >
        {{ t('liveStageTree.title') }}
      </router-link>

      <!-- 口径行（统计口径说明：UTC 日桶 / 水位 / 直查窗口）：放在标题行右侧，
           不占下一行工具栏的宽度，也不隐藏口径。 -->
      <span v-if="statsNote" class="live-topology__note" data-testid="stats-note">{{ statsNote }}</span>
    </header>

    <!-- 标题下一行（2026-12-21 /live 版面轮）：
         过滤条件 + 统计条件（区间 / 明细折叠）合并同一行，总计信息放该行右侧。
         owner 口径：统计相关的条件收进这一行，不再让统计面板独占一行。 -->
    <div class="live-topology__toolbar">
      <!-- 过滤栏（2026-11-16 抽出为共享组件：/live 与 /live2 阶段树共用同一份实现，
           避免两页过滤口径漂移；data-testid 沿用原值，既有钉测不受影响）。 -->
      <LiveTopologyFilterBar
        :filters="topo.filters.value"
        :options="topo.options.value"
        :active-filter-count="topo.activeFilterCount.value"
        @patch="onFilterPatch"
        @clear="clearFilters"
      />
      <LiveStatsControls :stats="stats" />
      <LiveStatsTotals
        class="live-topology__totals"
        :stats="stats"
        :in-flight="topo.coreMetric.value?.inFlight ?? null"
        :queue-depth="queueDepth"
      />
    </div>

    <p v-if="connection !== 'open'" class="live-topology__banner">
      {{ t('liveTopology.banner.connecting') }}
    </p>
    <p v-else-if="!initialDataReceived" class="live-topology__banner">
      {{ t('liveTopology.banner.waitingFirstFrame') }}
    </p>
    <p v-else-if="isEmptyByFilter" class="live-topology__banner">
      {{ t('liveTopology.banner.filteredEmpty') }}
    </p>
    <!-- 窗口丢弃必须说出口：否则图空了用户分不清是「真没流量」还是
         「有流量但落在窗口外」——这两种情况该采取的动作完全不同。 -->
    <p v-if="topo.droppedByWindow.value" class="live-topology__banner live-topology__banner--muted">
      {{ t('liveTopology.banner.droppedByWindow', { n: topo.droppedByWindow.value }) }}
    </p>
    <!-- 数据开关隐藏了多少条也必须说出口（同上一条的理由：图上比预期少
         需要能被解释，否则「被开关藏了」会被读成「丢数据」）。 -->
    <p
      v-if="topo.hiddenProbeCount.value || topo.hiddenInvalidCount.value"
      class="live-topology__banner live-topology__banner--muted"
      data-testid="hidden-counts-banner"
    >
      <template v-if="topo.hiddenProbeCount.value">{{ t('liveTopology.banner.hiddenProbe', { n: topo.hiddenProbeCount.value }) }}</template>
      <template v-if="topo.hiddenProbeCount.value && topo.hiddenInvalidCount.value"> · </template>
      <template v-if="topo.hiddenInvalidCount.value">{{ t('liveTopology.banner.hiddenInvalid', { n: topo.hiddenInvalidCount.value }) }}</template>
    </p>

    <div class="live-topology__body">
      <div class="live-topology__stage">
      <FlowStage
        :show-probe="topo.filters.value.showProbe"
        @toggle-probe="onFilterPatch({ showProbe: !topo.filters.value.showProbe })"
        :graph="topo.graph.value"
        :journeys="journeys"
        :trace="selectedTrace"
        :lookup-trace="lookupTrace"
        :live="live"
        :highlight-edges="highlightEdges"
        :selected-node-id="selectedNodeId ?? undefined"
        :selected-request-id="selectedRequestId ?? undefined"
        :latest-request-id="latestRequestId"
        :replay-version="replayVersion"
        :selected-module="selectedModule"
        :gateway-stats="topo.gatewayStats.value"
        :plugins="topo.plugins.value"
        :queue-depth="queueDepth"
        :selection="topo.selectionStats.value"
        :direct-measured="topo.localProviderCodes.value !== undefined"
        :local-provider-codes="topo.localProviderCodes.value"
        @replay="replaySelected"
        @select-node="onSelectNode"
        @select-module="onSelectModule"
      >
        <template #docks="{ width }">
          <!-- 请求 / 响应浮层：总数与状态取统计区间（5m/1h/day），与统计卡同源。 -->
          <FlowDock
            :width="width"
            :decisions="decisions"
            :clients="topo.clientRequests.value"
            :providers="topo.providerResponses.value"
            :client-summary="statsClientDock"
            :provider-summary="statsProviderDock"
            @collapse="onCollapse"
          >
            <template #left>
              <ClientRequestPanel
                :requests="topo.clientRequests.value"
                :active-request-id="selectedRequestId ?? undefined"
                :total-text="statsClientDock.totalText"
                :scope-label="statsIntervalLabel"
                @zoom="(entry) => onZoomRequest(entry, 'left')"
                @open-page="onOpenPage"
              />
              <RequestZoomPanel
                v-if="zoomEntry && zoomSide === 'left'"
                ref="zoomPanelRef"
                :side="zoomSide"
                :entry="zoomEntry"
                :decisions="zoomDecisions"
                @close="zoomEntry = null"
                @open-page="onOpenPage"
              />
            </template>
            <template #right>
              <ProviderResponsePanel
                :responses="topo.providerResponses.value"
                :active-request-id="selectedRequestId ?? undefined"
                :total-text="statsProviderDock.totalText"
                :scope-label="statsIntervalLabel"
                @zoom="(entry) => onZoomRequest(entry, 'right')"
                @open-page="onOpenPage"
              />
              <RequestZoomPanel
                v-if="zoomEntry && zoomSide === 'right'"
                ref="zoomPanelRef"
                :side="zoomSide"
                :entry="zoomEntry"
                :decisions="zoomDecisions"
                @close="zoomEntry = null"
                @open-page="onOpenPage"
              />
            </template>
          </FlowDock>
          <!-- 统计分类浮层（图内两侧）：左客户端、右模型 + 供应商；点卡展开明细。 -->
          <FlowStatsDock
            v-if="!statsCollapsed"
            :width="width"
            :stats="stats"
            :summaries="statsDockSummaries"
            @select-client="onSelectClient"
            @select-provider="onSelectProvider"
            @select-model="onSelectModel"
          />
        </template>
      </FlowStage>
      </div>
    </div>
  </div>
</template>

<style scoped>
.live-topology {
  display: flex;
  flex-direction: column;
  gap: 8px;
  position: relative;
  min-width: 0;
  flex: 1 0 auto;
  height: auto;
  min-height: 0;
  padding: 8px 12px 12px;
}

.live-topology__bar {
  display: flex;
  align-items: center;
  gap: 8px;
  min-width: 0;
  flex-wrap: wrap;
}

/* 统计口径行（UTC 日桶 / 水位 / 直查窗口）：靠标题行右侧，不隐藏口径。 */
.live-topology__note {
  margin-left: auto;
  min-width: 0;
  font-size: var(--kx-text-2xs);
  color: var(--kx-muted);
  white-space: nowrap;
  overflow: hidden;
  text-overflow: ellipsis;
}

/* 标题下一行：过滤条件 + 统计条件（区间 / 明细折叠）合并同一行，
   总计信息靠右。放不下时整组自然换行（工具栏从不藏控件）。 */
.live-topology__toolbar {
  display: flex;
  align-items: center;
  gap: 4px 8px;
  flex-wrap: wrap;
  min-width: 0;
  /* 工具栏是单行密度：过滤控件比 /live2 的默认宽收窄，让「过滤 + 统计条件 +
     总计」在 1440 宽桌面能同处一行（过滤栏自身支持横向滚动兜底）。 */
  --live-filter-select-w: 96px;
  --live-filter-select-pad: 4px;
  --live-filter-select-gap: 2px;
  --live-filter-native-max: 82px;
}

/* 过滤栏在工具栏里参与伸缩：空间不足时自身横向滚动，不把统计控件/总计挤出。 */
.live-topology__toolbar > :deep(.live-topology__filters) {
  width: auto;
  flex: 1 1 auto;
  min-width: 0;
}

.live-topology__totals {
  margin-left: auto;
  flex: 0 1 auto;
}

.live-topology__title {
  margin: 0;
  font-size: 16px;
  color: var(--kx-text);
}

.live-topology__conn {
  padding: 1px 8px;
  border-radius: 999px;
  font-size: 11px;
  display: inline-flex;
  align-items: center;
  gap: var(--space-1);
}

/* 心跳圆点（2026-10-28 live 页动效轮）：「已连接」不是一句静态文案，
   是一条活着的 SSE 连接 —— 呼吸的圆点让「在线」有生命体征。
   connecting 呼吸更快（正在重连）；down 不呼吸（常亮红 = 故障要醒目，
   动起来反而像「正在恢复」）。 */
.live-topology__conn::before {
  content: '';
  flex: none;
  width: 6px;
  height: 6px;
  border-radius: 50%;
  background: currentColor;
}

.live-topology__conn.is-open::before {
  animation: conn-breathe 2.2s ease-in-out infinite;
}

.live-topology__conn.is-connecting::before {
  animation: conn-breathe 1.1s ease-in-out infinite;
}

@keyframes conn-breathe {
  0%, 100% { opacity: 0.45; }
  50% { opacity: 1; }
}

.live-topology__conn.is-open {
  color: var(--kx-success);
  background: var(--kx-success-soft);
}

.live-topology__conn.is-connecting {
  color: var(--kx-warning);
  background: var(--kx-warning-soft);
}

.live-topology__conn.is-down {
  color: var(--kx-danger);
  background: var(--kx-danger-soft);
}

@media (prefers-reduced-motion: reduce) {
  .live-topology__conn.is-open::before,
  .live-topology__conn.is-connecting::before {
    animation: none;
  }
}

.live-topology__redis {
  font-size: 11px;
  color: var(--kx-warning);
}

/* 阶段树（live2）入口按钮：与顶栏其它控件同族同高。 */
.live-topology__stagetree {
  display: inline-flex;
  align-items: center;
  height: 24px;
  padding: 0 var(--kx-space-2);
  border: 1px solid var(--kx-border);
  border-radius: var(--kx-radius-sm);
  background: var(--kx-bg-container);
  color: var(--kx-text-secondary);
  font-size: var(--kx-text-2xs);
  text-decoration: none;
  white-space: nowrap;
}

.live-topology__stagetree:hover {
  color: var(--kx-primary);
  border-color: var(--kx-primary);
}

.live-topology__banner {
  margin: 0;
  padding: 4px 8px;
  border-radius: 8px;
  font-size: var(--kx-font-sm, 12px);
  color: var(--kx-warning);
  background: var(--kx-warning-soft);
}

/* 窗口丢弃提示是「解释」不是「告警」：用中性色，别和真正的故障横幅抢眼。 */
.live-topology__banner--muted {
  color: var(--kx-muted);
  background: var(--kx-surface);
  border: 1px dashed var(--kx-border);
}

/* Guest pages have no fixed-height main container, so percentage height alone
   leaves a gap beneath the diagram in tall windows. */
:global(.guest-main:has(> .live-topology)) {
  display: flex;
  flex-direction: column;
}

/* 主体：中央网关工厂图占满整行；统计分类卡片与请求/响应卡都是 plot 内的
   绝对定位浮层（不参与图的行高计算，图不会被统计明细撑高或压扁）。 */
.live-topology__body {
  display: flex;
  flex: 1 0 auto;
  min-width: 0;
  min-height: 0;
}

.live-topology__stage {
  display: flex;
  flex: 1 1 auto;
  flex-direction: column;
  min-width: 0;
  min-height: 0;
}

@media (min-width: 1024px) {
  /* 展开态下中央图的下限随视口高度收敛（默认 clamp(600px,70dvh,…) 在
     1440×900 会把图底顶出首屏）。图仍保底可读，大屏照常伸展。 */
  .live-topology:not(.is-stats-collapsed) {
    --plot-min: clamp(420px, calc(100dvh - 380px), 1140px);
    --scene-min: clamp(480px, calc(100dvh - 280px), 600px);
  }
}

/* Let flexbox subtract the actual navigation, filters, stats and live banners.
   A percentage of the viewport alone also counts the space used by the top bar. */
@media (min-width: 1024px) {
  :global(.guest-layout:has(.live-topology)) { height: 100dvh; }
  :global(.main-body:has(> .live-topology.is-stats-collapsed)) { padding-block: 8px; }
  .live-topology.is-stats-collapsed {
    height: 100%;
    box-sizing: border-box;
    padding-block: 4px;
    gap: 4px;
    --scene-min: 296px;
    --plot-min: 260px;
  }
  .live-topology.is-stats-collapsed .live-topology__body {
    flex: 1 0 0;
    min-height: min-content;
  }
}
</style>
