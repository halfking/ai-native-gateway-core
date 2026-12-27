// liveStreamStore — module-level singleton EventSource for the
// dashboard swim lane. Multiple Vue components that call
// useLiveStream() share one EventSource; the connection is opened
// on the first acquire() and closed on the last release().
//
// Auth: EventSource does not accept custom headers, so we append
// ?token=<jwt> to the URL (AdminMiddleware extracts it to Authorization).
// The HttpOnly cookie is also sent (credentials: 'include').

import { reactive, computed, ref, type ComputedRef } from 'vue'
import { authBearer } from '../store'
import type { RouteIncidentUpdate } from '../types/routeIncident'
import { usePersistedValue } from './usePersistedValue'
import { applyIncidentUpdate } from './useRouteIncidents'

export type LiveStatus = 'in_progress' | 'success' | 'failure' | 'rate_limited'

export type LiveModelCategory = 'openai' | 'anthropic' | 'domestic' | 'oss' | 'other'

export interface LiveRequest {
  type?: 'request' | 'idle_marker'
  ts: string
  request_id?: string
  tenant_id?: string
  gw_session_id?: string
  model?: string
  // 2026-10-16（实时拓扑页）：canonical_name 与 credential_* 一直在 SSE 线上
  // （Go 侧 LiveRequest 有，见 admin/live_stream_sse.go），但 TS 侧漏了声明，
  // 于是任何按「标准模型名」「凭据级」聚合的代码都拿不到类型。
  // 实时拓扑的供应端节点正是凭据级（node_update 同口径），这里补齐声明。
  canonical_name?: string
  credential_id?: number
  credential_label?: string
  // 2026-10-28（live 拓扑·模型选择层表达轮）: 选路与压缩可观测字段
  // （后端 admin.LiveRequest additive 投影，缺省 = 未上报）。
  client_model?: string
  is_auto_request?: boolean
  task_type?: string
  token_band?: string
  // 2026-11-16（/live 阶段树 Phase 1）：上游协议。
  //
  // ★ 缓存命中率的分母口径**取决于上游协议**（domains/streaming/usage.go 的
  //   CacheTokenConventionForProtocol）：
  //     · anthropic-messages ⇒ 并列口径（input_tokens 不含 cache_read）
  //       ⇒ 分母 = prompt + cache_read；
  //     · openai-*         ⇒ 包含口径（prompt_tokens 已含 cached_tokens）
  //       ⇒ 分母 = prompt；
  //     · 其它 / 空 / 未知 ⇒ **不猜**（与生产同一把尺）⇒ 命中率显示「—」。
  // 缺省 = 上游未上报 ⇒ 禁止用 0% 冒充。
  upstream_protocol?: string
  // 2026-10-28 环回口径轮：压缩层实际改写出站体（strategy 非空且非
  // delta_append）。★ token_band ≠ 压缩发生：档位只按绝对 token 量分类，
  // COUNT/相对窗口/IDLE 触发的压缩 band 可以是 below（211 实测 4665 条
  // 实际压缩里 1069 条 band='below'）——压缩格计数只认本字段。
  compressed?: boolean
  model_category?: LiveModelCategory
  provider_code?: string
  status?: LiveStatus
  latency_ms?: number | null
  prompt_tokens?: number | null
  completion_tokens?: number | null
  total_tokens?: number | null
  // 2026-09-18: 缓存 token（request_logs.cache_read/write_tokens 同口径）。
  // null/缺省 = 未上报，渲染层禁止用 0 冒充。
  cache_read_tokens?: number | null
  cache_write_tokens?: number | null
  cost_usd?: number | null
  error_kind?: string | null
  failure_stage?: string | null  // "gateway" | "upstream" — failure origin
  client_profile?: string | null
  identity_hash?: string | null
  credits_charged?: number | null
  // 2026-07-27: 客户端感知 (SSE 从后端 request_logs_hot.agent_* 推送)
  agent_name?: string
  agent_type?: string
  client_protocol?: string
  // 2026-07-13: error-triggered probe fields
  is_probe?: boolean
  probe_origin?: 'direct' | 'gateway' | 'scheduled'
  probe_attempt?: number
  // 2026-08-15 (24号 §3): lifecycle extension fields — camelCase on the wire.
  // stage is the §1 state-machine enum the request currently sits in
  // (arriving/routing/queued_model/queued_node/forwarding/first_byte/
  // streaming/done/failed/rejected/...). All optional + backward compatible.
  stage?: string
  retrySeq?: number
  retryReasonClass?: string
  parentRequestId?: string
  requestType?: 'chat' | 'title' | 'summary' | 'sensitive_word' | 'probe' | 'unknown'
  // 2026-08-15 (24号 §4): stage 的呈现分类（routing/llm/retrying/terminal）。
  // lifecycle patch 落到请求 tile 时写入；in-flight 且尚无分类的请求在
  // 渲染前默认补 'routing'（见 normalizeRequests）。
  stage_category?: 'routing' | 'llm' | 'retrying' | 'terminal'
}

/**
 * ActionEvent — one row of the 24号 §2 action vocabulary
 * (arrive | route_resolved | model_enqueued | credential_selected |
 *  node_enqueued | node_selected | upstream_request | first_byte | reply |
 *  node_switch | model_switch | no_route).
 *
 * `seq` is monotonically increasing WITHIN a request_id; the store sorts by
 * seq, never by arrival order. Field names keep the store's snake_case wire
 * style. All fields optional + backward compatible (13号 contract principle):
 * absent fields must be treated as "not reported", never rendered as zero.
 */
export interface ActionEvent {
  request_id?: string
  seq?: number
  action?: string
  ts?: string
  model?: string
  credential_id?: number
  credential_label?: string
  error_kind?: string | null
  retry_seq?: number
  retry?: boolean
  stage?: string
  stage_category?: 'routing' | 'llm' | 'retrying' | 'terminal'
  // §2 per-action detail fields (only present on the actions that use them)
  client_protocol?: string
  local_inference?: string
  auto_decision?: string
  queue_depth?: number
  weight?: number
  tier?: string
  sticky?: boolean
  attempt?: number
  ttfb_ms?: number
  status?: string
  latency_ms?: number | null
  from_credential_id?: number
  to_credential_id?: number
  reason?: string
  from_model?: string
  to_model?: string
  blocked_reasons?: string[]
  // 2026-11-16（/live 阶段树 Phase 1）：**线上真形状**。
  //
  // ★ 上面那批扁平字段是历史声明，Go 侧 ActionEvent **并没有**这些顶层
  //   JSON tag —— 真正的 per-action 明细全部装在 `Detail map[string]string`
  //   里（internal/liveactions/liveactions.go 的 `json:"detail,omitempty"`）。
  //   值一律是**字符串**（Go 侧已用 strconv 转换过），前端要自己 parse。
  //
  // ★ 纪律：读动作明细必须走 `detail`，不要按扁平字段读 —— 后者永远
  //   undefined，任何依赖它的界面都只能显示「未测量」。
  //
  // 各动作的 detail 键（2026-11-16 对生产发射点逐条核过）：
  //   arrive              → client_protocol
  //   route_resolved      → candidates / auto / auto_task_type / auto_confidence
  //                         / auto_fallbacks
  //   model_enqueued      → queue_depth
  //   credential_selected → candidates / weight / tier
  //   node_enqueued       → queue_depth / vendor
  //   node_selected       → attempt
  //   upstream_request    → attempt / provider_id / raw_model
  //   first_byte          → ttfb_ms
  //   reply               → status / latency_ms
  //   node_switch         → from_credential_id / to_credential_id / reason
  //   model_switch        → from_model / to_model / reason
  //   no_route            → blocked_reason
  //   approval_decided    → decision / approval_id / dur_ms
  //   injection_scored    → score / decision / dur_ms
  //   sanitize_applied    → mutations / dur_ms
  //   tools_restored      → restored / tools_count / dur_ms
  detail?: Record<string, string>
}

export interface LiveStreamStats {
  total: number
  success: number
  failure: number
  in_progress?: number
}

export interface LiveStreamTile {
  request_id: string
  timestamp: string
  model: string
  vendor: string
  provider: string
  credential_id?: number
  credential_label?: string
  status: string
  error_kind?: string | null
  latency_ms?: number | null
  cost_usd?: number | null
  prompt_tokens?: number | null
  completion_tokens?: number | null
  cache_read_tokens?: number | null
  cache_write_tokens?: number | null
  gw_session_id?: string
  is_probe?: boolean
  probe_origin?: string
  probe_attempt?: number
  stage?: string
  stage_category?: 'routing' | 'llm' | 'retrying' | 'terminal'
}

export interface LiveStreamLane {
  id: string
  name: string
  dimension: 'credential' | 'vendor' | 'provider' | 'model'
  requests: LiveStreamTile[]
  stats: LiveStreamStats
  isOthers: boolean
}

export interface LiveStreamLegendItem {
  key: string
  name: string
  count: number
}

export interface LiveStreamSnapshot {
  summary: LiveStreamStats
  detail_dimensions?: Record<'credential' | 'vendor' | 'provider' | 'model', LiveStreamLane[]>
  dimensions: Record<'credential' | 'vendor' | 'provider' | 'model', LiveStreamLane[]>
  dimension_legends: Record<'credential' | 'vendor' | 'provider' | 'model', LiveStreamLegendItem[]>
  status_legends: LiveStreamLegendItem[]
  latest_request_ts?: string
}

export interface LiveStreamDelta {
  summary: LiveStreamStats
  changed_lanes: Record<'credential' | 'vendor' | 'provider' | 'model', LiveStreamLane[]>
  dimension_legends: Record<'credential' | 'vendor' | 'provider' | 'model', LiveStreamLegendItem[]>
  status_legends: LiveStreamLegendItem[]
}

/**
 * Slim wire (2026-10-27, ?slim=1): tile-granular alternative to
 * LiveStreamDelta. The backend sends whole lanes per changed dimension,
 * which at steady traffic re-sends nearly the full snapshot every 2s tick —
 * the main driver of the ~200GB/day egress. The slim delta carries only the
 * tiles that actually changed, keyed dim → lane id → patch, plus the lane
 * roster diff. Upserts reuse the LiveStreamTile shape; `removed` carries
 * request_ids that left the lane; removed_lanes lists lanes gone entirely.
 */
export interface LiveStreamLanePatch {
  name?: string
  stats: LiveStreamStats
  upserts?: LiveStreamTile[]
  removed?: string[]
}

export type LiveStreamTilePatchMap = Record<string, Record<string, LiveStreamLanePatch>>

export interface LiveStreamTileDelta {
  summary: LiveStreamStats
  changed_tiles?: LiveStreamTilePatchMap
  // Partial: the Go side is a plain map with omitempty — dimensions without
  // changes are absent from the wire, never emitted as empty arrays.
  removed_lanes?: Partial<Record<'credential' | 'vendor' | 'provider' | 'model', string[]>>
  dimension_legends?: Partial<Record<'credential' | 'vendor' | 'provider' | 'model', LiveStreamLegendItem[]>>
  status_legends?: LiveStreamLegendItem[]
}

export interface LiveStreamHealth {
  redis_connected: boolean
  redis_error?: string
}

export interface LiveQueueLaneSnapshot {
  model?: string
  credential?: number
  mode?: string
  depth: number
  limit?: number
  full?: boolean
}

// OBS-BE3 (V3.3-OBS, 2026-08-15, 13号 §4 pipeline 层): 全链路 pipeline 聚合
// 口径。字段 optional 语义：waitingMsP50/P95 无样本时缺省（不是 0），
// pipeline 整层在 dispatch 未启用/未接线时缺省 —— 前端必须按缺省隐藏，
// 禁止零值冒充。
export interface LiveQueuePipelineStats {
  depth: number
  waitingMsP50?: number | null
  waitingMsP95?: number | null
  inFlight: number
  degraded: boolean
}

export interface LiveQueueSnapshot {
  enabled: boolean
  wired: boolean
  sourceVersion?: number
  pipeline?: LiveQueuePipelineStats | null
  models: LiveQueueLaneSnapshot[]
  credentials: LiveQueueLaneSnapshot[]
}

export interface LiveNodeStatus {
  credential_id: number
  credential_label?: string
  provider_id?: number
  provider_code?: string
  circuit_state?: string
  availability_state?: string
  quota_state?: string
  health_status?: string
  manual_disabled: boolean
  in_flight?: number
  last_latency_ms?: number
  last_error?: string
  // OBS-BE4 (V3.3-OBS, 2026-08-15): fpslot/降级投影。全部 optional：
  // 健康节点缺省；fp_disabled 仅在 true 时上报；disable_kind ∈
  // manual | system（缺省 = ok）；时间为 RFC3339 字符串，未上报不渲染。
  fp_disabled?: boolean
  fp_disabled_until?: string
  disable_kind?: 'manual' | 'system' | ''
  system_recover_at?: string
  last_error_at?: string
  // 2026-08-17 (OBS-UI model-grouped nodes): 该凭据当前路由可见的原始
  // 模型名列表（credential_model_bindings 投影）。未上报时缺省，
  // 前端不得用空数组冒充"无绑定"。
  raw_models?: string[]
}

export interface LiveStreamEnvelope {
  type: 'initial_data' | 'request' | 'idle_marker' | 'health_update' | 'incident_update' | 'snapshot_refresh' | 'queue_snapshot' | 'node_update' | 'request_lifecycle' | 'child_request'
  ts: string
  request?: LiveRequest
  requests?: LiveRequest[]
  // 2026-10-16 audit fix: the authoritative initial replay is declared by this
  // flag, NOT by the presence of `requests`. `requests` carries `omitempty` on
  // the server, so an empty (or nil) replay is absent from the wire entirely and
  // `Array.isArray(env.requests)` was false for exactly the quiet tenants that
  // most need the ready signal — pinning them to "接收首批数据中" forever.
  // Mirrors queue_present / nodes_present, which exist for the same reason.
  requests_present?: boolean
  snapshot?: LiveStreamSnapshot
  delta?: LiveStreamDelta
  // Slim (?slim=1) tile-granular delta — replaces `delta` on slim clients.
  tile_delta?: LiveStreamTileDelta
  health?: LiveStreamHealth
  incident?: RouteIncidentUpdate
  lane_ids?: string[]
  queue?: LiveQueueSnapshot
  queue_present?: boolean
  nodes?: LiveNodeStatus[]
  nodes_present?: boolean
  // 2026-08-15 (24号 §3): request_lifecycle payload. The backend normally
  // sends one action object, but an aggregated batch frame may carry an array
  // — both shapes are accepted. `actions` is a defensive alias.
  action?: ActionEvent | ActionEvent[]
  actions?: ActionEvent[]
  // 2026-08-15 (24号 §3): child_request payload key.
  parent_request_id?: string
}

export type ConnectionState = 'idle' | 'connecting' | 'open' | 'reconnecting' | 'closed' | 'unsupported'

export const liveStreamState = reactive({
  requests: [] as LiveRequest[],
  snapshot: null as LiveStreamSnapshot | null,
  connection: 'idle' as ConnectionState,
  paused: false,
  // Observability timestamp: every valid envelope advances it, including
  // health/keepalive-adjacent frames. It must NOT drive UI delivery state.
  lastEventAt: 0,
  // Delivery marker for the current EventSource generation. Only the
  // authoritative initial_data envelope flips this; a health_update cannot
  // falsely claim that queue/nodes/snapshot have arrived.
  initialDataReceived: false,
  redisHealthy: true,
  redisError: '',
  queue: null as LiveQueueSnapshot | null,
  nodes: [] as LiveNodeStatus[],
  // 2026-08-15 (24号 §7): per-request action timeline + parent→children
  // index. Both Maps live inside the reactive state so Vue tracks
  // get/set/iteration on them.
  actions: new Map<string, ActionEvent[]>(),
  children: new Map<string, LiveRequest[]>(),
})

// Action timeline caps (24号 §7): 50 events per request, 2000 globally
// (oldest evicted; the Map is re-inserted on touch so eviction is LRU by
// last-activity, falling back to insertion order).
export const ACTIONS_PER_REQUEST_CAP = 50
export const ACTIONS_GLOBAL_CAP = 2000
export const CHILDREN_PER_PARENT_CAP = 50
export const CHILDREN_GLOBAL_CAP = 2000
// Per-lane merge cap (frontend). Backend admin/live_stream_redis_store.go
// keeps a separate LiveStreamLaneVisibleLimit = 100 for the redis snapshot.
// Raised from 20 to 50 to match the 24号 §3 wider swim-lane viewport.
export const LANE_VISIBLE_LIMIT = 50

let actionsTotal = 0
let childrenTotal = 0
// Test-only observation point: how many times the visibility handler decided to
// reconnect (openConnection is inert without an EventSource, so jsdom tests
// cannot tell "reconnected" from "declined" without counting the calls —
// including the inert early-return ones, which is the point).
let openConnectionTotal = 0

// Page visibility state
const visibilityState = reactive({
  isVisible: typeof document !== 'undefined' ? !document.hidden : true,
  lastVisibleAt: Date.now(),
  missedWhileHidden: false,
})

let needsFullRefresh = false

// Visibility change handler (stored so we can remove it properly)
let visibilityChangeHandler: (() => void) | null = null

// Track page visibility changes
function installVisibilityListener() {
  if (typeof document === 'undefined' || visibilityChangeHandler) return
  visibilityState.isVisible = !document.hidden
  
  visibilityChangeHandler = () => {
    const wasHidden = !visibilityState.isVisible
    visibilityState.isVisible = !document.hidden

    if (!document.hidden && wasHidden) {
      // Page became visible after being hidden
      const hiddenDuration = Date.now() - visibilityState.lastVisibleAt
      console.log(`[LiveStream] Page visible after ${Math.round(hiddenDuration / 1000)}s`)
      
      // Suspending transport creates a replay gap even if no frame arrived.
      // A fresh connection restores requests, lifecycle actions and children.
      if (refCount > 0) openConnection()
      visibilityState.missedWhileHidden = false
    } else if (document.hidden) {
      visibilityState.lastVisibleAt = Date.now()
      visibilityState.missedWhileHidden = true
      closeConnection()
    }
  }
  
  document.addEventListener('visibilitychange', visibilityChangeHandler)
}

function removeVisibilityListener() {
  if (typeof document === 'undefined' || !visibilityChangeHandler) return
  document.removeEventListener('visibilitychange', visibilityChangeHandler)
  visibilityChangeHandler = null
}

// Vue auto-unwraps `ref` and `reactive` proxies in templates.
// Exposing the reactive properties as ComputedRef keeps the
// type-safety of the composable's public API while letting
// `useLiveStream()` return a stable interface. We deliberately
// wrap the reactive property in a computed() so consumers do not
// need to know whether the underlying state is a ref or a
// reactive object property.
export const requestsRef: ComputedRef<LiveRequest[]> = computed(() => liveStreamState.requests)
/**
 * 数据修订号：实时流里**请求集合每变动一次**（新请求落库 / 生命周期补丁 /
 * 快照重灌 / 清空）就 +1 的单调计数。
 *
 * 2026-10-29 统计同步轮：头部 StatsPanel 的统计是 DB 直查口径（不走 SSE），
 * 此前只靠 30s/60s 轮询 ⇒ 新请求进来图和面板立刻动、统计最多滞后一个
 * 轮询周期。消费方（StatsPanel）watch 本号 + 尾沿防抖 ⇒ 突发合流成一次
 * 刷新，新数据落地后秒级同步，且不会每个 SSE 帧都打一次端点。
 * ★ 只在「真正应用到可见缓冲」时 bump —— 暂停态进 pending 队列不算
 * （flushPending 重放时才算）。
 */
export const liveDataRevision = ref(0)

function bumpDataRevision(): void {
  liveDataRevision.value += 1
}
export const snapshotRef: ComputedRef<LiveStreamSnapshot | null> = computed(() => liveStreamState.snapshot)
export const connectionRef: ComputedRef<ConnectionState> = computed(() => liveStreamState.connection)
export const pausedRef: ComputedRef<boolean> = computed(() => liveStreamState.paused)
export const lastEventAtRef: ComputedRef<number> = computed(() => liveStreamState.lastEventAt)
export const initialDataReceivedRef: ComputedRef<boolean> = computed(() => liveStreamState.initialDataReceived)
export const redisHealthyRef: ComputedRef<boolean> = computed(() => liveStreamState.redisHealthy)
export const redisErrorRef: ComputedRef<string> = computed(() => liveStreamState.redisError)
export const queueRef: ComputedRef<LiveQueueSnapshot | null> = computed(() => liveStreamState.queue)
export const nodesRef: ComputedRef<LiveNodeStatus[]> = computed(() => liveStreamState.nodes)
export const actionsRef: ComputedRef<Map<string, ActionEvent[]>> = computed(() => liveStreamState.actions)
export const childrenRef: ComputedRef<Map<string, LiveRequest[]>> = computed(() => liveStreamState.children)

/** Action timeline of one request, ordered by seq ASC. Empty when unknown. */
export function getRequestActions(requestId: string): ActionEvent[] {
  return liveStreamState.actions.get(requestId) ?? []
}

/** Child requests of one parent request_id, collapsed by request_id. */
export function getRequestChildren(parentRequestId: string): LiveRequest[] {
  return liveStreamState.children.get(parentRequestId) ?? []
}

const TILE_WIDTH = 80
const TILE_GAP = 6
const TILES_PER_LANE_ESTIMATE = 12 // average lanes visible in a typical viewport

function computeMaxVisible(): number {
  if (typeof window === 'undefined') return 60
  const viewportWidth = window.innerWidth
  const tilesPerRow = Math.floor((viewportWidth + TILE_GAP) / (TILE_WIDTH + TILE_GAP))
  // Keep 2x viewport-width of tiles to allow smooth scroll buffer
  return Math.max(20, Math.min(200, tilesPerRow * 2 * TILES_PER_LANE_ESTIMATE))
}

export let MAX_VISIBLE = computeMaxVisible()

export function recomputeMaxVisible() {
  MAX_VISIBLE = computeMaxVisible()
}

export const ENDPOINT = '/api/admin/live-stream'

// localStorage 中允许管理员写入一个自定义 SSE endpoint（reverse proxy / 隧道）
// 读取时若为空字符串 / 不可达 / 同源默认则走 ENDPOINT。
//
// LP8 (2026-08-24): persistence path now goes through usePersistedValue so
// the SSE endpoint share the lifecycle-flush / error-degrade primitives
// with the rest of the frontend. Read still happens lazily through the
// module-level `customEndpoint` cache so module-init order is preserved.
function readCustomEndpoint(): string {
  try {
    const v = localStorage.getItem('llmgw_sse_endpoint')
    return (v || '').trim()
  } catch {
    return ''
  }
}

const sseEndpointPersisted = usePersistedValue<string>(
  'llmgw_sse_endpoint',
  () => '',
  {
    immediate: true,
    // Store the raw URL (no JSON quoting) so existing call sites that
    // read localStorage.getItem('llmgw_sse_endpoint') and expect a bare
    // string continue to work unchanged.
    serialize: (v) => v,
    deserialize: (r) => r,
  },
)

function buildUrl(endpoint: string): string {
  // 2026-08-26 (P1-7 fix): do NOT append a `?token=` query parameter.
  // Anything in the URL lives in browser history, server access logs,
  // and proxy logs — that is a long-lived JWT / api-key exposure.
  // The backend already accepts the HttpOnly `llmgw_session` cookie
  // for EventSource auth (admin/auth_cookie_helpers.go), and the
  // EventSource is opened with `credentials: 'include'` below, so
  // the browser will attach the cookie automatically. Legacy api-key
  // users still work because their Authorization: Bearer header is
  // ignored by EventSource (it cannot set custom headers) — they must
  // rely on the cookie path, which admin/auth.go already supports via
  // ExtractBearerOrCookieToken.
  // Slim wire (2026-10-27): opt into tile-granular deltas (?slim=1) and, when
  // the UI expressed a lane dimension, subscribe to just that dimension
  // (?dims=). An older backend ignores both unknown params, so rolling
  // deploys degrade gracefully to the legacy whole-lane format. `dims=` with
  // an empty value subscribes to NO dimension (queue-mode UIs) — the param
  // must therefore be sent even when empty, and omitted entirely when the UI
  // never expressed a preference.
  //
  // Probe lane (2026-11-02 U2/U3): ?probe=1 显式订探测频道。默认不带 ⇒
  // 后端网络层不下发探测 tile（不只靠前端 requestTypes 过滤）。
  const sep = endpoint.includes('?') ? '&' : '?'
  let url = `${endpoint}${sep}slim=1`
  if (streamDimsQuery !== null) url += `&dims=${encodeURIComponent(streamDimsQuery)}`
  if (streamWantProbe) url += '&probe=1'
  return url
}

// ── slim dims subscription ────────────────────────────────────────────────
// The lane dimension the UI currently renders. 'queue' (the default view)
// consumes dispatch-queue lanes that never ride the dimension delta, so it
// maps to the empty subscription. null = no lane UI has spoken yet → omit
// the dims param entirely (backend sends every dimension — the safe default
// for consumers like RequestRegistryView that only read `request` events).
let streamDimsQuery: string | null = null
let dimsReconnectTimer: ReturnType<typeof setTimeout> | null = null

/**
 * Declare the lane dimension the UI currently shows ('' = queue mode →
 * subscribe to no dimension). Changing the value while the stream is live
 * schedules one debounced reconnect so the backend re-scopes the
 * subscription and re-baselines from a fresh initial_data frame.
 */
export function setLiveStreamDimsQuery(query: string | null) {
  if (query === streamDimsQuery) return
  streamDimsQuery = query
  if (refCount <= 0 || !es) {
    // Not connected (or not acquired): the next openConnection() picks the
    // new value up via buildUrl — no reconnect needed.
    return
  }
  if (dimsReconnectTimer) clearTimeout(dimsReconnectTimer)
  dimsReconnectTimer = setTimeout(() => {
    dimsReconnectTimer = null
    reconnectStream()
  }, 300)
}

/** @internal test-only: reset the dims subscription between tests. */
export function __resetStreamDimsForTest() {
  streamDimsQuery = null
  if (dimsReconnectTimer) {
    clearTimeout(dimsReconnectTimer)
    dimsReconnectTimer = null
  }
}

// ── probe lane subscription (U2/U3) ───────────────────────────────────────
// Default false = business channel only. Toggling the dashboard「探测」
// filter calls setLiveStreamWantProbe(true) so EventSource reconnects with
// ?probe=1 and the backend merges the probe Redis lane into initial_data.
let streamWantProbe = false
let probeReconnectTimer: ReturnType<typeof setTimeout> | null = null

/**
 * Declare whether this client wants the probe traffic channel.
 * Debounced reconnect mirrors setLiveStreamDimsQuery.
 */
export function setLiveStreamWantProbe(want: boolean) {
  if (want === streamWantProbe) return
  streamWantProbe = want
  if (refCount <= 0 || !es) return
  if (probeReconnectTimer) clearTimeout(probeReconnectTimer)
  probeReconnectTimer = setTimeout(() => {
    probeReconnectTimer = null
    reconnectStream()
  }, 300)
}

/** @internal test-only */
export function __resetStreamWantProbeForTest() {
  streamWantProbe = false
  if (probeReconnectTimer) {
    clearTimeout(probeReconnectTimer)
    probeReconnectTimer = null
  }
}

// 用户层想要使用的最终 URL（可能被管理员通过弹窗覆盖）
let customEndpoint = readCustomEndpoint()

export function setCustomEndpoint(url: string) {
  customEndpoint = (url || '').trim()
  if (customEndpoint) {
    sseEndpointPersisted.value.value = customEndpoint
  } else {
    sseEndpointPersisted.remove()
  }
}

export function getCustomEndpoint(): string {
  if (!customEndpoint) {
    customEndpoint = readCustomEndpoint()
  }
  return customEndpoint
}

/**
 * @internal Test-only: drop the module-level cache so the next
 * getCustomEndpoint() re-reads localStorage. Production callers should
 * use setCustomEndpoint() to mutate state. Exposed here (instead of as a
 * separate test helper module) so beforeEach cleanup in useLiveStreamUrl's
 * test suite can reset state without spinning up extra mock plumbing.
 */
export function __resetCustomEndpointForTest(): void {
  customEndpoint = ''
}

const idIndex = new Set<string>()
const pending: LiveRequest[] = []
const PENDING_CAP = MAX_VISIBLE * 4

// maxSeenTs tracks the maximum request timestamp the frontend has ever
// received (from snapshots, deltas, or initial_data). The backend's
// snapshot_refresh carries LatestRequestTs; the frontend rejects any
// snapshot whose timestamp ≤ maxSeenTs to prevent stale Redis data from
// overwriting newer deltas already applied in local state.
let maxSeenTs = ''

let es: EventSource | null = null
let refCount = 0
let connectionGeneration = 0
let resizeHandler: (() => void) | null = null

let onEvictCb: ((id: string) => void) | null = null
const terminalListeners = new Set<(req: LiveRequest) => void>()
// 2026-09-01 (P1 audit fix): onEvictCb was a single-callback slot — every
// component that called setOnRequestEvicted() silently overwrote the
// previous one, leaving dangling "should be cleaned up" callbacks on
// unmounted components. Promote to a Set so multiple consumers can
// coexist and each useLiveStream() cleanup only removes its own callback.
const evictListeners = new Set<(id: string) => void>()

function notifyTerminalRequest(req: LiveRequest) {
  if (req.type === 'idle_marker' || !req.request_id) return
  if (req.status !== 'success' && req.status !== 'failure' && req.status !== 'rate_limited') return
  for (const fn of terminalListeners) fn(req)
}

// ---------------------------------------------------------------------------
// 2026-08-15 (24号 §2/§3/§7): request_lifecycle action timeline + child_request
// index. Store layer only — rendering is done by consumers (RequestDetail /
// RequestProcessingTrail upgrade).
// ---------------------------------------------------------------------------

function seqOf(a: ActionEvent): number {
  return a.seq ?? 0
}

// 2026-08-17 (OBS-UI model-grouped nodes): 派生索引 request_id → 当前
// credential_id。ActionEvent 在 credential_selected / node_selected /
// upstream_request / node_switch / reply 等动作上携带 credential_id（同
// request 内以 seq 递增）。仅取该请求最近一条带 credential_id 的动作作为
// "当前凭据"——支持故障转移（node_switch.from→to）只保留最新。
//
// 窗口语义：仅覆盖当前 SSE 回放窗口内（≈最近 200 条 + 实时流入）的请求。
// 与"实时请求流"栏目本身的窗口语义一致，不承诺全量历史。
type RequestCredentialIndex = Map<string, { credentialId: number; seq: number; ts: number }>
const requestCredential: RequestCredentialIndex = new Map()
export const requestCredentialRevision = ref(0)

// Carry-credential actions: ActionEvent 中带 credential_id 且表示"请求
// 绑定到该凭据"的子集。node_switch 携带 from_credential_id +
// to_credential_id；reply 携带 credential_id；其余只携带 credential_id。
function extractCredentialFromAction(action: ActionEvent): { credentialId: number; seq: number; ts: number } | null {
  const seq = action.seq ?? 0
  const ts = action.ts ? Date.parse(action.ts) : 0
  if (action.action === 'node_switch') {
    // 故障转移目标优先；缺省时退回到原凭据（让索引至少有一个非空值）。
    if (typeof action.to_credential_id === 'number') {
      return { credentialId: action.to_credential_id, seq, ts }
    }
    if (typeof action.from_credential_id === 'number') {
      return { credentialId: action.from_credential_id, seq, ts }
    }
    return null
  }
  if (typeof action.credential_id === 'number') {
    return { credentialId: action.credential_id, seq, ts }
  }
  return null
}

function applyRequestCredentialIndex(requestId: string, action: ActionEvent) {
  const next = extractCredentialFromAction(action)
  if (!next) return
  const prev = requestCredential.get(requestId)
  // 用 (seq, ts) 比较保证：① seq 大的胜出；② seq 缺失/相同时 ts 大的胜出
  // —— 避免 node_switch 乱序造成"旧凭据"覆盖"新凭据"。
  if (prev && prev.seq > next.seq) return
  if (prev && prev.seq === next.seq && prev.ts > next.ts) return
  requestCredential.set(requestId, next)
  requestCredentialRevision.value++
}

function rebuildRequestCredentialIndex(requestId: string, timeline: ActionEvent[]) {
  requestCredential.delete(requestId)
  for (const action of timeline) {
    applyRequestCredentialIndex(requestId, action)
  }
}

export function getRequestCredentialId(requestId: string): number | null {
  return requestCredential.get(requestId)?.credentialId ?? null
}

/** Return the requests in the current SSE replay window that are bound to
 *  the given credential_id. Filter runs over the flat `liveStreamState.requests`
 *  buffer, no extra data is kept. */
export function getRequestsForCredential(credentialId: number): LiveRequest[] {
  if (!Number.isFinite(credentialId)) return []
  const out: LiveRequest[] = []
  for (const r of liveStreamState.requests) {
    if (!r || r.type === 'idle_marker' || !r.request_id) continue
    if (getRequestCredentialId(r.request_id) === credentialId) {
      out.push(r)
    }
  }
  return out
}

/** Reverse index for model-grouped nodes: model name → nodes that
 *  route-serve that model. Backed solely by the wire `raw_models` field. */
export function getNodesForModel(model: string): LiveNodeStatus[] {
  if (!model) return []
  const out: LiveNodeStatus[] = []
  for (const n of liveStreamState.nodes) {
    if (!n) continue
    if (Array.isArray(n.raw_models) && n.raw_models.includes(model)) {
      out.push(n)
    }
  }
  return out
}

export function clearRequestCredentialIndex() {
  requestCredential.clear()
  requestCredentialRevision.value++
}

function applyStageToRequest(requestId: string, action: ActionEvent) {
  if (!requestId || (!action.stage && !action.stage_category)) return
  const patch: Partial<LiveStreamTile> = {}
  if (action.stage) patch.stage = action.stage
  if (action.stage_category) patch.stage_category = action.stage_category
  for (const request of liveStreamState.requests) {
    if (request.request_id === requestId) Object.assign(request, patch)
  }
  const snapshot = liveStreamState.snapshot
  if (!snapshot) return
  for (const dim of ['credential', 'vendor', 'provider', 'model'] as const) {
    for (const lane of snapshot.dimensions[dim] || []) {
      const tile = lane.requests.find((item) => item.request_id === requestId)
      if (tile) Object.assign(tile, patch)
    }
    // Optional backward compatibility: detail_dimensions may not exist in new snapshots
    if (snapshot.detail_dimensions?.[dim]) {
      for (const lane of snapshot.detail_dimensions[dim]) {
        const tile = lane.requests.find((item) => item.request_id === requestId)
        if (tile) Object.assign(tile, patch)
      }
    }
  }
}

/** Insert one action into its request's timeline, kept sorted by seq ASC.
 *  Re-delivering an existing seq (Redis replay dedupe) replaces in place. */
function recordAction(action: ActionEvent) {
  const requestId = action.request_id
  if (!requestId) return
  let list = liveStreamState.actions.get(requestId)
  if (!list) {
    list = []
    liveStreamState.actions.set(requestId, list)
  } else {
    // Refresh LRU order: delete + re-insert so the least recently active
    // request is evicted first when the global cap is hit.
    liveStreamState.actions.delete(requestId)
    liveStreamState.actions.set(requestId, list)
  }

  const existingIndex = list.findIndex((a) => seqOf(a) === seqOf(action))
  if (existingIndex >= 0) {
    // Same seq replays (snapshot refresh / reconnect): last write wins.
    list[existingIndex] = action
    // 2026-08-17 (audit P1): timeline 用同 seq last-write-wins；索引必须
    // 从替换后的 timeline 重建，不能让旧 action 的时间戳覆盖该语义。
    rebuildRequestCredentialIndex(requestId, list)
    return
  }

  list.push(action)
  // Array#sort is stable, so equal-seq events keep arrival order and the
  // overall order depends only on seq — never on message arrival history.
  list.sort((a, b) => seqOf(a) - seqOf(b))
  actionsTotal += 1
  applyRequestCredentialIndex(requestId, action)

  // Per-request cap: drop the OLDEST actions (smallest seq).
  while (list.length > ACTIONS_PER_REQUEST_CAP) {
    list.shift()
    actionsTotal -= 1
  }
  enforceGlobalActionsCap()
}

/** Global cap: evict the oldest actions of the least recently active request
 *  (Map insertion order front) until the total is back under the cap. */
function enforceGlobalActionsCap() {
  while (actionsTotal > ACTIONS_GLOBAL_CAP && liveStreamState.actions.size > 0) {
    const oldestKey = liveStreamState.actions.keys().next().value as string | undefined
    if (oldestKey === undefined) {
      actionsTotal = 0
      break
    }
    const list = liveStreamState.actions.get(oldestKey)
    if (!list || list.length === 0) {
      liveStreamState.actions.delete(oldestKey)
      continue
    }
    list.shift()
    actionsTotal -= 1
    if (list.length === 0) liveStreamState.actions.delete(oldestKey)
  }
}

/** request_lifecycle frame: `action` may be a single object or an aggregated
 *  batch array; `actions` is accepted as a defensive alias. */
function applyLifecycleActions(payload: ActionEvent | ActionEvent[] | undefined) {
  if (!payload) return
  const batch = Array.isArray(payload) ? payload : [payload]
  for (const action of batch) {
    if (!action || typeof action !== 'object') continue
    recordAction(action)
    applyStageToRequest(action.request_id || '', action)
  }
}

/** child_request frame: attach the child request to its parent's index and
 *  refresh the child's card in the flat replay buffer when it is visible. */
function applyChildRequest(parentRequestId: string, child: LiveRequest) {
  const enriched: LiveRequest = { ...child, parentRequestId: child.parentRequestId ?? parentRequestId }
  if (!enriched.request_id) return

  let list = liveStreamState.children.get(parentRequestId)
  if (!list) {
    list = []
    liveStreamState.children.set(parentRequestId, list)
  } else {
    liveStreamState.children.delete(parentRequestId)
    liveStreamState.children.set(parentRequestId, list)
  }

  const existingIndex = list.findIndex((c) => c.request_id === enriched.request_id)
  if (existingIndex >= 0) {
    // Lifecycle update of a known child: collapse in place, keep list order.
    list[existingIndex] = { ...list[existingIndex], ...enriched }
  } else {
    list.push(enriched)
    childrenTotal += 1
    while (list.length > CHILDREN_PER_PARENT_CAP) {
      list.shift()
      childrenTotal -= 1
    }
    enforceGlobalChildrenCap()
  }

  // Update the corresponding request card if the child is present in the
  // flat replay buffer (children may never enter the main swim lane).
  if (idIndex.has(enriched.request_id)) {
    const cardIndex = liveStreamState.requests.findIndex((r) => r.request_id === enriched.request_id)
    if (cardIndex >= 0) {
      liveStreamState.requests[cardIndex] = { ...liveStreamState.requests[cardIndex], ...enriched }
      bumpDataRevision()
    }
  }
}

function enforceGlobalChildrenCap() {
  while (childrenTotal > CHILDREN_GLOBAL_CAP && liveStreamState.children.size > 0) {
    const oldestKey = liveStreamState.children.keys().next().value as string | undefined
    if (oldestKey === undefined) {
      childrenTotal = 0
      break
    }
    const list = liveStreamState.children.get(oldestKey)
    if (!list || list.length === 0) {
      liveStreamState.children.delete(oldestKey)
      continue
    }
    list.shift()
    childrenTotal -= 1
    if (list.length === 0) liveStreamState.children.delete(oldestKey)
  }
}

function trimOldest() {
  if (liveStreamState.requests.length < MAX_VISIBLE) return
  const dropped = liveStreamState.requests.shift()
  if (!dropped) return
  if (dropped.type !== 'idle_marker' && dropped.request_id) {
    idIndex.delete(dropped.request_id)
    if (onEvictCb) onEvictCb(dropped.request_id)
    for (const fn of evictListeners) fn(dropped.request_id)
  }
}

function ensureDefaultStageCategory(item: LiveRequest) {
  // In-flight tiles without a lifecycle patch yet default to "routing"
  // so operators can tell "received / routing" from "waiting on LLM".
  if (item.type === 'idle_marker') return
  if (item.status === 'in_progress' && !item.stage_category) {
    item.stage_category = 'routing'
  }
}

function pushOrQueue(item: LiveRequest) {
  ensureDefaultStageCategory(item)
  if (liveStreamState.paused) {
    pending.push(item)
    if (pending.length > PENDING_CAP) {
      const dropped = pending.splice(0, pending.length - PENDING_CAP)
      for (const d of dropped) {
        if (d.type !== 'idle_marker' && d.request_id) {
          idIndex.delete(d.request_id)
          if (onEvictCb) onEvictCb(d.request_id)
          for (const fn of evictListeners) fn(d.request_id)
        }
      }
    }
    return
  }
  // 暂停态走了 pending 分支（未应用，不 bump）；以下每条路径都是
  // 「真正应用到可见缓冲」。
  let applied = false
  if (item.type === 'idle_marker' && item.request_id) {
    const existingIndex = liveStreamState.requests.findIndex(
      (r) => r.request_id === item.request_id,
    )
    if (existingIndex >= 0) {
      // Idle markers keep a stable request_id; update payload in place so
      // the tile stays in chronological order (pushed left by newer requests).
      liveStreamState.requests[existingIndex] = item
      applied = true
    }
  }
  if (!applied && item.type !== 'idle_marker' && item.request_id) {
    if (idIndex.has(item.request_id)) {
      const existingIndex = liveStreamState.requests.findIndex(
        r => r.request_id === item.request_id
      )
      if (existingIndex >= 0) {
        // A lifecycle update keeps the same request identity. Replacing the
        // item in place preserves both queue order and the tile's Vue key,
        // preventing a routine in-progress -> terminal transition from
        // looking like a remove/reinsert flicker.
        liveStreamState.requests[existingIndex] = item
      } else {
        // The index can be stale after a snapshot reconcile. Recover by
        // inserting the request instead of silently dropping the update.
        liveStreamState.requests.push(item)
      }
      applied = true
    } else {
      idIndex.add(item.request_id)
    }
  }
  if (!applied) {
    liveStreamState.requests.push(item)
  }
  while (liveStreamState.requests.length > MAX_VISIBLE) {
    trimOldest()
  }
  bumpDataRevision()
}

function flushPending() {
  if (pending.length === 0) return
  const drained = pending.splice(0, pending.length)
  for (const item of drained) {
    pushOrQueue(item)
  }
}

function applyInitialData(items: LiveRequest[]) {
  const sorted = [...items].sort((a, b) => (a.ts || '').localeCompare(b.ts || ''))
  const kept = sorted.slice(-MAX_VISIBLE)
  const newIds = new Set<string>()
  for (const r of kept) {
    if (r.type !== 'idle_marker' && r.request_id) newIds.add(r.request_id)
  }
  if (onEvictCb || evictListeners.size > 0) {
    for (const oldId of idIndex) {
      if (!newIds.has(oldId)) {
        if (onEvictCb) onEvictCb(oldId)
        for (const fn of evictListeners) fn(oldId)
      }
    }
  }
  idIndex.clear()
  liveStreamState.children.clear()
  childrenTotal = 0
  for (const r of kept) {
    if (r.type !== 'idle_marker' && r.request_id) idIndex.add(r.request_id)
  }
  liveStreamState.requests = kept
  for (const r of kept) {
    if (r.parentRequestId) applyChildRequest(r.parentRequestId, r)
  }
  bumpDataRevision()
}

function handleEnvelope(env: LiveStreamEnvelope) {
  liveStreamState.lastEventAt = Date.now()
  if (env.queue_present) {
    liveStreamState.queue = env.queue ?? null
  } else if (env.queue) {
    // Backward compatibility with pre-presence servers.
    liveStreamState.queue = env.queue
  }
  if (env.nodes_present) {
    liveStreamState.nodes = env.nodes ?? []
  } else if (env.nodes) {
    // Backward compatibility with pre-presence servers.
    liveStreamState.nodes = env.nodes
  }
  if (env.health) {
    liveStreamState.redisHealthy = env.health.redis_connected
    liveStreamState.redisError = env.health.redis_error || ''
  }

  if (env.type === 'initial_data' && env.requests_present === true) {
    // Only an authoritative initial replay (including an explicit empty replay)
    // declares the current tenant/user stream ready for rendering.
    // Gate on requests_present, not Array.isArray(env.requests): the server's
    // `omitempty` drops a zero-length slice, so an empty replay arrives with no
    // `requests` key and the array check never fired for quiet identities.
    liveStreamState.initialDataReceived = true
    if (env.snapshot) {
      mergeSnapshotFromServer(env.snapshot)
      if (env.snapshot.latest_request_ts && env.snapshot.latest_request_ts > maxSeenTs) {
        maxSeenTs = env.snapshot.latest_request_ts
      }
    } else if (env.delta) {
      mergeDelta(env.delta)
    }
    // The gate no longer implies the array exists (requests_present is the
    // authority), so normalise before iterating: an authoritative EMPTY replay
    // arrives with no `requests` key at all and `for...of undefined` would throw.
    const replay = Array.isArray(env.requests) ? env.requests : []
    applyInitialData(replay)
    for (const r of replay) {
      if (r.ts && r.ts > maxSeenTs) maxSeenTs = r.ts
    }
    return
  }

  // A periodic snapshot reconciles lane aggregates. Keep the independent
  // flat replay buffer intact so the UI never briefly renders an empty queue.
  // 2026-07-26: Fixed the always-skip guard. Previously `incomingTs <= maxSeenTs`
  // rejected EVERY periodic snapshot once any delta had raised maxSeenTs above
  // the snapshot's ts — so reconciliation never ran and local state drifted
  // until some rare strictly-newer snapshot force-applied everything at once
  // (the "page flip"). Now: skip only when STRICTLY older (`<`); when equal,
  // apply it — deterministic sorting (mergeTilesById) makes an equal-timed
  // snapshot idempotent, so applying it produces no visual change. The
  // regression guard against genuinely-stale snapshots is preserved.
  if (env.type === 'snapshot_refresh' && env.snapshot) {
    const incomingTs = env.snapshot.latest_request_ts
    if (incomingTs && maxSeenTs && incomingTs < maxSeenTs) {
      console.debug('[LiveStream] Skipping stale snapshot', { incomingTs, maxSeenTs })
      return
    }
    if (incomingTs && incomingTs > maxSeenTs) {
      maxSeenTs = incomingTs
    }
    mergeSnapshotFromServer(env.snapshot)
    return
  }

  if (env.tile_delta) {
    mergeTileDelta(env.tile_delta)
    for (const dim of ['credential', 'vendor', 'provider', 'model'] as const) {
      const patches = env.tile_delta.changed_tiles?.[dim]
      if (!patches) continue
      for (const patch of Object.values(patches)) {
        for (const tile of patch.upserts ?? []) {
          if (tile.timestamp && tile.timestamp > maxSeenTs) {
            maxSeenTs = tile.timestamp
          }
        }
      }
    }
  } else if (env.delta) {
    mergeDelta(env.delta)
    for (const dim of ['credential', 'vendor', 'provider', 'model'] as const) {
      const lanes = env.delta.changed_lanes[dim]
      if (!lanes) continue
      for (const lane of lanes) {
        for (const tile of lane.requests) {
          if (tile.timestamp && tile.timestamp > maxSeenTs) {
            maxSeenTs = tile.timestamp
          }
        }
      }
    }
  } else if (env.snapshot) {
    mergeSnapshotFromServer(env.snapshot)
  }

  if (env.type === 'request' && env.request) {
    pushOrQueue(env.request)
    if (env.request.ts && env.request.ts > maxSeenTs) {
      maxSeenTs = env.request.ts
    }
    notifyTerminalRequest(env.request)
    return
  }
  if (env.type === 'idle_marker') {
    // Backend now writes idle markers to Redis and includes them in the
    // envelope's delta payload (see admin/live_stream_sse.go
    // maybeEmitIdleMarker). The delta was merged above, so do not merge it
    // again here: the five-minute heartbeat must not trigger a second lane
    // array replacement and unnecessary repaint.
    return
  }
  if (env.type === 'request_lifecycle') {
    applyLifecycleActions(env.action ?? env.actions)
    return
  }
  if (env.type === 'child_request' && env.request && env.parent_request_id) {
    applyChildRequest(env.parent_request_id, env.request)
    return
  }

  if (env.type === 'health_update') {
    return
  }
  if (env.type === 'incident_update' && env.incident) {
    applyIncidentUpdate(env.incident!)
    return
  }
}

/** 
 * Handle idle_marker envelope: backend broadcasts all known lane IDs every 5 min.
 * For each lane, check if it has recent (<5min) non-idle activity.
 * If idle → create/update an idle tile in the snapshot lane's request list.
 * If active → remove any existing idle tile.
 * 
 * NOTE: This function is currently NOT CALLED. Idle markers are handled via
 * delta.changed_lanes by the backend. Keeping for reference if needed later.
 */
function handleLaneIdleCheck_UNUSED(laneIds: string[], backendTs: string) {
  const snap = liveStreamState.snapshot
  if (!snap) return

  const now = Date.now()
  const idleThresholdMs = 5 * 60 * 1000

  for (const laneId of laneIds) {
    const colonIdx = laneId.indexOf(':')
    if (colonIdx === -1) continue
    const dim = laneId.substring(0, colonIdx) as 'vendor' | 'provider' | 'model'
    const key = laneId.substring(colonIdx + 1)

    const lanes = snap.dimensions[dim]
    if (!lanes) continue
    const lane = lanes.find(l => l.id === key)
    if (!lane) continue

    // Check for recent non-idle tiles
    const hasRecentActivity = lane.requests.some(tile => {
      if (tile.status === 'idle') return false
      const tileTs = new Date(tile.timestamp).getTime()
      return !Number.isNaN(tileTs) && (now - tileTs) < idleThresholdMs
    })

    const stableId = `idle-${dim}-${key.replace(/[:/]/g, '_')}`

    // Remove existing idle tile if lane is active
    if (hasRecentActivity) {
      const idx = lane.requests.findIndex(t => t.request_id === stableId)
      if (idx >= 0) lane.requests.splice(idx, 1)
      continue
    }

    // Find the last non-idle tile's timestamp to calculate idle duration
    const sorted = [...lane.requests]
      .filter(t => t.status !== 'idle')
      .sort((a, b) => new Date(b.timestamp).getTime() - new Date(a.timestamp).getTime())
    const idleSince = sorted.length > 0 ? sorted[0].timestamp : backendTs

    const idleTile: LiveStreamTile = {
      request_id: stableId,
      timestamp: idleSince,
      model: dim === 'model' ? key : '空闲',
      vendor: dim === 'vendor' ? key : '__idle__',
      provider: dim === 'provider' ? key : '系统心跳',
      status: 'idle',
    }

    // Replace existing idle tile or add
    const existing = lane.requests.findIndex(t => t.request_id === stableId)
    if (existing >= 0) {
      lane.requests[existing] = idleTile
    } else {
      lane.requests.push(idleTile)
    }
  }
}

function normalizeLaneTiles(lane: LiveStreamLane) {
  const tiles = [...lane.requests]
  mergeTilesById(lane.requests, tiles)
}

function mergeSnapshotFromServer(incoming: LiveStreamSnapshot) {
  if (!liveStreamState.snapshot) {
    // The backend serializes lane tiles newest-first for its own replay/cap
    // semantics. The UI contract is the opposite: FIFO, oldest on the left
    // and newest on the right. Normalize the first snapshot too; incremental
    // merges already pass through mergeTilesById below.
    for (const dim of ['credential', 'vendor', 'provider', 'model'] as const) {
      for (const lane of incoming.dimensions[dim] || []) {
        normalizeLaneTiles(lane)
      }
      // Optional backward compatibility: detail_dimensions may not exist
      if (incoming.detail_dimensions?.[dim]) {
        for (const lane of incoming.detail_dimensions[dim]) {
          normalizeLaneTiles(lane)
        }
      }
    }
    liveStreamState.snapshot = incoming
    return
  }
  const s = liveStreamState.snapshot
  s.summary = incoming.summary
  s.status_legends = incoming.status_legends
  for (const dim of ['credential', 'vendor', 'provider', 'model'] as const) {
    if (incoming.dimensions[dim]) {
      if (!s.dimensions[dim]) s.dimensions[dim] = []
      mergeLanesById(s.dimensions[dim], incoming.dimensions[dim])
    }
    // Optional backward compatibility: detail_dimensions may not exist in new snapshots
    if (incoming.detail_dimensions?.[dim]) {
      if (!s.detail_dimensions) s.detail_dimensions = { credential: [], vendor: [], provider: [], model: [] }
      if (!s.detail_dimensions[dim]) s.detail_dimensions[dim] = []
      mergeLanesById(s.detail_dimensions[dim], incoming.detail_dimensions[dim])
    }
    if (incoming.dimension_legends[dim]) {
      if (!s.dimension_legends[dim]) s.dimension_legends[dim] = []
      mergeLegendsByKey(s.dimension_legends[dim], incoming.dimension_legends[dim])
    }
  }
}

function tilesEqual(a: LiveStreamTile[], b: LiveStreamTile[]): boolean {
  if (a.length !== b.length) return false
  for (let i = 0; i < a.length; i++) {
    const x = a[i]
    const y = b[i]
    if (
      x.request_id !== y.request_id ||
      x.timestamp !== y.timestamp ||
      x.status !== y.status ||
      x.model !== y.model ||
      x.vendor !== y.vendor ||
      x.provider !== y.provider ||
      x.credential_id !== y.credential_id ||
      x.credential_label !== y.credential_label
    ) {
      return false
    }
  }
  return true
}

function statsEqual(a: LiveStreamStats, b: LiveStreamStats): boolean {
  return (
    a.total === b.total &&
    a.success === b.success &&
    a.failure === b.failure &&
    (a.in_progress ?? 0) === (b.in_progress ?? 0)
  )
}

function laneDataEqual(a: LiveStreamLane, b: LiveStreamLane): boolean {
  return (
    a.id === b.id &&
    a.name === b.name &&
    a.dimension === b.dimension &&
    a.isOthers === b.isOthers &&
    statsEqual(a.stats, b.stats) &&
    tilesEqual(a.requests, b.requests)
  )
}

/** Patch lanes by id; reuse unchanged lane objects to avoid SwimLane remounts. */
function mergeLaneList(existing: LiveStreamLane[], incoming: LiveStreamLane[]): LiveStreamLane[] {
  const byId = new Map(existing.map((lane) => [lane.id, lane]))
  return incoming.map((inc) => {
    const prev = byId.get(inc.id)
    if (prev && laneDataEqual(prev, inc)) return prev
    return inc
  })
}

function mergeDelta(delta: LiveStreamDelta) {
  // 2026-07-14: the previous implementation did
  //   s.dimensions[dim] = delta.changed_lanes[dim]
  // which **replaced** the entire lane array per dimension every time
  // ANY single lane changed. That broke Vue's TransitionGroup inside
  // SwimLane.vue: the surrounding keys stayed stable but every lane
  // component was re-rendered as a brand-new child, producing the
  // "swim lane flicker" operators reported.
  //
  // The fix is lane-id keyed merge:
  //   - for each lane in the delta's changed_lanes, look up by
  //     lane.id in the existing snapshot
  //     · hit  → mutate the existing object in place (Stats + Requests)
  //     · miss → append it to the snapshot, preserving current order
  //   - lanes that vanish from the new snapshot are NOT removed here
  //     (we never had a "removed_lane_ids" channel — the backend
  //     simply omits them in the next snapshot, so a follow-up
  //     computeScopeDelta path or a periodic reconcile takes care
  //     of it. See `pruneStaleLanes` below.)
  if (!liveStreamState.snapshot) {
    liveStreamState.snapshot = {
      summary: delta.summary,
      dimensions: { credential: [], vendor: [], provider: [], model: [] },
      dimension_legends: delta.dimension_legends || { credential: [], vendor: [], provider: [], model: [] },
      status_legends: delta.status_legends,
    }
  }
  const s = liveStreamState.snapshot
  s.summary = delta.summary
  s.status_legends = delta.status_legends
  for (const dim of ['credential', 'vendor', 'provider', 'model'] as const) {
    if (delta.changed_lanes[dim]) {
      // mergeLanesById updates in place and preserves lane order so
      // backend rank changes do not reshuffle the whole swim-lane row.
      if (!s.dimensions[dim]) s.dimensions[dim] = []
      mergeLanesById(s.dimensions[dim], delta.changed_lanes[dim])
      // Optional backward compatibility: maintain detail_dimensions if it exists
      if (s.detail_dimensions?.[dim]) {
        mergeLanesById(s.detail_dimensions[dim], delta.changed_lanes[dim])
      }
    }
    if (delta.dimension_legends && delta.dimension_legends[dim]) {
      if (!s.dimension_legends[dim]) s.dimension_legends[dim] = []
      mergeLegendsByKey(s.dimension_legends[dim], delta.dimension_legends[dim])
    }
  }
}

/**
 * mergeTileDelta — slim (?slim=1) counterpart of mergeDelta. Applies
 * tile-granular patches keyed dim → lane id, plus the lane roster diff
 * (removed_lanes). Mirrors admin/live_stream_tile_delta.go: upserts replace
 * by request_id in place or append (server order = oldest first); `removed`
 * filters the lane's tiles; a lane patch for an unknown lane id creates the
 * lane. Legends/summary ride the same envelope as the legacy format.
 *
 * Lane ORDER is deliberately handled exactly like mergeLanesById: existing
 * lanes keep their positions, brand-new lanes append at the tail — the
 * backend's rank reshuffle must not re-run leave/enter animations.
 */
function mergeTileDelta(td: LiveStreamTileDelta) {
  if (!liveStreamState.snapshot) {
    liveStreamState.snapshot = {
      summary: td.summary,
      dimensions: { credential: [], vendor: [], provider: [], model: [] },
      dimension_legends: { credential: [], vendor: [], provider: [], model: [] },
      status_legends: td.status_legends ?? [],
    }
  }
  const s = liveStreamState.snapshot
  s.summary = td.summary
  if (td.status_legends) s.status_legends = td.status_legends
  for (const dim of ['credential', 'vendor', 'provider', 'model'] as const) {
    const patches = td.changed_tiles?.[dim]
    if (patches) {
      if (!s.dimensions[dim]) s.dimensions[dim] = []
      for (const [laneId, patch] of Object.entries(patches)) {
        if (!laneId) continue
        let lane = s.dimensions[dim].find((item) => item.id === laneId)
        if (!lane) {
          lane = {
            id: laneId,
            name: patch.name || laneId,
            dimension: dim,
            requests: [],
            stats: patch.stats,
            isOthers: false,
          }
          s.dimensions[dim].push(lane)
        } else {
          lane.stats = patch.stats
          if (patch.name) lane.name = patch.name
        }
        applyLanePatch(lane, patch)
      }
    }
    const removedLanes = td.removed_lanes?.[dim]
    if (removedLanes?.length && s.dimensions[dim]) {
      const gone = new Set(removedLanes)
      s.dimensions[dim] = s.dimensions[dim].filter((lane) => !gone.has(lane.id))
    }
    const legends = td.dimension_legends?.[dim]
    if (legends) {
      if (!s.dimension_legends[dim]) s.dimension_legends[dim] = []
      mergeLegendsByKey(s.dimension_legends[dim], legends)
    }
  }
}

/** applyLanePatch applies one lane's upsert/remove patch in place. */
function applyLanePatch(lane: LiveStreamLane, patch: LiveStreamLanePatch) {
  if (patch.removed?.length) {
    const gone = new Set(patch.removed)
    lane.requests = lane.requests.filter((tile) => !gone.has(tile.request_id))
  }
  if (patch.upserts?.length) {
    const byId = new Map<string, number>()
    lane.requests.forEach((tile, i) => {
      if (tile.request_id) byId.set(tile.request_id, i)
    })
    for (const tile of patch.upserts) {
      const idx = tile.request_id ? byId.get(tile.request_id) : undefined
      if (idx !== undefined) {
        lane.requests[idx] = tile
      } else {
        lane.requests.push(tile)
        if (tile.request_id) byId.set(tile.request_id, lane.requests.length - 1)
      }
    }
  }
}

// mergeLanesById merges an incoming lanes list into the existing one
// without changing order or component identity. For each incoming
// lane:
//
//   - If an existing lane has the same id, update its Stats and
//     Requests in place (Vue sees the same component, just with new
//     props — no remount, no TransitionGroup flicker).
//   - Otherwise append the new lane to the tail of the existing
//     list. The Tailwind/TransitionGroup enter animation runs once.
//
// We deliberately do NOT re-sort the existing array. The backend
// already sorts lanes by stats.Total DESC + lane.id ASC tie-breaker
// (admin/live_stream_redis_store.go:buildLiveStreamLanes), and a
// position swap of an existing lane would re-run the leave/enter
// animation. If a lane's rank changes (because a newer request
// landed on a previously-silent lane), the backend's lanesChanged
// check will include that lane in the next changed_lanes batch and
// the new ordering arrives whole — but the existing lanes that did
// NOT change rank stay where they are. This is what the operator
// wants: "no flicker" + "newest lane visible".
function mergeLanesById(existing: LiveStreamLane[], incoming: LiveStreamLane[]) {
  const byId = new Map(existing.filter((lane) => lane.id).map((lane) => [lane.id, lane]))
  const next: LiveStreamLane[] = []
  const seen = new Set<string>()
  for (const lane of incoming) {
    if (!lane.id || seen.has(lane.id)) continue
    seen.add(lane.id)
    const target = byId.get(lane.id)
    if (target) {
      target.name = lane.name
      target.dimension = lane.dimension
      target.isOthers = lane.isOthers
      target.stats = lane.stats
      const laneTotal = lane.stats?.total
      const authoritativeTrim =
        laneTotal != null
        && laneTotal === lane.requests.length
        && lane.requests.length < target.requests.length
      mergeTilesById(target.requests, lane.requests, { dropAbsent: authoritativeTrim })
      next.push(target)
    } else {
      const normalized = { ...lane, requests: [...lane.requests] }
      normalizeLaneTiles(normalized)
      next.push(normalized)
    }
  }
  existing.splice(0, existing.length, ...next)
}

function mergeTilesById(
  existing: LiveStreamTile[],
  incoming: LiveStreamTile[],
  opts?: { dropAbsent?: boolean },
) {
  const dropAbsent = opts?.dropAbsent === true
  // Retain existing tiles absent from a partial delta so a single-tile
  // push cannot briefly wipe the lane. Authoritative trims (stats.total
  // matches incoming count and is smaller than local) drop extras.
  const incomingById = new Map(
    incoming.filter((tile) => tile.request_id).map((tile) => [tile.request_id, tile]),
  )
  const next: LiveStreamTile[] = []
  const seen = new Set<string>()
  for (const tile of existing) {
    if (!tile.request_id || seen.has(tile.request_id)) continue
    seen.add(tile.request_id)
    const update = incomingById.get(tile.request_id)
    if (update) {
      // Preserve locally-derived stage_category when the wire omitempty
      // field is absent on the update payload.
      const prevCategory = tile.stage_category
      Object.assign(tile, update)
      if (!tile.stage_category && prevCategory) tile.stage_category = prevCategory
      if (tile.status === 'in_progress' && !tile.stage_category) tile.stage_category = 'routing'
      next.push(tile)
      incomingById.delete(tile.request_id)
    } else if (!dropAbsent) {
      next.push(tile)
    }
  }
  for (const tile of incomingById.values()) {
    if (!tile.request_id || seen.has(tile.request_id)) continue
    seen.add(tile.request_id)
    const copy = { ...tile }
    if (copy.status === 'in_progress' && !copy.stage_category) copy.stage_category = 'routing'
    next.push(copy)
  }
  next.sort((a, b) => {
    const timestamp = (a.timestamp || '').localeCompare(b.timestamp || '')
    return timestamp || (a.request_id || '').localeCompare(b.request_id || '')
  })
  existing.splice(0, existing.length, ...next.slice(-LANE_VISIBLE_LIMIT))
}

// mergeLegendsByKey is the same idea but for the legend strips —
// merge by legend.key instead of replacing the whole array.
function mergeLegendsByKey(existing: LiveStreamLegendItem[], incoming: LiveStreamLegendItem[]) {
  const byKey = new Map<string, number>()
  for (let i = 0; i < existing.length; i++) {
    byKey.set(existing[i].key, i)
  }
  for (const item of incoming) {
    const idx = byKey.get(item.key)
    if (idx === undefined) {
      byKey.set(item.key, existing.length)
      existing.push(item)
    } else {
      const target = existing[idx]
      target.name = item.name
      target.count = item.count
    }
  }
}

function openConnection() {
  openConnectionTotal++
  if (es || refCount <= 0 || !visibilityState.isVisible) return
  if (typeof EventSource === 'undefined') {
    liveStreamState.connection = 'unsupported'
    return
  }
  const generation = ++connectionGeneration
  // 2026-10-16 audit: a new connection generation owns a fresh authoritative
  // initial-data window. Health/node tick frames are not enough to prove that
  // tenant-scoped requests/snapshot state has arrived.
  liveStreamState.lastEventAt = 0
  liveStreamState.initialDataReceived = false
  // Recompute MAX_VISIBLE on resize so the replay buffer stays at 2× viewport.
  recomputeMaxVisible()
  resizeHandler = () => recomputeMaxVisible()
  window.addEventListener('resize', resizeHandler)
  // Browser EventSource cannot set Authorization headers, and the
  // project uses HttpOnly cookies that some reverse-proxy / dev
  // setups do not propagate to the EventSource request (e.g. a
  // vite dev-server reverse-proxy, or a third-party iframe host).
  // To stay robust in BOTH the production cookie path and the
  // legacy api_key path, we promote the admin api_key (read from
  // localStorage) to a `?token=` query parameter when present.
  //
  // The backend (admin/live_stream_sse.go) accepts this only as a
  // fallback when neither the Bearer header nor the cookie is set,
  // so the security profile is unchanged.
  const url = buildUrl(getCustomEndpoint() || ENDPOINT)
  let connection: EventSource
  try {
    connection = new EventSource(url, { withCredentials: true })
    es = connection
  } catch (err) {
    console.warn('[liveStream] EventSource construct failed', err)
    closeConnection()
    return
  }
  liveStreamState.connection = 'connecting'

  connection.onopen = () => {
    if (es !== connection || connectionGeneration !== generation) return
    liveStreamState.connection = 'open'
    onConnectionStateChanged('open')
  }
  connection.onmessage = (ev) => {
    if (es !== connection || connectionGeneration !== generation) return
    try {
      const env = JSON.parse(ev.data) as LiveStreamEnvelope
      
      // Defend against a message queued before the visibility event closes us.
      if (!visibilityState.isVisible) {
        console.debug('[LiveStream] Message received but page hidden, marking as missed')
        visibilityState.missedWhileHidden = true
        return
      }
      
      // Handle full refresh after page becomes visible
      if (needsFullRefresh && env.type === 'snapshot_refresh') {
        console.log('[LiveStream] Applying full snapshot after visibility change')
        needsFullRefresh = false
      }
      
      handleEnvelope(env)
    } catch (err) {
      console.warn('[liveStream] bad envelope', err)
    }
  }
  connection.onerror = () => {
    if (es !== connection || connectionGeneration !== generation) return
    if (connection.readyState === 2) {
      liveStreamState.connection = 'closed'
      onConnectionStateChanged('closed')
      scheduleFatalReconnect()
    } else {
      liveStreamState.connection = 'reconnecting'
      onConnectionStateChanged('reconnecting')
    }
  }
}

// Fatal reconnect (2026-10-16 audit): after an HTTP-level EventSource failure
// (401/403/404/5xx → readyState=2) the browser never retries on its own. The
// backoff used to live in LiveRequestStreamV2 only, so direct consumers
// (RequestRegistry / RequestJourneyDetail) stayed closed forever. It now lives
// beside the connection state machine: bounded exponential backoff, only while
// at least one consumer is mounted, cleared by any state transition (someone
// else already acted) and by final release.
const FATAL_RECONNECT_BASE_MS = 5_000
const FATAL_RECONNECT_MAX_MS = 30_000
let fatalReconnectTimer: ReturnType<typeof setTimeout> | null = null
let fatalReconnectAttempt = 0

function clearFatalReconnect() {
  if (fatalReconnectTimer) {
    clearTimeout(fatalReconnectTimer)
    fatalReconnectTimer = null
  }
}

function scheduleFatalReconnect() {
  if (fatalReconnectTimer || refCount <= 0) return
  const delay = Math.min(FATAL_RECONNECT_BASE_MS * 2 ** fatalReconnectAttempt, FATAL_RECONNECT_MAX_MS)
  fatalReconnectAttempt += 1
  fatalReconnectTimer = setTimeout(() => {
    fatalReconnectTimer = null
    if (refCount <= 0) return
    // Inert while another path already reopened (es !== null is checked inside).
    reconnectStream()
  }, delay)
}

function onConnectionStateChanged(state: ConnectionState) {
  // Any transition means somebody (browser retry, URL save, this backoff)
  // already acted — a pending timer would stack a second reconnect.
  clearFatalReconnect()
  if (state === 'open') {
    fatalReconnectAttempt = 0
  }
}

function closeConnection() {
  const connection = es
  es = null
  connectionGeneration += 1
  if (connection) {
    try { connection.close() } catch { /* ignore */ }
  }
  if (resizeHandler) {
    window.removeEventListener('resize', resizeHandler)
    resizeHandler = null
  }
  // Visibility follows consumer refs, including while transport is suspended.
  clearFatalReconnect()
  liveStreamState.connection = 'closed'
}

export function acquireLiveStream(): () => void {
  refCount += 1
  if (refCount === 1) {
    installVisibilityListener()
    openConnection()
  }
  // Idempotent release: a double cleanup must not close the singleton out
  // from under a second live consumer.
  let released = false
  return () => {
    if (released) return
    released = true
    refCount -= 1
    if (refCount <= 0) {
      refCount = 0
      closeConnection()
      removeVisibilityListener()
    }
  }
}

// Request full snapshot refresh from backend
export function requestSnapshotRefresh() {
  if (liveStreamState.connection !== 'open') {
    console.warn('[LiveStream] Cannot refresh: connection not open')
    return
  }

  // Trigger backend snapshot push via HTTP endpoint
  const token = authBearer()
  const url = '/api/admin/live-stream/trigger-snapshot'
  
  fetch(url, {
    method: 'POST',
    headers: token ? { 'Authorization': `Bearer ${token}` } : {},
    credentials: 'include',
  })
    .then(res => {
      if (res.ok) {
        console.log('[LiveStream] Snapshot refresh triggered successfully')
        needsFullRefresh = true
      } else {
        console.warn('[LiveStream] Snapshot refresh failed:', res.status)
      }
    })
    .catch(err => {
      console.warn('[LiveStream] Snapshot refresh error:', err)
    })
}

// 2026-09-01 (P2 cleanup): removed _requestSnapshotRefresh forward declaration.
// The visibility handler used to call this back-reference before the function
// was defined below; visibility now suspends and reopens transport directly,
// so the indirection is dead code.

export function pauseStream() {
  liveStreamState.paused = true
}
export function resumeStream() {
  if (!liveStreamState.paused) return
  liveStreamState.paused = false
  flushPending()
}
export function togglePause() {
  if (liveStreamState.paused) resumeStream()
  else pauseStream()
}
export function resetStream() {
  // Tenant/user-scoped state. A partial reset is a cross-account data leak:
  // queue/nodes can render immediately on the next dashboard mount before the
  // new identity's first SSE frame arrives.
  liveStreamState.requests = []
  liveStreamState.snapshot = null
  liveStreamState.queue = null
  liveStreamState.nodes = []
  liveStreamState.actions.clear()
  liveStreamState.children.clear()
  liveStreamState.lastEventAt = 0
  liveStreamState.initialDataReceived = false
  bumpDataRevision()
  liveStreamState.redisHealthy = true
  liveStreamState.redisError = ''
  liveStreamState.paused = false
  // 复用 clearRequestCredentialIndex，让依赖于 requestCredentialRevision 的
  // 组件（RequestTile、LiveRequestBlock）在重连/重建流时立即刷新凭据显示。
  clearRequestCredentialIndex()
  actionsTotal = 0
  childrenTotal = 0
  idIndex.clear()
  pending.length = 0
  maxSeenTs = ''
  needsFullRefresh = false
}

/**
 * Atomically cross an auth/tenant boundary: fence the old EventSource
 * generation, clear every user-scoped projection, then reconnect only when
 * live consumers still exist. This is safe for both logout (components will
 * shortly unmount) and an in-place tenant/user swap.
 */
export function resetLiveStreamIdentity() {
  const shouldReconnect = refCount > 0
  closeConnection()
  resetStream()
  if (shouldReconnect) openConnection()
}

// store.ts cannot import this module (liveStreamStore already imports the auth
// store). Register the identity-boundary reset through the same cycle-free
// global callback pattern used by the relay-key cache invalidator.
globalThis.__llmgwLiveStreamIdentityInvalidator = resetLiveStreamIdentity

export function reconnectStream() {
  if (refCount <= 0) return
  closeConnection()
  openConnection()
}
/**
 * Register a callback fired whenever a live request_id is evicted from the
 * frontend replay buffer. Multiple consumers may register simultaneously —
 * each `useLiveStream()` cleanup only removes its own callback.
 */
export function setOnRequestEvicted(cb: ((id: string) => void) | null): () => void {
  if (!cb) return () => {}
  evictListeners.add(cb)
  // Preserve the legacy single-callback slot so existing code paths that read
  // `onEvictCb` still see the most recent registration.
  onEvictCb = cb
  return () => {
    evictListeners.delete(cb)
    if (onEvictCb === cb) onEvictCb = null
  }
}

/** Subscribe to completed requests (success/failure) for board stat deltas. */
export function subscribeTerminalRequests(listener: (req: LiveRequest) => void): () => void {
  terminalListeners.add(listener)
  return () => terminalListeners.delete(listener)
}

export const __testing = {
  state: liveStreamState,
  idIndex,
  pending,
  pushOrQueue,
  flushPending,
  handleEnvelope,
  applyInitialData,
  mergeDelta,
  mergeTileDelta,
  // Slim wire (2026-10-27): URL/subscription hooks for the bandwidth tests.
  buildUrl,
  streamDimsQuery: () => streamDimsQuery,
  streamWantProbe: () => streamWantProbe,
  mergeSnapshotFromServer,
  mergeLaneList,
  mergeTilesById,
  laneDataEqual,
  recordAction,
  applyLifecycleActions,
  applyChildRequest,
  actionsTotal: () => actionsTotal,
  childrenTotal: () => childrenTotal,
  requestCredential,
  requestCredentialRevision,
  getRequestCredentialId,
  getRequestsForCredential,
  getNodesForModel,
  clearRequestCredentialIndex,
  resetStream,
  refCount: () => refCount,
  openConnectionTotal: () => openConnectionTotal,
  // Test-only: force the module back to its initial state between cases.
  // resetStream() deliberately leaves refCount alone (production never needs
  // that), so a case that fails mid-way would leak a ref into the next one and
  // make every later assertion meaningless — a cascade that hides the real
  // failure behind a pile of confusing ones.
  resetForTest: () => {
    closeConnection()
    removeVisibilityListener()
    clearFatalReconnect()
    fatalReconnectAttempt = 0
    refCount = 0
    visibilityState.isVisible = typeof document !== 'undefined' ? !document.hidden : true
    visibilityState.lastVisibleAt = Date.now()
    visibilityState.missedWhileHidden = false
    needsFullRefresh = false
    liveStreamState.connection = 'closed'
  },
  // ---------------------------------------------------------------------------
  // Test-only hooks. Each one exists because the corresponding behaviour is
  // otherwise unobservable from a unit test, and a test that cannot observe it
  // would pass for every implementation — including a broken one.
  // ---------------------------------------------------------------------------

  // Lets a test assert on the *decision* the visibility handler makes. The
  // recovery branch calls openConnection(), which is inert
  // without an EventSource, so without this a test could not tell "recovered"
  // from "declined to recover" — the exact ambiguity that hid the
  // missedWhileHidden bug for as long as it existed.
  missedWhileHidden: () => visibilityState.missedWhileHidden,

  // Models a frame arriving while the page is hidden — the onmessage early
  // return. `hidden` is explicit rather than read from current state because
  // the handler re-reads document.hidden on every transition and jsdom pins it
  // to false, so the reactive flag has already been overwritten by the time a
  // test could inspect it. Passing false still throws: it would drop nothing.
  dropFrameWhileHidden: (hidden = true) => {
    if (!hidden) {
      throw new Error(
        'dropFrameWhileHidden(hidden=false) models a frame that would NOT be ' +
          'dropped, so it asserts nothing.',
      )
    }
    visibilityState.missedWhileHidden = true
  },

  // Drives the visibilitychange handler with a forced visibility state.
  //
  // The override is installed as an OWN property of `document` and removed
  // afterwards. An earlier version saved/restored the descriptor on the
  // prototype while defining it on the instance: the restore then wrote a
  // getter-less descriptor to the prototype and the leaked own property kept
  // returning the old value on every later call, so the second transition was
  // seen as hidden and the recovery branch never ran — making the assertion
  // pass for the broken implementation too.
  fireVisibilityChange: (hidden: boolean) => {
    const hadOwn = Object.prototype.hasOwnProperty.call(document, 'hidden')
    const previousOwn = Object.getOwnPropertyDescriptor(document, 'hidden')
    Object.defineProperty(document, 'hidden', { configurable: true, get: () => hidden })
    try {
      visibilityChangeHandler?.()
    } finally {
      if (hadOwn && previousOwn) Object.defineProperty(document, 'hidden', previousOwn)
      else delete (document as unknown as Record<string, unknown>).hidden
    }
  },

  // Undo an override left behind by a test that threw mid-call.
  restoreDocumentHidden: () => {
    delete (document as unknown as Record<string, unknown>).hidden
  },


  // Test-only: same as acquireLiveStream() but stubs out the network
  // handshake so unit tests can exercise the refCount ↔ visibility
  // listener wiring without spinning up EventSource.
  acquireForTest: (): (() => void) => {
    refCount += 1
    if (refCount === 1) {
      // Intentionally do NOT call openConnection() — the store keeps
      // refCount-relative bookkeeping independent of the network state,
      // which is exactly the property we want to assert here.
      liveStreamState.connection = 'closed'
      // Like production, attach on the first consumer even without transport.
      // Without it here, the handler is never attached and any
      // assertion about its recovery decision would pass for every
      // implementation — including the broken one — because nothing would run.
      installVisibilityListener()
    }
    let released = false
    return () => {
      if (released) return
      released = true
      refCount -= 1
      if (refCount <= 0) {
        refCount = 0
        closeConnection()
        removeVisibilityListener()
      }
    }
  },
  es: () => es,
  MAX_VISIBLE,
  maxSeenTs: () => maxSeenTs,
}
