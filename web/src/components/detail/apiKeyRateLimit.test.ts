// apiKeyRateLimit.test.ts — 限流判定口径的定点回归。
//
// 覆盖四类口径（每一类都有「会触发」与「不该触发」两侧）：
//   ① 链路事件定位：rate_limit_check 事件找得到 / 找不到；
//   ② 限流识别：账本口径（request_status / error_kind / failure_detail_code）
//      与链路口径的合取；
//   ③ 成因判定降级链：reason → failure_detail_code → error_kind → unknown；
//   ④ **九类成因各自的落点**（写入侧逐一核对过的清单，见 apiKeyRateLimit.ts
//      头注释）—— 重点是「不是限额闸」的那几类不能被误判成 RPM 闸。
import { describe, expect, it } from 'vitest'
import type { RequestTrace, TraceEvent } from '../../api/trace'
import {
  describeLimit,
  findBlockedRateLimitEvent,
  findRateLimitEvent,
  isRateLimited,
  readRateLimitSnapshot,
  resolveRateLimitCause,
} from './apiKeyRateLimit'

function event(partial: Partial<TraceEvent>): TraceEvent {
  return {
    seq: 1,
    stage: 'rate_limit_check',
    module: 'ratelimit',
    timestamp: '2026-12-16T10:00:00Z',
    duration_ms: 1,
    status: 'success',
    ...partial,
  }
}

function traceOf(events: TraceEvent[]): RequestTrace {
  return {
    request_id: 'req-1',
    events,
    final_status: 'failed',
    failed_at_stage: 'rate_limit_check',
    total_duration_ms: 5,
    source: 'postgres',
  }
}

describe('findRateLimitEvent', () => {
  it('按 stage 字段找到限流闸事件', () => {
    const ev = event({})
    expect(findRateLimitEvent(traceOf([ev]))).toBe(ev)
  })

  it('按 stage_name 字段（trace.stage.rate_limit_check）也能找到', () => {
    const ev = event({ stage: 'weird', stage_name: 'trace.stage.rate_limit_check' })
    expect(findRateLimitEvent(traceOf([ev]))).toBe(ev)
  })

  it('没有限流闸事件时返回 null', () => {
    expect(findRateLimitEvent(traceOf([event({ stage: 'upstream_request' })]))).toBeNull()
    expect(findRateLimitEvent(null)).toBeNull()
    expect(findRateLimitEvent({ ...traceOf([]), events: undefined as never })).toBeNull()
  })
})

describe('findBlockedRateLimitEvent', () => {
  it('status=failed 视为被拒', () => {
    const ev = event({ status: 'failed' })
    expect(findBlockedRateLimitEvent(traceOf([ev]))).toBe(ev)
  })

  it('details.passed=false 视为被拒（即便 status 不是 failed）', () => {
    const ev = event({ status: 'success', details: { passed: false } })
    expect(findBlockedRateLimitEvent(traceOf([ev]))).toBe(ev)
  })

  it('通过的闸不是被拒事件', () => {
    const ev = event({ status: 'success', details: { passed: true } })
    expect(findBlockedRateLimitEvent(traceOf([ev]))).toBeNull()
  })
})

describe('readRateLimitSnapshot', () => {
  it('读出 limit / remaining / reset_sec / reason / api_key_id', () => {
    const ev = event({
      status: 'failed',
      details: {
        passed: false,
        limit: 120,
        remaining: 0,
        reset_sec: 60,
        reason: 'tpm_limit',
        api_key_id: 42,
      },
    })
    expect(readRateLimitSnapshot(ev)).toEqual({
      limit: 120,
      remaining: 0,
      resetSec: 60,
      reason: 'tpm_limit',
      passed: false,
      apiKeyId: 42,
    })
  })

  it('缺字段时给出 null 而不是 0（0 与「没有」语义不同）', () => {
    const ev = event({ status: 'failed', details: {} })
    expect(readRateLimitSnapshot(ev)).toEqual({
      limit: null,
      remaining: null,
      resetSec: null,
      reason: null,
      passed: null,
      apiKeyId: null,
    })
  })
})

describe('isRateLimited', () => {
  it('链路里有被拒的限流闸事件 ⇒ 命中', () => {
    const trace = traceOf([event({ status: 'failed' })])
    expect(isRateLimited({ trace })).toBe(true)
  })

  it('账本口径：request_status=rate_limited ⇒ 命中', () => {
    expect(isRateLimited({ requestStatus: 'rate_limited' })).toBe(true)
  })

  it('账本口径：error_kind 落在限流码家族 ⇒ 命中（九类成因的码都在内）', () => {
    const kinds = [
      'rate_limit_exceeded', // ①②③⑧
      'tpm_limit_exceeded',
      'concurrent_limit_exceeded',
      'key_throttled', // ④
      'loop_guard_repeat', // ⑤
      'loop_guard_terminated',
      'loop_guard_backoff',
      'ingress_capacity_exceeded', // ⑥
      'rate_limit', // ⑦
      'concurrent',
      'upstream_rate_limit',
    ]
    for (const kind of kinds) {
      expect(isRateLimited({ errorKind: kind })).toBe(true)
    }
  })

  it('账本口径：failure_detail_code=gw_* ⇒ 命中', () => {
    expect(isRateLimited({ failureDetailCode: 'gw_tpm_exceeded' })).toBe(true)
    expect(isRateLimited({ failureDetailCode: 'gw_rpm_exceeded' })).toBe(true)
    expect(isRateLimited({ failureDetailCode: 'gw_concurrent_exceeded' })).toBe(true)
    expect(isRateLimited({ failureDetailCode: 'gw_key_throttled' })).toBe(true)
  })

  it('Key/账户侧预算与额度（HTTP 402）不是限流（request_status 投影成 failure）⇒ 不命中', () => {
    expect(isRateLimited({ errorKind: 'budget_exhausted' })).toBe(false)
    expect(isRateLimited({ errorKind: 'insufficient_credits' })).toBe(false)
    expect(isRateLimited({ errorKind: 'billing_insufficient_balance' })).toBe(false)
    expect(isRateLimited({ requestStatus: 'failure', errorKind: 'budget_exhausted' })).toBe(false)
  })

  it('★ 租户/团队月预算超限用的是 HTTP 429 ⇒ 也落进限流标签 ⇒ 必须命中', () => {
    // 预算闸用 429 拒绝（handler.go:1994 / :2724 / responses.go:410 /
    // messages.go:366 / audio_service.go:1490）⇒ 824 投影把它算成
    // request_status='rate_limited' ⇒ 卡片必须出现并说明「不是限流闸」。
    expect(isRateLimited({ errorKind: 'tenant_budget_exceeded' })).toBe(true)
    expect(isRateLimited({ errorKind: 'team_budget_exceeded' })).toBe(true)
    expect(isRateLimited({ requestStatus: 'rate_limited', errorKind: 'team_budget_exceeded' })).toBe(true)
  })

  it('★ 2026-12-17 审计：投影列 rate_limited + 非限流 error_kind ⇒ 不命中（交给通用诊断）', () => {
    // 824 投影把任何 status_code=429 都记成 rate_limited；no_candidate
    // 因上游额度耗尽返回 429（245 七天 9,909 行）不是限流。
    expect(
      isRateLimited({
        requestStatus: 'rate_limited',
        errorKind: 'no_candidate',
        failureDetailCode: 'upstream_quota_exhausted',
      }),
    ).toBe(false)
    expect(isRateLimited({ requestStatus: 'rate_limited', errorKind: 'provider_error' })).toBe(false)
    // error_kind 为空时仍按投影兜底（旧行无写入侧真值）。
    expect(isRateLimited({ requestStatus: 'rate_limited', errorKind: '' })).toBe(true)
  })

  it('与限流无关的请求 ⇒ 不命中', () => {
    expect(
      isRateLimited({
        requestStatus: 'success',
        errorKind: '',
        failureDetailCode: '',
        trace: traceOf([event({ status: 'success', details: { passed: true } })]),
      }),
    ).toBe(false)
  })
})

describe('resolveRateLimitCause', () => {
  // ① 链路 reason（最精确）
  it('reason=rpm_limit ⇒ rpm', () => {
    const ev = event({ status: 'failed', details: { reason: 'rpm_limit' } })
    expect(resolveRateLimitCause({ event: ev })).toBe('rpm')
  })

  it('reason=tpm_limit ⇒ tpm', () => {
    const ev = event({ status: 'failed', details: { reason: 'tpm_limit' } })
    expect(resolveRateLimitCause({ event: ev })).toBe('tpm')
  })

  it('排队类 reason（queue_full / queue_budget_exceeded / bucket_timeout）⇒ queue', () => {
    for (const reason of ['queue_full', 'queue_budget_exceeded', 'bucket_timeout']) {
      const ev = event({ status: 'failed', details: { reason } })
      expect(resolveRateLimitCause({ event: ev })).toBe('queue')
    }
  })

  it('reason=admission_error ⇒ unknown（准入异常不能冒充某一道闸）', () => {
    const ev = event({ status: 'failed', details: { reason: 'admission_error' } })
    expect(resolveRateLimitCause({ event: ev })).toBe('unknown')
  })

  it('reason 优先于账本口径', () => {
    const ev = event({ status: 'failed', details: { reason: 'tpm_limit' } })
    expect(
      resolveRateLimitCause({
        event: ev,
        failureDetailCode: 'gw_rpm_exceeded',
        errorKind: 'rate_limit_exceeded',
      }),
    ).toBe('tpm')
  })

  // ② 明细码（gw_ 前缀＝网关侧成因）
  it('没有 reason 时降级到 failure_detail_code', () => {
    const ev = event({ status: 'failed', details: {} })
    expect(resolveRateLimitCause({ event: ev, failureDetailCode: 'gw_tpm_exceeded' })).toBe('tpm')
    expect(resolveRateLimitCause({ event: ev, failureDetailCode: 'gw_rpm_exceeded' })).toBe('rpm')
    expect(resolveRateLimitCause({ event: ev, failureDetailCode: 'gw_concurrent_exceeded' })).toBe(
      'concurrent',
    )
    expect(resolveRateLimitCause({ event: ev, failureDetailCode: 'gw_key_throttled' })).toBe(
      'key-throttled',
    )
  })

  it('无 gw_ 前缀的明细码（rate_limit / concurrent）⇒ upstream（供应商侧）', () => {
    expect(resolveRateLimitCause({ failureDetailCode: 'rate_limit' })).toBe('upstream')
    expect(resolveRateLimitCause({ failureDetailCode: 'concurrent' })).toBe('upstream')
  })

  // ③ error_kind（写入侧真值）
  it('再降级到 error_kind', () => {
    expect(resolveRateLimitCause({ errorKind: 'tpm_limit_exceeded' })).toBe('tpm')
    expect(resolveRateLimitCause({ errorKind: 'concurrent_limit_exceeded' })).toBe('concurrent')
    expect(resolveRateLimitCause({ errorKind: 'key_throttled' })).toBe('key-throttled')
  })

  it('loop_guard_* ⇒ session-loop（不是限额闸）', () => {
    expect(resolveRateLimitCause({ errorKind: 'loop_guard_repeat' })).toBe('session-loop')
    expect(resolveRateLimitCause({ errorKind: 'loop_guard_terminated' })).toBe('session-loop')
    expect(resolveRateLimitCause({ errorKind: 'loop_guard_backoff' })).toBe('session-loop')
  })

  it('ingress_capacity_exceeded ⇒ ingress（进程容量，不是 Key 限额）', () => {
    expect(resolveRateLimitCause({ errorKind: 'ingress_capacity_exceeded' })).toBe('ingress')
  })

  it('tenant/team_budget_exceeded ⇒ budget（429 的预算拒绝，不是限流闸）', () => {
    expect(resolveRateLimitCause({ errorKind: 'tenant_budget_exceeded' })).toBe('budget')
    expect(resolveRateLimitCause({ errorKind: 'team_budget_exceeded' })).toBe('budget')
    expect(resolveRateLimitCause({ failureDetailCode: 'team_budget_exceeded' })).toBe('budget')
    expect(resolveRateLimitCause({ failureDetailCode: 'gw_budget_exceeded' })).toBe('budget')
  })

  it('rate_limit / concurrent / upstream_rate_limit ⇒ upstream（供应商侧 429）', () => {
    expect(resolveRateLimitCause({ errorKind: 'rate_limit' })).toBe('upstream')
    expect(resolveRateLimitCause({ errorKind: 'concurrent' })).toBe('upstream')
    expect(resolveRateLimitCause({ errorKind: 'upstream_rate_limit' })).toBe('upstream')
  })

  it('error_kind=rate_limit_exceeded 且无明细码/无 reason ⇒ unknown（不默认 rpm）', () => {
    // 这是本轮修正的核心：rate_limit_exceeded 由 key RPM/TPM/排队闸与 key 并发闸
    // 共用 ⇒ 缺证据时判 unknown（否则会去调一把根本没被限的 Key 的限额）。
    expect(resolveRateLimitCause({ errorKind: 'rate_limit_exceeded' })).toBe('unknown')
    const ev = event({ status: 'failed', details: {} })
    expect(resolveRateLimitCause({ event: ev, errorKind: 'rate_limit_exceeded' })).toBe('unknown')
  })

  it('完全无从判定时如实给 unknown', () => {
    expect(resolveRateLimitCause({})).toBe('unknown')
  })

  // ── 第十类成因：限流后端不可用（2026-12-16 P0-1）────────────────────
  //
  // ★ 为什么单独判：fail-closed 让「Redis 挂了」与「Key 超额」变成同一个
  //   拒绝动作 ⇒ 若共用成因码，运维会去调一把**根本没被限**的 Key 的限额
  //   ⇒ 与本文件头注释里「九类成因逐类归因」是同一条纪律。
  it('limiter_unavailable ⇒ limiter-unavailable（限流后端不可用，不是配额）', () => {
    expect(resolveRateLimitCause({ errorKind: 'limiter_unavailable' })).toBe('limiter-unavailable')
  })

  it('明细码 gw_limiter_unavailable ⇒ limiter-unavailable', () => {
    expect(resolveRateLimitCause({ failureDetailCode: 'gw_limiter_unavailable' })).toBe(
      'limiter-unavailable',
    )
  })

  it('链路 reason=limiter_unavailable ⇒ limiter-unavailable（最精确）', () => {
    const ev = event({
      status: 'failed',
      details: { passed: false, reason: 'limiter_unavailable' },
    })
    expect(resolveRateLimitCause({ event: ev })).toBe('limiter-unavailable')
  })

  it('★ 降级成因不得被误判成 rpm（否则会去调一把没被限的 Key 的限额）', () => {
    const ev = event({
      status: 'failed',
      details: { passed: false, reason: 'limiter_unavailable' },
    })
    expect(resolveRateLimitCause({ event: ev, failureDetailCode: 'gw_limiter_unavailable' })).not.toBe(
      'rpm',
    )
    expect(resolveRateLimitCause({ failureDetailCode: 'gw_limiter_unavailable' })).not.toBe('rpm')
  })

  it('★ 正控：gw_rpm_exceeded 仍是 rpm（不能被降级臂吞掉）', () => {
    expect(resolveRateLimitCause({ failureDetailCode: 'gw_rpm_exceeded' })).toBe('rpm')
  })

  it('isRateLimited：降级码也算「与限流有关」', () => {
    expect(isRateLimited({ failureDetailCode: 'gw_limiter_unavailable' })).toBe(true)
    expect(isRateLimited({ errorKind: 'limiter_unavailable' })).toBe(true)
  })
})

describe('describeLimit', () => {
  it('RPM 列：NULL = 档位默认、0 = 不限、正值 = 帽值', () => {
    expect(describeLimit(null, 'rpm')).toEqual({ kind: 'tierDefault' })
    expect(describeLimit(0, 'rpm')).toEqual({ kind: 'unlimited' })
    expect(describeLimit(120, 'rpm')).toEqual({ kind: 'value', value: 120 })
  })

  it('TPM / 并发列：NULL 或 0 = 未设限', () => {
    expect(describeLimit(null, 'tpm')).toEqual({ kind: 'unset' })
    expect(describeLimit(0, 'tpm')).toEqual({ kind: 'unset' })
    expect(describeLimit(null, 'concurrent')).toEqual({ kind: 'unset' })
    expect(describeLimit(6, 'concurrent')).toEqual({ kind: 'value', value: 6 })
  })
})
