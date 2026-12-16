import { describe, expect, it } from 'vitest'
import { GATEWAY_STATIONS, gatewayItinerary, gatewayTrace } from './gatewayTrace'

describe('gateway trace', () => {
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
    expect(gatewayItinerary(trace)).toEqual(GATEWAY_STATIONS)
  })

  it('separates access rejection and routing failure from an upstream failure', () => {
    const rejected = gatewayTrace({ status: 'failure' }, [
      { action: 'arrive' }, { action: 'injection_scored', detail: { decision: 'block' } },
      { action: 'reply', status: 'failure' },
    ])
    expect(rejected.stopped).toBe(true)
    expect(rejected.steps[1].tone).toBe('failure')
    expect(gatewayItinerary(rejected)).toEqual(['access'])
    const blocked = gatewayTrace({}, [{ action: 'no_route' }, { action: 'reply', status: 'failure' }])
    expect(blocked.stopped).toBe(true)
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
