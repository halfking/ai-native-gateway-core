import {
  BoxGeometry, CylinderGeometry, Group, IcosahedronGeometry, Mesh, MeshBasicMaterial,
  MeshStandardMaterial, OctahedronGeometry, TorusGeometry, type BufferGeometry, type Material,
} from 'three'
import type { TopoColumn } from '../types/liveTopology'

export const tint = { client: 0x53dcff, gateway: 0x70f5fb, model: 0xb9a1ff, provider: 0x50e7bc }

// Each device shares its geometry and materials with the other instances in its row.
export function makeDevices() {
  const metal = (color: number) => new MeshStandardMaterial({ color, metalness: .28, roughness: .42 })
  const lit = (color: number) => new MeshBasicMaterial({ color })
  const base = metal(0x243e62)
  const panel = metal(0x436890)
  const screen = metal(0x081a34)
  const white = lit(0xe4faff)
  const cube = new BoxGeometry()
  const templates = new Map<TopoColumn, Group>()
  function build(kind: TopoColumn) {
    const device = new Group()
    const light = lit(tint[kind])
    const add = (shape: BufferGeometry, mat: Material, x: number, y: number, z: number) => {
      const mesh = new Mesh(shape, mat)
      mesh.position.set(x, y, z)
      device.add(mesh)
      return mesh
    }
    const box = (mat: Material, x: number, y: number, z: number, w: number, h: number, d: number) =>
      add(cube, mat, x, y, z).scale.set(w, h, d)
    const ring = (radius: number, y: number, thickness: number) => {
      const mesh = add(new TorusGeometry(radius, thickness, 6, 64), light, 0, y, 0)
      mesh.rotation.x = Math.PI / 2
      return mesh
    }
    const core = kind === 'gateway'
    const radius = core ? 51 : 28
    const sides = core ? 8 : 6
    add(new CylinderGeometry(radius, radius, 6, sides), base, 0, 0, 0)
    add(new CylinderGeometry(radius, radius, 1.4, sides), light, 0, 2.3, 0)
    add(new CylinderGeometry(radius - 2, radius - 1, 3, sides), screen, 0, 4, 0)
    if (!core) {
      // Recessed feet, two luminous rims and a translucent collar give the
      // elevated devices a visible underside when orbiting below them.
      add(new CylinderGeometry(26, 24, 6, sides), panel, 0, -6, 0)
      add(new CylinderGeometry(23, 22, 2, sides), light, 0, -10, 0)
      add(new CylinderGeometry(21, 18, 3, sides), screen, 0, -12, 0)
      const glass = new MeshBasicMaterial({ color: tint[kind], transparent: true, opacity: .12, depthWrite: false })
      add(new CylinderGeometry(25, 34, 27, 24, 1, true), glass, 0, -24, 0)
      const rim = add(new TorusGeometry(34, .7, 6, 48), glass, 0, -37, 0)
      rim.rotation.x = Math.PI / 2
      ring(29, 2, .65)
    }
    if (kind === 'client') {
      box(panel, 0, 20, -3, 35, 23, 4)
      box(screen, 0, 20, -.8, 31, 19, 1)
      box(base, 0, 7, 4, 35, 3, 18)
      box(light, 0, 7, 13, 12, 1, 1)
      for (const sign of [-1, 1]) {
        box(light, -7, 20 + sign * 2, 0, 7, 1.8, 1)
        device.children.at(-1)!.rotation.z = -sign * .62
      }
      box(white, 4, 16, 0, 9, 1.6, 1)
    } else if (kind === 'provider') {
      for (let i = 0; i < 3; i++) {
        const y = 10 + i * 9
        box(i === 2 ? panel : base, 0, y, 0, 33, 7, 24)
        box(screen, 0, y, 12, 31, 5, 1)
        box(light, -6, y, 13, 14, 1.3, 1)
        box(white, 11, y, 13, 2, 2, 1)
      }
    } else if (kind === 'model') {
      ring(19, 7, .85)
      add(new OctahedronGeometry(17), metal(0x8064e0), 0, 24, 0)
      add(new OctahedronGeometry(18), new MeshBasicMaterial({ wireframe: true, color: tint.model }), 0, 24, 0)
    } else {
      ring(58, 0, .65)
      ring(40, 6, 1.1)
      add(new CylinderGeometry(31, 34, 9, 8), panel, 0, 11, 0)
      add(new CylinderGeometry(31, 31, 2, 8), light, 0, 16, 0)
      add(new CylinderGeometry(29, 30, 4, 8), screen, 0, 19, 0)
      add(new IcosahedronGeometry(21), metal(0x178db9), 0, 40, 0)
      add(new IcosahedronGeometry(22), new MeshBasicMaterial({ wireframe: true, color: tint.gateway }), 0, 40, 0)
      ring(31, 40, .8).rotation.y = .6
      ring(31, 40, .7).rotation.y = -.6
      for (let i = 0; i < 16; i++) {
        const angle = i * Math.PI / 8
        box(i % 4 ? light : white, 43 * Math.sin(angle), 6, 43 * Math.cos(angle), 2, 1, 3)
        device.children.at(-1)!.rotation.y = angle
      }
    }
    device.rotation.y = core ? Math.PI / 8 : -.52
    return device
  }
  return (kind: TopoColumn) => {
    if (!templates.has(kind)) templates.set(kind, build(kind))
    return templates.get(kind)!.clone()
  }
}
