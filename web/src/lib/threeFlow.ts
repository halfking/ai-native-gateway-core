import {
  AmbientLight, Color, ConeGeometry, CubicBezierCurve3, DirectionalLight, Group, InstancedMesh, Mesh,
  MeshBasicMaterial, Object3D, OrthographicCamera, Scene, SphereGeometry,
  TubeGeometry, Vector3, WebGLRenderer,
} from 'three'
import { makeDevices, tint } from './flowSolids'
import { sampleJourney, type FlowLayout, type Journey } from './liveFlow'
import { isEdgeHighlighted } from './liveTopologyLayout'
import type { TopoLayoutEdge } from '../types/liveTopology'

const MAX_JOURNEYS = 36
const TRAIL = 5
const elevation = Math.PI / 5
const sin = Math.sin(elevation)
const cos = Math.cos(elevation)

function disposeTree(group: Object3D) {
  const resources = new Set<{ dispose(): void }>()
  group.traverse(obj => {
    if (!(obj instanceof Mesh)) return
    resources.add(obj.geometry)
    resources.add(obj.material)
    if (obj instanceof InstancedMesh) resources.add(obj)
  })
  resources.forEach(resource => resource.dispose())
  group.clear()
}

export function createFlowScene(canvas: HTMLCanvasElement) {
  const renderer = new WebGLRenderer({ canvas, alpha: true, antialias: true, powerPreference: 'low-power' })
  const scene = new Scene()
  const camera = new OrthographicCamera(-1, 1, 1, -1, 1, 12000)
  camera.position.set(0, 5000 * sin, 5000 * cos)
  camera.lookAt(0, 0, 0)
  const key = new DirectionalLight(0xb7efff, 3.2)
  key.position.set(-3, 7, 5)
  const rim = new DirectionalLight(0x82aaff, 4.8)
  rim.position.set(3, 5, -6)
  const objects = new Group()
  const dots = new InstancedMesh(new SphereGeometry(1, 10, 8), new MeshBasicMaterial(), MAX_JOURNEYS * TRAIL)
  dots.count = 0
  dots.frustumCulled = false
  scene.add(key, rim, new AmbientLight(0xc8ddff, 1.4), objects, dots)
  const curves = new Map<string, CubicBezierCurve3>()
  const tubes = new Map<string, MeshBasicMaterial>()
  const flights: { journey: Journey; start: number }[] = []
  let geometryKey = ''
  let highlight = new Set<string>()
  let layout: FlowLayout
  let frame = 0
  let last = 0
  const particle = new Object3D()
  const color = new Color()
  const reduce = window.matchMedia('(prefers-reduced-motion: reduce)')

  function highlighted(link: TopoLayoutEdge) {
    return isEdgeHighlighted(highlight, link.id, link.sourceIds)
  }

  function rebuild({ width, height, points, links }: FlowLayout) {
    disposeTree(objects)
    curves.clear()
    tubes.clear()
    renderer.setPixelRatio(Math.min(window.devicePixelRatio || 1, width < 600 ? 1.5 : 2))
    renderer.setSize(width, height, false)
    Object.assign(camera, { left: -width / 2, right: width / 2, top: height / 2, bottom: -height / 2 })
    camera.updateProjectionMatrix()
    // Inverse orthographic projection. Raising the control points bends the paths in depth
    // without shifting their visible centreline away from the pointer targets.
    const world = (x: number, y: number, up = 0) =>
      new Vector3(x - width / 2, up, (y - height / 2 + up * cos) / sin)
    const device = makeDevices()
    for (const node of points) {
      const obj = device(node.column)
      const core = node.column === 'gateway'
      const scale = Math.min(height / 680, core ? 1.15 : 1.3, node.width / (core ? 124 : 66))
      obj.scale.setScalar(scale)
      obj.position.copy(world(node.x, node.y + (core ? 10 : 5) * scale))
      objects.add(obj)
    }
    const arrowhead = new ConeGeometry(5, 11, 8)
    const up = new Vector3(0, 1, 0)
    for (const link of links) {
      const [a, b, c, d] = link.path.map((p, i) => world(p.x, p.y, i === 1 || i === 2 ? 15 : 0))
      const curve = new CubicBezierCurve3(a, b, c, d)
      const material = new MeshBasicMaterial({ transparent: true, depthWrite: false })
      objects.add(new Mesh(new TubeGeometry(curve, 32, 1.6, 6, false), material))
      const arrow = new Mesh(arrowhead, material)
      const progress = link.from.startsWith('client:') ? .43 : .62
      curve.getPoint(progress, arrow.position)
      arrow.quaternion.setFromUnitVectors(up, curve.getTangent(progress))
      objects.add(arrow)
      tubes.set(link.id, material)
      for (const id of [link.id, ...link.sourceIds]) curves.set(id, curve)
    }
  }

  function update(next: FlowLayout, active: string[]) {
    layout = next
    highlight = new Set(active)
    const id = JSON.stringify([next.width, next.height, next.points.map(p => p.id), next.links.map(l => [l.id, l.sourceIds])])
    if (geometryKey !== id) {
      rebuild(next)
      geometryKey = id
    }
    for (const link of next.links) {
      const material = tubes.get(link.id)!
      const bright = highlighted(link)
      material.opacity = bright ? 1 : highlight.size ? .13 : .65
      material.color.setHex(bright ? 0xffdf86 : link.failure ? 0xff827d :
        link.from.startsWith('model:') ? tint.provider : link.from.startsWith('client:') ? tint.client : tint.model)
    }
    draw(performance.now())
  }

  function play(journeys: Journey[]) {
    if (reduce.matches || document.hidden || !layout) return
    const now = performance.now()
    journeys.forEach((journey, i) => {
      const prev = flights.findIndex(f => f.journey.id === journey.id)
      if (prev >= 0) flights.splice(prev, 1)
      flights.push({ journey, start: now + i * 32 })
    })
    if (flights.length > MAX_JOURNEYS) flights.splice(0, flights.length - MAX_JOURNEYS)
    if (!frame && flights.length) frame = requestAnimationFrame(tick)
  }

  function draw(now: number) {
    if (document.hidden || !layout) return
    let count = 0
    for (let i = flights.length - 1; i >= 0; i--) {
      const { journey, start } = flights[i]
      if (now < start) continue
      const sample = sampleJourney(journey, now - start)
      if (!sample) { flights.splice(i, 1); continue }
      const curve = curves.get(sample.id)
      if (!curve) continue
      color.setHex(journey.status === 'failure' ? 0xff7770 : journey.status === 'rate_limited' ? 0xffc453 :
        sample.returning ? 0x55ffc6 : 0x8aeaff)
      for (let j = 0; j < TRAIL; j++) {
        const t = sample.t + (sample.returning ? 1 : -1) * j * .032
        if (t < 0 || t > 1) break
        curve.getPoint(t, particle.position)
        particle.scale.setScalar((journey.isProbe ? 3 : 4.4) * (1 - j * .19))
        particle.updateMatrix()
        dots.setMatrixAt(count, particle.matrix)
        dots.setColorAt(count++, color)
      }
    }
    dots.count = count
    dots.instanceMatrix.needsUpdate = true
    if (dots.instanceColor) dots.instanceColor.needsUpdate = true
    renderer.render(scene, camera)
    last = now
  }

  function tick(now: number) {
    frame = 0
    if (now - last >= 30) draw(now)
    if (flights.length) frame = requestAnimationFrame(tick)
  }

  function reset() {
    cancelAnimationFrame(frame)
    frame = 0
    flights.length = 0
    draw(performance.now())
  }
  document.addEventListener('visibilitychange', reset)
  reduce.addEventListener('change', reset)
  function dispose() {
    document.removeEventListener('visibilitychange', reset)
    reduce.removeEventListener('change', reset)
    cancelAnimationFrame(frame)
    disposeTree(scene)
    renderer.dispose()
  }
  return { update, play, reset, dispose }
}
