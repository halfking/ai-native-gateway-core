import { req } from './_core'

// session.ts — v6.0 audit T12 (2026-06-22)
// v4 session APIs added 2026-06-21:
//
//  - getSessionCompare: shows original vs compressed messages for a
//    session, the strategy used, and the cache info (L1/L2 hits).
//  - executeHandoff: "compress + summarize + start a new session" —
//    used when a session gets too long and the user wants to keep
//    going without resetting context.
// ★ L227 轮删除了 `getSessionList`（★ 它照着**已废弃的 v1** 契约声明 ★
//   ★ `page/size/pages`、★ 而活的 `handleListSessions` 只返回 `sessions/total` ★
//   ★ ⇒ ★ 前端声明**恒越界**、★ 且该函数**全仓零消费** ★ ⇒ ★ 死代码直接删 ★）。

export interface MessageView {
  index: number
  role: string
  content: string
  tool_calls?: string
  token_count: number
}

export interface CacheInfo {
  l1_hit: boolean
  l2_hit: boolean
  l3_fallback: boolean
  last_refresh: string
}

export interface SessionStats {
  original_tokens: number
  compressed_tokens: number
  saved_tokens: number
  saved_percent: number
  compression_strategy: string
  compression_timestamp: string
}

export interface SessionCompareData {
  session_id: string
  tenant_id: string
  original_msgs: MessageView[]
  compressed_msgs: MessageView[]
  response_msgs: MessageView[]
  cache_info: CacheInfo
  stats: SessionStats
  is_compressed: boolean
  context_usage: number
  context_window: number
  model_used: string
  msg_count: number
  /** Per-turn three-stage (original/compressed/secured) view, each carrying
   *  send + receive. Added 2026-07-08 for the session detail turns panel. */
  turns?: TurnView[]
  /** Session-level (not per-turn) multi-dimensional tags, projected from
   *  SessionState v6 (security/compliance/pii/approval) + session_summaries
   *  (task/client/llm/topic/intent/quality). Added 2026-07-09. */
  session_tags?: SessionTagView[]
}

/** One row of the session_tags table (session-level tag). */
export interface SessionTagView {
  tag_key: string
  tag_value: string
  tag_source: string
  confidence: number
}

/** One direction (send/receive) of a single pipeline stage for a turn. */
export interface TurnStage {
  send: string
  receive: string
  tokens: number
  /** Compressed span start turn (1-based), only on Compressed stage. */
  range_start?: number
  /** Compressed span end turn (1-based), only on Compressed stage. */
  range_end?: number
  /** Security transforms applied (pii_strip, strip_tools, audit:n, ...). */
  applied_tags?: string[]
}

/** One request round across the three-stage pipeline. Stages share the
 *  same turn index so the UI can align them in three columns. */
export interface TurnView {
  turn: number
  request_id: string
  ts: string
  strategy?: string
  summary_marker?: string
  original: TurnStage
  compressed: TurnStage
  secured: TurnStage
  /** 此轮响应是否被脱敏（增强 3, 2026-07-09）。
   *  从 compression_meta["pii_strip_turn"] 读取。 */
  pii_stripped_this_turn?: boolean
}

export interface HandoffRequest {
  session_id: string
  tenant_id?: string
  create_new: boolean
}

export interface HandoffResponse {
  status: string
  session_id: string
  handoff_summary: string
  new_session_id?: string
  new_session_hint?: string
  completed_tasks: number
}

/** Get session compare data. Optional requestId filters to one turn. */
export async function getSessionCompare(
  sessionId: string,
  tenantId?: string,
  opts?: { requestId?: string },
): Promise<SessionCompareData> {
  let path = `/api/admin/session-compare?session_id=${encodeURIComponent(sessionId)}`
  if (tenantId) path += `&tenant_id=${encodeURIComponent(tenantId)}`
  if (opts?.requestId) path += `&request_id=${encodeURIComponent(opts.requestId)}`
  return req<SessionCompareData>('GET', path)
}

/** Execute session handoff. */
export async function executeHandoff(reqData: HandoffRequest): Promise<HandoffResponse> {
  return req<HandoffResponse>('POST', '/api/admin/session-handoff', reqData)
}

/** Production GET /api/admin/sessions (session manager), not the deprecated v1 aggregator. */
export interface CatalogSession {
  session_id: string
  tenant_id: string
  status: string
  current_model: string
  total_turns: number
  total_prompt_tokens: number
  total_completion_tokens: number
  total_cost_usd: number
  title: string
  tags: string
  health_score?: number
  health_grade?: string
  last_active: string
  last_request_at: string
}

export interface CatalogSessionsResponse {
  sessions: CatalogSession[]
  total: number
}

export async function listCatalogSessions(params: {
  status?: 'active' | 'stopped' | 'all'
  limit?: number
  sort?: 'health' | 'cost' | 'tokens' | 'created_at'
  health_grade?: string
  q?: string
} = {}): Promise<CatalogSessionsResponse> {
  const q = new URLSearchParams()
  if (params.status) q.set('status', params.status)
  if (params.limit) q.set('limit', String(params.limit))
  if (params.sort) q.set('sort', params.sort)
  if (params.health_grade) q.set('health_grade', params.health_grade)
  if (params.q) q.set('q', params.q)
  const qs = q.toString()
  return req<CatalogSessionsResponse>('GET', `/api/admin/sessions${qs ? `?${qs}` : ''}`)
}