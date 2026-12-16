import { ExtrudeGeometry, Group, IcosahedronGeometry, LatheGeometry, Shape, Vector2, type Material } from 'three'
import type { ServiceKey } from './factoryServices'
import { glass, lit, workshop } from './flowWorkshop'

export const serviceColors: Record<ServiceKey, number> = {
  governance: 0x54f1be, intent: 0xffbd51, probe: 0x52dfff, analysis: 0xff786e, memora: 0xbfa1ff,
}

export function makeServiceModel(key: ServiceKey) {
  const { add, axle, box, ring, batch, hull, rim, recess, white } = workshop()
  const group = new Group()
  const fixed = new Group()
  const head = new Group()
  group.add(fixed, head)
  const color = serviceColors[key]
  const lamp = lit(color)
  const idle = lamp.color.clone()
  const glow = glass(color, .32)
  axle(fixed, hull, 0, -21, 0, 31, 8)
  axle(fixed, lamp, 0, -17, 0, 31.5, 3)
  axle(fixed, recess, 0, -15, 0, 29, 3)
  const halo = ring(fixed, glow, 0, -17, 0, 33, 1.1)

  // Thick solid strokes stay legible at phone scale and when orbiting the board.
  function stroke(parent: Group, mat: Material, x: number, y: number, u: number, v: number, z: number, width: number) {
    const length = Math.hypot(u - x, v - y)
    box(parent, mat, (x + u) / 2, (y + v) / 2, z, length + width / 2, width, 3).rotation.z = Math.atan2(v - y, u - x)
  }

  let drive: (pulse: number, power: number, phase: number) => void
  if (key === 'governance') {
    const shield = new Shape()
    shield.moveTo(0, 21)
    shield.lineTo(21, 14)
    shield.quadraticCurveTo(22, -11, 0, -22)
    shield.quadraticCurveTo(-22, -11, -21, 14)
    shield.closePath()
    const plate = new ExtrudeGeometry(shield, { depth: 4, bevelSize: .8, bevelThickness: .7, bevelSegments: 1 })
    add(head, plate, lamp, 0, 0, -3)
    add(head, plate, hull, 0, 0, -1.5).scale.set(.81, .81, 1)
    stroke(head, white, -10, 1, -3, -6, 4.5, 5)
    stroke(head, white, -3, -6, 11, 8, 4.5, 5)
    batch(head)
    head.rotation.x = -.43
    drive = pulse => { head.position.y = 6 + 4 * pulse }
  } else if (key === 'intent') {
    const node = new IcosahedronGeometry(6, 1)
    const branches = new Group()
    branches.rotation.x = -.4
    fixed.add(branches)
    axle(fixed, rim, 0, -9, 0, 6, 10)
    for (const x of [-22, 0, 22]) {
      const y = x === 0 ? 21 : 11
      stroke(branches, lamp, 0, 0, x, y, 0, 4)
      add(branches, node, lamp, x, y, 0)
    }
    add(head, node, white, 0, 0, 0).scale.setScalar(1.4)
    add(head, new IcosahedronGeometry(12), glass(color, .42), 0, 0, 0)
    drive = pulse => { head.scale.setScalar(1 + pulse * .4) }
  } else if (key === 'probe') {
    axle(fixed, rim, 0, -8, 0, 8, 13)
    head.position.y = -3
    head.rotation.set(0, 0, .78, 'YXZ')
    // Closed bowl with a raised rim and a receiver on the dish axis.
    const profile = [[0, -2], [8, -2], [16, 2], [23, 10], [21, 10], [14, 4], [0, 1]]
    add(head, new LatheGeometry(profile.map(([r, y]) => new Vector2(r, y)), 24), rim, 0, 0, 0)
    ring(head, lamp, 0, 10, 0, 22, 2)
    axle(head, white, 0, 15, 0, 2, 28)
    add(head, new IcosahedronGeometry(5.5, 1), lamp, 0, 30, 0)
    drive = (_, power, phase) => { head.rotation.y = .2 + power * Math.sin(phase * Math.PI * 2) * .8 }
  } else if (key === 'analysis') {
    axle(fixed, rim, 0, -11, 0, 10, 8)
    box(head, hull, 0, 0, -2, 52, 37, 10)
    box(head, lamp, 0, 0, 3, 52, 37, 3)
    box(head, recess, 0, 0, 5, 47, 32, 2)
    const points = [[-19, 0], [-11, 0], [-5, 10], [3, -10], [9, 0], [19, 0]]
    for (let i = 1; i < points.length; i++) {
      const [x, y] = points[i - 1], [u, v] = points[i]
      stroke(head, lamp, x, y, u, v, 7.5, 3.8)
    }
    batch(head)
    head.rotation.x = -.45
    head.position.y = 6
    const sweep = box(head, glass(0xffffff, 0), 0, 0, 10, 3, 29, 1)
    drive = (_, power, phase) => {
      sweep.position.x = (phase * 40 - 20) * power
      sweep.material.opacity = power * .8
    }
  } else {
    for (const y of [-8, 3, 14]) {
      const disk = y === 14 ? head : fixed
      axle(disk, hull, 0, y, 0, 21, 9)
      axle(disk, lamp, 0, y + 4, 0, 21.5, 3)
      box(disk, white, 4, y - 1, 20, 6, 2, 2)
    }
    axle(head, rim, 0, 20, 0, 18, 2)
    ring(head, lamp, 0, 21, 0, 11, 1.6)
    drive = pulse => { head.position.y = 5 * pulse }
  }
  batch(fixed)
  function animate(intensity: number, phase: number) {
    lamp.color.copy(idle).lerp(white.color, intensity * .38)
    glow.opacity = .32 + intensity * .58
    halo.scale.setScalar(1 + intensity * .07)
    const pulse = intensity * (.5 - .5 * Math.cos(phase * Math.PI * 2))
    drive(pulse, intensity, phase)
  }
  animate(0, 0)
  return { group, animate }
}
