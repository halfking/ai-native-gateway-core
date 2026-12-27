import { describe, expect, it } from 'vitest'
import { gatewayTrace } from './gatewayTrace'
import { externalEdges, throughGateway } from './flowFlight'

const journey = { id: 'r1', edges: ['in', 'model', 'provider'], status: 'success', isProbe: false }
describe('gateway playback', () => {
  it('connects all six stations to the external path', () => {
    expect(throughGateway(journey).edges).toEqual(['in', 'rail:0', 'rail:1', 'rail:2', 'rail:3', 'rail:4', 'model', 'provider'])
    expect(journey.edges).toHaveLength(3)
  })
  it('returns at the gateway when the route is rejected', () => {
    const trace = gatewayTrace({}, [{ action: 'no_route' }, { action: 'reply' }])
    expect(throughGateway({ ...journey, trace }).edges).toEqual(['in', 'rail:0', 'rail:1', 'rail:2'])
    expect(throughGateway({ ...journey, trace: gatewayTrace({ failure_stage: 'gateway' }, []) }).edges).toEqual(['in'])
  })
  it('returns at throttle or security without visiting the model while allowing upstream limits through', () => {
    const local = gatewayTrace({ status: 'rate_limited', failure_stage: 'gateway' }, [{ action: 'arrive' }])
    expect(throughGateway({ ...journey, trace: local }).edges).toEqual(['in', 'rail:0'])
    const blocked = gatewayTrace({ status: 'failure', error_kind: 'session_audit_block' }, [])
    expect(throughGateway({ ...journey, trace: blocked }).edges).toEqual(['in', 'rail:0', 'rail:1'])
    const upstream = gatewayTrace({ status: 'rate_limited', failure_stage: 'upstream' }, [])
    expect(externalEdges({ ...journey, trace: upstream })).toEqual(journey.edges)
  })
  it('never interprets a model name or a reserved credential as evidence of dispatch on failure', () => {
    for (const status of ['failure', 'rate_limited'] as const) {
      const trace = gatewayTrace({ status }, [])
      expect(throughGateway({ ...journey, status, trace }).edges).toEqual(['in'])
      const retry = gatewayTrace({ status }, [{ action: 'upstream_request' }, { action: 'node_switch' }])
      expect(externalEdges({ ...journey, status, trace: retry })).toEqual(['in'])
    }
  })
  it('can revisit routing from upstream and keep the path continuous on retry', () => {
    const trace = gatewayTrace({}, ['upstream_request', 'node_switch', 'upstream_request'].map(action => ({ action })))
    expect(throughGateway({ ...journey, trace }).edges).toEqual([
      'in', 'rail:0', 'rail:1', 'rail:2', 'rail:3', 'rail:4', 'back:4', 'back:3', 'rail:3', 'rail:4', 'model', 'provider',
    ])
  })
  it('does not leave an in-progress gateway without evidence of dispatch', () => {
    const trace = gatewayTrace({}, [{ action: 'model_enqueued' }])
    expect(throughGateway({ ...journey, edges: ['in', 'model'], status: 'in_progress', trace }).edges)
      .toEqual(['in', 'rail:0', 'rail:1', 'rail:2', 'rail:3'])
  })
  it('keeps a selected credential inside the gateway until this attempt is actually sent', () => {
    const waiting = { ...journey, status: 'in_progress' }
    const frames = (actions: string[]) => ({ ...waiting, trace: gatewayTrace({}, actions.map(action => ({ action }))) })
    for (const pending of ['credential_selected', 'node_selected', 'model_enqueued', 'node_enqueued', 'tools_restored']) {
      const current = frames([pending])
      expect(throughGateway(current).edges).not.toContain('provider')
      expect(externalEdges(current)).toEqual(['in'])
    }
    expect(throughGateway(frames(['node_enqueued'])).edges).toEqual(['in', 'rail:0', 'rail:1', 'rail:2', 'rail:3'])
    expect(externalEdges(frames(['upstream_request', 'node_switch']))).toEqual(['in'])
    for (const sent of ['upstream_request', 'first_byte']) {
      expect(externalEdges(frames(['node_enqueued', sent]))).toEqual(journey.edges)
    }
    expect(throughGateway(frames([])).edges).toEqual(['in'])
  })

  it('allows a late upstream event or successful reply to supersede a temporary no_route', () => {
    for (const evidence of [{ action: 'upstream_request' }, { action: 'first_byte' }, { action: 'reply', status: 'success' }]) {
      const trace = gatewayTrace({ status: 'in_progress' }, [{ action: 'no_route' }, evidence])
      const active = { ...journey, trace, status: 'in_progress' }
      expect(externalEdges(active)).toEqual(journey.edges)
      expect(throughGateway(active).edges.at(-1)).toBe('provider')
    }
    const trace = gatewayTrace({ status: 'in_progress' }, [{ action: 'reply', status: 'success' }])
    expect(throughGateway({ ...journey, status: 'in_progress', trace }).status).toBe('success')
  })
})

it('does not turn a no_route concurrency error into a provider trip', () => {
  const miss = { action: 'no_route', seq: 1 }
  const reply = { action: 'reply', seq: 3, status: 'failure', error_kind: 'concurrent' }
  for (const failure_stage of [undefined, 'upstream']) {
    const trace = gatewayTrace({ failure_stage }, [miss, reply])
    expect(trace).toMatchObject({ dispatched: false, stopped: true, stopStation: 'routing' })
    expect(trace.limitOrigin).toBeUndefined()
    expect(throughGateway({ ...journey, trace }).edges).toEqual(['in', 'rail:0', 'rail:1', 'rail:2'])
  }
  const sent = gatewayTrace({}, [miss, { action: 'upstream_request', seq: 2 }, reply])
  expect(sent).toMatchObject({ dispatched: true, stopped: false, limitOrigin: 'upstream' })
})

it('bypasses content checks only for a confirmed local scope, preserving conflicting evidence', () => {
  const local = { action: 'arrive', detail: { local_inference: 'true' } }
  const send = [{ action: 'route_resolved' }, { action: 'node_enqueued' }, { action: 'upstream_request' }]
  const trace = gatewayTrace({}, [local, ...send])
  expect(throughGateway({ ...journey, trace }).edges).toEqual([
    'in', 'rail:0', 'rail:local', 'rail:3', 'rail:4', 'model', 'provider',
  ])
  for (const events of [send, [local, { action: 'sanitize_applied' }, ...send],
    [{ action: 'arrive', local_inference: 'false' }, ...send]]) {
    expect(throughGateway({ ...journey, trace: gatewayTrace({}, events) }).edges).toContain('rail:1')
  }
  const blocked = gatewayTrace({ status: 'failure', error_kind: 'policy_violation' }, [local])
  expect(throughGateway({ ...journey, trace: blocked }).edges).toEqual(['in', 'rail:0', 'rail:1'])
})
