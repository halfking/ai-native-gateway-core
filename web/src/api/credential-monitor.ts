import { req, type RequestOptions } from './_core'

// credential-monitor.ts — credential monitoring, sliding window, and manual promotion/demotion

// SlidingWindowSource 是滑动窗口响应的 `source` 字段取值集合。
//
// ★ R182 轮新增（★ 这是一个**前端 ↔ 后端字面量契约**，不是随手写的联合）：★
//   后端 `admin/credential_monitor.go` 的取值只有两个：
//     · "redis"        —— 主腿（Redis 记录器）
//     · "session_turns" —— 回退腿（★ 2026-10-24 起；读面早已是会话族）
//   ⇒ ⇒ 本联合必须与后端**逐字相等** ⇒ ⇒ 由
//   `web/src/api/__tests__/credentialMonitorSourceContract.test.ts` 钉住。
//   ★ 历史教训：旧联合写的是 `'redis' | 'request_logs'` ⇒ 后端**永不可能**产出
//   'request_logs' ⇒ 抽屉把 session_turns 的数据错标成 "request_logs"
//   ⇒ ★ **退役表的旧名直接上屏** ⇒ ★ 那道门就是为了钉死这一类漂移。
export type SlidingWindowSource = 'redis' | 'session_turns'

export interface CredentialMonitorSummary {
  id: number
  provider_id: number
  provider_name: string
  label: string
  status: string
  effective_state?: string | null
  effective_reason?: string | null
  availability_state: string
  health_status: string
  quota_state: string
  concurrency_limit: number | null
  concurrency_limit_auto: number | null
  effective_concurrency: number
  manual_disabled: boolean
  consecutive_failures: number
  availability_recover_at: string | null
  state_reason_code: string | null
  state_reason_detail: string | null
  health_checked_at: string | null
  total_requests: number
  // 2026-10-07：这三个键对一部分凭据是**整个键不存在**，不是值为 0。
  // 245 实测 /api/credentials/monitor-summary?mode=core 的 65 条里
  //   model_available / model_total  各缺 7 条（99001/99002/32/36/47/55/74，
  //     如 canary-cred-A/B，auth_failed 且长期未检查）；
  //   broken_model_count           缺 25 条。
  // 声明成必填会让消费方以为「缺了就是 0」而写下 `?? 0` 回落 —— 那等于对
  // 一个**没被测量过**的凭据断言「0 个可用」。故如实标为可选。
  // 缺数据时的渲染约定见 CredentialMonitorTable.modelsLabel / modelsClass。
  model_total?: number
  model_available?: number
  broken_model_count?: number
  // Per-(credential, model) availability breakdown (2026-06-22). Replaces the
  // single-model recent_window_stats. Empty array when the credential has no
  // model_offers rows.
  models?: CredentialModelStatus[]
// Min recent success rate across the credential's models (conservative).
// null when there are no samples.
  aggregated_success_rate?: number | null
}

// Per-(credential, model) availability row for the credential monitor drawer.
export interface CredentialModelStatus {
  raw_model_name: string
  /** Optional catalog mapping fields when monitor payload includes them. */
  standardized_name?: string | null
  canonical_name?: string | null
  offer_available: boolean
  offer_unavailable_reason?: string | null
  binding_available: boolean
  binding_unavailable_reason?: string | null
  // 'broken_confirmed' | 'healthy_confirmed' | 'recovering' | 'unknown'
  probe_state: string
  probe_last_status?: string | null
  probe_last_attempt_at?: string | null
  recent_success_rate?: number | null
  recent_samples: number
  // ── 2026-06-23 credentials 详情页 4-tab 重构 ─────────────────────────
  // 延迟 P95 (ms) — 来源 bg_rollup (5min) > live_recent (3h percentile_cont)
  p95_latency_ms?: number | null
  // 平均延迟 (ms) — 3h live AVG
  avg_latency_ms?: number | null
  // P95 计算来源 — 'bg_rollup' | 'live_recent' | 'no_data'
  p95_source: string
  // 数据来源 — 'live' (24h 内被实际调用过) | 'declared' (从未调用)
  data_source: 'live' | 'declared'
  // 最近一次调用时间 (RFC3339, 24h 窗口)
  last_used_at?: string | null
  // 24h 内调用次数
  total_calls: number
  // 派生 5 状态 — 详情页模型可用性表的核心显示字段
  // 'available' | 'manual_disabled' | 'probe_broken' | 'offer_missing' | 'binding_missing'
  effective_state: ModelEffectiveState
  // 人类可读的禁用原因 (中文),前端 hover tooltip 用
  model_disabled_reason?: string
}

export interface CredentialMonitorMeta {
  cache_hit: boolean
  generated_at: string
  expires_at: string
  ttl_seconds: number
  server_duration_ms: number
}

export type ModelEffectiveState =
  | 'available'
  | 'manual_disabled'
  | 'probe_broken'
  | 'offer_missing'
  | 'binding_missing'

export interface WindowStats {
  total: number
  success: number
  failed: number
  failure_rate: number
  error_kinds: Record<string, number>
  sample_model?: string
}

export interface CallEntry {
  rid: string
  ts: number  // unix milliseconds
  ok: boolean
  lat: number // latency ms
  err?: string // error kind
}

export function getCredentialMonitorSummary(
  opts?: { provider_id?: number; credential_id?: number; mode?: 'core' | 'detail' },
  requestOptions?: RequestOptions,
) {
  const params = new URLSearchParams()
  if (opts?.provider_id) params.set('provider_id', String(opts.provider_id))
  if (opts?.credential_id) params.set('credential_id', String(opts.credential_id))
  if (opts?.mode) params.set('mode', opts.mode)
  const qs = params.toString()
  return req<{ credentials: CredentialMonitorSummary[]; count: number; meta?: CredentialMonitorMeta }>(
    'GET',
    `/api/credentials/monitor-summary${qs ? `?${qs}` : ''}`,
    undefined,
    requestOptions,
  )
}

export interface CredentialSessionPingResponse {
  outbound_model?: string
  http_status?: number
  credential_id: number
  model: string
  latency_ms: number
  status: 'healthy' | 'timeout' | 'unreachable' | 'auth_failed' | 'model_not_found' | 'upstream_error' | 'error'
  tested_at: string
  error_code?: string
  error?: string
}

export function sessionPingCredential(credentialId: number, model: string) {
  return req<CredentialSessionPingResponse>(
    'POST',
    `/api/admin/credentials/${credentialId}/session-ping`,
    { model },
  )
}

/** 异步入队单模型探活（202 Accepted）；结果经 probe/history 可见。 */
export function testCredentialModel(credentialId: number, model: string) {
  return req<{ message: string; credential_id: number; model: string; status: string }>(
    'POST',
    `/api/credentials/${credentialId}/models/${encodeURIComponent(model)}/test`,
  )
}

export function getSlidingWindow(credentialId: number, model: string, minutes = 60, requestOptions?: RequestOptions) {
  const params = new URLSearchParams()
  params.set('credential_id', String(credentialId))
  params.set('model', model)
  params.set('minutes', String(minutes))
  return req<{
    credential_id: number
    model: string
    window_minutes: number
    // ★ R182 轮修正：★ 后端 `admin/credential_monitor.go` 的回退腿在 2026-10-24
    //   起产出的是 **"session_turns"**（读面早已是会话族）⇒ ⇒ 旧联合里的
    //   'request_logs' 是**后端永不可能产出**的值 ⇒ ⇒ 它让抽屉把
    //   session_turns 的数据错标成 "request_logs"（★ 退役表的旧名上屏）。
    // ★ 由 web/src/api/__tests__/credentialMonitorSourceContract.test.ts 钉住
    //   （前端联合必须与后端字面量集合逐字相等）。
    source: SlidingWindowSource
    entries: CallEntry[]
    stats: {
      total: number
      success: number
      failed: number
      failure_rate: number
      error_kinds: Record<string, number>
    }
  }>('GET', `/api/credentials/sliding-window?${params.toString()}`, undefined, requestOptions)
}

export type SlidingWindowBatchItem = { credential_id: number; model: string }

export type SlidingWindowBatchOptions = {
  minutes?: number
  includeEntries?: boolean
  entryLimit?: number
}

export type SlidingWindowBatchResult = {
  credential_id: number
  model: string
  source?: SlidingWindowSource
  stats?: {
    total: number
    success: number
    failed: number
    failure_rate: number
    error_kinds?: Record<string, number>
  }
  entries?: CallEntry[]
  error?: string
}

/**
 * 看板的「队列视角」会把所有 凭据×模型 对一次塞进来（实测 ~250 条），
 * 而服务端硬上限是 slidingWindowBatchMaxItems = 100，超了直接 400
 * `items must be at most 100`（admin/credential_monitor_sliding_window.go:105）。
 *
 * 原来的后果不是「少了一批数据」，而是**整批失败**：调用方 catch 之后回退到
 * legacy N 路 GET 轮询，于是 /dashboard 和 / 每次打开都先报一条 400，
 * 再发 250 个单条请求。错误信息（400）还和真正的原因（分批）毫无关系，
 * 排查时很容易被带偏。
 *
 * 这里在 API 层按上限切片并行发出再合并：
 *  - 切片数不写死，跟随服务端上限常量（见下方 SLIDING_WINDOW_BATCH_MAX）。
 *  - 合并顺序按切片序号稳定拼接，避免结果顺序随网络返回抖动。
 */
const SLIDING_WINDOW_BATCH_MAX = 100

function chunk<T>(items: T[], size: number): T[][] {
  const out: T[][] = []
  for (let i = 0; i < items.length; i += size) out.push(items.slice(i, i + size))
  return out
}

/** Queue-perspective stats: one POST for many credential×model pairs. */
export function getSlidingWindowBatch(
  items: SlidingWindowBatchItem[],
  minutesOrOptions: number | SlidingWindowBatchOptions = 5,
  requestOptions?: RequestOptions,
): Promise<{
  window_minutes: number
  count: number
  results: SlidingWindowBatchResult[]
}> {
  const options: SlidingWindowBatchOptions =
    typeof minutesOrOptions === 'number'
      ? { minutes: minutesOrOptions }
      : (minutesOrOptions ?? {})
  const minutes = options.minutes ?? 5

  const post = (chunkItems: SlidingWindowBatchItem[]) => {
    const body: Record<string, unknown> = { minutes, items: chunkItems }
    if (options.includeEntries) {
      body.include_entries = true
      if (options.entryLimit != null) body.entry_limit = options.entryLimit
    }
    return req<{
      window_minutes: number
      count: number
      results: SlidingWindowBatchResult[]
    }>('POST', '/api/credentials/sliding-window/batch', body, requestOptions)
  }

  if (items.length <= SLIDING_WINDOW_BATCH_MAX) return post(items)

  const chunks = chunk(items, SLIDING_WINDOW_BATCH_MAX)
  return Promise.all(chunks.map(post)).then((parts) => ({
    window_minutes: minutes,
    count: parts.reduce((n, p) => n + (p.count ?? 0), 0),
    results: parts.flatMap((p) => p.results ?? []),
  }))
}

export function promoteCredential(credentialId: number, reason: string) {
  return req<{ success: boolean; message: string }>(
    'POST',
    '/api/credentials/promote',
    { credential_id: credentialId, reason }
  )
}

export function demoteCredential(credentialId: number, reason: string, recoverAfterHours = 2) {
  return req<{ success: boolean; message: string; recover_at: string }>(
    'POST',
    '/api/credentials/demote',
    { credential_id: credentialId, reason, recover_after_hours: recoverAfterHours }
  )
}

export function setConcurrencyAuto(credentialId: number, concurrencyLimitAuto: number, reason: string) {
  return req<{ success: boolean; message: string }>(
    'POST',
    '/api/credentials/set-concurrency-auto',
    { credential_id: credentialId, concurrency_limit_auto: concurrencyLimitAuto, reason }
  )
}

// ── Manual model online/offline toggle (2026-06-23) ──────────────────────
//
// Operators can flip a single (credential_id, raw_model_name) binding off
// the candidate pool or back on. Manual offline is sticky — the auto probe
// runner will not touch it until the operator toggles it back to online.
// See admin/credential_monitor.go handleModelToggle for the full spec.

export type ModelToggleAction = 'online' | 'offline'

export interface ModelToggleResponse {
  success: boolean
  available: boolean
  unavailable_reason?: string | null
  prev_available: boolean
  prev_reason?: string | null
  action: ModelToggleAction
}

export function toggleModelAvailability(
  credentialId: number,
  rawModel: string,
  action: ModelToggleAction,
  reason: string,
) {
  return req<ModelToggleResponse>('POST', '/api/credentials/model-toggle', {
    credential_id: credentialId,
    raw_model_name: rawModel,
    action,
    reason,
  })
}

// ── State-change history (2026-06-23) ────────────────────────────────────
//
// Merged UNION of automatic probe consensus transitions
// (model_probe_runs.state_change IN ('recovered','broke')) and manual
// operator toggles (routing_audit_log.action IN
// ('credential.model_toggle_online','credential.model_toggle_offline')),
// ordered by timestamp DESC. The history endpoint is read-only and
// capped at 200 events per call.

export type ModelHistorySource = 'auto' | 'manual'

export type ModelHistoryEventKind =
  | 'recovered'  // auto: probe consensus flipped back to healthy_confirmed
  | 'broke'      // auto: probe consensus flipped to broken_confirmed
  | 'online'     // manual: operator toggled a model back into the pool
  | 'offline'    // manual: operator toggled a model out of the pool

export interface ModelHistoryEvent {
  ts: string
  source: ModelHistorySource
  triggered_by?: string | null  // auto: 'scheduler' | 'manual'; manual: null
  event: ModelHistoryEventKind
  probe_status?: string | null  // auto only
  http_status?: number | null   // auto only
  error_code?: string | null    // auto only
  error_message?: string | null // auto only
  actor?: string | null         // manual: admin username; auto: null
  reason?: string | null        // manual: operator-supplied reason
}

export interface ModelHistoryResponse {
  credential_id: number
  raw_model_name: string
  events: ModelHistoryEvent[]
  count: number
}

export function getModelHistory(credentialId: number, rawModel: string, limit = 50, requestOptions?: RequestOptions) {
  const params = new URLSearchParams()
  params.set('credential_id', String(credentialId))
  params.set('raw_model_name', rawModel)
  params.set('limit', String(limit))
  return req<ModelHistoryResponse>(
    'GET',
    `/api/credentials/model-history?${params.toString()}`,
    undefined,
    requestOptions,
  )
}

// ── Credential routing decisions (2026-06-23) ────────────────────────────
//
// Get recent routing decisions for a specific credential. This is a
// filtered view of routing_decision_log scoped to chosen_credential_id.

export interface CredentialRoutingDecision {
  ts: string
  request_id: string
  model: string
  tier: number | null
  success: boolean
  latency_ms: number | null
  error_class: string | null
  chosen_provider_id: number | null
  client_model: string | null
  outbound_model: string | null
  sticky_hit: boolean | null
}

export interface CredentialDecisionsResponse {
  credential_id: number
  decisions: CredentialRoutingDecision[]
  total: number
}

// 2026-08-18: optional model filter scopes the list to one model×credential
// pair (dashboard node detail drawer). Backend matches model/client_model/
// outbound_model case-insensitively.
export function getCredentialDecisions(credentialId: number, limit = 50, model?: string, requestOptions?: RequestOptions) {
  const params = new URLSearchParams()
  params.set('credential_id', String(credentialId))
  params.set('limit', String(limit))
  if (model) params.set('model', model)
  return req<CredentialDecisionsResponse>(
    'GET',
    `/api/credentials/decisions?${params.toString()}`,
    undefined,
    requestOptions,
  )
}

// ── Clear manual_disabled (2026-06-23) ───────────────────────────────────
//
// Force-clear manual_disabled flag to restore credential to normal routing pool.

export function clearManualDisabled(credentialId: number, reason: string) {
  return req<{ success: boolean; message: string }>(
    'POST',
    '/api/credentials/clear-manual-disabled',
    { credential_id: credentialId, reason }
  )
}

// ── Set manual_disabled (2026-06-23) ─────────────────────────────────────
//
// Set manual_disabled flag (true/false) to control credential routing availability.

export function setManualDisabled(credentialId: number, disabled: boolean, reason: string) {
  return req<{ success: boolean; message: string }>(
    'POST',
    '/api/credentials/set-manual-disabled',
    { credential_id: credentialId, manual_disabled: disabled, reason }
  )
}

// ── Routing log timeline (2026-09-07) ────────────────────────────────────
//
// Merged time line for the 路由记录 tab: per-request routing decisions,
// self-test (probe) runs, and status-change events (probe consensus flips +
// manual model toggles). See docs/FEATURE-REQ-credential-heatmap-routing-log.md §5.

export type RoutingLogKind = 'all' | 'routing' | 'probe' | 'state_change'
export type RoutingLogResult = 'all' | 'success' | 'failed'

export interface RoutingLogEntry {
  ts: string
  kind: 'routing' | 'probe' | 'state_change'
  change?: 'recovered' | 'broke' | 'online' | 'offline'
  model: string
  credential_id?: number | null
  credential_label: string
  provider_name: string
  success?: boolean | null
  status: string
  latency_ms?: number | null
  error_code?: string | null
  error_message?: string | null
  request_id?: string | null
  tier?: number | null
  source: string
  actor?: string | null
  // F-4 (2026-09-07 audit): contract fields per FEATURE-REQ §5
  http_status?: number | null      // probe: upstream HTTP status code
  sticky?: boolean | null          // routing: sticky_hit (session affinity)
  outbound_model?: string | null   // routing: model sent to provider
  detail?: string | null           // unified: additional context/metadata
}

export interface RoutingLogMeta {
  time_start: string
  time_end: string
  kind: string
  model: string
  result: string
  limit: number
  offset: number
  duration_ms: number
}

export interface RoutingLogResponse {
  meta: RoutingLogMeta
  entries: RoutingLogEntry[]
  total: number
}

export interface RoutingLogQueryOptions {
  timeStart: string
  timeEnd: string
  kind?: RoutingLogKind
  model?: string
  result?: RoutingLogResult
  credentialId?: number
  limit?: number
  offset?: number
}

export function getCredentialRoutingLog(options: RoutingLogQueryOptions, requestOptions?: RequestOptions) {
  const params = new URLSearchParams()
  params.set('time_start', options.timeStart)
  params.set('time_end', options.timeEnd)
  if (options.kind && options.kind !== 'all') params.set('kind', options.kind)
  if (options.model) params.set('model', options.model)
  if (options.result && options.result !== 'all') params.set('result', options.result)
  if (options.credentialId) params.set('credential_id', String(options.credentialId))
  if (options.limit) params.set('limit', String(options.limit))
  if (options.offset) params.set('offset', String(options.offset))
  return req<RoutingLogResponse>(
    'GET',
    `/api/credentials/routing-log?${params.toString()}`,
    undefined,
    requestOptions,
  )
}

// ── Credential Heatmap (2026-09-06) ──────────────────────────────────────
//
// Time-series visualization of credential health status across multiple
// models and time buckets. Supports dynamic granularity (1m, 5m, 15m, 1h, 1d)
// and filtering by credential IDs, model names, and time ranges.

export interface HeatmapBucket {
  time_bucket: string
  status: string
  total_requests: number
  success_count: number
  failed_count: number
  success_rate: number
  avg_latency_ms: number | null
  p95_latency_ms: number | null
  error_distribution: Record<string, number>
  sample_request_ids: string[]
}

/** 当前节点状态(单一事实源 node_probe_state,与 probe-health/路由同源)。 */
export interface HeatmapNodeStatus {
  /** healthy_confirmed | broken_confirmed | suspicious | probing | unknown(手动下线) | unprobed(尚无状态行) */
  state: string
  /** 路由当前是否可用(与路由判定一致) */
  routable: boolean
  last_direct_ok: boolean | null
  last_err_code?: string | null
  last_attempt_at?: string | null
  next_retry_at?: string | null
  consecutive_failures: number
  consecutive_successes: number
  paused: boolean
}

export interface HeatmapModel {
  raw_model_name: string
  buckets: HeatmapBucket[]
  node_status?: HeatmapNodeStatus | null
}

export interface HeatmapCredential {
  credential_id: number
  label: string
  provider_name: string
  models: HeatmapModel[]
}

export interface HeatmapMeta {
  time_start: string
  time_end: string
  granularity: string
  bucket_count: number
  cache_hit: boolean
  generated_at: string
  expires_at: string
  duration_ms: number
}

export interface HeatmapResponse {
  meta: HeatmapMeta
  credentials: HeatmapCredential[]
}

export interface HeatmapQueryOptions {
  credentialIds?: number[]
  models?: string[]
  excludeSelfTest?: boolean
}

export function getCredentialHeatmap(
  timeStart: string,
  timeEnd: string,
  granularity: '1m' | '5m' | '15m' | '1h' | '1d',
  options?: HeatmapQueryOptions,
  requestOptions?: RequestOptions,
): Promise<HeatmapResponse> {
  const params = new URLSearchParams()
  params.set('time_start', timeStart)
  params.set('time_end', timeEnd)
  params.set('granularity', granularity)
  
  if (options?.excludeSelfTest !== undefined) {
    params.set('exclude_self_test', String(options.excludeSelfTest))
  }
  if (options?.credentialIds?.length) {
    params.set('credential_ids', options.credentialIds.join(','))
  }
  if (options?.models?.length) {
    params.set('models', options.models.join(','))
  }
  
  return req<HeatmapResponse>(
    'GET',
    `/api/credentials/heatmap?${params.toString()}`,
    undefined,
    requestOptions,
  )
}
