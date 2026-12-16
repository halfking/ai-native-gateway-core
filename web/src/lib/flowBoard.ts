import {
  BoxGeometry, Color, CylinderGeometry, ExtrudeGeometry, GridHelper, Group, Mesh,
  MeshBasicMaterial, MeshStandardMaterial, Shape, TorusGeometry, type BufferGeometry, type Material,
} from 'three'
import type { Space } from './flowSpace'
import { makeDevices } from './flowSolids'

const steel = (color: number) => new MeshStandardMaterial({ color, metalness: .32, roughness: .44 })
const led = (color: number) => new MeshBasicMaterial({ color })

// A chamfered, layered backplane with four independently addressable sockets.
export function makeBoard(space: Space, device: ReturnType<typeof makeDevices>) {
  const group = new Group()
  const base = steel(0x142f50), edge = steel(0x315479), surface = steel(0x0c233d)
  const blue = led(0x43bcfc), white = led(0xc2ffff), track = led(0x286a96)
  const cube = new BoxGeometry()
  const { board, pitch, stations } = space
  const half = pitch * 2
  function add(to: Group, shape: BufferGeometry, mat: Material, x: number, y: number, z: number) {
    const obj = new Mesh(shape, mat)
    obj.position.set(x, y, z)
    to.add(obj)
    return obj
  }
  function box(to: Group, mat: Material, x: number, y: number, z: number, w: number, h: number, d: number) {
    const mesh = add(to, cube, mat, x, y, z)
    mesh.scale.set(w, h, d)
    return mesh
  }
  const body = new Group()
  body.position.copy(board)
  group.add(body)
  function slab(w: number, d: number, h: number, y: number, mat: Material) {
    const shape = new Shape()
    shape.moveTo(-w + 16, -d)
    for (const [x, z] of [[w - 16, -d], [w, -d + 16], [w, d - 16], [w - 16, d],
      [-w + 16, d], [-w, d - 16], [-w, -d + 16]]) shape.lineTo(x, z)
    shape.closePath()
    const geometry = new ExtrudeGeometry(shape, { depth: h, bevelEnabled: false })
    add(body, geometry, mat, 0, y, 0).rotation.x = -Math.PI / 2
  }
  slab(half - 9, 49, 7, -25, base)
  slab(half - 7, 51, 2, -18, blue)
  slab(half, 56, 13, -16, edge)
  slab(half, 56, 1.4, -3, blue)
  slab(half - 3, 53, 2, -1.6, surface)
  for (const sign of [-1, 1]) {
    for (const d of [37, 43, 47]) box(body, track, 0, .6, sign * d, 2 * half - 40, .6, 1)
    for (let j = 0; j < 10; j++) {
      box(body, j < 3 ? white : base, sign * (half - 24 - j * 6), -9, 56, 3, 5, 2)
    }
  }
  const color = [0x5ce8ff, 0x53c9ff, 0xffc478, 0x70f2ce]
  const indicators = stations.map((point, i) => {
    const mount = new Group()
    mount.position.copy(point)
    mount.scale.setScalar(Math.min(1.22, pitch / 78))
    group.add(mount)
    const lamp = led(color[i])
    const ring = (r: number, y: number, s: number, material: Material) => {
      const obj = add(mount, new TorusGeometry(r, s, 8, 64), material, 0, y, 0)
      obj.rotation.x = Math.PI / 2
      return obj
    }
    if (i === 1) {
      const core = device('gateway')
      core.scale.setScalar(.61)
      core.position.y = -19
      mount.add(core)
    } else {
      for (const [r, y, h, mat] of [[31, -17, 6, edge], [30, -13, 2, lamp], [27, -11, 3, base]] as const) {
        add(mount, new CylinderGeometry(r, r, h, 8), mat, 0, y, 0)
      }
      ring(22, -9, .9, lamp)
    }
    if (i === 0) {
      // Twin illuminated ingress portals.
      for (const z of [-6, 6]) {
        const arch = ring(16, 6, 2.7, z < 0 ? edge : lamp)
        arch.position.z = z
        arch.rotation.x = .06
      }
      box(mount, white, 0, 7, 3, 14, 3, 3)
      box(mount, white, 0, 7, 3, 3, 14, 3)
    } else if (i === 2) {
      for (let n = 0; n < 3; n++) {
        box(mount, edge, 0, n * 10 - 4, 0, 31, 6, 23)
        box(mount, lamp, 0, n * 10 - 1, 0, 31, 1.6, 23)
        box(mount, white, -9, n * 10 - 4, 12, 7, 2, 1)
      }
    } else if (i === 3) {
      for (const z of [-12, 0, 12]) {
        const hoop = ring(14, 6, 2, z === 0 ? white : lamp)
        hoop.position.z = z
        hoop.rotation.x = .16
      }
      box(mount, lamp, 0, 6, 0, 4, 4, 44)
    }
    const indicator = ring(33, -16, 1.5, lamp)
    return { lamp, indicator, idle: new Color(color[i]) }
  })
  return { group, indicators }
}

export function makeFloor() {
  const floor = new GridHelper(5200, 100, 0x3988bf, 0x2b6f9d)
  floor.material.transparent = true
  floor.material.opacity = .18
  floor.material.depthWrite = false
  floor.position.y = -260
  return floor
}
