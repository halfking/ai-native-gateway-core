import { CubicBezierCurve3, MathUtils, PerspectiveCamera, Vector3 } from 'three'
import { GATEWAY_STATIONS } from './gatewayTrace'
import { GATEWAY_CORE_ID } from '../types/liveTopology'
import { placeServices } from './serviceSpace'
import type { FlowLayout } from './liveFlow'

export type Space = ReturnType<typeof createSpace>
export type View = ReturnType<typeof defaultView>
export type Motion = Partial<View>
export const defaultView = () => ({ yaw: .19, tilt: .64, zoom: 1, x: 0, y: 0, focus: false })

export function moveView(view: View, delta: Motion) {
  const { clamp } = MathUtils
  view.yaw += delta.yaw ?? 0
  view.tilt = clamp(view.tilt + (delta.tilt ?? 0), -.12, 1.32)
  view.zoom = clamp(view.zoom * (delta.zoom ?? 1), .55, 3.6)
  view.x = clamp(view.x + (delta.x ?? 0), -.65, .65)
  view.y = clamp(view.y + (delta.y ?? 0), -.65, .65)
}

// The conveyor doubles back on phones, keeping all six machine footprints
// large enough to inspect. Paths, hit targets and the moving load share anchors.
function boardSpace({ width, height, points, links }: FlowLayout) {
  const folded = width < 700 && !(width >= 640 && height < 440)
  const columns = folded ? 3 : GATEWAY_STATIONS.length
  const pitch = 166
  const compact = height < 490
  const stationScale = compact ? .78 : .9
  const deviceScale = compact ? .72 : .84
  const half = columns * pitch / 2
  const depth = folded ? 187 : 81
  const board = new Vector3(0, 0, -48)
  const stations = GATEWAY_STATIONS.map((_, i) => {
    const front = i >= columns
    const col = front ? 2 * columns - i - 1 : i
    return new Vector3((col - (columns - 1) / 2) * pitch, 40, board.z + (folded ? front ? 106 : -106 : 0))
  })
  const anchors = new Map<string, Vector3>()
  const scale = new Map<string, number>()
  const span = folded ? 362 : MathUtils.clamp(width / height * 396, 735, 962)
  const stretch = folded ? 2.45 : MathUtils.clamp(height / width * 1.97, .84, 1.5)
  const banks = {
    client: { y: 44 + 103 * stretch, z: board.z - depth - 51 * stretch, spread: 1, shift: -.055 },
    model: { y: -66 * stretch, z: board.z + depth + 57 * stretch, spread: .9, shift: .025 },
    provider: { y: -66 * stretch - (folded ? 128 : 82 * stretch), z: board.z + depth + 57 * stretch + (folded ? 114 : 76 * stretch), spread: .84, shift: .05 },
  }
  const core = new Vector3(0, -23, board.z + depth + 8)
  for (const column of ['client', 'model', 'provider'] as const) {
    const group = points.filter(n => n.column === column)
    const { y, z, spread, shift } = banks[column]
    const step = Math.min(370, span * spread / Math.max(group.length - 1, 1))
    group.forEach(({ id }, i) => {
      const k = i - (group.length - 1) / 2
      const arc = group.length < 3 ? 0 : (2 * k / (group.length - 1)) ** 2
      anchors.set(id, new Vector3(k * step + span * shift, y + arc * 9, z + arc * 26 - k * step * .18))
      scale.set(id, deviceScale * MathUtils.clamp(step / 82, .73, folded ? 1.12 : 1.26))
    })
  }
  anchors.set(GATEWAY_CORE_ID, core)
  const paths = new Map<string, CubicBezierCurve3>()
  for (const link of links) {
    const start = link.from === GATEWAY_CORE_ID ? stations.at(-1)! : anchors.get(link.from)!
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
    return new CubicBezierCurve3(start, start.clone().lerp(end, 1 / 3), start.clone().lerp(end, 2 / 3), end)
  })
  // A rejection may leave every tier except the client empty. Reserve those
  // positions so the service devices never drift on top of the conveyor.
  const tiers = Object.values(banks).map(({ y, z, shift }) => new Vector3(span * shift, y, z))
  return { width, height, tiers, anchors, scale, board, pitch, stations, stationScale, paths, rails, half, depth, folded }
}

export function createSpace(layout: FlowLayout) {
  const space = boardSpace(layout)
  const camera = new PerspectiveCamera()
  frameSpace(camera, space, defaultView())
  const services = placeServices(camera, space.width, space.height, space.folded)
  const scale = MathUtils.clamp(Math.min(space.width / 54, space.height / 18), 15, 32)
  const serviceScale = scale * 2 * camera.position.length() / (32 * camera.projectionMatrix.elements[5] * space.height)
  return { ...space, services, serviceScale }
}

export function project(v: Vector3, camera: PerspectiveCamera, size: { width: number; height: number }) {
  const p = v.clone().project(camera)
  return { x: (p.x + 1) * size.width / 2, y: (1 - p.y) * size.height / 2, depth: p.z }
}

// Keep all tiers in frame when rotating the overview. Fit to the active
// orientation before applying the user's zoom and screen-space translation.
export function frameSpace(camera: PerspectiveCamera, space: ReturnType<typeof boardSpace> & Partial<Pick<Space, 'services'>>, view: View) {
  const { width, height, anchors, stations, board } = space
  const center = view.focus ? board : new Vector3()
  const radius = space.folded ? 1280 : 1720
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
  const corners = [-1, 1].flatMap(side => [-1, 1].flatMap(depth => [-26, 74].map(y =>
    board.clone().add(new Vector3(side * space.half, y, depth * space.depth)))))
  const bounds = view.focus ? corners : [...space.tiers, ...anchors.values(), ...stations, ...corners]
  if (space.services) bounds.push(...Object.values(space.services))
  const projected = bounds.map(v => v.clone().project(camera))
  const xs = projected.map(p => p.x)
  const ys = projected.map(p => p.y)
  const left = Math.min(...xs), right = Math.max(...xs)
  const top = Math.max(...ys), bottom = Math.min(...ys)
  const margin = space.folded ? width * .075 : width * (space.services ? .084 : .202)
  // Reserve a clear area for the two independently expanding request docks.
  const compact = height < 440
  const above = compact ? width < 960 ? 86 : 73 : space.folded ? 122 : view.focus ? 96 : 109
  const below = compact ? 47 : 65
  const fit = Math.min((2 - 4 * margin / width) / (right - left),
    2 * Math.max(.2, 1 - (above + below) / height) / (top - bottom))
  camera.zoom = fit * view.zoom
  camera.updateProjectionMatrix()
  camera.projectionMatrix.elements[8] = (left + right) * fit / 2 - view.x * 2
  camera.projectionMatrix.elements[9] = (top + bottom) * fit / 2 + view.y * 2 + (above - below) / height
  camera.projectionMatrixInverse.copy(camera.projectionMatrix).invert()
}
