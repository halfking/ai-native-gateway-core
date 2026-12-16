import { describe, expect, it } from 'vitest'
import { Mesh, type TubeGeometry } from 'three'
import { createSpace } from './flowSpace'
import { gatewayTrace } from './gatewayTrace'
import { makeServiceScene } from './serviceScene'

describe('three-dimensional service signals', () => {
  it('lights the matching intent branch and resets, with no delivery on a session link', () => {
    const scene = makeServiceScene(createSpace({ width: 1240, height: 420, points: [], links: [] }))
    const trace = gatewayTrace({ is_auto_request: true, task_type: 'chat', gw_session_id: 'present' }, [])
    const dot = scene.group.getObjectByName('signal:intent')!
    scene.reset()
    expect(dot.visible).toBe(false)
    scene.sample(trace, 3, false, false, .1)
    const start = dot.position.clone()
    scene.sample(trace, 3, false, false, .6)
    expect(dot.visible).toBe(true)
    expect(start.distanceTo(dot.position)).toBeGreaterThan(5)
    scene.sample(trace, 0, false, false, .5)
    expect(scene.group.getObjectByName('signal:memora')!.visible).toBe(false)
    scene.reset()
    expect(dot.visible).toBe(false)
  })

  it('keeps the active error pickup when a newer request has succeeded and clears it after the hold', () => {
    const scene = makeServiceScene(createSpace({ width: 1390, height: 516, points: [], links: [] }))
    const failure = gatewayTrace({ status: 'failure', error_kind: 'no_candidate' }, [])
    const latest = gatewayTrace({ status: 'success' }, [])
    scene.sample(failure, 3, false, true, .5)
    scene.sample(latest, 1, false, false, .2)
    expect(scene.error).toBe(failure)
    expect(scene.group.getObjectByName('signal:analysis')!.visible).toBe(true)
    scene.reset()
    scene.sample(failure, 3, true, false, .1)
    expect(scene.error).toBeUndefined()
    expect(scene.group.getObjectByName('signal:analysis')!.visible).toBe(false)
  })

  it('reconnects only the analysis tube on a failure at a different station', () => {
    const space = createSpace({ width: 1390, height: 516, points: [], links: [] })
    const scene = makeServiceScene(space)
    const wire = scene.group.getObjectByName('branch:analysis') as Mesh<TubeGeometry>
    const original = wire.geometry
    const failure = gatewayTrace({ status: 'failure', error_kind: 'no_candidate' }, [])
    expect(scene.route(failure)).toBe(true)
    expect(wire.geometry).not.toBe(original)
    expect(wire.geometry.parameters.path.getPoint(0)).toEqual(space.stations[3])
    const unchanged = wire.geometry
    expect(scene.route(failure)).toBe(false)
    expect(wire.geometry).toBe(unchanged)
    scene.sample(failure, 3, false, true, .38)
    expect(scene.group.getObjectByName('signal:analysis')!.visible).toBe(true)
    expect(scene.route(undefined)).toBe(true)
    expect(wire.geometry.parameters.path.getPoint(0)).toEqual(space.board)
  })
})
