import { CubicBezierCurve3, MathUtils, PerspectiveCamera, Vector3 } from 'three'
import { GATEWAY_CORE_ID } from '../types/liveTopology'
import type { FlowLayout } from './liveFlow'

export type Space = ReturnType<typeof createSpace>
export type View = ReturnType<typeof defaultView>
export type Motion = Partial<View>
export const defaultView = () => ({ yaw: .38, tilt: .57, zoom: 1, x: 0, y: 0, focus: false })

export function moveView(view: View, delta: Motion) {
  const { clamp } = MathUtils
  view.yaw += delta.yaw ?? 0
  view.tilt = clamp(view.tilt + (delta.tilt ?? 0), -.12, 1.32)
  view.zoom = clamp(view.zoom * (delta.zoom ?? 1), .55, 3.6)
  view.x = clamp(view.x + (delta.x ?? 0), -.65, .65)
  view.y = clamp(view.y + (delta.y ?? 0), -.65, .65)
}

// Distances are in scene units. Tier offsets, curved banks of devices and the
// four sockets on the switchboard remain fixed when the observer moves.
export function createSpace({ width, height, points, links }: FlowLayout) {
  const span = MathUtils.clamp(width / height * 588, 326, 1170)
  const pitch = Math.min(210, span * .268)
  const stations = [-1.5, -.5, .5, 1.5].map(k => new Vector3(k * pitch, 67, -63))
  const anchors = new Map<string, Vector3>()
  const scale = new Map<string, number>()
  const banks = {
    client: { y: 180, z: -207, spread: .99, shift: -.14 },
    model: { y: -78, z: 76, spread: .86, shift: .07 },
    provider: { y: -178, z: 187, spread: .75, shift: .075 },
  }
  const board = new Vector3(0, 43, -63)
  const core = new Vector3(0, 13, 17)
  for (const column of ['client', 'model', 'provider'] as const) {
    const group = points.filter(n => n.column === column)
    const { y, z, spread, shift } = banks[column]
    const step = Math.min(355, span * spread / Math.max(group.length - 1, 1))
    group.forEach(({ id }, i) => {
      const k = i - (group.length - 1) / 2
      const arc = group.length < 3 ? 0 : (2 * k / (group.length - 1)) ** 2
      anchors.set(id, new Vector3(k * step + span * shift, y + arc * 9, z + arc * 26 - k * step * .18))
      scale.set(id, MathUtils.clamp(step / 80, .78, column === 'client' ? 1.85 : 1.5))
    })
  }
  anchors.set(GATEWAY_CORE_ID, core)
  const paths = new Map<string, CubicBezierCurve3>()
  for (const link of links) {
    const start = link.from === GATEWAY_CORE_ID ? stations[3] : anchors.get(link.from)!
    const end = link.to === GATEWAY_CORE_ID ? stations[0] : anchors.get(link.to)!
    const a = start.clone()
    const b = end.clone()
    const dz = end.z - start.z
    a.z += dz * .72
    b.z -= dz * .72
    a.y -= 12
    b.y += 30
    paths.set(link.id, new CubicBezierCurve3(start, a, b, end))
  }
  const rails = stations.slice(1).map((end, i) => {
    const start = stations[i]
    return new CubicBezierCurve3(start, start.clone().add(new Vector3(pitch * .32, 18, 0)),
      end.clone().add(new Vector3(-pitch * .32, 18, 0)), end)
  })
  return { width, height, anchors, scale, board, pitch, stations, paths, rails }
}

export function project(v: Vector3, camera: PerspectiveCamera, size: { width: number; height: number }) {
  const p = v.clone().project(camera)
  return { x: (p.x + 1) * size.width / 2, y: (1 - p.y) * size.height / 2, depth: p.z }
}

// Keep all tiers in frame when rotating the overview. Fit to the active
// orientation before applying the user's zoom and screen-space translation.
export function frameSpace(camera: PerspectiveCamera, space: Space, view: View) {
  const { width, height, anchors, stations, board } = space
  const center = view.focus ? board : new Vector3()
  const radius = view.focus ? 790 : 1010
  const position = ({ yaw, tilt }: View) => {
    camera.position.setFromSphericalCoords(radius, Math.PI / 2 - tilt, yaw).add(center)
    camera.lookAt(center)
    camera.updateMatrixWorld()
  }
  camera.aspect = width / height
  camera.fov = 34
  camera.near = 1
  camera.far = 4000
  camera.zoom = 1
  camera.updateProjectionMatrix()
  position(view)
  const bounds = view.focus ? [
    ...stations,
    ...[-1, 1].flatMap(side => [-1, 1].map(depth =>
      board.clone().add(new Vector3(side * space.pitch * 2, 0, depth * 56)))),
  ] : [...anchors.values(), ...stations]
  const projected = bounds.map(v => v.clone().project(camera))
  const xs = projected.map(p => p.x)
  const ys = projected.map(p => p.y)
  const left = Math.min(...xs), right = Math.max(...xs)
  const top = Math.max(...ys), bottom = Math.min(...ys)
  const margin = view.focus ? Math.min(38, width * .05) : Math.min(74, width * .125)
  const fit = Math.min((2 - 4 * margin / width) / (right - left),
    (2 - (view.focus ? 240 : 276) / height) / (top - bottom), view.focus ? 3.2 : 1.3)
  camera.zoom = Math.max(.1, fit) * view.zoom
  camera.updateProjectionMatrix()
  camera.projectionMatrix.elements[8] = (left + right) * fit / 2 - view.x * 2
  camera.projectionMatrix.elements[9] = (top + bottom) * fit / 2 + view.y * 2 - (view.focus ? 34 : 16) / height
  camera.projectionMatrixInverse.copy(camera.projectionMatrix).invert()
}
