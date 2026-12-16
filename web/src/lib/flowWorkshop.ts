import {
  BoxGeometry, CylinderGeometry, Group, InstancedMesh, Mesh, MeshBasicMaterial,
  MeshStandardMaterial, TorusGeometry, type Material, type BufferGeometry,
} from 'three'

export const lit = (color: number) => new MeshBasicMaterial({ color })
export const glass = (color: number, opacity: number) =>
  new MeshBasicMaterial({ color, transparent: true, opacity, depthWrite: false })
const steel = (color: number) => new MeshStandardMaterial({ color, metalness: .38, roughness: .45 })

// Batch identical rigid parts after construction. The joints and status lamps
// retain their own transforms and materials so they can follow live traffic.
export function workshop() {
  const cube = new BoxGeometry()
  const drum = new CylinderGeometry(1, 1, 1, 16)
  const hull = steel(0x193758), rim = steel(0x6088b5), recess = steel(0x081b32)
  const alloy = steel(0xb4d8eb), caution = steel(0xff9128), white = lit(0xd7ffff)
  const blue = lit(0x34b8ed), seam = lit(0x27638b)
  function add(to: Group, shape: BufferGeometry, mat: Material, x: number, y: number, z: number) {
    const part = new Mesh(shape, mat)
    part.position.set(x, y, z)
    to.add(part)
    return part
  }
  function box(to: Group, mat: Material, x: number, y: number, z: number, w: number, h: number, d: number) {
    const mesh = add(to, cube, mat, x, y, z)
    mesh.scale.set(w, h, d)
    return mesh
  }
  function axle(to: Group, mat: Material, x: number, y: number, z: number, radius: number, length: number) {
    const mesh = add(to, drum, mat, x, y, z)
    mesh.scale.set(radius, length, radius)
    return mesh
  }
  function ring(to: Group, mat: Material, x: number, y: number, z: number, radius: number, thickness: number) {
    const mesh = add(to, new TorusGeometry(radius, thickness, 7, 48), mat, x, y, z)
    mesh.rotation.x = Math.PI / 2
    return mesh
  }
  function batch(group: Group) {
    group.updateMatrixWorld(true)
    const parts = new Map<string, Mesh[]>()
    group.traverse(obj => {
      if (!(obj instanceof Mesh) || obj.material.transparent) return
      const key = obj.geometry.uuid + obj.material.uuid
      if (!parts.has(key)) parts.set(key, [])
      parts.get(key)!.push(obj)
    })
    for (const list of parts.values()) {
      if (list.length < 2) continue
      const { geometry, material } = list[0]
      const cluster = new InstancedMesh(geometry, material, list.length)
      list.forEach((mesh, i) => {
        cluster.setMatrixAt(i, mesh.matrixWorld)
        mesh.removeFromParent()
      })
      group.add(cluster)
    }
  }
  return { box, axle, ring, add, batch, hull, rim, recess, alloy, caution, white, blue, seam }
}
export type Workshop = ReturnType<typeof workshop>
