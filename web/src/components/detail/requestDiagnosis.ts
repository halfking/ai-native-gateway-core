// requestDiagnosis.ts — 请求失败「诊断说明」的纯函数层。
//
// 目标（2026-12-17 请求流程日志审计轮）：
//   请求出错时，请求详情页（概览 / 流程 Trace）给出可快速定位问题的说明：
//     · 结论（哪一类失败、失败在哪个阶段、主错误码）
//     · 证据（账本与链路的原始码/状态码/尝试次数——只展示真实存在的字段）
//     · 检查点（这一类失败应该去核对什么）
//     · 下一步建议（处置方向，避免「调一把没被限的 Key」这类走偏）
//
// 设计纪律：
//   ① 限流族（Key 限额闸 / 上游 429 / 入口容量 / loop guard / 预算 429 等）
//      由 RequestRateLimitPanel + apiKeyRateLimit.ts 负责（九类成因逐类文案），
//      本模块返回 null，不再重复一张卡。
//   ② `request_status='rate_limited'` 是投影列：任何 429 都会落进这个标签
//      （例如 no_candidate 因上游额度耗尽返回 429，245 生产 7 天有 9,909 行）。
//      是否算限流族由 isRateLimited 决定（它已排除 error_kind 为非限流码的行），
//      本模块因此会接手这些「投影成 rate_limited 但其实不是限流」的失败。
//   ③ 链路证据只在**存在且可信**时使用：
//      · 旧 trace 的 failed_at_stage 曾把上游 429 错归到 rate_limit_check
//        （classify.go 2026-12-17 已修）——若 rate_limit_check 事件本身是
//        passed=true 且没有其他被拒的 rate_limit_check 事件，不采信这个阶段。
//      · 账本码优先、链路口径其次、都没有就如实给 unknown（不猜）。
//   ④ 文案全部走 i18n（requestDetail.diagnosis.*），本模块只输出结构化数据。

import type { RequestLogDetail } from '../../api/logs'
import type { RequestTrace, TraceEvent } from '../../api/trace'
import { findBlockedRateLimitEvent, isRateLimited } from './apiKeyRateLimit'

export type DiagnosisCategory =
  | 'upstream'
  | 'upstreamCredential'
  | 'routing'
  | 'budget'
  | 'auth'
  | 'requestInvalid'
  | 'contextLimit'
  | 'policy'
  | 'session'
  | 'clientCancel'
  | 'gateway'
  | 'unknown'

export type DiagnosisFactKey =
  | 'errorKind'
  | 'detailCode'
  | 'failureStage'
  | 'failedStage'
  | 'httpStatus'
  | 'attempts'
  | 'attemptError'
  | 'traceError'

export interface DiagnosisFact {
  key: DiagnosisFactKey
  value: string
}

export interface RequestDiagnosis {
  category: DiagnosisCategory
  /** 主错误码（error_kind；缺失时回退 failure_detail_code / 链路错误码）。 */
  code: string
  /** 明细码（failure_detail_code）。 */
  detailCode: string
  /** 推断/核对后的失败阶段（trace stage 原始标识，由组件本地化）。 */
  stage: string
  /** 证据清单（只列出非空项）。 */
  facts: DiagnosisFact[]
  /** 是否拿到了链路数据（组件据此决定是否提示「本视图未加载链路」）。 */
  traceLoaded: boolean
}

// ── 错误码词表（写入侧逐条核对；未列出的码走 unknown，不硬猜）───────────────

const UPSTREAM_CREDENTIAL_CODES = new Set([
  'upstream_credential_invalid',
  'upstream_credential_revoked',
  'upstream_quota_permanent',
  'upstream_quota_periodic',
  'quota_permanent',
  'quota_periodic',
  'auth_revoked',
])

const ROUTING_CODES = new Set([
  'no_candidate',
  'no_candidates',
  'invalid_model',
  'model_not_routable',
  'model_forbidden_after_auto',
  'modality_mismatch',
  'executor_unavailable',
  'auto_route_decider_failed',
])

const BUDGET_CODES = new Set([
  'budget_exhausted',
  'insufficient_credits',
  'budget_unavailable',
  'tenant_budget_exceeded',
  'tenant_budget_unavailable',
  'team_budget_exceeded',
  'billing_insufficient_balance',
  'insufficient_quota',
])

const AUTH_CODES = new Set([
  'missing_key',
  'invalid_key',
  'auth_unavailable',
  'auth_error',
  'authentication_required',
])

const REQUEST_INVALID_CODES = new Set([
  'body_read_error',
  'body_too_large',
  'json_parse_error',
  'invalid_json',
  'missing_model',
  'missing_max_tokens',
  'conversion_error',
  'chat_to_anthropic_conversion_error',
  'unsupported_feature',
  'request_rejected',
  'single_message_too_large',
  'request_read_failed',
  'invalid_request',
  'unsupported_param',
  'model_deprecated',
  'method_not_allowed',
])

const CONTEXT_LIMIT_CODES = new Set([
  'context_length_exceeded',
  'context_budget_exceeded',
  'context_limit_exceeded',
  'upstream_context_loss',
  'prompt_tokens_body_mismatch',
])

const POLICY_CODES = new Set([
  'policy_violation',
  'model_forbidden',
  'content_filter',
  'prompt_injection_blocked',
  'sanitize_error',
  'output_policy_blocked',
  'session_audit_block',
  'session_audit_pending_approval',
  'approval_required',
  'external_hook_block',
  'blocked',
])

const SESSION_CODES = new Set([
  'session_forbidden',
  'session_unavailable',
  'session_error',
  'session_archive_unavailable',
  'session_crosstalk',
])

const CLIENT_CANCEL_CODES = new Set([
  'client_cancel',
  'client_disconnected',
  'canceled',
  'request_canceled',
  'routing_client_canceled',
  'client_timeout',
])

const UPSTREAM_CODES = new Set([
  'provider_error',
  'transient',
  'timeout',
  'stream_error',
  'stream_timeout',
  'first_byte_timeout',
  'eof_without_done',
  'eof_mid_tool_call',
  'no_deltas',
  'invalid_first_chunk',
  'empty_response',
  'openai_empty_response',
  'empty_upstream_response',
  'upstream_error',
  'upstream_5xx',
  'upstream_4xx',
  'upstream_timeout',
  'upstream_overloaded',
  'upstream_rate_limit',
  'upstream_connection_error',
  'upstream_status_5xx',
  'provider_circuit_open',
  'circuit_open',
  'connection_reset',
  'hangup',
  'write_failed',
  'model_unavailable',
  'model_not_found',
  'no_available_channel',
  'stream_interrupted',
])

const GATEWAY_CODES = new Set([
  'gateway_survival_fail_closed',
  'gateway_survival_fail_terminal',
  'gateway_survival_resume_blocked',
  'internal_panic',
  'internal_error',
])

/** 限流族（已由 RequestRateLimitPanel 负责）的码：本模块不应接手。 */
const RATE_LIMIT_FAMILY_CODES = new Set([
  'rate_limit_exceeded',
  'tpm_limit_exceeded',
  'concurrent_limit_exceeded',
  'key_throttled',
  'loop_guard_repeat',
  'loop_guard_terminated',
  'loop_guard_backoff',
  'ingress_capacity_exceeded',
  'rate_limit',
  'concurrent',
  'limiter_unavailable',
])

function normalizeCode(v: unknown): string {
  return typeof v === 'string' ? v.trim() : ''
}

function categorize(code: string, detail: string): DiagnosisCategory {
  // 先主码、后明细码；明细码用于主码缺失，或明细码本身更具体的情况。
  for (const c of [code, detail]) {
    if (!c) continue
    if (UPSTREAM_CREDENTIAL_CODES.has(c)) return 'upstreamCredential'
    if (ROUTING_CODES.has(c)) return 'routing'
    if (BUDGET_CODES.has(c)) return 'budget'
    if (AUTH_CODES.has(c)) return 'auth'
    if (REQUEST_INVALID_CODES.has(c)) return 'requestInvalid'
    if (CONTEXT_LIMIT_CODES.has(c)) return 'contextLimit'
    if (POLICY_CODES.has(c)) return 'policy'
    if (SESSION_CODES.has(c)) return 'session'
    if (CLIENT_CANCEL_CODES.has(c)) return 'clientCancel'
    if (UPSTREAM_CODES.has(c)) return 'upstream'
    if (GATEWAY_CODES.has(c)) return 'gateway'
  }
  // 主码缺失时的明细码线索：no_candidate + upstream_quota_exhausted / provider_disabled
  if (detail === 'upstream_quota_exhausted' || detail === 'provider_disabled') return 'routing'
  if (detail === 'invalid_model') return 'requestInvalid'
  return 'unknown'
}

const CATEGORY_DEFAULT_STAGE: Record<DiagnosisCategory, string> = {
  upstream: 'upstream_request',
  upstreamCredential: 'upstream_request',
  routing: 'route_resolve',
  budget: 'request_complete',
  auth: 'authenticate',
  requestInvalid: 'body_parse',
  contextLimit: 'upstream_request',
  policy: 'request_complete',
  session: 'session_lookup',
  clientCancel: 'request_complete',
  gateway: 'request_complete',
  unknown: 'request_complete',
}

function eventsOf(trace: RequestTrace | null | undefined): TraceEvent[] {
  const events = trace?.events
  return Array.isArray(events) ? events.filter(Boolean) : []
}

function detailsOf(ev: TraceEvent | undefined | null): Record<string, unknown> {
  if (!ev || !ev.details || typeof ev.details !== 'object') return {}
  return ev.details as Record<string, unknown>
}

function readInt(v: unknown): number | null {
  if (typeof v === 'number' && Number.isFinite(v)) return Math.trunc(v)
  if (typeof v === 'string' && v.trim() !== '') {
    const n = Number(v)
    if (Number.isFinite(n)) return Math.trunc(n)
  }
  return null
}

function readStr(v: unknown): string {
  return typeof v === 'string' ? v.trim() : ''
}

function clip(text: string, max = 180): string {
  if (text.length <= max) return text
  return `${text.slice(0, max)}…`
}

/**
 * resolveFailedStage 推断失败阶段。
 *
 * 证据优先级：
 *   ① 链路里**非 request_complete** 的失败/超时事件（最接近事实的阶段）
 *   ② trace.failed_at_stage / request_complete.details.failed_stage
 *      —— 但要防旧数据的错归因：若它指向 rate_limit_check、而链路里没有被拒的
 *      rate_limit_check 事件（旧 classify 会把上游 429 错归到这里，闸事件本身
 *      passed=true），则不采信，落 ③ 按类别给默认。
 *   ③ 按失败类别给默认阶段（不猜一个不存在的阶段）。
 */
export function resolveFailedStage(
  category: DiagnosisCategory,
  trace: RequestTrace | null | undefined,
): string {
  const events = eventsOf(trace)
  const failedEvent = [...events].reverse().find((ev) => {
    if (ev.status !== 'failed' && ev.status !== 'timeout') return false
    return ev.stage !== 'request_complete'
  })
  if (failedEvent?.stage) return failedEvent.stage

  let claimed = ''
  const complete = events.find((ev) => ev.stage === 'request_complete')
  const completeStage = readStr(detailsOf(complete).failed_stage)
  if (trace?.failed_at_stage) claimed = String(trace.failed_at_stage)
  if (!claimed && completeStage) claimed = completeStage

  if (claimed) {
    if (claimed === 'rate_limit_check') {
      // 只有真的被限流闸拒过才采信 rate_limit_check；否则是旧 classify 的错归因。
      if (findBlockedRateLimitEvent(trace)) return claimed
    } else {
      return claimed
    }
  }
  return CATEGORY_DEFAULT_STAGE[category]
}

function isErrorState(log: RequestLogDetail): boolean {
  const status = (log.request_status || '').trim()
  if (status === 'success' || status === 'in_progress') return false
  if (log.success === true) return false
  return (
    status === 'failure'
    || status === 'rate_limited'
    || log.success === false
    || Boolean(normalizeCode(log.error_kind))
    || Boolean(normalizeCode(log.failure_detail_code))
  )
}

/**
 * buildRequestDiagnosis 生成诊断说明；不该显示时返回 null。
 *
 * 返回 null 的情形：
 *   · log 缺失 / 请求成功或在途
 *   · 属于限流族（含被拒的 rate_limit_check 事件或限流码家族）——由限流卡负责
 */
export function buildRequestDiagnosis(
  log: RequestLogDetail | null | undefined,
  trace?: RequestTrace | null,
): RequestDiagnosis | null {
  if (!log || !isErrorState(log)) return null

  const errorKind = normalizeCode(log.error_kind)
  const detailCode = normalizeCode(log.failure_detail_code)
  const traceEvents = eventsOf(trace)

  // 限流族 → 交给限流卡（九类成因专用文案）；这里避免重复/冲突说明。
  if (
    isRateLimited({
      requestStatus: log.request_status,
      errorKind,
      failureDetailCode: detailCode,
      trace,
    })
  ) {
    return null
  }

  // 链路失败事件里的**结构化**错误码（账本缺码时兜底）。
  // 只认 error_kind 字段：ev.error / error_summary 是自由文本摘要，不是错误码，
  // 不能塞进 code 参与分类（否则会把整段错误消息当码展示）。
  const failedEvents = traceEvents.filter((ev) => ev.status === 'failed' || ev.status === 'timeout')
  let traceCode = ''
  for (const ev of failedEvents) {
    const candidate = readStr(detailsOf(ev).error_kind)
    if (candidate && !traceCode) traceCode = candidate
  }

  const code = errorKind || detailCode || traceCode

  const category = categorize(errorKind || traceCode, detailCode)
  const stage = resolveFailedStage(category, trace)

  // ── 证据提取 ───────────────────────────────────────────────────────────
  const facts: DiagnosisFact[] = []
  if (errorKind) facts.push({ key: 'errorKind', value: errorKind })
  if (detailCode) facts.push({ key: 'detailCode', value: detailCode })
  const ledgerStage = normalizeCode(log.failure_stage)
  if (ledgerStage) facts.push({ key: 'failureStage', value: ledgerStage })
  facts.push({ key: 'failedStage', value: stage })

  // 上游 HTTP 状态：链路失败事件 details.http_status > request_complete
  // details.upstream_status > 路由尝试里的最后一次 http_status。
  let httpStatus: number | null = null
  for (const ev of failedEvents) {
    const s = readInt(detailsOf(ev).http_status)
    if (s != null && s > 0) httpStatus = s
  }
  if (httpStatus == null) {
    const complete = traceEvents.find((ev) => ev.stage === 'request_complete')
    const s = readInt(detailsOf(complete).upstream_status)
    if (s != null && s > 0) httpStatus = s
  }
  const attempts = Array.isArray(log.routing_attempts?.attempts)
    ? log.routing_attempts.attempts
    : []
  if (httpStatus == null) {
    for (const a of attempts) {
      const s = readInt(a.http_status)
      if (s != null && s > 0) httpStatus = s
    }
  }
  if (httpStatus != null) facts.push({ key: 'httpStatus', value: String(httpStatus) })

  // 尝试次数：路由尝试列表长度优先，其次链路事件的 tried。
  let tried: number | null = null
  if (attempts.length > 0) tried = attempts.length
  for (const ev of traceEvents) {
    const t = readInt(detailsOf(ev).tried)
    if (t != null && t > 0) tried = Math.max(tried ?? 0, t)
  }
  if (tried != null && tried > 0) facts.push({ key: 'attempts', value: String(tried) })

  // 最近一次尝试错误 / 链路错误摘要（截断展示，原样来自已有字段）
  const lastAttemptErr = [...attempts].reverse().map((a) => readStr(a.error_message)).find(Boolean) || ''
  if (lastAttemptErr) facts.push({ key: 'attemptError', value: clip(lastAttemptErr) })

  let traceErr = ''
  for (const ev of [...failedEvents].reverse()) {
    const d = detailsOf(ev)
    const candidate = readStr(d.error_summary) || readStr(ev.error) || readStr(d.error)
    if (candidate) {
      traceErr = candidate
      break
    }
  }
  if (!traceErr) {
    const complete = traceEvents.find((ev) => ev.stage === 'request_complete')
    const candidate = readStr(detailsOf(complete).error_summary) || readStr(complete?.error)
    if (candidate) traceErr = candidate
  }
  if (traceErr) facts.push({ key: 'traceError', value: clip(traceErr) })

  return {
    category,
    code: code || '—',
    detailCode,
    stage,
    facts,
    traceLoaded: trace != null,
  }
}

/**
 * formatTraceDetailValue 把 trace 事件 details 的某个值转成可读文本。
 * 对象/数组走 JSON.stringify 并截断，避免详情展开撑爆布局。
 */
export function formatTraceDetailValue(value: unknown, max = 240): string {
  if (value == null) return '—'
  if (typeof value === 'string') return clip(value, max)
  if (typeof value === 'number' || typeof value === 'boolean') return String(value)
  try {
    return clip(JSON.stringify(value), max)
  } catch {
    return String(value)
  }
}

/** diagnosisCategoryLabelKey — 类别标签的 i18n key 后缀（白名单式，便于扫描）。 */
export const DIAGNOSIS_CATEGORIES: readonly DiagnosisCategory[] = [
  'upstream',
  'upstreamCredential',
  'routing',
  'budget',
  'auth',
  'requestInvalid',
  'contextLimit',
  'policy',
  'session',
  'clientCancel',
  'gateway',
  'unknown',
]

/** 判断码是否属于限流族（供测试/兜底口径复用）。 */
export function isRateLimitFamilyCode(code: string): boolean {
  return RATE_LIMIT_FAMILY_CODES.has(code.trim())
}
