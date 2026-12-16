import { expect, it } from 'vitest'
import { gatewayTrace } from './gatewayTrace'
import { SEGMENT_MS } from './liveFlow'
import { factoryPlayback, factorySample, resultKey, queueFlight } from './factoryPlayback'

const journey = { id: '1', status: 'success', edges: ['in', 'model', 'provider'], isProbe: false }
it('holds a rejected load at the closed gate, then sends it back to the client', () => {
  const trace = gatewayTrace({ status: 'rate_limited', failure_stage: 'gateway' }, [])
  const path = factoryPlayback({ ...journey, trace })
  expect(resultKey(trace)).toBe('limitedHere')
  expect(factorySample(path, SEGMENT_MS * 1.4)).toMatchObject({ id: 'rail:0', returning: false })
  expect(factorySample(path, SEGMENT_MS * 2.5)).toMatchObject({ id: 'rail:0', t: 1, stopped: true })
  expect(factorySample(path, SEGMENT_MS * 3.5)).toMatchObject({ id: 'rail:0', returning: true })
  expect(factorySample(path, SEGMENT_MS * 4.5)).toMatchObject({ id: 'in', returning: true })
  expect(factorySample(path, SEGMENT_MS * 5)).toBeNull()
})
it('a retry returns directly without replaying the failed attempt in reverse', () => {
  const trace = gatewayTrace({ status: 'success' }, ['upstream_request', 'node_switch', 'upstream_request'].map(action => ({ action })))
  const path = factoryPlayback({ ...journey, trace })
  expect(path.edges).toContain('back:4')
  expect(path.returnPath).toEqual(['in', 'rail:0', 'rail:1', 'rail:2', 'rail:3', 'rail:4', 'model', 'provider'])
  expect(factorySample(path, SEGMENT_MS * (path.edges.length + 8))).toBeNull()
})
it('shows unknown origin, upstream limit and other outcomes separately', () => {
  expect(resultKey(gatewayTrace({ status: 'rate_limited' }, []))).toBe('limitedUnknown')
  expect(resultKey(gatewayTrace({ status: 'failure', error_kind: 'upstream_rate_limited' }, []))).toBe('limitedUpstream')
  expect(resultKey(gatewayTrace({ status: 'failure' }, []))).toBe('returningError')
  expect(resultKey(gatewayTrace({ status: 'success' }, []))).toBe('delivered')
  const path = factoryPlayback({ ...journey, status: 'in_progress', trace: gatewayTrace({ status: 'in_progress' }, []) })
  expect(factorySample(path, SEGMENT_MS)).toBeNull()
})

it('tells real retry hops from normal backwards movement and gateway limits', () => {
  const make = (actions: string[]) => factoryPlayback({ ...journey, trace: gatewayTrace({}, actions.map(action => ({ action }))) })
  const selected = make(['node_enqueued', 'node_selected', 'upstream_request'])
  expect(selected.edges).toContain('back:3')
  expect(selected.retryHops.size).toBe(0)
  const blocked = factoryPlayback({ ...journey,
    trace: gatewayTrace({ status: 'rate_limited', failure_stage: 'gateway' }, [{ action: 'approval_decided' }]),
  })
  expect(blocked.retryHops.size).toBe(0)
  const retry = make(['upstream_request', 'node_switch', 'upstream_request'])
  expect([...retry.retryHops].map(i => retry.edges[i])).toEqual(['back:4', 'back:3'])
})

it('continues on a same-ID completion, preserves tracked flights and restarts only on explicit replay', () => {
  const arrivals: import('./factoryPlayback').Flight[] = []
  queueFlight(arrivals, { ...journey, status: 'in_progress' }, 0, '1', 3)
  queueFlight(arrivals, journey, SEGMENT_MS * 10, '1', 3)
  expect(arrivals[0].start).toBe(SEGMENT_MS * 9)
  for (const id of ['2', '3', '4']) queueFlight(arrivals, { ...journey, id }, 12000, '1', 3)
  expect(arrivals.map(f => f.source.id)).toEqual(['1', '3', '4'])
  queueFlight(arrivals, journey, 12100, '1', 3)
  expect(arrivals[0].start).toBe(SEGMENT_MS * 9)
  queueFlight(arrivals, journey, 12200, '1', 3, true)
  expect(arrivals.find(f => f.source.id === '1')?.start).toBe(12200)
})

it('returns monthly budget rejections from the quota gate without blaming a provider or a rate limit', () => {
  const trace = gatewayTrace({ status: 'rate_limited', error_kind: 'tenant_budget_exceeded', failure_stage: 'upstream' }, [])
  const path = factoryPlayback({ ...journey, trace })
  expect(path.edges).toEqual(['in', 'rail:0'])
  expect(resultKey(trace)).toBe('budgetBlocked')
})
