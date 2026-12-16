import { Box3, Mesh, Vector3, type Group } from 'three'
import { describe, expect, it } from 'vitest'
import { makeServiceModel, serviceColors } from './serviceModels'

const services = ['governance', 'intent', 'probe', 'analysis', 'memora'] as const

function snapshot(group: Group) {
  group.updateMatrixWorld()
  const parts: { matrix: number[], tint: number, opacity: number }[] = []
  group.traverse(obj => {
    if (obj instanceof Mesh) {
      parts.push({ matrix: obj.matrixWorld.toArray(), tint: obj.material.color.getHex(), opacity: obj.material.opacity })
    }
  })
  return parts
}

describe('3D service devices', () => {
  it('uses a distinct illuminated accent on each model', () => {
    expect(new Set(Object.values(serviceColors)).size).toBe(services.length)
    for (const key of services) {
      const parts = snapshot(makeServiceModel(key).group)
      expect(parts.some(part => part.tint === serviceColors[key])).toBe(true)
    }
  })

  it.each(services)('keeps %s inside the projected target throughout motion', key => {
    const { group, animate } = makeServiceModel(key)
    const bounds = new Box3(new Vector3(-37, -33, -37), new Vector3(37, 33, 37))
    for (const phase of [0, .25, .5, .75, 1]) {
      animate(1, phase)
      const model = new Box3().setFromObject(group, true)
      expect(model.containsPoint(new Vector3())).toBe(true)
      expect(bounds.containsBox(model)).toBe(true)
    }
    expect(snapshot(group).length).toBeLessThanOrEqual(14)
  })

  it.each(services)('drives %s by phase and restores its exact idle pose', key => {
    const { group, animate } = makeServiceModel(key)
    const idle = snapshot(group)
    animate(1, .25)
    const active = snapshot(group)
    animate(1, .5)
    expect(snapshot(group)).not.toEqual(active)
    animate(0, .9)
    expect(snapshot(group)).toEqual(idle)
  })
})
