import { describe, expect, it } from 'vitest'
import { PerspectiveCamera, Vector3 } from 'three'
import { buildTopology } from './liveTopologyGraph'
import { flowLayout } from './liveFlow'
import { createSpace, frameSpace, project, defaultView, moveView } from './flowSpace'

function layout(width: number) {
  const graph = buildTopology({ nodes: [], now: 1, windowMs: 1000,
    requests: Array.from({ length: 15 }, (_, i) => ({
      request_id: String(i), agent_name: 'client' + i, model: 'm' + i, credential_id: i + 1,
    })),
  })
  return flowLayout(graph, width, 548)
}
describe('perspective request scene', () => {
  it.each([280, 344, 512, 928, 1400])('frames all anchors and routes on %ipx stages', width => {
    const data = layout(width)
    const space = createSpace(data)
    const camera = new PerspectiveCamera()
    frameSpace(camera, space, defaultView())
    expect(space.stations).toHaveLength(6)
    expect(space.rails).toHaveLength(5)
    space.rails.forEach((rail, i) => {
      expect(rail.v0).toEqual(space.stations[i])
      expect(rail.v3).toEqual(space.stations[i + 1])
    })
    expect(new Set(space.stations.map(station => station.z)).size).toBe(width < 700 ? 2 : 1)
    const rows = new Set(Array.from(space.anchors.values(), anchor => anchor.y))
    expect(rows.size).toBeGreaterThanOrEqual(4)
    for (const point of [...space.anchors.values(), ...space.stations]) {
      const screen = project(point, camera, data)
      expect(screen.x).toBeGreaterThan(20)
      expect(screen.x).toBeLessThan(width - 20)
      expect(screen.y).toBeGreaterThan(20)
      expect(screen.y).toBeLessThan(data.height - 20)
    }
    for (const link of data.links) {
      const curve = space.paths.get(link.id)!
      expect(curve).toBeTruthy()
      expect(curve.getPoint(0)).toEqual(link.from === 'gateway:core' ? space.stations[5] : space.anchors.get(link.from))
      expect(curve.getPoint(1)).toEqual(link.to === 'gateway:core' ? space.stations[0] : space.anchors.get(link.to))
    }
  })
  it('rotates in perspective and restores the same framing', () => {
    const space = createSpace(layout(960))
    const cam = new PerspectiveCamera()
    const view = defaultView()
    const p = new Vector3(0, 100, -180)
    frameSpace(cam, space, view)
    const before = p.clone().project(cam)
    moveView(view, { yaw: 1.1, tilt: 5, zoom: 20 })
    frameSpace(cam, space, view)
    expect(view.tilt).toBeLessThan(Math.PI / 2)
    expect(view.zoom).toBeLessThan(5)
    expect(Math.abs(p.clone().project(cam).x - before.x)).toBeGreaterThan(.15)
    frameSpace(cam, space, defaultView())
    expect(p.clone().project(cam)).toEqual(before)
  })
})
