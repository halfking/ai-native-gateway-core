import {
  AmbientLight, BoxGeometry, Color, ConeGeometry, CubicBezierCurve3, DirectionalLight, Group, InstancedMesh, Mesh,
  MeshBasicMaterial, Object3D, Line, PerspectiveCamera, FogExp2, Scene, SphereGeometry,
  TubeGeometry, Vector3, WebGLRenderer,
} from 'three'
import { makeServiceScene } from './serviceScene'
import { SEGMENT_MS } from './liveFlow'
import { makeBoard, makeFloor } from './flowBoard'
import { createSpace, defaultView, moveView, type Motion, type Space } from './flowSpace'
import { projectScene, type Projection } from './flowProjection'
import { factorySample, queueFlight, reconcile, signalColor, type Flight, type Cue } from './factoryPlayback'
import { serviceStation } from './factoryServices'
import { GATEWAY_STATIONS, type GatewayTrace } from './gatewayTrace'
import { bindFlowControls } from './flowControls'
import { makeDevices, tint } from './flowSolids'
import type { FlowLayout, Journey } from './liveFlow'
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

export function createFlowScene(canvas: HTMLCanvasElement, onChange: (value: Projection) => void,
  onCue: (cue?: Cue) => void) {
  const renderer = new WebGLRenderer({ canvas, alpha: true, antialias: true, powerPreference: 'low-power' })
  const scene = new Scene()
  const camera = new PerspectiveCamera()
  scene.fog = new FogExp2(0x09172a, .00017)
  let space: Space
  let view = defaultView()
  let external: Group
  let board: ReturnType<typeof makeBoard>
  let services: ReturnType<typeof makeServiceScene>
  function position() {
    external.visible = !view.focus
    draw(performance.now(), true)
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
  const loads = new InstancedMesh(new BoxGeometry(), new MeshBasicMaterial(), MAX_JOURNEYS)
  const halos = new InstancedMesh(new SphereGeometry(1, 12, 10),
    new MeshBasicMaterial({ transparent: true, opacity: .24, depthWrite: false }), MAX_JOURNEYS)
  loads.frustumCulled = halos.frustumCulled = false
  loads.count = halos.count = 0
  dots.count = 0
  dots.frustumCulled = false
  scene.add(key, rim, new AmbientLight(0xc8ddff, 1.4), objects, dots, loads, halos, makeFloor())
  const curves = new Map<string, CubicBezierCurve3>()
  const tubes = new Map<string, MeshBasicMaterial>()
  const flights: Flight[] = []
  let pinned = false
  let tracking = ''
  let observed: GatewayTrace | undefined
  let projectedOrigin = serviceStation('analysis')
  let currentCue = ''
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
    board = makeBoard(space)
    services = makeServiceScene(space)
    objects.add(board.group, services.group)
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
    function pipe(curve: CubicBezierCurve3, progress: number) {
      const parent = external
      const material = new MeshBasicMaterial({ transparent: true, depthWrite: false })
      parent.add(new Mesh(new TubeGeometry(curve, 32, 1.6, 7), material))
      const glow = new MeshBasicMaterial({ color: 0x80ddff, transparent: true, opacity: .08, depthWrite: false })
      parent.add(new Mesh(new TubeGeometry(curve, 32, 4.5, 7), glow))
      const arrow = new Mesh(arrowhead, material)
      curve.getPoint(progress, arrow.position)
      arrow.quaternion.setFromUnitVectors(up, curve.getTangent(progress))
      parent.add(arrow)
      return material
    }
    function registerRail(curve: CubicBezierCurve3, i: number | string) {
      curves.set('rail:' + i, curve)
      curves.set('back:' + i, new CubicBezierCurve3(curve.v3, curve.v2, curve.v1, curve.v0))
    }
    space.rails.forEach(registerRail)
    // Keep the station vectors as endpoints so picking and playback cues agree.
    const security = GATEWAY_STATIONS.indexOf('security')
    const from = space.stations[security - 1], to = space.stations[security + 1]
    const lift = new Vector3(0, 100, 0)
    registerRail(new CubicBezierCurve3(from, from.clone().add(lift), to.clone().add(lift), to), 'local')
    for (const link of links) {
      const curve = space.paths.get(link.id)!
      tubes.set(link.id, pipe(curve, link.from.startsWith('client:') ? .45 : .55))
      for (const id of [link.id, ...link.sourceIds]) curves.set(id, curve)
    }
  }

  function update(next: FlowLayout, active: string[], idToTrack: string, trace?: GatewayTrace, selected = false) {
    pinned = selected
    tracking = idToTrack
    observed = trace
    layout = next
    highlight = new Set(active)
    const id = JSON.stringify([next.width, next.height, next.points.map(p => p.id), next.links.map(l => [l.id, l.sourceIds])])
    const changed = geometryKey !== id
    if (changed) rebuild(next)
    geometryKey = id
    for (const link of next.links) {
      const material = tubes.get(link.id)!
      const bright = highlighted(link)
      material.opacity = bright ? 1 : highlight.size ? .13 : .65
      material.color.setHex(bright ? 0xffdf86 : link.failure ? 0xff827d :
        link.from.startsWith('model:') ? tint.provider : link.from.startsWith('client:') ? tint.client : tint.model)
    }
    draw(performance.now(), changed)
  }

  function play(journeys: Journey[], replay = false) {
    if (reduce.matches || document.hidden || !layout) return
    const now = performance.now()
    journeys.forEach((source, i) => queueFlight(flights, source, now, tracking, MAX_JOURNEYS, replay, i * 54))
    if (!frame && flights.length) frame = requestAnimationFrame(tick)
  }

  // A lifecycle frame can arrive after the request snapshot. Reconcile only
  // tracked flights and preserve progress along their common prefix.
  function refresh(lookup: NonNullable<import('./liveFlow').StageProps['lookupTrace']>) {
    for (const flight of flights) {
      const trace = lookup(flight.source.id)
      if (!trace || flight.source.trace === trace) continue
      reconcile(flight, { ...flight.source, trace }, performance.now())
      if (!frame) frame = requestAnimationFrame(tick)
    }
  }

  function draw(now: number, reproject = false) {
    if (!layout || (document.hidden && !reproject)) return
    let count = 0, load = 0
    let cue: Cue | undefined
    const drives = board.indicators.map(() => 0)
    const blocked = GATEWAY_STATIONS.findIndex(key => observed?.stopStation === key)
    const alarm = observed?.limitOrigin ? 0xffa22c : 0xff6058
    for (const signal of board.signals) signal.show(false)
    for (const light of board.indicators) light.lamp.color.copy(light.idle)
    services.reset()
    let held = -1
    for (let i = flights.length - 1; i >= 0; i--) {
      const { journey, start } = flights[i]
      if (now < start) continue
      const sample = factorySample(journey, now - start)
      if (!sample) {
        if (journey.status === 'in_progress') flights[i].waiting = true
        else flights.splice(i, 1)
        continue
      }
      const curve = curves.get(sample.id)
      if (!curve) continue
      const retry = sample.retry
      const station = space.stations.indexOf(sample.t < .5 ? curve.v0 : curve.v3)
      const tracked = tracking === journey.id
      if (pinned && !tracked) continue
      if (tracked) cue = { id: tracking, station, returning: sample.returning, stopped: sample.stopped, retry }
      const inside = sample.id.startsWith('back:') || sample.id.startsWith('rail:')
      if (view.focus && !inside && station < 0) continue
      const tint = signalColor(journey, sample.returning || sample.stopped, retry)
      color.setHex(tint)
      if (inside && !sample.id.endsWith(':local')) board.signals[Number(sample.id.split(':')[1])].show(sample.returning || sample.id.startsWith('back:'), tint)
      if (sample.stopped) held = station
      if (station >= 0) {
        drives[station] = Math.max(drives[station], Math.abs(sample.t * 2 - 1))
        board.indicators[station].lamp.color.copy(color)
        // Join the last half of the incoming hop and first half of the next.
        const t = sample.returning ? 1 - sample.t : sample.t
        const phase = sample.stopped ? ((now - start) / SEGMENT_MS) % 1 : t < .5 ? t + .5 : t - .5
        services.sample(journey.trace, station, sample.returning, sample.stopped, phase)
      }
      if (view.focus && !inside) continue
      const radius = tracked ? 14 : journey.isProbe ? 5 : 8
      curve.getPoint(sample.t, particle.position)
      particle.scale.setScalar(radius * 1.6)
      particle.rotation.set(0, now * .003, Math.PI / 4)
      particle.updateMatrix()
      loads.setMatrixAt(load, particle.matrix)
      loads.setColorAt(load, color)
      particle.scale.setScalar(radius * 2.35)
      particle.updateMatrix()
      halos.setMatrixAt(load, particle.matrix)
      halos.setColorAt(load++, color)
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
    const branchTrace = services.error ?? observed
    services.route(branchTrace)
    const origin = serviceStation('analysis', branchTrace)
    if (reproject || origin !== projectedOrigin) {
      projectedOrigin = origin
      onChange(projectScene(camera, space, layout, view, branchTrace))
    }
    const key = cue ? [tracking, cue.station, cue.returning, cue.retry, cue.stopped].join('|') : ''
    if (key !== currentCue) { currentCue = key; onCue(cue) }
    board.indicators.forEach((light, i) => {
      const stop = i === held || (i === blocked && (!cue || cue.stopped || cue.returning))
      if ((stop && i === blocked) || (GATEWAY_STATIONS[i] === 'upstream' && observed?.dispatched &&
          (observed.status === 'failure' || observed.limitOrigin === 'upstream'))) light.lamp.color.setHex(alarm)
      light.indicator.scale.setScalar(1 + drives[i] * .12)
      light.drive(drives[i], stop)
    })
    dots.count = count
    loads.count = halos.count = load
    for (const mesh of [dots, loads, halos]) {
      mesh.instanceMatrix.needsUpdate = true
      if (mesh.instanceColor) mesh.instanceColor.needsUpdate = true
    }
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
