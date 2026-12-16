import { Color, Group, IcosahedronGeometry, OctahedronGeometry } from 'three'
import { glass, lit, type Workshop } from './flowWorkshop'
import type { GatewayStation } from './gatewayTrace'

const accents = {
  access: 0x61ddff, throttle: 0xffb242, security: 0x51f6dd,
  routing: 0xb59aff, queue: 0xffc56b, upstream: 0x63ffc4,
}

export function machine(key: GatewayStation, mount: Group, active: Group, tools: Workshop) {
  const { box, axle, add, ring, hull, rim, alloy, recess, caution, white } = tools
  const lamp = lit(accents[key])
  const pane = glass(accents[key], .16)
  const actuator = new Group()
  actuator.name = key
  active.add(actuator)
  const indicator = ring(mount, lamp, 0, -34, 0, 62, 1.25)
  for (const side of [-1, 1]) {
    box(mount, hull, 0, -24, 43 * side, 72, 18, 24)
    box(mount, rim, 0, -14, 43 * side, 74, 3, 25)
    box(mount, lamp, 0, -22, 56 * side, 53, 3, 1)
    for (const x of [-32, 32]) box(mount, alloy, x, -24, 56 * side, 3, 12, 2)
  }
  let drive: (phase: number, blocked: boolean) => void
  if (key === 'access') {
    // Two reader arches and a descending optical scan bar.
    for (const x of [-23, 23]) {
      for (const side of [-1, 1]) {
        box(mount, rim, x, 8, 37 * side, 14, 50, 15)
        box(mount, lamp, x, 12, 45 * side, 4, 31, 2)
      }
      box(mount, hull, x, 38, 0, 18, 15, 92)
      box(mount, alloy, x, 46, 0, 14, 3, 85)
      box(mount, lamp, x, 35, 46, 13, 6, 2)
      box(mount, pane, x, 7, 0, 1, 47, 60)
    }
    box(actuator, lamp, 0, 0, 0, 33, 2, 64)
    box(actuator, white, 0, 0, 0, 4, 3, 68)
    drive = p => { actuator.position.y = 27 - 34 * p }
  } else if (key === 'throttle') {
    // Hinged striped traffic barrier, anchored on the back of the belt.
    box(mount, caution, 0, 4, -41, 35, 39, 25)
    box(mount, recess, 0, 8, -28, 23, 22, 2)
    axle(mount, alloy, 0, 9, -30, 8, 39).rotation.z = Math.PI / 2
    for (const x of [-26, 26]) {
      box(mount, hull, x, 4, 40, 13, 36, 13)
      axle(mount, lamp, x, 26, 40, 5, 10)
      axle(mount, pane, x, 26, 40, 10, 15)
    }
    actuator.position.set(0, 10, -30)
    box(actuator, lamp, 0, 0, 33, 11, 11, 68)
    for (let i = 0; i < 6; i++) box(actuator, recess, 0, 0, 5 + i * 11, 12, 12, 5).rotation.y = .22
    box(actuator, white, 0, 0, 66, 13, 13, 4)
    drive = (p, blocked) => { actuator.rotation.x = blocked ? 0 : -.86 - .43 * p }
  } else if (key === 'security') {
    for (const x of [-21, 21]) {
      ring(mount, hull, x, 11, 0, 36, 7).rotation.y = Math.PI / 2
      ring(mount, lamp, x, 11, 0, 31, 2).rotation.y = Math.PI / 2
    }
    axle(mount, pane, 0, 11, 0, 31, 42).rotation.z = Math.PI / 2
    actuator.position.y = 11
    for (const sign of [-1, 1]) {
      box(actuator, white, 0, 0, sign * 31, 22, 11, 6)
      box(actuator, lamp, 0, 0, sign * 23, 3, 2, 14)
    }
    drive = p => { actuator.rotation.x = p * Math.PI }
  } else if (key === 'routing') {
    // A pick-and-place arm above a rotating prism.
    for (const side of [-1, 1]) {
      const x = side * 38
      axle(mount, hull, x, 0, -37, 14, 28)
      axle(mount, lamp, x, 15, -37, 13, 4)
      box(mount, caution, x, 32, -28, 12, 43, 14).rotation.x = .48
      axle(mount, alloy, x, 49, -17, 10, 15).rotation.x = Math.PI / 2
      box(mount, caution, x * .67, 47, -8, 39, 10, 11).rotation.y = side * .6
      box(mount, recess, x * .31, 40, 0, 7, 15, 8)
    }
    actuator.position.y = 14
    add(actuator, new OctahedronGeometry(23), rim, 0, 0, 0)
    add(actuator, new IcosahedronGeometry(14), lamp, 0, 10, 0)
    ring(actuator, lamp, 0, 2, 0, 31, 2).rotation.z = .42
    drive = p => { actuator.rotation.y = Math.PI * p; actuator.position.y = 14 + p * 8 }
  } else if (key === 'queue') {
    for (const x of [-32, 32]) {
      for (const z of [-33, 33]) {
        box(mount, rim, x, 18, z, 6, 62, 7)
        box(mount, lamp, x, 17, z + 4, 3, 50, 1)
      }
      box(mount, alloy, x, 48, 0, 9, 4, 74)
    }
    for (let n = 0; n < 3; n++) {
      const y = n * 15 + 3
      box(actuator, hull, 0, y, 0, 52, 12, 53)
      box(actuator, lamp, 0, y + 5, 0, 53, 3, 54)
      box(actuator, white, -14, y, 27, 12, 2, 2)
    }
    drive = p => { actuator.position.y = p * 14 }
  } else {
    for (const x of [-27, 0, 27]) {
      ring(mount, rim, x, 11, 0, 33, 4).rotation.y = Math.PI / 2
      ring(mount, lamp, x, 11, 0, 29, 2).rotation.y = Math.PI / 2
    }
    actuator.position.y = 11
    for (let i = 0; i < 6; i++) {
      const a = i * Math.PI / 3
      box(actuator, i % 2 ? alloy : lamp, 0, 34 * Math.cos(a), 34 * Math.sin(a), 48, 5, 10).rotation.x = a
    }
    axle(actuator, pane, 0, 0, 0, 26, 64).rotation.z = Math.PI / 2
    drive = p => { actuator.rotation.x = p * Math.PI * 1.5 }
  }
  drive(0, false)
  return { lamp, indicator, actuator, drive, idle: new Color(accents[key]) }
}
