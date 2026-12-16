import { describe, expect, it } from 'vitest'
import { GATEWAY_STATIONS, gatewayItinerary, gatewayTrace } from './gatewayTrace'

describe('gateway trace', () => {
  it('separates physical gates from measured stages and projects routing metrics from both wire formats', () => {
    expect(GATEWAY_STATIONS).toEqual(['access', 'throttle', 'security', 'routing', 'queue', 'upstream'])
    const selected = { action: 'credential_selected', candidates: '3', weight: 0 }
    const trace = gatewayTrace({}, [
      { action: 'sanitize_applied' }, selected,
      { action: 'upstream_request', detail: { attempt: '2', candidates: '-1', weight: 'NaN' } },
    ])
    expect(trace.steps[0].station).toBe('security')
    expect(trace.steps[1]).toMatchObject({ station: 'routing', candidates: 3, weight: 0 })
    expect(trace.steps[2]).toMatchObject({ attempt: 2, candidates: undefined, weight: undefined })
  })

  it('locates gateway limits without manufacturing a throttle event', () => {
    for (const request of [
      { status: 'rate_limited', failure_stage: 'gateway' },
      { status: 'rate_limited', error_kind: 'key_throttled' },
      { status: 'failure', error_kind: 'rate_limit_exceeded' },
      { status: 'failure', error_kind: 'key_concurrent_limit' },
    ] as const) {
      const trace = gatewayTrace(request, [])
      expect(trace).toMatchObject({ stopped: true, stopStation: 'throttle', limitOrigin: 'gateway', dispatched: false })
      expect(trace.steps).toEqual([])
      expect(gatewayItinerary(trace)).toEqual(['access', 'throttle'])
    }
    const trace = gatewayTrace({}, [{ action: 'reply', detail: { status: 'rate_limited', error_kind: 'key_throttled' } }])
    expect(trace.steps).toMatchObject([{ action: 'reply', station: 'throttle', tone: 'failure' }])
  })

  it('distinguishes explicit upstream limits, ambiguous limits and recovered attempts', () => {
    const upstream = gatewayTrace({ status: 'failure', error_kind: 'upstream_rate_limited' }, [])
    expect(upstream).toMatchObject({ limitOrigin: 'upstream', dispatched: true, stopped: false })
    const sent = gatewayTrace({}, [{ action: 'upstream_request' }, { action: 'reply', status: 'failure', error_kind: 'rate_limit' }])
    expect(sent.limitOrigin).toBe('upstream')
    const unknown = gatewayTrace({ status: 'rate_limited' }, [])
    expect(unknown).toMatchObject({ limitOrigin: 'unknown', dispatched: false, stopped: false })
    expect(unknown.stopStation).toBeUndefined()
    expect(gatewayItinerary(unknown)).toEqual(['access'])
    const recovered = gatewayTrace({ status: 'success' }, [{ action: 'node_switch', error_kind: 'rate_limit' }])
    expect(recovered.limitOrigin).toBeUndefined()
  })

  it('does not infer dispatch from an unrecognized error name or carry an old attempt across a switch', () => {
    const unknown = gatewayTrace({ status: 'failure', error_kind: 'upstream_unknown' }, [])
    expect(unknown.dispatched).toBe(false)
    const retry = gatewayTrace({ status: 'in_progress', failure_stage: 'upstream' }, [
      { action: 'upstream_request' }, { action: 'node_switch' }, { action: 'node_selected', attempt: 2 },
    ])
    expect(retry.dispatched).toBe(false)
  })

  it('separates security decisions from onward progress and localizes terminal error codes', () => {
    for (const decision of ['need_approval', 'block']) {
      const trace = gatewayTrace({}, [{ action: 'approval_decided', detail: { decision } }])
      expect(trace).toMatchObject({ stopped: true, stopStation: 'security' })
    }
    const warning = gatewayTrace({ status: 'success' }, [
      { action: 'injection_scored', detail: { decision: 'block' } }, { action: 'upstream_request' },
    ])
    expect(warning.stopped).toBe(false)
    const pending = gatewayTrace({ status: 'in_progress' }, [
      { action: 'injection_scored', detail: { decision: 'block' } }, { action: 'route_resolved' },
    ])
    expect(pending.stopped).toBe(false)
    for (const [error_kind, station] of [
      ['invalid_key', 'access'], ['session_audit_block', 'security'], ['no_candidate', 'routing'],
    ]) {
      expect(gatewayTrace({ status: 'failure', error_kind }, [])).toMatchObject({ stopped: true, stopStation: station })
    }
  })

  it('retains ordered events, repeated attempts and terminal timing without replaying the upstream on reply', () => {
    const actions = [
      { action: 'first_byte', seq: 5, detail: { ttfb_ms: '28' } },
      { action: 'upstream_request', seq: 2 },
      { action: 'arrive', seq: 1 },
      { action: 'node_switch', seq: 3, retry: true },
      { action: 'upstream_request', seq: 4, retry: true },
      { action: 'reply', seq: 6, status: 'success', latency_ms: 103 },
    ]
    const trace = gatewayTrace({}, actions)
    expect(actions[0].seq).toBe(5)
    expect(trace.steps.map(s => s.seq)).toEqual([1, 2, 3, 4, 5, 6])
    expect(trace.steps[2].tone).toBe('retry')
    expect(trace.steps[4].ttfbMs).toBe(28)
    expect(trace.steps[5]).toMatchObject({ tone: 'success', latencyMs: 103 })
    expect(gatewayItinerary(trace)).toEqual(['access', 'upstream', 'routing', 'upstream'])
  })

  it('takes only measured fields from flattened SSE and nested detail, preserving zero', () => {
    const flat = { action: 'approval_decided', dur_ms: '0', decision: 'pass' }
    const trace = gatewayTrace({ latency_ms: 0 }, [
      flat, { action: 'route_resolved' }, { action: 'model_enqueued', queue_depth: 3 },
      { action: 'node_enqueued', detail: { queue_depth: '' } },
      { action: 'first_byte', detail: { ttfb_ms: '-1' } },
      { action: 'reply', detail: { latency_ms: 'NaN' } },
    ])
    expect(trace.latencyMs).toBe(0)
    expect(trace.steps[0].durationMs).toBe(0)
    expect(trace.steps[1].durationMs).toBeUndefined()
    expect(trace.steps[2].queueDepth).toBe(3)
    expect(trace.steps[3].queueDepth).toBeUndefined()
    expect(trace.steps[4].ttfbMs).toBeUndefined()
    expect(trace.steps[5].latencyMs).toBeUndefined()
    expect(gatewayItinerary(trace)).toEqual(['access', 'security', 'routing', 'queue', 'upstream'])
  })

  it('separates security rejection and routing failure from an upstream failure', () => {
    const rejected = gatewayTrace({ status: 'failure' }, [
      { action: 'arrive' }, { action: 'approval_decided', detail: { decision: 'block' } },
      { action: 'reply', status: 'failure' },
    ])
    expect(rejected.stopped).toBe(true)
    expect(rejected.steps[1].tone).toBe('failure')
    expect(gatewayItinerary(rejected)).toEqual(['access', 'security'])
    const blocked = gatewayTrace({}, [{ action: 'no_route' }, { action: 'reply', status: 'failure' }])
    expect(blocked.stopped).toBe(true)
    expect(blocked.stopStation).toBe('routing')
    expect(gatewayItinerary(blocked)).toEqual(['access', 'routing'])
    const failed = gatewayTrace({ status: 'failure', failure_stage: 'upstream' }, [
      { action: 'upstream_request' }, { action: 'reply', error_kind: 'upstream_timeout' },
    ])
    expect(failed.stopped).toBe(false)
    expect(failed.steps[1].tone).toBe('failure')
  })

  it('keeps missing evidence distinct from an illustrative path and never replays gateway rejections externally', () => {
    const trace = gatewayTrace({ status: 'success' }, [{ action: 'state_change' }, { action: 'future' }])
    expect(trace.steps).toEqual([])
    expect(gatewayItinerary(trace)).toEqual(GATEWAY_STATIONS)
    expect(gatewayItinerary()).toEqual(GATEWAY_STATIONS)
    expect(gatewayItinerary(gatewayTrace({ failure_stage: 'gateway', status: 'failure' }, []))).toEqual(['access'])
    expect(gatewayItinerary(gatewayTrace({}, [{ action: 'terminal' }]))).toEqual(['access'])
  })

  it('recognizes legacy actions and projects only allowlisted values', () => {
    const trace = gatewayTrace({}, [
      { action: 'auth' }, { action: 'enqueue' }, { action: 'resolve' }, { action: 'upstream' },
      { action: 'fallback', detail: { reason: 'discard' } }, { action: 'terminal', status: 'failure' },
    ])
    expect(gatewayItinerary(trace)).toEqual(['access', 'queue', 'routing', 'upstream', 'routing'])
    expect(trace.steps.at(-2)?.tone).toBe('retry')
    expect(JSON.stringify(trace)).not.toContain('discard')
  })
  it('lets confirmed survival override a provisional no_route even if sequence counters restarted', () => {
    const miss = { action: 'no_route', seq: 4 }
    expect(gatewayTrace({ status: 'success' }, [miss]).stopped).toBe(false)
    expect(gatewayTrace({}, [miss, { action: 'upstream_request', seq: 1 }]).stopped).toBe(false)
    expect(gatewayTrace({}, [miss, { action: 'reply', status: 'failure' }]).stopped).toBe(true)
  })

  it('replaces duplicate seq and never returns a raw error kind or arbitrary status', () => {
    const trace = gatewayTrace({}, [
      { action: 'no_route', seq: 1 },
      { action: 'first_byte', seq: 1 },
      { action: 'reply', seq: 2, detail: { error_kind: 'discard', status: 'discard' } },
    ])
    expect(trace.steps.map(s => s.action)).toEqual(['first_byte', 'reply'])
    expect(trace.steps[1].tone).toBe('failure')
    expect(JSON.stringify(trace)).not.toContain('discard')
  })
})

it('prefers proven local exits over the fallback upstream classification', () => {
  for (const error_kind of ['team_budget_exceeded', 'model_forbidden', 'model_forbidden_after_auto', 'billing_insufficient_balance', 'policy_violation']) {
    const trace = gatewayTrace({ status: 'failure', failure_stage: 'upstream', error_kind }, [])
    expect(trace).toMatchObject({ dispatched: false, stopped: true })
  }
  const trace = gatewayTrace({ status: 'failure', failure_stage: 'gateway', error_kind: 'internal_panic' }, [
    { action: 'injection_scored', detail: { decision: 'block' } },
  ])
  expect(trace.stopStation).toBeUndefined()
  expect(gatewayTrace({}, [{ action: 'model_switch', detail: { candidates_count: '0' } }]).steps[0].candidates).toBe(0)
})

it('stops non-traffic 429 responses at the right gate even when the backend falls back to upstream', () => {
  for (const [error_kind, station, reason] of [
    ['tenant_budget_exceeded', 'throttle', 'budgetBlocked'],
    ['team_budget_exceeded', 'throttle', 'budgetBlocked'],
    ['loop_guard_repeat', 'throttle', 'loopBlocked'],
    ['ingress_capacity_exceeded', 'access', 'ingressFull'],
  ]) {
    const request = { status: 'rate_limited' as const, failure_stage: 'upstream', error_kind }
    const trace = gatewayTrace(request, [])
    expect(trace).toMatchObject({ stopped: true, stopStation: station, stopReason: reason, dispatched: false })
    expect(trace.limitOrigin).toBeUndefined()
    expect(gatewayTrace({ ...request, status: 'success' }, []).stopReason).toBeUndefined()
  }
  for (const error_kind of ['rate_limit', 'concurrent', 'upstream_rate_limit']) {
    expect(gatewayTrace({ status: 'rate_limited', error_kind }, [])).toMatchObject({ limitOrigin: 'upstream', dispatched: true })
  }
})
