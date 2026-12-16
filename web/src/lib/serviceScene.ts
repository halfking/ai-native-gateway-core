import { ConeGeometry, Group, Mesh, MeshBasicMaterial, SphereGeometry, TubeGeometry, Vector3 } from 'three'
import { serviceKeys, servicePulse, serviceStation } from './factoryServices'
import { GATEWAY_STATIONS, type GatewayTrace } from './gatewayTrace'
import { makeServiceModel, serviceColors } from './serviceModels'
import { serviceBranches } from './serviceSpace'
import type { Space } from './flowSpace'

export function makeServiceScene(space: Space) {
  const group = new Group()
  const paths = serviceBranches(space)
  const radius = 1.65 * space.serviceScale
  const up = new Vector3(0, 1, 0)
  const sphere = new SphereGeometry(radius * 4, 12, 8)
  const cone = new ConeGeometry(radius * 3.5, radius * 8, 8)
  const devices = serviceKeys.map(key => {
    const model = makeServiceModel(key)
    model.group.position.copy(space.services[key])
    model.group.scale.setScalar(space.serviceScale)
    const color = serviceColors[key]
    const wire = new MeshBasicMaterial({ color, transparent: true, depthWrite: false })
    const tube = new Mesh(new TubeGeometry(paths[key], 32, radius, 6), wire)
    tube.name = 'branch:' + key
    const arrow = new Mesh(cone, wire)
    const dot = new Mesh(sphere, new MeshBasicMaterial({ color }))
    dot.name = 'signal:' + key
    const glow = new Mesh(sphere, new MeshBasicMaterial({ color, transparent: true, opacity: .34, depthWrite: false }))
    glow.scale.setScalar(2.75)
    dot.add(glow)
    group.add(model.group, tube, arrow, dot)
    function align() {
      paths[key].getPoint(.54, arrow.position)
      arrow.quaternion.setFromUnitVectors(up, paths[key].getTangent(.54))
    }
    align()
    return { key, model, wire, tube, dot, align }
  })

  // Only the error pickup can change with the inspected request. Reuse the
  // machine, materials and signal, and release the superseded buffer immediately.
  let origin = serviceStation('analysis')
  function route(trace?: GatewayTrace) {
    const next = serviceStation('analysis', trace)
    if (next === origin) return false
    origin = next
    const { tube, align } = devices.find(d => d.key === 'analysis')!
    paths.analysis = serviceBranches(space, trace).analysis
    tube.geometry.dispose()
    tube.geometry = new TubeGeometry(paths.analysis, 32, radius, 6)
    align()
    return true
  }

  let error: GatewayTrace | undefined
  function reset() {
    error = undefined
    for (const d of devices) {
      d.dot.visible = false
      d.wire.opacity = d.key === 'analysis' && !origin ? .44 : .7
      d.model.animate(0, 0)
    }
  }
  function sample(trace: GatewayTrace | undefined, station: number, returning: boolean, stopped: boolean, phase: number) {
    if (station < 0 || !trace?.services) return
    for (const d of devices) {
      const pulse = servicePulse(d.key, trace, GATEWAY_STATIONS[station], returning, stopped)
      if (!pulse) continue
      if (d.key === 'analysis') {
        // Flights arrive newest first. The newest *failure at its pickup*
        // owns this cable until the pulse ends, even if a newer request succeeds.
        if (error) continue
        error = trace
        route(trace)
      }
      d.wire.opacity = pulse === 'linked' ? .48 + .52 * Math.sin(Math.PI * phase) : 1
      d.model.animate(1, phase)
      if (pulse === 'flow') {
        paths[d.key].getPoint(phase, d.dot.position)
        d.dot.visible = true
      }
    }
  }
  reset()
  return { group, route, reset, sample, get error() { return error } }
}
