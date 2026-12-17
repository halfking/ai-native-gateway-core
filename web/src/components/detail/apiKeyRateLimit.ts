// apiKeyRateLimit.ts — 请求详情页「API Key / 限流」判定的纯函数层。
//
// 为什么单独成文件（而不是塞进 .vue）：
//   ① 判定口径（命中的是哪一类成因、这条请求算不算「被限流」）需要**可单测**，
//      组件里写就只能在 jsdom 里绕远路测；
//   ② 概览页（RequestOverviewPanel）与流程 Trace 页签（FlowTimingPanel）
//      两处都要用同一套判定 ⇒ 口径只能有一份。
//
// ★★★ 成因分类的完整来源清单（2026-12-16 全量核实）★★★
//
// 本轮核实方式：**写入侧逐条读过 + HTTP 状态码逐条核对**（不是只按前端拿到的
// 码反推），核实口径与结论固化在下面这段注释里 ⇒ 改判定前先看它。
//
// ── 账本标签 request_status='rate_limited' 的投影口径 ──────────────────────
// （db/request_logs_view_schema.go 的 sessionRequestStatusExpr / 824 迁移；
//   890 起 v1 族退役，canonical 视图只剩会话腿 ⇒ 这就是权威口径）
//
//	WHEN t.success IS NULL THEN NULL
//	WHEN t.success         THEN 'success'
//	WHEN t.error_kind IN ('rate_limit_exceeded','key_throttled') THEN 'rate_limited'
//	WHEN t.status_code = 429 THEN 'rate_limited'
//	ELSE 'failure'
//
// ★★ 最关键的一条：**`status_code = 429` 这条臂把语义完全不同的三类拒绝
//   一并塞进了同一个标签** —— 后端自己在 handler.go:3096 的注释里就写着
//   「loop guard 的 429 **不是限速**……用户明明用着不限速的 key，却被告知
//   『供应商限速』」（handler.go:3107 的 writeErrorJSON(..., 429, ...)）。
//   ⇒ 标签本身**回答不了**「是不是这把 Key 被限了」⇒ 前端必须逐类归因。
//
// ── 与限流这一族相关的全部成因（写入侧逐条核对，附 HTTP 状态码）──────────
//
//	① key RPM 闸      429  error_kind=rate_limit_exceeded  detail=gw_rpm_exceeded
//	                   ⇒ 有 rate_limit_check 事件（reason=rpm_limit）
//	                   （chat / responses / messages 三面 + embeddings / audio /
//	                     images 模态面，全部走 checkGatewayRateLimit）
//	② key TPM 闸      429  error_kind=rate_limit_exceeded  detail=gw_tpm_exceeded
//	                   ⇒ 有事件（reason=tpm_limit）
//	③ RPM 闸的排队面  429  error_kind=rate_limit_exceeded  detail=gw_rpm_exceeded
//	                   ⇒ 有事件（reason=queue_full / queue_budget_exceeded /
//	                     bucket_timeout）
//	                   ★ 与 ① **共用同一个明细码**（rateLimitDetailCode 只把
//	                     tpm_limit 分流出去）⇒ 只有链路 reason 能把 ①③ 区分开
//	④ Key 整把限速    429  error_kind=key_throttled       detail=gw_key_throttled
//	                   ⇒ 无事件（handler.go:2245，鉴权之后、限额闸之前）
//	⑤ 会话 loop guard 429  error_kind=loop_guard_repeat / loop_guard_terminated /
//	                     loop_guard_backoff ⇒ 无事件 ⇒ **不是限额闸**
//	⑥ 入口容量闸      429  error_kind=ingress_capacity_exceeded ⇒ 无事件
//	                   ⇒ 是**进程自身**容量，不是 Key 限额
//	⑦ 上游供应商 429  429  error_kind=rate_limit / concurrent ⇒ 无本闸事件
//	                   ⇒ 是**供应商侧**限速，不是本 Key 的闸
//	⑧ key 并发闸      429  error_kind=rate_limit_exceeded（客户端侧）
//	                   ⇒ **不写 request_logs 行** —— 闸在 telemetry 之前拦，
//	                     后端自己的注释写明「拒绝零可观测（无 request_logs 行、
//	                     无日志、无指标）」（key_concurrent_gate.go:18）
//	                     ⇒ 详情页看不到这条请求（既有可观测面缺口，登记不代改）
//	⑨ 租户/团队月预算超限 429 error_kind=tenant_budget_exceeded /
//	                     team_budget_exceeded（handler.go:1994 / :2724 /
//	                     responses.go:410 / messages.go:366 / audio_service.go:1490）
//	                   ⇒ **网关用 429 拒绝** ⇒ 落进同一个 rate_limited 标签
//	                   ⇒ 但它**根本不是限流**（是预算/额度耗尽）⇒ 必须单独归因
//	⑩ Key/账户侧预算与额度 402 error_kind=budget_exhausted / insufficient_credits /
//	                     billing_insufficient_balance ⇒ request_status='failure'
//	                     ⇒ **不属于**限流，本卡不触发
//
// ★★ 本轮修正的一处**旧结论**：⑩ 之前被写成「预算类一律 failure ⇒ 不触发」，
//    但⑨ 的租户/团队月预算用的是 **HTTP 429**（不是 402）⇒ 同样落进
//    rate_limited 标签 ⇒ 若不单独归因，运维会去调一把根本没被限的 Key 的限额。
//
// ── 链路段能拿到的闸类型（reason）词表 ────────────────────────────────────
// domains/streaming/rate_limit.go 的 outcome.Reason 取值**只有**这六个：
//   rpm_limit / tpm_limit / queue_full / queue_budget_exceeded /
//   bucket_timeout / admission_error
// ⇒ 没有「并发闸」的 reason（并发闸压根不产生链路事件，见 ⑧）；
// ⇒ admission_error 是准入异常，**不能**冒充某一道闸 ⇒ 判 unknown。
//
// ⇒ 由此得出两条硬纪律：
//   ① **error_kind='rate_limit_exceeded' 不等于「RPM 闸」**：它由 ①②③⑧ 共用，
//      只有 detail code（gw_tpm_exceeded / gw_rpm_exceeded）与链路 reason
//      才能把 ①②③ 与 ⑧ 区分开；缺证据时不能默认说「命中 RPM 闸」。
//   ② **凡是 rate_limited 都可能是「不是限额闸」**（④⑤⑥⑦⑨）⇒ 分类与文案必须
//      逐类给出，否则运维会去调一把根本没被限的 Key 的限额。
//
// 证据优先级（每条都写死在这里，避免两个页面各判各的）：
//   · 链路事件 details.reason（最高优先级，最精确）：rpm_limit / tpm_limit /
//     queue_full / queue_budget_exceeded / bucket_timeout / admission_error
//   · 请求账本 failure_detail_code：gw_rpm_exceeded / gw_tpm_exceeded /
//     gw_concurrent_exceeded / gw_key_throttled（gw_ 前缀＝网关侧成因）
//     ★ gw_rpm_exceeded 同时覆盖 ① 与 ③ ⇒ 只有它时**不能**断言是哪一种
//   · 请求账本 error_kind：rate_limit_exceeded / key_throttled /
//     loop_guard_* / ingress_capacity_exceeded / rate_limit / concurrent /
//     tenant_budget_exceeded / team_budget_exceeded
//   · 请求账本 request_status：rate_limited（兜底，说明「与限流有关」）
//
// ★ 落库时序提醒：reason 字段是 2026-12-16 才补进 trace 事件的 ⇒
//   **早于该版本的链路行没有 reason** ⇒ 判定必须逐级降级（reason →
//   failure_detail_code → error_kind → unknown），不能因为缺 reason 就
//   判成「不是限流」。

import type { RequestTrace, TraceEvent } from '../../api/trace'

/**
 * 限流成因分类。
 *
 * ★ 命名与 i18n 文案一一对应（requestDetail.rateLimit.gates.*）。
 * ★ 「cause」而不是「gate」：其中有五类（key-throttled / session-loop /
 *   ingress / upstream / budget）**根本不是限额闸**，用 gate 会把「上游 429」说成
 *   「本 Key 的闸」⇒ 归因错误 ⇒ 处置方向错。
 */
export type RateLimitCause =
  | 'rpm' // key 请求数闸
  | 'tpm' // key token 预算闸
  | 'queue' // key 请求数闸的排队面（分钟桶满 / 排队预算不足）
  | 'concurrent' // key 并发闸
  | 'key-throttled' // 该 Key 整把被限速（status='throttled'）
  | 'session-loop' // 会话 loop guard（同一轮无进展重复 ⇒ 拒绝）
  | 'ingress' // 入口容量闸（进程自身容量，不是 Key 限额）
  | 'upstream' // 上游供应商 429（供应商侧限速）
  | 'budget' // 预算/额度闸（租户或团队月预算超限 ⇒ HTTP 429 ⇒ 不是限流）
  | 'limiter-unavailable' // 限流后端（Redis）不可用 ⇒ 闸 fail-closed 拒绝
  | 'unknown' // 判不出

/** 限流闸事件在链路里的阶段名（后端 internal/trace.StageRateLimit）。 */
export const RATE_LIMIT_STAGE = 'rate_limit_check'

/** 请求账本 + 链路事件合起来的限流信号。 */
export interface RateLimitSignal {
  requestStatus?: string | null
  errorKind?: string | null
  failureDetailCode?: string | null
  trace?: RequestTrace | null
}

/** 拒绝时刻的限流快照（全部来自链路事件 details，可缺项）。 */
export interface RateLimitSnapshot {
  limit: number | null
  remaining: number | null
  resetSec: number | null
  reason: string | null
  passed: boolean | null
  apiKeyId: number | null
}

function num(value: unknown): number | null {
  if (typeof value === 'number' && Number.isFinite(value)) return value
  if (typeof value === 'string' && value.trim() !== '') {
    const n = Number(value)
    if (Number.isFinite(n)) return n
  }
  return null
}

function str(value: unknown): string | null {
  if (typeof value === 'string' && value.trim() !== '') return value.trim()
  return null
}

function bool(value: unknown): boolean | null {
  if (typeof value === 'boolean') return value
  if (value === 'true') return true
  if (value === 'false') return false
  return null
}

/**
 * findRateLimitEvent 找出链路里的限流闸事件（不限成败）。
 *
 * 认两种形状：stage 字段（后端 internal/trace.Stage）与 stage_name 字段
 * （后端填的 i18n key「trace.stage.rate_limit_check」）。两者都认，
 * 否则后端哪天只填其中一个，这里就会静默失配。
 */
export function findRateLimitEvent(trace?: RequestTrace | null): TraceEvent | null {
  const events = trace?.events
  if (!Array.isArray(events)) return null
  for (const ev of events) {
    if (!ev) continue
    if (ev.stage === RATE_LIMIT_STAGE) return ev
    if (ev.stage_name === `trace.stage.${RATE_LIMIT_STAGE}`) return ev
  }
  return null
}

/**
 * findBlockedRateLimitEvent 找出**被拒**的限流闸事件。
 *
 * 判定：status === 'failed'（终态失败）**或** details.passed === false
 * （闸自身判定未通过）。两者取或 ⇒ 后端任一改法都不会让这张卡消失。
 */
export function findBlockedRateLimitEvent(trace?: RequestTrace | null): TraceEvent | null {
  const ev = findRateLimitEvent(trace)
  if (!ev) return null
  const details = (ev.details ?? {}) as Record<string, unknown>
  const passed = bool(details.passed)
  if (ev.status === 'failed' || passed === false) return ev
  return null
}

/** readRateLimitSnapshot 从链路事件的 details 里读限流快照。 */
export function readRateLimitSnapshot(event?: TraceEvent | null): RateLimitSnapshot | null {
  if (!event) return null
  const details = (event.details ?? {}) as Record<string, unknown>
  return {
    limit: num(details.limit),
    remaining: num(details.remaining),
    resetSec: num(details.reset_sec),
    reason: str(details.reason),
    passed: bool(details.passed),
    apiKeyId: num(details.api_key_id),
  }
}

/**
 * 账本侧「与限流有关」的 error_kind 家族。
 *
 * ★ 为什么要按**码**判而不是只看 request_status：
 *   request_status 是**投影列**（824 迁移的 CASE 表达式），它把
 *   「status_code=429」也算成 rate_limited ⇒ 与 error_kind 不同步；
 *   而 error_kind 是**写入侧的真值**（每个拒绝点自己写的码）。
 *   两条腿（v1 request_logs 行 / session_turns 投影行）在这类行上可能给出
 *   不同的 request_status ⇒ 只看 status 会漏判。
 */
const RATE_LIMIT_ERROR_KINDS = new Set([
  'rate_limit_exceeded', // ①②③⑧：key RPM/TPM/排队闸（与并发闸共用）
  'tpm_limit_exceeded', // key TPM 闸
  'concurrent_limit_exceeded', // key 并发闸
  'key_throttled', // ④：Key 整把被限速
  'loop_guard_repeat', // ⑤：会话 loop guard
  'loop_guard_terminated',
  'loop_guard_backoff',
  'ingress_capacity_exceeded', // ⑥：入口容量闸
  'rate_limit', // ⑦：上游供应商 429
  'concurrent', // ⑦：上游 429/503
  'upstream_rate_limit',
  'limiter_unavailable', // ⑩：限流后端（Redis）不可用 ⇒ 闸 fail-closed 拒绝
  'tenant_budget_exceeded', // ⑨：租户月预算超限（**HTTP 429** ⇒ 也落进限流标签）
  'team_budget_exceeded', // ⑨：团队月预算超限（**HTTP 429** ⇒ 也落进限流标签）
])

/**
 * isRateLimited 判断这条请求是否与「限流」有关。
 *
 * 命中口径（任一成立即为真）：
 *   ① 链路里有**被拒**的 rate_limit_check 事件（最直接）；
 *   ② 请求账本 error_kind ∈ 限流码家族（写入侧真值，见 RATE_LIMIT_ERROR_KINDS）；
 *   ③ 请求账本 failure_detail_code ∈ {gw_rpm_exceeded, gw_tpm_exceeded,
 *      gw_concurrent_exceeded, gw_key_throttled}（网关侧成因，明细码带 gw_ 前缀）；
 *   ④ 请求账本 request_status = 'rate_limited'（投影列兜底）。
 *
 * ★ 本函数只回答「与限流有关吗」；「命中的是哪一类成因」由
 *   resolveRateLimitCause 判（要靠链路 reason / 明细码 / error_kind 逐级降级）。
 *   ★ ②③④ 里都可能是**不是限额闸**的成因（上游 429 / loop guard / 入口容量）
 *   ⇒ 卡片文案必须逐类区分，不能一律说成「被本 Key 的限流闸拒绝」。
 */
export function isRateLimited(signal: RateLimitSignal): boolean {
  if (findBlockedRateLimitEvent(signal.trace)) return true
  const ek = (signal.errorKind || '').trim()
  if (RATE_LIMIT_ERROR_KINDS.has(ek)) return true
  const dc = (signal.failureDetailCode || '').trim()
  if (
    dc === 'gw_rpm_exceeded' ||
    dc === 'gw_tpm_exceeded' ||
    dc === 'gw_concurrent_exceeded' ||
    dc === 'gw_key_throttled' ||
    // ★ P0-1：降级拒绝的明细码（闸 fail-closed ⇒ 不是配额问题）。
    dc === 'gw_limiter_unavailable'
  ) {
    return true
  }
  if ((signal.requestStatus || '').trim() === 'rate_limited') {
    // ★ 2026-12-17 审计修正：`request_status='rate_limited'` 是**投影列**——
    //   任何 429 响应都会落进这个标签（824 迁移的 status_code=429 臂）。
    //   典型误报：no_candidate 因上游额度耗尽返回 429 ⇒ 245 生产 7 天有
    //   9,909 行被记成 rate_limited，但它们**不是限流**，而是路由零候选
    //   （见 RequestDiagnosisPanel 的 routing 诊断）。写入侧 error_kind 是
    //   真值：只要它非空且不在限流码家族里，就不把这条请求当限流。
    if (ek !== '') return false
    return true
  }
  return false
}

/**
 * resolveRateLimitCause 判定命中的是**哪一类成因**。
 *
 * 降级链（证据强度从高到低）：
 *   ① trace details.reason —— 只有 key 限额闸会写这个事件 ⇒ 最精确
 *      （rpm_limit / tpm_limit / queue_* / admission_error）
 *   ② failure_detail_code —— 带 gw_ 前缀的是网关侧成因；不带的是上游侧
 *      （'rate_limit' / 'concurrent' ⇒ 上游 429）
 *   ③ error_kind —— 写入侧真值
 *   ④ unknown —— **如实说不知道**，不猜
 *
 * ★ ②③ 的关键区分（写错就会把处置带偏）：
 *   · error_kind='rate_limit_exceeded' 有多个写入点（key RPM/TPM/排队闸、
 *     key 并发闸），**只有** detail code（gw_rpm_exceeded / gw_tpm_exceeded）
 *     与链路 reason 能把它们分开 ⇒ 缺这些证据时判 'unknown'，**不默认 rpm**。
 *   · error_kind='rate_limit' / 'concurrent'（无 gw_ 前缀的明细码）是
 *     **上游供应商**的 429 ⇒ 成因是 'upstream'，**不是**本 Key 的闸。
 *   · ★ 明细码 gw_rpm_exceeded **同时覆盖**「命中 RPM 上限」与「这道闸的
 *     排队准入面」（后端 rateLimitDetailCode 只把 tpm_limit 分流出去）⇒
 *     只有明细码时判 'rpm'，但文案必须把「两者共用一个码」讲清楚 ⇒
 *     分析文案里带这一句（analysisRpm），不把「到底是哪一种」说死。
 */
export function resolveRateLimitCause(input: {
  event?: TraceEvent | null
  failureDetailCode?: string | null
  errorKind?: string | null
}): RateLimitCause {
  // ① 链路 reason（最精确）
  const reason = readRateLimitSnapshot(input.event)?.reason ?? ''
  switch (reason) {
    case 'rpm_limit':
      return 'rpm'
    case 'tpm_limit':
      return 'tpm'
    case 'queue_full':
    case 'queue_budget_exceeded':
    case 'bucket_timeout':
      return 'queue'
    case 'admission_error':
      return 'unknown'
    case 'limiter_unavailable':
      // 2026-12-16 P0-1: the limiter's backing store (Redis) is unusable
      // ⇒ the gate fails closed ⇒ this key was NOT over its quota.
      return 'limiter-unavailable'
    default:
      break
  }

  // ② 明细码（gw_ 前缀＝网关侧成因）
  const detail = (input.failureDetailCode || '').trim()
  if (detail === 'gw_tpm_exceeded') return 'tpm'
  if (detail === 'gw_rpm_exceeded') return 'rpm'
  if (detail === 'gw_concurrent_exceeded') return 'concurrent'
  if (detail === 'gw_key_throttled') return 'key-throttled'
  if (detail === 'gw_key_throttled') return 'key-throttled'
  // ★ P0-1：降级拒绝有自己的明细码 ⇒ 必须先于 gw_rpm_exceeded 判。
  if (detail === 'gw_limiter_unavailable') return 'limiter-unavailable'
  // 预算类明细码（团队/租户月预算超限：网关用 429 拒绝 ⇒ 也会落进限流标签）
  if (
    detail === 'team_budget_exceeded' ||
    detail === 'tenant_budget_exceeded' ||
    detail === 'gw_budget_exceeded'
  ) {
    return 'budget'
  }
  if (detail === 'rate_limit' || detail === 'concurrent') return 'upstream'

  // ③ error_kind（写入侧真值）
  const ek = (input.errorKind || '').trim()
  if (ek === 'tpm_limit_exceeded') return 'tpm'
  if (ek === 'concurrent_limit_exceeded') return 'concurrent'
  if (ek === 'key_throttled') return 'key-throttled'
  if (ek.startsWith('loop_guard')) return 'session-loop'
  if (ek === 'ingress_capacity_exceeded') return 'ingress'
  if (ek === 'ingress_capacity_exceeded') return 'ingress'
  if (ek === 'limiter_unavailable') return 'limiter-unavailable'
  if (ek === 'tenant_budget_exceeded' || ek === 'team_budget_exceeded') return 'budget'
  if (ek === 'rate_limit' || ek === 'concurrent' || ek === 'upstream_rate_limit') {
    return 'upstream'
  }
  // 'rate_limit_exceeded'：key RPM/TPM/排队闸**或** key 并发闸共用 ⇒ 缺
  // detail code 与链路 reason 时无法区分 ⇒ 如实判 unknown，不默认 rpm。
  if (ek === 'rate_limit_exceeded') return 'unknown'

  return 'unknown'
}

/**
 * describeLimit 把「限额列的取值」翻译成一句人话。
 *
 * 列语义（见 domains/authentication/verifier.go 的三个 getter）：
 *   · RPM      ：NULL = 落**档位默认**（tierDefaults）；0 = 显式不限；>0 = 帽值
 *   · TPM      ：NULL/0 = **不执法**；>0 = 帽值
 *   · 并发     ：NULL/0 = **不执法**（闸只执法显式列值）；>0 = 帽值
 */
export type LimitKind = 'rpm' | 'tpm' | 'concurrent'

export type LimitDisplay =
  | { kind: 'value'; value: number }
  | { kind: 'unlimited' }
  | { kind: 'tierDefault' }
  | { kind: 'unset' }
  | { kind: 'unknown' }

export function describeLimit(value: number | null | undefined, kind: LimitKind): LimitDisplay {
  if (value == null) {
    return kind === 'rpm' ? { kind: 'tierDefault' } : { kind: 'unset' }
  }
  if (!Number.isFinite(value)) return { kind: 'unknown' }
  if (value === 0) {
    return kind === 'rpm' ? { kind: 'unlimited' } : { kind: 'unset' }
  }
  if (value < 0) return { kind: 'unknown' }
  return { kind: 'value', value }
}
