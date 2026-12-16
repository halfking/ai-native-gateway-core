import { describe, expect, it } from 'vitest'
import { PerspectiveCamera, Vector3 } from 'three'
import { buildTopology } from './liveTopologyGraph'
import { flowLayout } from './liveFlow'
import { projectScene } from './flowProjection'
import { createSpace, frameSpace, project, defaultView, moveView } from './flowSpace'

function layout(width: number, count = 15) {
  const graph = buildTopology({ nodes: [], now: 1, windowMs: 1000,
    requests: Array.from({ length: count }, (_, i) => ({
      request_id: String(i), agent_name: 'client' + i, model: 'm' + i, credential_id: i + 1,
    })),
  })
  return flowLayout(graph, width, 548)
}
describe('perspective request scene', () => {
  it.each([[932, 342], [1280, 430]])('keeps provider readings inside %i × %i', (width, height) => {
    const data = { ...layout(width, 1), height }
    const point = data.points.find(p => p.column === 'provider')!
    const pin = projectScene(new PerspectiveCamera(), createSpace(data), data, defaultView()).anchors.get(point.id)!
    expect(pin.y + .75 * pin.size + 33).toBeLessThanOrEqual(height)
  })
  it.each([667, 844])('keeps the line legible on a %ipx landscape phone', width => {
    const data = { ...layout(width, 4), height: 298 }
    const space = createSpace(data)
    expect(space.folded).toBe(false)
    const camera = new PerspectiveCamera()
    frameSpace(camera, space, defaultView())
    const y = [...space.anchors.values()].map(point => project(point, camera, data).y)
    expect(Math.min(...y)).toBeGreaterThanOrEqual(53)
    expect(Math.max(...y) - Math.min(...y)).toBeGreaterThan(160)
    expect(Math.max(...y)).toBeLessThan(260)
  })
  it.each([360, 1350])('projects smaller icons around the same anchors at %ipx', width => {
    const data = layout(width, 1)
    const space = createSpace(data)
    const camera = new PerspectiveCamera()
    const { anchors } = projectScene(camera, space, data, defaultView())
    const right = new Vector3().setFromMatrixColumn(camera.matrixWorld, 0)
    function checkPin(id: string, point: Vector3, radius: number) {
      const pin = anchors.get(id)!
      const edge = project(point.clone().addScaledVector(right, radius), camera, space)
      expect(pin).toMatchObject(project(point, camera, space))
      expect(pin.size).toBeCloseTo(edge.x - pin.x)
      expect(pin.width).toBeGreaterThanOrEqual(44)
    }
    expect(space.scale.size).toBe(3)
    for (const [id, scale] of space.scale) {
      expect(scale).toBeCloseTo((space.folded ? 1.12 : 1.26) * .84)
      checkPin(id, space.anchors.get(id)!, 28 * scale)
    }
    space.stations.forEach((point, i) => checkPin('station:' + i, point, 57 * .9))
  })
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
