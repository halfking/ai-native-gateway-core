import { describe, expect, it } from 'vitest'
import { createSpace } from './flowSpace'
import { makeBoard } from './flowBoard'
import { GATEWAY_STATIONS } from './gatewayTrace'

describe('gateway machines', () => {
  it.each([360, 1350])('connects a distinct actuator to every station at width %i', width => {
    const space = createSpace({ width, height: 648, points: [], links: [] })
    const board = makeBoard(space)
    expect(board.indicators).toHaveLength(GATEWAY_STATIONS.length)
    board.indicators.forEach(({ drive, actuator }, i) => {
      expect(actuator.name).toBe(GATEWAY_STATIONS[i])
      actuator.updateMatrix()
      const rest = actuator.matrix.clone()
      drive(.8, false)
      actuator.updateMatrix()
      expect(actuator.matrix.equals(rest)).toBe(false)
      drive(0, false)
      actuator.updateMatrix()
      expect(actuator.matrix.equals(rest)).toBe(true)
    })
    expect(board.signals).toHaveLength(space.rails.length)
    board.signals[0].show(true, 0xffa532)
    expect(board.signals[0].arrows.scale.x).toBe(-1)
    board.signals[0].show(false)
    expect(board.signals[0].arrows.scale.x).toBe(1)
    const gate = board.indicators[1]
    gate.drive(0, true)
    expect(gate.actuator.rotation.x).toBe(0)
    gate.drive(0, false)
    expect(gate.actuator.rotation.x).toBeLessThan(-.5)
  })
})
