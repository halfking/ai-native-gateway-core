import {
  AmbientLight, Color, ConeGeometry, CubicBezierCurve3, DirectionalLight, Group, InstancedMesh, Mesh,
  MeshBasicMaterial, Object3D, Line, PerspectiveCamera, FogExp2, Scene, SphereGeometry,
  TubeGeometry, Vector3, WebGLRenderer,
} from 'three'
import { makeBoard, makeFloor } from './flowBoard'
import { createSpace, defaultView, moveView, type Motion, type Space } from './flowSpace'
import { projectScene, type Projection } from './flowProjection'
import { throughGateway } from './flowFlight'
import { bindFlowControls } from './flowControls'
import { makeDevices, tint } from './flowSolids'
import { SEGMENT_MS, sampleJourney, type FlowLayout, type Journey } from './liveFlow'
import { isEdgeHighlighted } from './liveTopologyLayout'
import type { TopoLayoutEdge } from '../types/liveTopology'

const MAX_JOURNEYS = 36
const TRAIL = 5

function disposeTree(group: Object3D) {
  const resources = new Set<{ dispose(): void }>()
  group.traverse(obj => {
    if (!(obj instanceof Mesh || obj instanceof Line)) return
    resources.add(obj.geometry)
    resources.add(obj.material)
    if (obj instanceof InstancedMesh) resources.add(obj)
  })
  resources.forEach(resource => resource.dispose())
  group.clear()
}

export function createFlowScene(canvas: HTMLCanvasElement, onChange: (value: Projection) => void) {
  const renderer = new WebGLRenderer({ canvas, alpha: true, antialias: true, powerPreference: 'low-power' })
  const scene = new Scene()
  const camera = new PerspectiveCamera()
  scene.fog = new FogExp2(0x09172a, .00029)
  let space: Space
  let view = defaultView()
  let external: Group
  let board: ReturnType<typeof makeBoard>
  function position() {
    external.visible = !view.focus
    onChange(projectScene(camera, space, layout, view))
    draw(performance.now())
  }
  function move(motion: Motion) {
    moveView(view, motion)
    position()
  }
  function home(focus = false) {
    view = { ...defaultView(), focus }
    position()
  }
  const key = new DirectionalLight(0xb7efff, 3.2)
  key.position.set(-3, 7, 5)
  const rim = new DirectionalLight(0x82aaff, 4.8)
  rim.position.set(3, 5, -6)
  const objects = new Group()
  const dots = new InstancedMesh(new SphereGeometry(1, 10, 8), new MeshBasicMaterial(), MAX_JOURNEYS * TRAIL)
  dots.count = 0
  dots.frustumCulled = false
  scene.add(key, rim, new AmbientLight(0xc8ddff, 1.4), objects, dots, makeFloor())
  const curves = new Map<string, CubicBezierCurve3>()
  const tubes = new Map<string, MeshBasicMaterial>()
  interface Flight { source: Journey; journey: Journey; start: number; waiting?: boolean }
  const flights: Flight[] = []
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
    space = createSpace(layout)
    external = new Group()
    external.visible = !view.focus
    objects.add(external)
    const device = makeDevices()
    board = makeBoard(space, device)
    objects.add(board.group)
    for (const node of points) {
      if (node.column === 'gateway') continue
      const obj = device(node.column)
      const scale = space.scale.get(node.id)!
      obj.scale.setScalar(scale)
      obj.rotation.y = .08
      obj.position.copy(space.anchors.get(node.id)!)
      obj.position.y -= 16 * scale
      external.add(obj)
    }
    const arrowhead = new ConeGeometry(5, 11, 8)
    const up = new Vector3(0, 1, 0)
    function pipe(curve: CubicBezierCurve3, progress: number, rail = false) {
      const parent = rail ? objects : external
      const material = new MeshBasicMaterial({ transparent: true, depthWrite: false })
      parent.add(new Mesh(new TubeGeometry(curve, 32, rail ? 2.4 : 1.6, 7), material))
      const glow = new MeshBasicMaterial({ color: rail ? 0x55dcff : 0x80ddff, transparent: true, opacity: .08, depthWrite: false })
      parent.add(new Mesh(new TubeGeometry(curve, 32, rail ? 6 : 4.5, 7), glow))
      const arrow = new Mesh(arrowhead, material)
      curve.getPoint(progress, arrow.position)
      arrow.quaternion.setFromUnitVectors(up, curve.getTangent(progress))
      parent.add(arrow)
      return material
    }
    space.rails.forEach((curve, i) => {
      const mat = pipe(curve, .5, true)
      mat.color.setHex(0x85f6ff)
      curves.set('rail:' + i, curve)
      curves.set('back:' + i, new CubicBezierCurve3(curve.v3, curve.v2, curve.v1, curve.v0))
    })
    for (const link of links) {
      const curve = space.paths.get(link.id)!
      tubes.set(link.id, pipe(curve, link.from.startsWith('client:') ? .45 : .55))
      for (const id of [link.id, ...link.sourceIds]) curves.set(id, curve)
    }
  }

  function update(next: FlowLayout, active: string[]) {
    layout = next
    highlight = new Set(active)
    const id = JSON.stringify([next.width, next.height, next.points.map(p => p.id), next.links.map(l => [l.id, l.sourceIds])])
    if (geometryKey !== id) {
      rebuild(next)
      onChange(projectScene(camera, space, layout, view))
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
      flights.push({ source: journey, journey: throughGateway(journey), start: now + i * 54 })
    })
    if (flights.length > MAX_JOURNEYS) flights.splice(0, flights.length - MAX_JOURNEYS)
    if (!frame && flights.length) frame = requestAnimationFrame(tick)
  }

  // A lifecycle frame can arrive after the request snapshot. Reconcile only
  // tracked flights and preserve progress along their common prefix.
  function refresh(lookup: NonNullable<import('./liveFlow').StageProps['lookupTrace']>) {
    for (const flight of flights) {
      const trace = lookup(flight.source.id)
      if (!trace || flight.source.trace === trace) continue
      flight.source = { ...flight.source, trace }
      const next = throughGateway(flight.source)
      const old = flight.journey
      let n = 0
      while (n < old.edges.length && old.edges[n] === next.edges[n]) n++
      if (n === old.edges.length && n === next.edges.length && next.status === old.status) continue
      flight.start = Math.max(flight.start, performance.now() - n * SEGMENT_MS)
      flight.journey = next
      flight.waiting = false
      if (!frame) frame = requestAnimationFrame(tick)
    }
  }

  function draw(now: number) {
    if (document.hidden || !layout) return
    let count = 0
    for (const light of board.indicators) {
      light.lamp.color.copy(light.idle)
      light.indicator.scale.setScalar(1)
    }
    for (let i = flights.length - 1; i >= 0; i--) {
      const { journey, start } = flights[i]
      if (now < start) continue
      const sample = sampleJourney(journey, now - start)
      if (!sample) {
        if (journey.status === 'in_progress') flights[i].waiting = true
        else flights.splice(i, 1)
        continue
      }
      const curve = curves.get(sample.id)
      if (!curve || (view.focus && !/^(rail|back):/.test(sample.id))) continue
      color.setHex(journey.status === 'failure' ? 0xff7770 : journey.status === 'rate_limited' ? 0xffc453 :
        sample.returning ? 0x55ffc6 : 0x8aeaff)
      const station = space.stations.indexOf(sample.t < .5 ? curve.v0 : curve.v3)
      if (station >= 0) {
        const light = board.indicators[station]
        light.indicator.scale.setScalar(1.13)
        light.lamp.color.copy(color).multiplyScalar(1.8)
      }
      for (let j = 0; j < TRAIL; j++) {
        const t = sample.t + (sample.returning ? 1 : -1) * j * .032
        if (t < 0 || t > 1) break
        curve.getPoint(t, particle.position)
        particle.scale.setScalar((journey.isProbe ? 4 : 6.2) * (1 - j * .19))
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
    if (flights.some(f => !f.waiting)) frame = requestAnimationFrame(tick)
  }

  function reset() {
    cancelAnimationFrame(frame)
    frame = 0
    flights.length = 0
    draw(performance.now())
  }
  document.addEventListener('visibilitychange', reset)
  reduce.addEventListener('change', reset)
  const unbind = bindFlowControls(canvas.parentElement!, move, home)
  function dispose() {
    unbind()
    document.removeEventListener('visibilitychange', reset)
    reduce.removeEventListener('change', reset)
    cancelAnimationFrame(frame)
    disposeTree(scene)
    renderer.dispose()
  }
  return { update, play, reset, dispose, move, home, refresh }
}
