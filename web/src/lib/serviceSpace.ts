import { CubicBezierCurve3, Vector3, type PerspectiveCamera } from 'three'
import { serviceStation, type ServiceKey } from './factoryServices'
import { GATEWAY_STATIONS, type GatewayTrace } from './gatewayTrace'
import type { Space } from './flowSpace'

// Pick the unused sides of the overview once, then keep the devices fixed in
// world space. Orbit, pan, zoom and the two ends of every tube move together.
export function placeServices(camera: PerspectiveCamera, width: number, height: number, folded: boolean) {
  function spot(x: number, y: number, z: number) {
    const depth = new Vector3(0, 0, z).project(camera).z
    return new Vector3(2 * x - 1, 1 - 2 * y / height, depth).unproject(camera)
  }
  const top = height < 400 ? 75 : 94
  const span = height - top - 42
  if (folded) {
    return {
      memora: spot(.21, top + span * .21, -205), governance: spot(.79, top + span * .21, -215),
      probe: spot(.145, top + span * .61, 166), analysis: spot(.5, top + span * .62, 198),
      intent: spot(.855, top + span * .61, 165),
    }
  }
  return {
    governance: spot(.14, Math.max(151, top + span * .32), -186),
    memora: spot(.092, top + span * .79, 123),
    intent: spot(.825, top + span * .12, -216),
    probe: spot(.922, top + span * .47, -34),
    analysis: spot(.847, top + span * .84, 183),
  }
}

export function serviceBranches(space: Space, trace?: GatewayTrace) {
  function branch(key: ServiceKey) {
    const module = space.services[key]
    const station = serviceStation(key, trace)
    const socket = station ? space.stations[GATEWAY_STATIONS.indexOf(station)] : space.board
    const fromBoard = key === 'analysis' || key === 'memora'
    const bend = fromBoard ? 1 : -1
    const dock = socket.clone()
    dock.y += 55
    dock.z += bend * 106
    const tip = module.clone().lerp(dock, .35)
    tip.y += 18
    if (!space.folded && key === 'governance') tip.y += 95
    if (!space.folded && key === 'analysis') {
      // Keep the failure trace above the model row until it clears the line.
      tip.x = module.x
      tip.y += 108
    }
    return fromBoard ? new CubicBezierCurve3(socket, dock, tip, module)
      : new CubicBezierCurve3(module, tip, dock, socket)
  }
  return {
    governance: branch('governance'), intent: branch('intent'), probe: branch('probe'),
    analysis: branch('analysis'), memora: branch('memora'),
  }
}
