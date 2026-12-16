<script setup lang="ts">
// LiveTopologyView.vue — 实时拓扑新首页（2026-10-17 改版：上→下 + 网关核心整体）
//
// 与旧首页并存：`/` 与 `/dashboard` 一行未改，本页是新增的 `/live`。
// 分工：泳道页（/dashboard?tab=stream）看**逐条精确**，本页看**当下态势**。
//
// 版面（维护者 2026-10-17 拍板；2026-10-28 头部统计轮更新）：
//   顶部  客户端 / 供应商 / 模型 / 节点 四维**多选**过滤（同维 OR、跨维 AND）
//   头部  区间统计面板（客户端+供应商+模型三组 + 请求数/token/成功率总量行，
//         5分钟/1小时/当天，可折叠；2026-10-29 owner 口径：全页只有这一份统计，
//         SSE 三块汇总退役；在途/排队等流程状态并入总量行）
//   主区  全宽实时拓扑：客户端 → 网关核心 → 模型 → 供应端节点
//   浮层  左上为客户端请求，右上为供应商响应。展开列表后点行查看摘要。
//
// 点选联动（owner 2026-10-29）：3D 详情中选择筛选或在 2D 直接点节点 ⇒ 左右
// 两栏自动收敛到该节点（写入同一份 filters，与 URL 双向同步）；再点同一个
// 节点 = 取消该维过滤；点画布空白区 = 三个维度全部失效，恢复完整数据。
// 网关大方块的模块点选仍是纯视觉聚焦，不参与过滤。
//
// **关键约束**：图、头部统计面板、左右两栏必须收敛到同一个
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
import FlowStage from '../components/live-topology/FlowStage.vue'
import ClientRequestPanel from '../components/live-topology/ClientRequestPanel.vue'
import ProviderResponsePanel from '../components/live-topology/ProviderResponsePanel.vue'
import StatsPanel from '../components/live-topology/StatsPanel.vue'
import LiveTopologyFilterBar from '../components/live-topology/LiveTopologyFilterBar.vue'
import RoutingDecisionTimeline from '../components/live-topology/RoutingDecisionTimeline.vue'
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

// 2026-11-25（owner 指令）：阶段树菜单暂时隐藏 ⇒ /live 顶栏的页内入口与菜单
// 同口径一并撤下（直达 /live2 路由保留）。复用 navHidden 路径清单作为唯一判据：
// 将来从清单里移除 /live2，菜单与本入口会**同时**恢复，不会出现「菜单藏了、
// 页内入口还开着」的口径分叉。
const showStageTreeEntry = !isHiddenNavPath('/live2')

const selectedNodeId = ref<string | null>(null)
const selectedRequestId = ref<string | null>(null)

/**
 * 用原生 Fullscreen API 把 .live-topology 本体推成全屏元素，
 * 包含拓扑、悬浮列表、顶栏过滤和
 * 头部统计作为一个整体占满视口，用于显示更多信息。ESC /系统手势退出。
 * 选原生 API而非 CSS覆盖层：element-plus 的 popper/overlay挂在
 * body 下、不进任何 CSS 全屏层（z-index竞赛不可赢）；退出即恢复原布局。
 */
const shellRef = ref<HTMLElement | null>(null)
const isFullscreen = ref(false)

function toggleFullscreen() {
  const el = shellRef.value
  if (!el) return
  if (document.fullscreenElement) {
    void document.exitFullscreen().catch(() => {})
  } else {
    void el.requestFullscreen().catch(() => {})
  }
}

// F11 /系统手势也会改全屏态：监听 fullscreenchange 同步按钮文案与
// 全屏布局；离开页面若还在全屏，主动退出（不带全屏态回壳布局）。
function onFullscreenChange() {
  isFullscreen.value = document.fullscreenElement === shellRef.value
}
onMounted(() => document.addEventListener('fullscreenchange', onFullscreenChange))
onUnmounted(() => {
  document.removeEventListener('fullscreenchange', onFullscreenChange)
  if (document.fullscreenElement) void document.exitFullscreen().catch(() => {})
})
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

const decisions = computed(() => (selectedRequestId.value ? topo.decisionsFor(selectedRequestId.value) : []))

/** 摘要浮层里的路由决策时间线（与左侧 timeline 同一份数据源）。 */
const zoomDecisions = computed(() => (zoomEntry.value ? topo.decisionsFor(zoomEntry.value.requestId) : []))

/** 头部统计面板跟随客户端/供应商/模型过滤（多选时取第一项，其余靠过滤后收敛）。 */
const activeClient = computed(() => topo.filters.value.clients[0] ?? '')
const activeProvider = computed(() => topo.filters.value.providers[0] ?? '')
const activeModel = computed(() => topo.filters.value.models[0] ?? '')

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
  <div ref="shellRef" class="live-topology" :class="{ 'is-fullscreen': isFullscreen }">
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

      <!-- 过滤栏（2026-11-16 抽出为共享组件：/live 与 /live2 阶段树共用同一份实现，
           避免两页过滤口径漂移；data-testid 沿用原值，既有钉测不受影响）。 -->
      <LiveTopologyFilterBar
        :filters="topo.filters.value"
        :options="topo.options.value"
        :active-filter-count="topo.activeFilterCount.value"
        show-fullscreen
        :is-fullscreen="isFullscreen"
        @patch="onFilterPatch"
        @clear="clearFilters"
        @toggle-fullscreen="toggleFullscreen"
      />
    </header>

    <!-- 头部区间统计面板（2026-10-28 owner 口径：所有统计放页面上部）：
         区间 5分钟/1小时/当天 + 总量行常驻 + 供应商/模型明细可折叠，
         点行联动图过滤（与图、两栏同一过滤子集）。 -->
    <StatsPanel
      class="live-topology__statspanel"
      :active-client="activeClient"
      :active-provider="activeProvider"
      :active-model="activeModel"
      :in-flight="topo.coreMetric.value?.inFlight ?? null"
      :queue-depth="queueDepth"
      :data-revision="liveDataRevision"
      @select-client="onSelectClient"
      @select-provider="onSelectProvider"
      @select-model="onSelectModel"
    />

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
      <FlowStage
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
          <FlowDock :width="width" :clients="topo.clientRequests.value" :providers="topo.providerResponses.value" @collapse="onCollapse">
            <template #left>
              <ClientRequestPanel
                :requests="topo.clientRequests.value"
                :active-request-id="selectedRequestId ?? undefined"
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
        </template>
      </FlowStage>
      <RoutingDecisionTimeline :decisions="decisions" />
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
  /* 标题/连接态一行，过滤栏独占第二行且自身永不换行 —— owner 要求
     「筛选条件放在一行内」。浏览器实测 1600 宽下过滤控件需 ~1110px，
     挤在标题同一行只剩 ~1010px，右端必被裁。 */
  flex-wrap: wrap;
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



/*全屏态：:fullscreen 的宽高由 UA钉死(100%);高度由主图适配视口,
 并补全屏层背景(透明会把两侧留成黑边)。 */
.live-topology:fullscreen {
  height: 100%;
  overflow: auto;
  background: var(--bg, var(--kx-surface));
}

.live-topology.is-fullscreen {
  height: 100%;
}

/* 头部区间统计面板：不参与伸缩（高度=内容），把剩余高度全部留给 body。 */
.live-topology__statspanel {
  flex: none;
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

/* The stage owns its minimum height. Keep both the canvas and timeline reachable
   when a short viewport or expanded statistics leave less space than that. */
.live-topology__body {
  display: flex;
  flex-direction: column;
  flex: 1 0 auto;
  gap: 8px;
  min-width: 0;
}
.live-topology__body > .decisions { flex: none; }

@media (min-width: 1024px) {
  .live-topology {
    height: 100%;
    max-height: 100dvh;
  }
}
</style>
