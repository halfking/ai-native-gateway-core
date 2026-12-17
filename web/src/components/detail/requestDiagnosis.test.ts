// requestDiagnosis.test.ts — 失败诊断说明的定点回归。
//
// 钉住本次（2026-12-17 请求流程日志审计）几条关键口径：
//   ① 限流族（含投影列 rate_limited 的真实限流码）交给 RequestRateLimitPanel，
//      buildRequestDiagnosis 返回 null；
//   ② 投影列 rate_limited + 非限流 error_kind（no_candidate 等）不能被当成
//      限流而被静默吞掉 ⇒ 必须产出通用诊断（routing）；
//   ③ 旧 trace 把上游 429 错归因到 rate_limit_check（闸事件却 passed=true）
//      时不得采信，按类别默认阶段推断；
//   ④ 证据只列真实存在的字段（http_status / attempts / attempt_error 等）；
//   ⑤ 成功/在途请求不产生诊断。
import { describe, expect, it } from 'vitest'
import type { RequestLogDetail } from '../../api/logs'
import type { RequestTrace, TraceEvent } from '../../api/trace'
import {
  buildRequestDiagnosis,
  formatTraceDetailValue,
  isRateLimitFamilyCode,
  resolveFailedStage,
} from './requestDiagnosis'

function log(partial: Partial<RequestLogDetail> = {}): RequestLogDetail {
  return {
    ts: '2026-12-17T00:00:00Z',
    request_id: 'req-1',
    api_key_id: 42,
    request_status: 'failure',
    success: false,
    error_kind: null,
    failure_detail_code: null,
    failure_stage: null,
    routing_attempts: null,
    request_body: null,
    response_body: null,
    ...partial,
  } as unknown as RequestLogDetail
}

function ev(partial: Partial<TraceEvent> = {}): TraceEvent {
  return {
    seq: 1,
    stage: 'upstream_request',
    module: 'upstream',
    timestamp: '2026-12-17T00:00:00Z',
    duration_ms: 12,
    status: 'failed',
    ...partial,
  }
}

function trace(events: TraceEvent[], extra: Partial<RequestTrace> = {}): RequestTrace {
  return {
    request_id: 'req-1',
    events,
    final_status: 'failed',
    total_duration_ms: 20,
    source: 'postgres',
    ...extra,
  }
}

describe('buildRequestDiagnosis — 触发范围', () => {
  it('成功 / 在途请求 ⇒ 不产生诊断', () => {
    expect(buildRequestDiagnosis(log({ request_status: 'success', success: true }), null)).toBeNull()
    expect(buildRequestDiagnosis(log({ request_status: 'in_progress', success: null }), null)).toBeNull()
    expect(buildRequestDiagnosis(null, null)).toBeNull()
  })

  it('真实限流族（rate_limit_exceeded / tenant_budget_exceeded 的 429）⇒ null（交给限流卡）', () => {
    expect(
      buildRequestDiagnosis(
        log({ request_status: 'rate_limited', error_kind: 'rate_limit_exceeded' }),
        null,
      ),
    ).toBeNull()
    expect(
      buildRequestDiagnosis(
        log({ request_status: 'rate_limited', error_kind: 'team_budget_exceeded' }),
        null,
      ),
    ).toBeNull()
  })

  it('★ no_candidate 被 824 投影成 rate_limited ⇒ 不是限流，必须产出 routing 诊断', () => {
    const d = buildRequestDiagnosis(
      log({
        request_status: 'rate_limited',
        success: false,
        error_kind: 'no_candidate',
        failure_detail_code: 'upstream_quota_exhausted',
        routing_attempts: {
          attempts: [
            {
              seq: 1,
              provider_id: 0,
              credential_id: 0,
              raw_model: 'gpt-x',
              upstream_url: '',
              result: 'failed',
              latency_ms: 2,
              error_message: 'modality=text => 0 candidates',
            },
          ],
        },
      }),
      null,
    )
    expect(d).not.toBeNull()
    expect(d!.category).toBe('routing')
    expect(d!.code).toBe('no_candidate')
    expect(d!.stage).toBe('route_resolve')
    expect(d!.traceLoaded).toBe(false)
    const keys = d!.facts.map((f) => f.key)
    expect(keys).toEqual(expect.arrayContaining(['errorKind', 'detailCode', 'failedStage', 'attemptError']))
    expect(d!.facts.find((f) => f.key === 'attemptError')!.value).toBe('modality=text => 0 candidates')
  })

  it('request_status=rate_limited 且无 error_kind ⇒ 交给限流卡（兜底口径不变）', () => {
    expect(buildRequestDiagnosis(log({ request_status: 'rate_limited' }), null)).toBeNull()
  })
})

describe('buildRequestDiagnosis — 分类与证据', () => {
  it('provider_error + 链路失败事件（http_status 502 / tried 2）⇒ upstream，证据齐全', () => {
    const tr = trace([
      ev({ seq: 1, stage: 'receive_request', status: 'success' }),
      ev({
        seq: 2,
        stage: 'upstream_request',
        status: 'failed',
        error: 'upstream HTTP 502: bad gateway',
        details: { http_status: 502, error_kind: 'provider_error', tried: 2, error_summary: 'bad gateway' },
      }),
      ev({ seq: 3, stage: 'request_complete', status: 'failed', details: { failed_stage: 'upstream_request' } }),
    ])
    const d = buildRequestDiagnosis(
      log({
        error_kind: 'provider_error',
        failure_stage: 'upstream_request',
        routing_attempts: {
          attempts: [
            { seq: 1, provider_id: 1, credential_id: 1, raw_model: 'm', upstream_url: '', result: 'failed', latency_ms: 10, http_status: 503, error_message: 'first failed' },
            { seq: 2, provider_id: 1, credential_id: 1, raw_model: 'm', upstream_url: '', result: 'failed', latency_ms: 10, http_status: 502, error_message: 'second failed' },
          ],
        },
      }),
      tr,
    )
    expect(d).not.toBeNull()
    expect(d!.category).toBe('upstream')
    expect(d!.stage).toBe('upstream_request')
    expect(d!.traceLoaded).toBe(true)
    const facts = Object.fromEntries(d!.facts.map((f) => [f.key, f.value]))
    expect(facts.errorKind).toBe('provider_error')
    expect(facts.failureStage).toBe('upstream_request')
    expect(facts.failedStage).toBe('upstream_request')
    expect(facts.httpStatus).toBe('502')
    expect(facts.attempts).toBe('2')
    expect(facts.attemptError).toBe('second failed')
    expect(facts.traceError).toBe('bad gateway')
  })

  it('上游凭据被拒 / 预算 / 上下文 / 策略 / 会话 / 未知 各自落类', () => {
    expect(buildRequestDiagnosis(log({ error_kind: 'upstream_credential_invalid' }), null)!.category).toBe(
      'upstreamCredential',
    )
    expect(buildRequestDiagnosis(log({ error_kind: 'budget_exhausted' }), null)!.category).toBe('budget')
    expect(buildRequestDiagnosis(log({ error_kind: 'context_length_exceeded' }), null)!.category).toBe(
      'contextLimit',
    )
    expect(buildRequestDiagnosis(log({ error_kind: 'content_filter' }), null)!.category).toBe('policy')
    expect(buildRequestDiagnosis(log({ error_kind: 'session_unavailable' }), null)!.category).toBe('session')
    const unk = buildRequestDiagnosis(log({ error_kind: 'some_future_code' }), null)!
    expect(unk.category).toBe('unknown')
    expect(unk.code).toBe('some_future_code')
  })

  it('明细码兜底：error_kind 缺省时从 failure_detail_code 归类', () => {
    expect(
      buildRequestDiagnosis(log({ failure_detail_code: 'upstream_quota_exhausted' }), null)!.category,
    ).toBe('routing')
    // invalid_model 与后端 classify.go 同口径归 route_resolve/routing（模型名不可路由）。
    const d = buildRequestDiagnosis(log({ error_kind: '', failure_detail_code: 'invalid_model' }), null)!
    expect(d.category).toBe('routing')
    expect(d.code).toBe('invalid_model')
  })

  it('旧 trace 错归因（failed_at_stage=rate_limit_check 但闸 passed=true）不采信', () => {
    const tr = trace(
      [
        ev({
          seq: 1,
          stage: 'rate_limit_check',
          status: 'success',
          details: { passed: true, reason: 'rpm_limit' },
        }),
        ev({
          seq: 2,
          stage: 'request_complete',
          status: 'failed',
          details: { failed_stage: 'rate_limit_check' },
        }),
      ],
      { failed_at_stage: 'rate_limit_check' },
    )
    const d = buildRequestDiagnosis(log({ error_kind: 'provider_error' }), tr)!
    expect(d.category).toBe('upstream')
    expect(d.stage).toBe('upstream_request')
  })

  it('旧 trace failed_at_stage=rate_limit_check 且链路里没有闸事件 ⇒ 同样不采信', () => {
    const tr = trace(
      [
        ev({
          seq: 1,
          stage: 'request_complete',
          status: 'failed',
          details: { failed_stage: 'rate_limit_check' },
        }),
      ],
      { failed_at_stage: 'rate_limit_check' },
    )
    expect(resolveFailedStage('upstream', tr)).toBe('upstream_request')
  })

  it('账本缺码时只取链路结构化 error_kind，不把自由文本摘要当错误码', () => {
    const tr = trace([
      ev({
        seq: 1,
        stage: 'upstream_request',
        status: 'failed',
        error: 'some long free text',
        details: { error_summary: 'upstream bad gateway text' },
      }),
    ])
    const d = buildRequestDiagnosis(log({ error_kind: null, failure_detail_code: null }), tr)!
    expect(d.code).toBe('—')
    expect(d.category).toBe('unknown')
  })

  it('真的被限流闸拒 → resolveFailedStage 采信 rate_limit_check', () => {
    const tr = trace(
      [
        ev({ seq: 1, stage: 'rate_limit_check', status: 'failed', details: { passed: false } }),
        ev({ seq: 2, stage: 'request_complete', status: 'failed', details: { failed_stage: 'rate_limit_check' } }),
      ],
      { failed_at_stage: 'rate_limit_check' },
    )
    expect(resolveFailedStage('upstream', tr)).toBe('rate_limit_check')
  })

  it('链路失败事件优先于 trace.failed_at_stage（非 request_complete 事件最接近事实）', () => {
    const tr = trace(
      [
        ev({ seq: 1, stage: 'route_resolve', status: 'failed' }),
        ev({ seq: 2, stage: 'request_complete', status: 'failed', details: { failed_stage: 'route_resolve' } }),
      ],
      { failed_at_stage: 'request_complete' },
    )
    expect(resolveFailedStage('routing', tr)).toBe('route_resolve')
  })

  it('没有链路时按类别给默认阶段，不猜不存在的阶段', () => {
    expect(resolveFailedStage('routing', null)).toBe('route_resolve')
    expect(resolveFailedStage('budget', null)).toBe('request_complete')
    expect(resolveFailedStage('unknown', null)).toBe('request_complete')
  })

  it('attempt_error / trace_error 展示前截断（避免撑爆布局）', () => {
    const long = 'x'.repeat(400)
    const d = buildRequestDiagnosis(
      log({
        error_kind: 'provider_error',
        routing_attempts: {
          attempts: [
            { seq: 1, provider_id: 1, credential_id: 1, raw_model: 'm', upstream_url: '', result: 'failed', latency_ms: 10, error_message: long },
          ],
        },
      }),
      null,
    )!
    const errFact = d.facts.find((f) => f.key === 'attemptError')!
    expect(errFact.value.length).toBeLessThanOrEqual(181)
    expect(errFact.value.endsWith('…')).toBe(true)
  })
})

describe('formatTraceDetailValue / isRateLimitFamilyCode', () => {
  it('对象序列化并按长度截断；null 显示为占位', () => {
    expect(formatTraceDetailValue(null)).toBe('—')
    expect(formatTraceDetailValue(42)).toBe('42')
    expect(formatTraceDetailValue({ a: 1 })).toBe('{"a":1}')
    expect(formatTraceDetailValue('y'.repeat(300), 240).endsWith('…')).toBe(true)
  })

  it('限流码家族口径与 apiKeyRateLimit 对齐', () => {
    expect(isRateLimitFamilyCode('rate_limit_exceeded')).toBe(true)
    expect(isRateLimitFamilyCode('no_candidate')).toBe(false)
  })
})
