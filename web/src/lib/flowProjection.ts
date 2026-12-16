import { type PerspectiveCamera, type CubicBezierCurve3, Vector3 } from 'three'
import type { FlowLayout } from './liveFlow'
import { frameSpace, project, type Space, type View } from './flowSpace'
import { GATEWAY_CORE_ID } from '../types/liveTopology'

export interface Anchor { x: number; y: number; size: number; width: number; depth: number }
export interface Projection {
  anchors: Map<string, Anchor>
  paths: Map<string, string>
  rails: string[]
  focus: boolean
  zoom: number
}

// Perspective does not preserve cubic Beziers. Project the same samples as the
// tubes, so the pointer surface does not drift away from a foreshortened arc.
export function projectScene(camera: PerspectiveCamera, space: Space, layout: FlowLayout, view: View): Projection {
  frameSpace(camera, space, view)
  const anchors = new Map<string, Anchor>()
  const paths = new Map<string, string>()
  function pin(id: string, position: Vector3, radius: number, maxWidth: number) {
    const { x, y, depth } = project(position, camera, space)
    const distance = -position.clone().applyMatrix4(camera.matrixWorldInverse).z
    const size = radius * camera.projectionMatrix.elements[5] * space.height / (distance * 2)
    const width = Math.min(maxWidth, 2 * Math.min(x, space.width - x) - 4)
    anchors.set(id, { x, y, size, width: Math.max(44, width), depth })
  }
  function stroke(path: CubicBezierCurve3) {
    return path.getPoints(32).map((v, i) => {
      const { x, y } = project(v, camera, space)
      return (i ? 'L' : 'M') + x.toFixed(1) + ',' + y.toFixed(1)
    }).join(' ')
  }
  for (const node of layout.points) {
    const core = node.id === GATEWAY_CORE_ID
    pin(node.id, space.anchors.get(node.id)!, core ? 0 : 28 * space.scale.get(node.id)!, core ? 170 : node.width)
  }
  space.stations.forEach((point, i) => {
    pin('station:' + i, point, Math.min(38, space.pitch * .39), 140)
  })
  const core = anchors.get(GATEWAY_CORE_ID)!
  const sockets = space.stations.map((_, i) => anchors.get('station:' + i)!)
  // The gateway summary sits immediately below its four labels, including on
  // narrow screens where projecting the board centre would cover a station.
  const middle = sockets.filter(s => Math.abs(s.x - core.x) < 90)
  core.y = Math.max(core.y, ...middle.map(s => s.y + .8 * s.size + 39))
  // Keep adjacent labels compact at oblique angles. Reduced widths do not
  // shrink the hit target below the useful minimum.
  for (const [id, a] of anchors) {
    if (id === GATEWAY_CORE_ID) continue
    for (const [other, b] of anchors) {
      if (other === id || other === GATEWAY_CORE_ID) continue
      if (Math.abs(a.y - b.y) < 38) a.width = Math.max(44, Math.min(a.width, Math.abs(a.x - b.x) - 3))
    }
  }
  for (const [id, path] of space.paths) paths.set(id, stroke(path))
  return { anchors, paths, rails: space.rails.map(stroke), focus: view.focus, zoom: view.zoom }
}
