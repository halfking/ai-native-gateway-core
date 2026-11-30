// api-autoroute.ts — v2.0 auto-route admin API bindings.
// Backend endpoints: admin/auto_route.go RegisterAutoRouteRoutes

import { getKeys, revealKey, type ApiKey } from './api'
import { store, authBearer } from './store'
import { BoundedCache } from './lib/boundedCache'

const BASE = ''
// 2026-08-26 (P1-28 fix): _relayApiKeyCache was a single module-level `let`
// shared across every page mount. Switching between tenants (or just
// logging out and logging in as another user) without a full page reload
// would surface a stale sk-* key from the previous tenant — that is a
// cross-tenant credential leak.
//
// Keyed cache: the lookup key encodes (tenant_id, user_id, bearer) so
// different tenants cannot collide. ClearRelayApiKeyCache() is wired
// into store.ts mutations so logout / user-switch drops the cache
// eagerly. resolveRelayApiKey() also drops an entry whose bearer no
// longer matches the live auth state, so a stale entry can never be
// served even if a mutation handler is added later that forgets to
// call the clear function.
//
// 2026-12-01: 容量与存活期上界。此前该 Map 无任何上界：bearer 参与 key
// 构造 ⇒ 每次 token 轮换都产生一个全新 key，旧 key 永不再命中却仍占位
// ⇒ 条目数随轮换次数单调增长。改为有界缓存后，旧条目按 LRU/TTL 自然淘汰。
const RELAY_CACHE_MAX_ENTRIES = 8
const RELAY_CACHE_TTL_MS = 30 * 60_000

const _relayApiKeyCache = new BoundedCache<string, string>({
  maxEntries: RELAY_CACHE_MAX_ENTRIES,
  ttlMs: RELAY_CACHE_TTL_MS,
})

function relayCacheKey(): string {
  const tenant = store.userInfo?.tenant_id || 'default'
  const uid = store.userInfo?.id != null ? String(store.userInfo.id) : 'anon'
  const bearer = authBearer() || ''
  return `${tenant}|${uid}|${bearer}`
}

/**
 * Drop every cached sk-* key. Call this whenever the auth state changes
 * (login / logout / tenant switch / api-key rotation). Idempotent and
 * safe to call repeatedly.
 */
export function clearRelayApiKeyCache(): void {
  _relayApiKeyCache.clear()
}

// 2026-08-26 (P1-28 fix): store.ts mutates auth state and must drop the
// cache synchronously. A direct `import './store'` from here would cycle
// (api-autoroute → store → api-autoroute), so we expose the invalidator
// via a globalThis slot that store.ts reads with optional chaining.
declare global {
  // eslint-disable-next-line no-var
  var __llmgwRelayCacheInvalidator: (() => void) | undefined
}
if (typeof globalThis !== 'undefined') {
  globalThis.__llmgwRelayCacheInvalidator = () => _relayApiKeyCache.clear()
}

async function req<T>(method: string, path: string, body?: unknown): Promise<T> {
  const headers: Record<string, string> = {}
  if (store.apiKey) headers.Authorization = `Bearer ${store.apiKey}`
  if (body !== undefined) headers['Content-Type'] = 'application/json'
  const resp = await fetch(BASE + path, {
    method,
    headers,
    credentials: 'same-origin',
    body: body !== undefined ? JSON.stringify(body) : undefined,
  })
  if (!resp.ok) {
    const text = await resp.text().catch(() => '')
    throw new Error(`${resp.status} ${resp.statusText}: ${text}`)
  }
  return resp.json() as Promise<T>
}

// ── Types ─────────────────────────────────────────────

export interface AutoRouteIndexEntry {
  credential_id: number
  raw_model: string
  canonical_id?: number
  canonical_name?: string
  billing_mode?: string
  unit_price_in_per_1m?: number
  unit_price_out_per_1m?: number
  context_window?: number
  success_rate?: number
  p95_latency_ms?: number
  active_sessions?: number
  concurrency_limit?: number
  pressure_ratio?: number
  score_smart?: number
  score_speed_first?: number
  score_cost_first?: number
  updated_at?: string
  bucket?: string
}

export interface AutoRouteDecision {
  ts: string
  request_id: string
  task_type?: string
  work_type?: string
  auto_profile?: string
  auto_confidence?: number
  client_model?: string
  outbound_model?: string
  credential_id?: number
  api_key_id?: number
  success: boolean
  latency_ms?: number
  auto_decision?: {
    task_type: string
    confidence: number
    classifier: string
    profile: string
    chosen_model: string
    chosen_raw_model?: string
    chosen_credential_id: number
    candidates_top3: Array<{
      model: string
      composite_score: number
      price_score?: number
      speed_score?: number
      stability_score?: number
      match_score?: number
      pressure_score?: number
      context_fit?: number
    }>
  }
}

export interface AutoRouteAudit {
  total_auto_requests: number
  /** Non-auto requests where the client specified a model name directly. */
  specified_model_requests?: number
  /** Sum of auto + specified-model requests over the audit window. */
  total_requests?: number
  success_rate: number
  task_distribution: Record<string, number>
  profile_distribution: Record<string, number>
  top_chosen_models: Array<{ model: string; count: number }>
}

/**
 * Synthetic task_type key the gateway emits for explicit-model requests
 * (model != "auto"). Surfaced as a first-class row in the analytics
 * heatmap / Sankey so users can see the full routing volume.
 */
export const SPECIFIED_MODEL_TASK_KEY = '__specified__'

/** Human-readable label rendered in the UI in place of the synthetic key. */
export const SPECIFIED_MODEL_DISPLAY_LABEL = '指定模型'

export interface CustomerCostRow {
  api_key_id: number
  key_alias?: string
  cost_usd_1h?: number
  cost_usd_24h?: number
  cost_usd_7d?: number
  total_auto_requests?: number
  total_auto_success?: number
  active_concurrent?: number
  avg_pressure_1h?: number
  best_score_smart?: number
  best_score_speed_first?: number
  best_score_cost_first?: number
  last_request_at?: string
}

export interface ModelCostRow {
  raw_model: string
  canonical_id?: number
  total_cost_usd?: number
  total_tokens?: number
  avg_cost_per_1m_usd?: number
  success_rate?: number
  avg_latency_ms?: number
  total_requests?: number
  unique_api_keys?: number
}

export interface ProfileWeights {
  Price: number
  Speed: number
  Stability: number
  Match: number
  Pressure: number
  ContextFit: number
}

export const DEFAULT_PROFILE_WEIGHTS: Record<string, ProfileWeights> = {
  smart:       { Price: 25, Speed: 25, Stability: 20, Match: 25, Pressure: 10, ContextFit: 15 },
  speed_first: { Price: 10, Speed: 50, Stability: 20, Match: 15, Pressure: 5,  ContextFit: 10 },
  cost_first:  { Price: 50, Speed: 10, Stability: 15, Match: 20, Pressure: 5,  ContextFit: 10 },
}

// 2026-07-20: TASK_TYPES removed. L1 task types are now DB-driven via
// /api/admin/work-types/l1-task-types (see api-work-types.ts:listL1TaskTypes
// and composables/useL1TaskTypes.ts). Frontend consumers should use
// useL1TaskTypes() composable. The hardcoded canonical 8 lives in
// api-work-types.ts:L1_TASK_TYPES (frontend seed) and
// admin/work_types.go:canonicalL1TaskTypes (backend authoritative) —
// keep them in sync.

export const TASK_TAGS: Record<string, string[]> = {
  reasoning:     ['reasoning', 'math', 'logic'],
  code:          ['code', 'programming'],
  agent:         ['agent', 'tool_use', 'function_call'],
  creative:      ['creative', 'writing'],
  long_context:  ['long_context', '128k', '200k', '512k', '1m'],
  vision:        ['vision', 'multimodal'],
  function_call: ['function_call', 'tool_use'],
  chat:          [],
}

// ── API functions ─────────────────────────────────────

export function getAutoRouteIndex(top = 20): Promise<AutoRouteIndexEntry[]> {
  return req<AutoRouteIndexEntry[]>('GET', `/api/admin/auto-route/index?top=${top}`)
}

export function getAutoRouteAudit(): Promise<AutoRouteAudit> {
  return req<AutoRouteAudit>('GET', '/api/admin/auto-route/audit')
}

export function getCustomerCost(top = 10): Promise<CustomerCostRow[]> {
  return req<CustomerCostRow[]>('GET', `/api/admin/auto-route/cost/customer?top=${top}`)
}

export function getModelCost(top = 10): Promise<ModelCostRow[]> {
  return req<ModelCostRow[]>('GET', `/api/admin/auto-route/cost/model?top=${top}`)
}

export function refreshAutoRouteIndex(): Promise<{ refreshed: boolean; refreshed_at: string }> {
  return req('POST', '/api/admin/auto-route/refresh')
}

// ── Analytics (Phase 2a) ──────────────────────────────

export type AnalyticsMetric = 'count' | 'success_rate' | 'p95_ms' | 'cost_usd'
/**
 * 2026-11-19 时间范围统一轮：接受 Nd 形式（1..90 天），与后端
 * parseAnalyticsWindow 对齐；24h/7d 字面量保留（7d 命中物化视图）。
 */
export type AnalyticsWindow = '24h' | '7d' | `${number}d`

/**
 * ★ 2026-11-23 批判式审计轮：分析端点的时间范围参数。
 *
 * 预设窗口用 `window`（Nd）；**用户手选的历史区间**用 `start`/`end`
 * （YYYY-MM-DD，系统时区）⇒ 原样透传，不再被压成「跨度天数」。
 *
 * 后端：admin/analytics.go parseStatsTimeRange（start/end 与 window/days 双入口）。
 */
export interface AnalyticsRange {
  /** 预设窗口标签（24h / 7d / Nd）。自定义区间时不传。 */
  window?: AnalyticsWindow
  /** 真实区间起点（YYYY-MM-DD）。与 end 同时出现时优先于 window。 */
  start?: string
  /** 真实区间终点（YYYY-MM-DD）。 */
  end?: string
}

/** 把时间范围参数拼进 query（start/end 优先于 window）。 */
function analyticsRangeQuery(range: AnalyticsRange | AnalyticsWindow): URLSearchParams {
  const q = new URLSearchParams()
  if (typeof range === 'string') {
    q.set('window', range)
    return q
  }
  if (range.start && range.end) {
    q.set('start', range.start)
    q.set('end', range.end)
  } else if (range.window) {
    q.set('window', range.window)
  }
  return q
}

export type AnalyticsRowDim = 'task_type' | 'work_type'

export interface AnalyticsMatrix {
  rows: string[]
  cols: string[]
  cells: number[][]
  meta: {
    window: AnalyticsWindow
    metric: AnalyticsMetric
    row?: AnalyticsRowDim
    /** Per-row (model) alias map: canonical name → raw outbound/client
     *  names seen for that model. Surfaced as a tooltip on the row
     *  header. (2026-06-22: was col_aliases when cols were models.) */
    row_aliases?: Record<string, string[]>
  }
}

export interface AnalyticsFlowNode {
  id: string
  label: string
  layer: number
}

export interface AnalyticsFlowLink {
  source: string
  target: string
  value: number
  task_type?: string
}

export interface AnalyticsFlow {
  nodes: AnalyticsFlowNode[]
  links: AnalyticsFlowLink[]
  meta?: { window: AnalyticsWindow }
}

export interface ModelTaskIndexItem {
  canonical_id?: number
  canonical_name?: string
  task_type: string
  sample_count?: number
  success_rate?: number
  avg_latency_ms?: number
  p95_latency_ms?: number
  avg_cost_per_1k_usd?: number
  primary_credential_id?: number
  updated_at?: string
}

export interface ModelTaskIndexResponse {
  bucket: string | null
  items: ModelTaskIndexItem[]
  warning?: string
}

export function getAnalyticsMatrix(
  window: AnalyticsWindow | AnalyticsRange = '7d',
  metric: AnalyticsMetric = 'count',
  row: AnalyticsRowDim = 'task_type',
): Promise<AnalyticsMatrix> {
  const q = analyticsRangeQuery(window)
  q.set('metric', metric)
  q.set('row', row)
  return req<AnalyticsMatrix>('GET', `/api/admin/auto-route/analytics/matrix?${q}`)
}

export function getAutoRouteDecisions(
  limit = 20,
  task?: string,
  profile?: string,
  model?: string,
  workType?: string,
): Promise<AutoRouteDecision[]> {
  let q = `/api/admin/auto-route/decisions?limit=${limit}`
  if (task) q += `&task=${encodeURIComponent(task)}`
  if (profile) q += `&profile=${encodeURIComponent(profile)}`
  if (model) q += `&model=${encodeURIComponent(model)}`
  if (workType) q += `&work_type=${encodeURIComponent(workType)}`
  return req<AutoRouteDecision[]>('GET', q)
}

export function getAnalyticsFlow(window: AnalyticsWindow | AnalyticsRange = '7d'): Promise<AnalyticsFlow> {
  const q = analyticsRangeQuery(window)
  return req<AnalyticsFlow>('GET', `/api/admin/auto-route/analytics/flow?${q}`)
}

export function getModelTaskIndex(task_type?: string, top = 20): Promise<ModelTaskIndexResponse> {
  let q = `/api/admin/auto-route/analytics/model-task-index?top=${top}`
  if (task_type) q += `&task_type=${encodeURIComponent(task_type)}`
  return req<ModelTaskIndexResponse>('GET', q)
}

// ── Analytics Phase 2b ────────────────────────────────

export interface DecisionReplayL1 {
  task_type?: string
  confidence?: number
  classifier?: string
  profile?: string
  chosen_model?: string
  chosen_credential_id?: number
  candidates_top3?: Array<{
    model: string
    composite_score: number
    price_score?: number
    speed_score?: number
    stability_score?: number
    match_score?: number
    pressure_score?: number
    context_fit?: number
  }>
  [key: string]: unknown
}

export interface DecisionReplayL2 {
  ts?: string
  success?: boolean
  chosen_credential_id?: number
  chosen_provider_id?: number
  tier?: number
  candidates_tried?: number
  resolution_path?: string
  canonical_model?: string
  decision_trace?: Record<string, unknown>
}

export interface DecisionReplayResponse {
  request_id: string
  ts: string
  success: boolean
  client_model?: string
  outbound_model?: string
  credential_id?: number
  latency_ms?: number
  l1: DecisionReplayL1
  l2?: DecisionReplayL2
}

export interface AnalyticsFunnelStage {
  key: string
  label: string
  value: number
  hint?: string
}

export interface AnalyticsFunnelResponse {
  model: string
  window: AnalyticsWindow
  requests: number
  stages: AnalyticsFunnelStage[]
  meta?: {
    approximate?: boolean
    data_source?: 'exact' | 'approximate' | 'mixed'
    blocked?: number
    chosen?: number
    sample_n?: number
    trace_rows?: number
    trace_ratio?: number
    confidence?: 'high' | 'medium' | 'low'
    confidence_hint?: string
  }
}

export function getDecisionReplay(requestId: string): Promise<DecisionReplayResponse> {
  return req<DecisionReplayResponse>('GET', `/api/admin/auto-route/analytics/decision/${encodeURIComponent(requestId)}`)
}

export function getAnalyticsFunnel(model: string, window: AnalyticsWindow | AnalyticsRange = '7d'): Promise<AnalyticsFunnelResponse> {
  const q = analyticsRangeQuery(window)
  q.set('model', model)
  return req<AnalyticsFunnelResponse>('GET', `/api/admin/auto-route/analytics/funnel?${q}`)
}

export async function simulateAutoRoute(prompt: string, profile: string, hint?: string): Promise<{
  status: number
  decision?: Record<string, unknown>
  body?: string
  error?: string
}> {
  try {
    const relayApiKey = await resolveRelayApiKey()
    if (!relayApiKey) {
      return { status: 0, error: '未找到可用的 sk-* 密钥，请先在「对话」页选择密钥或在「API 密钥」页创建可还原密钥。' }
    }

    const headers: Record<string, string> = {
      'Authorization': `Bearer ${relayApiKey}`,
      'Content-Type': 'application/json',
      'X-Gw-Auto-Profile': profile,
    }
    if (hint) headers['X-Gw-Task-Hint'] = hint
    const resp = await fetch('/v1/chat/completions', {
      method: 'POST',
      headers,
      body: JSON.stringify({
        model: 'auto',
        messages: [{ role: 'user', content: prompt }],
        max_tokens: 10,
        stream: false,
      }),
    })
    const decisionHeader = resp.headers.get('X-Gw-Auto-Decision') || ''
    let decision: Record<string, unknown> | undefined
    if (decisionHeader) {
      try { decision = JSON.parse(decisionHeader) } catch { /* ignore */ }
    }
    const body = await resp.text()
    return { status: resp.status, decision, body }
  } catch (e) {
    return { status: 0, error: String(e) }
  }
}

function isActiveKey(k: ApiKey): boolean {
  if (k.status !== 'active' || !k.enabled) return false
  if (k.expires_at && new Date(k.expires_at).getTime() <= Date.now()) return false
  return true
}

async function resolveRelayApiKey(): Promise<string> {
  // 显式传入的 apiKey 永远优先 —— 它意味着调用方已经在 session 里指定了 sk-*，
  // 跳过 cache 避免对某个 sk-* 的 cache 误命中另一个 sk-*。
  if (store.apiKey?.startsWith('sk-')) {
    return store.apiKey
  }

  // 只在 (tenant, user, bearer) 完全一致时才命中 cache。
  const k = relayCacheKey()
  const cached = _relayApiKeyCache.get(k)
  if (cached && cached.startsWith('sk-')) {
    return cached
  }

  const keys = await getKeys()
  const active = keys.filter(isActiveKey)
  for (const key of active) {
    try {
      const revealed = await revealKey(key.id)
      if (revealed.api_key?.startsWith('sk-')) {
        // recheck 一次 —— await 期间 store 可能被另一个 setUserInfo 调用改写，
        // 此时不能把当前 reveal 的 key 写到旧 cache key 下，否则又会跨租户命中。
        const kNow = relayCacheKey()
        _relayApiKeyCache.set(kNow, revealed.api_key)
        return revealed.api_key
      }
    } catch {
      // continue trying next key
    }
  }
  return ''
}