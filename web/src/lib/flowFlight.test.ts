import { describe, expect, it } from 'vitest'
import { gatewayTrace } from './gatewayTrace'
import { externalEdges, throughGateway } from './flowFlight'

const journey = { id: 'r1', edges: ['in', 'model', 'provider'], status: 'success', isProbe: false }
describe('gateway playback', () => {
  it('connects access, routing, queue and dispatch to the external path', () => {
    expect(throughGateway(journey).edges).toEqual(['in', 'rail:0', 'rail:1', 'rail:2', 'model', 'provider'])
    expect(journey.edges).toHaveLength(3)
  })
  it('returns at the gateway when the route is rejected', () => {
    const trace = gatewayTrace({}, [{ action: 'no_route' }, { action: 'reply' }])
    expect(throughGateway({ ...journey, trace }).edges).toEqual(['in', 'rail:0'])
    expect(throughGateway({ ...journey, trace: gatewayTrace({ failure_stage: 'gateway' }, []) }).edges).toEqual(['in'])
  })
  it('can revisit routing from upstream and keep the path continuous on retry', () => {
    const trace = gatewayTrace({}, ['upstream_request', 'node_switch', 'upstream_request'].map(action => ({ action })))
    expect(throughGateway({ ...journey, trace }).edges).toEqual([
      'in', 'rail:0', 'rail:1', 'rail:2', 'back:2', 'back:1', 'rail:1', 'rail:2', 'model', 'provider',
    ])
  })
  it('does not leave an in-progress gateway without evidence of dispatch', () => {
    const trace = gatewayTrace({}, [{ action: 'model_enqueued' }])
    expect(throughGateway({ ...journey, edges: ['in', 'model'], status: 'in_progress', trace }).edges)
      .toEqual(['in', 'rail:0', 'rail:1'])
  })
  it('keeps a selected credential inside the gateway until this attempt is actually sent', () => {
    const waiting = { ...journey, status: 'in_progress' }
    const frames = (actions: string[]) => ({ ...waiting, trace: gatewayTrace({}, actions.map(action => ({ action }))) })
    for (const pending of ['credential_selected', 'node_selected', 'model_enqueued', 'node_enqueued', 'tools_restored']) {
      const current = frames([pending])
      expect(throughGateway(current).edges).not.toContain('provider')
      expect(externalEdges(current)).toEqual(['in'])
    }
    expect(throughGateway(frames(['node_enqueued'])).edges).toEqual(['in', 'rail:0', 'rail:1'])
    expect(externalEdges(frames(['upstream_request', 'node_switch']))).toEqual(['in'])
    for (const sent of ['upstream_request', 'first_byte']) {
      expect(externalEdges(frames(['node_enqueued', sent]))).toEqual(journey.edges)
    }
    expect(externalEdges(frames([]))).toEqual(journey.edges)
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
