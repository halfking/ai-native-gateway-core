import { ExtrudeGeometry, GridHelper, Group, Shape, type Material } from 'three'
import { GATEWAY_STATIONS } from './gatewayTrace'
import type { Space } from './flowSpace'
import { machine } from './flowMachines'
import { lit, workshop } from './flowWorkshop'

export function makeBoard(space: Space) {
  const group = new Group()
  const rigid = new Group()
  const body = new Group()
  const tools = workshop()
  const { box, add, axle, hull, rim, recess, blue, seam, caution, white } = tools
  const { board, half, stations, stationScale, depth } = space
  const deckHeight = 1.4
  body.position.copy(board)
  rigid.add(body)
  group.add(rigid)
  function slab(w: number, d: number, h: number, y: number, mat: Material) {
    const shape = new Shape()
    shape.moveTo(-w + 16, -d)
    for (const [x, z] of [[w - 16, -d], [w, -d + 16], [w, d - 16], [w - 16, d],
      [-w + 16, d], [-w, d - 16], [-w, -d + 16]]) shape.lineTo(x, z)
    shape.closePath()
    add(body, new ExtrudeGeometry(shape, { depth: h, bevelEnabled: false }), mat, 0, y, 0).rotation.x = -Math.PI / 2
  }
  slab(half - 11, depth - 7, 8, -32, recess)
  slab(half - 6, depth - 4, 3, -24, blue)
  slab(half, depth, 18, -21, hull)
  slab(half, depth, 3, -3, rim)
  slab(half - 4, depth - 4, deckHeight, 0, recess)
  for (const sign of [-1, 1]) {
    for (const d of [8, 13]) box(body, seam, 0, 2, sign * (depth - d), 2 * half - 44, .8, 1)
    for (let j = 0; j < 10; j++) {
      box(body, j < 3 ? white : rim, sign * (half - 36 - j * 6), -11, depth, 3, 8, 1.5).rotation.z = -.32
    }
    for (const x of [-half + 18, half - 18]) {
      box(body, caution, x, 4, sign * (depth - 19), 18, 5, 11)
      box(body, white, x, 7, sign * (depth - 19), 9, 2, 4)
    }
  }

  const signals = space.rails.map(rail => {
    const belt = new Group()
    belt.position.copy(rail.getPoint(.5))
    belt.rotation.y = -Math.atan2(rail.v3.z - rail.v0.z, rail.v3.x - rail.v0.x)
    rigid.add(belt)
    const arrows = new Group()
    arrows.position.copy(belt.position)
    arrows.rotation.copy(belt.rotation)
    group.add(arrows)
    const signal = lit(0x96c5da)
    const length = rail.v0.distanceTo(rail.v3)
    box(belt, recess, 0, -22, 0, length, 10, 48)
    for (let x = -length / 2; x < length / 2 - 4; x += 9) {
      axle(belt, rim, x + 4, -16, 0, 3.6, 44).rotation.x = Math.PI / 2
    }
    for (const sign of [-1, 1]) {
      box(belt, hull, 0, -17, sign * 26, length, 14, 8)
      box(belt, blue, 0, -10, sign * 26, length, 2, 3)
      box(belt, rim, 0, -30, sign * 26, 9, 20, 8)
      for (const x of [-11, 0, 11]) box(arrows, signal, x, -11, sign * 5, 4, 1, 13).rotation.y = -sign * .53
    }
    const show = (reverse: boolean, color?: number) => {
      arrows.scale.x = reverse ? -1 : 1
      signal.color.setHex(color ?? 0x96c5da)
    }
    return { arrows, show }
  })
  const indicators = stations.map((point, i) => {
    const active = new Group()
    const mount = new Group()
    // Scale around the conveyor surface before batching the rigid parts.
    const beltY = -12
    for (const part of [mount, active]) {
      part.position.copy(point)
      part.position.y += beltY * (1 - stationScale)
      part.scale.setScalar(stationScale)
    }
    group.add(active)
    rigid.add(mount)
    // The pedestal spans the deck and the underside of the scaled housing.
    const baseY = board.y + deckHeight
    const height = mount.position.y - 33 * stationScale - baseY
    axle(rigid, hull, point.x, baseY + height / 2, point.z, 64 * stationScale, height)
    box(mount, recess, 0, beltY - 1, 0, 69, 2, 50)
    return machine(GATEWAY_STATIONS[i], mount, active, tools)
  })
  tools.batch(rigid)
  return { group, indicators, signals }
}

export function makeFloor() {
  const floor = new GridHelper(5200, 104, 0x3988bf, 0x2b6f9d)
  floor.material.transparent = true
  floor.material.opacity = .18
  floor.material.depthWrite = false
  floor.position.y = -320
  return floor
}
