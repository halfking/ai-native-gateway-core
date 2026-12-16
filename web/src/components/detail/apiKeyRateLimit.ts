// apiKeyRateLimit.ts — 请求详情页「API Key / 限流」判定的纯函数层。
//
// 为什么单独成文件（而不是塞进 .vue）：
//   ① 判定口径（哪一道闸被命中、这条请求算不算「被限流」）需要**可单测**，
//      组件里写就只能在 jsdom 里绕远路测；
//   ② 概览页（RequestOverviewPanel）与流程 Trace 页签（FlowTimingPanel）
//      两处都要用同一套判定 ⇒ 口径只能有一份。
//
// 数据来源与优先级（每条都写死在这里，避免两个页面各判各的）：
//   · 链路事件 details.reason ＝ 限流闸内部成因码（最高优先级，最精确）：
//       rpm_limit / tpm_limit / queue_full / queue_budget_exceeded /
//       bucket_timeout / admission_error（见 domains/streaming/rate_limit.go）
//   · 请求账本 failure_detail_code ＝ gw_tpm_exceeded / gw_rpm_exceeded
//     （见 domains/streaming/rate_limit.go#rateLimitDetailCode）
//   · 请求账本 error_kind ＝ rate_limit_exceeded / tpm_limit_exceeded /
//     concurrent_limit_exceeded / key_throttled
//   · 请求账本 request_status ＝ rate_limited
//
// ★ 落库时序提醒：reason 字段是 2026-12-16 才补进 trace 事件的 ⇒
//   **早于该版本的链路行没有 reason** ⇒ 判定必须逐级降级（reason →
//   failure_detail_code → error_kind → unknown），不能因为缺 reason 就
//   判成「不是限流」。

import type { RequestTrace, TraceEvent } from '../../api/trace'

/** 命中的限流闸。 */
export type RateLimitGate = 'rpm' | 'tpm' | 'queue' | 'concurrent' | 'unknown'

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
 * isRateLimited 判断这条请求是否被 API Key 限流闸拒绝。
 *
 * 命中口径（任一成立即为真）：
 *   ① 链路里有**被拒**的 rate_limit_check 事件（最直接）；
 *   ② 请求账本 request_status = 'rate_limited'（后端 v2 投影口径）；
 *   ③ error_kind ∈ {rate_limit_exceeded, tpm_limit_exceeded,
 *      concurrent_limit_exceeded, key_throttled}；
 *   ④ failure_detail_code ∈ {gw_rpm_exceeded, gw_tpm_exceeded}。
 *
 * ★ 注意 ②③④ 是**请求账本口径**，它们可能来自**上游 429**（上游供应商自己
 *   限流）而非本 Key 的限流闸 ⇒ 所以本函数只回答「这条请求与限流有关吗」，
 *   「是不是本 Key 的闸拒的」由 resolveRateLimitGate + 链路事件一起判。
 */
export function isRateLimited(signal: RateLimitSignal): boolean {
  if (findBlockedRateLimitEvent(signal.trace)) return true
  if ((signal.requestStatus || '').trim() === 'rate_limited') return true
  const ek = (signal.errorKind || '').trim()
  if (
    ek === 'rate_limit_exceeded' ||
    ek === 'tpm_limit_exceeded' ||
    ek === 'concurrent_limit_exceeded' ||
    ek === 'key_throttled'
  ) {
    return true
  }
  const dc = (signal.failureDetailCode || '').trim()
  if (dc === 'gw_rpm_exceeded' || dc === 'gw_tpm_exceeded') return true
  return false
}

/**
 * resolveRateLimitGate 判定命中的到底是哪一道闸。
 *
 * 降级链：trace details.reason → failure_detail_code → error_kind → unknown。
 * 「unknown」不是失败，而是**如实说不知道**（例如链路事件早于 reason 字段
 * 上线、且账本口径只给了通用 rate_limit_exceeded）。
 */
export function resolveRateLimitGate(input: {
  event?: TraceEvent | null
  failureDetailCode?: string | null
  errorKind?: string | null
}): RateLimitGate {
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
    default:
      break
  }

  const detail = (input.failureDetailCode || '').trim()
  if (detail.includes('tpm')) return 'tpm'
  if (detail.includes('rpm')) return 'rpm'

  const ek = (input.errorKind || '').trim()
  if (ek === 'tpm_limit_exceeded') return 'tpm'
  if (ek === 'concurrent_limit_exceeded') return 'concurrent'
  if (ek === 'rate_limit_exceeded') return 'rpm'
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
