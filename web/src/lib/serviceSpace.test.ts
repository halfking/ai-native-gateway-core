import { describe, expect, it } from 'vitest'
import { PerspectiveCamera } from 'three'
import { buildTopology } from './liveTopologyGraph'
import { flowLayout } from './liveFlow'
import { createSpace, defaultView, project } from './flowSpace'
import { projectScene } from './flowProjection'
import { gatewayTrace } from './gatewayTrace'
import { servicePulse, serviceStation, serviceKeys } from './factoryServices'
import { serviceBranches } from './serviceSpace'

function layout(width: number, height: number) {
  return flowLayout(buildTopology({ now: 1, windowMs: 1000, nodes: [],
    requests: Array.from({ length: 12 }, (_, i) => ({
      request_id: String(i), agent_name: 'c' + i, model: 'm' + i, credential_id: i + 1,
    })),
  }), width, height)
}

describe('service branches in the 3D request diagram', () => {
  it.each([[1292, 375], [1210, 336], [1850, 680], [1440, 813], [356, 600], [390, 713], [844, 335]])(
    'projects models and the entire cable inside %i × %i', (width, height) => {
      const data = layout(width, height)
      const space = createSpace(data)
      const camera = new PerspectiveCamera()
      const frame = projectScene(camera, space, data, defaultView())
      const branches = serviceBranches(space)
      expect(serviceKeys).toHaveLength(5)
      const pins = serviceKeys.map(key => {
        const id = 'service:' + key
        const pin = frame.anchors.get(id)!
        expect(pin).toMatchObject(project(space.services[key], camera, data))
        expect(pin.x).toBeGreaterThan(24)
        expect(pin.x).toBeLessThan(width - 24)
        expect(pin.y).toBeGreaterThan(width < 768 ? 76 : 63)
        if (width >= 768 && pin.x < 202 && height >= 400) expect(pin.y).toBeGreaterThan(143)
        expect(pin.y).toBeLessThan(height - 35)
        expect(frame.paths.get(id)).toMatch(/^M.+L/)
        const cable = branches[key]
        expect([cable.v0, cable.v3]).toContain(space.services[key])
        for (const point of cable.getPoints(8)) {
          const p = project(point, camera, data)
          expect(p.x).toBeGreaterThan(0)
          expect(p.x).toBeLessThan(width)
          expect(p.y).toBeGreaterThan(0)
          expect(p.y).toBeLessThan(height)
        }
        return pin
      })
      for (const a of pins) for (const b of pins) {
        if (a !== b) expect(Math.hypot(a.x - b.x, a.y - b.y)).toBeGreaterThan(44)
      }
      const rotated = projectScene(camera, space, data, { ...defaultView(), yaw: .53, focus: true })
      for (const key of serviceKeys) {
        const id = 'service:' + key
        expect(rotated.anchors.get(id)).toMatchObject(project(space.services[key], camera, data))
        expect(rotated.paths.get(id)).not.toBe(frame.paths.get(id))
      }
    })

  it('connects known failures to the responsible machine and unknown cases to the board', () => {
    const space = createSpace(layout(1250, 500))
    const error = gatewayTrace({ status: 'rate_limited', error_kind: 'tenant_budget_exceeded' }, [])
    const branches = serviceBranches(space, error)
    expect(branches.analysis.v0).toBe(space.stations[1])
    expect(branches.analysis.v3).toBe(space.services.analysis)
    expect(serviceBranches(space).analysis.v0).toBe(space.board)
    expect(branches.governance.v3).toBe(space.stations[2])
    expect(branches.intent.v3).toBe(space.stations[3])
    expect(branches.probe.v3).toBe(space.stations[5])
    expect(branches.memora.v0).toBe(space.stations[0])
  })

  it('indicates a session association locally without simulating a Memora write', () => {
    const trace = gatewayTrace({ gw_session_id: 'session', is_auto_request: true, task_type: 'chat' }, [])
    expect(servicePulse('memora', trace, 'access', false, false)).toBe('linked')
    expect(servicePulse('memora', trace, 'access', true, false)).toBeUndefined()
    expect(servicePulse('intent', trace, 'routing', false, false)).toBe('flow')
    expect(servicePulse('governance', trace, 'security', false, false)).toBeUndefined()
    expect(servicePulse('probe', trace, 'upstream', false, false)).toBeUndefined()
    expect(servicePulse('analysis', trace, 'upstream', true, false)).toBeUndefined()
    expect(serviceStation('analysis', trace)).toBeUndefined()
    const failed = gatewayTrace({ status: 'failure', error_kind: 'upstream_timeout' }, [])
    expect(servicePulse('analysis', failed, 'upstream', true, false)).toBe('flow')
    const probe = gatewayTrace({ is_probe: true, probe_origin: 'scheduled' }, [])
    expect(servicePulse('probe', probe, 'upstream', false, false)).toBe('flow')
  })
})

it.each([[364, 600], [390, 696], [360, 531], [340, 600], [667, 331], [1292, 362]])(
  'keeps the error module clear of the gateway in an empty %i × %i scene', (width, height) => {
    const data = flowLayout(buildTopology({ now: 1, windowMs: 1000, nodes: [], requests: [] }), width, height)
    const { anchors } = projectScene(new PerspectiveCamera(), createSpace(data), data, defaultView())
    const core = anchors.get('gateway:core')!
    const pin = anchors.get('service:analysis')!
    expect(Math.abs(core.x - pin.x) > 78 || Math.abs(core.y - pin.y) > 36).toBe(true)
  })

it('reserves the lower tier when a rejected request never reached a provider', () => {
  const data = flowLayout(buildTopology({ now: 1, windowMs: 1000, nodes: [],
    requests: [{ request_id: 'rejected', agent_name: 'only', status: 'failure', failure_stage: 'gateway' }] }), 364, 600)
  const { anchors } = projectScene(new PerspectiveCamera(), createSpace(data), data, defaultView())
  const error = anchors.get('service:analysis')!
  for (const [id, pin] of anchors) {
    if (id !== 'service:analysis') expect(Math.hypot(pin.x - error.x, pin.y - error.y)).toBeGreaterThan(37)
  }
})

it('keeps a small orbit step continuous', () => {
  const data = layout(1280, 405)
  const space = createSpace(data)
  const view = defaultView()
  const frame = () => projectScene(new PerspectiveCamera(), space, data, view).anchors.get('station:0')!
  const a = frame()
  view.yaw += .001
  const b = frame()
  expect(Math.hypot(a.x - b.x, a.y - b.y)).toBeLessThan(2)
})
