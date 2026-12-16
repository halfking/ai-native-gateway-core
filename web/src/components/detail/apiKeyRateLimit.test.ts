// apiKeyRateLimit.test.ts — 限流判定口径的定点回归。
//
// 覆盖三类口径（每一类都有「会触发」与「不该触发」两侧）：
//   ① 链路事件定位：rate_limit_check 事件找得到 / 找不到；
//   ② 限流识别：账本口径（request_status / error_kind / failure_detail_code）
//      与链路口径的合取；
//   ③ 闸判定降级链：reason → failure_detail_code → error_kind → unknown。
import { describe, expect, it } from 'vitest'
import type { RequestTrace, TraceEvent } from '../../api/trace'
import {
  describeLimit,
  findBlockedRateLimitEvent,
  findRateLimitEvent,
  isRateLimited,
  readRateLimitSnapshot,
  resolveRateLimitGate,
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

  it('账本口径：error_kind=rate_limit_exceeded ⇒ 命中', () => {
    expect(isRateLimited({ errorKind: 'rate_limit_exceeded' })).toBe(true)
    expect(isRateLimited({ errorKind: 'key_throttled' })).toBe(true)
  })

  it('账本口径：failure_detail_code=gw_tpm_exceeded ⇒ 命中', () => {
    expect(isRateLimited({ failureDetailCode: 'gw_tpm_exceeded' })).toBe(true)
    expect(isRateLimited({ failureDetailCode: 'gw_rpm_exceeded' })).toBe(true)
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

describe('resolveRateLimitGate', () => {
  it('reason 优先于账本口径', () => {
    const ev = event({ status: 'failed', details: { reason: 'tpm_limit' } })
    expect(
      resolveRateLimitGate({ event: ev, failureDetailCode: 'gw_rpm_exceeded', errorKind: 'rate_limit_exceeded' }),
    ).toBe('tpm')
  })

  it('没有 reason 时降级到 failure_detail_code', () => {
    const ev = event({ status: 'failed', details: {} })
    expect(resolveRateLimitGate({ event: ev, failureDetailCode: 'gw_tpm_exceeded' })).toBe('tpm')
    expect(resolveRateLimitGate({ event: ev, failureDetailCode: 'gw_rpm_exceeded' })).toBe('rpm')
  })

  it('再降级到 error_kind', () => {
    expect(resolveRateLimitGate({ errorKind: 'tpm_limit_exceeded' })).toBe('tpm')
    expect(resolveRateLimitGate({ errorKind: 'concurrent_limit_exceeded' })).toBe('concurrent')
    expect(resolveRateLimitGate({ errorKind: 'rate_limit_exceeded' })).toBe('rpm')
  })

  it('排队类成因归到 queue 闸', () => {
    const ev = event({ status: 'failed', details: { reason: 'queue_full' } })
    expect(resolveRateLimitGate({ event: ev })).toBe('queue')
  })

  it('完全无从判定时如实给 unknown（不是默认 rpm）', () => {
    expect(resolveRateLimitGate({})).toBe('unknown')
    expect(resolveRateLimitGate({ errorKind: 'key_throttled' })).toBe('unknown')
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
