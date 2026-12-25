import { describe, expect, it } from 'vitest'
import {
  applyNavOrder,
  clampSidebarWidth,
  computeResizedWidth,
  moveNavKey,
  navKeyListEquals,
  normalizeNavOrder,
  SIDEBAR_DEFAULT_WIDTH,
  SIDEBAR_MAX_WIDTH,
  SIDEBAR_MIN_WIDTH,
} from './sidebarLayout'

describe('sidebarLayout — 可调整宽度', () => {
  it('默认/上下界/取整/非法值', () => {
    expect(clampSidebarWidth(SIDEBAR_DEFAULT_WIDTH)).toBe(SIDEBAR_DEFAULT_WIDTH)
    expect(clampSidebarWidth(10)).toBe(SIDEBAR_MIN_WIDTH)
    expect(clampSidebarWidth(9999)).toBe(SIDEBAR_MAX_WIDTH)
    expect(clampSidebarWidth(260.6)).toBe(261)
    expect(clampSidebarWidth(Number.NaN)).toBe(SIDEBAR_DEFAULT_WIDTH)
    expect(clampSidebarWidth('280')).toBe(280)
    expect(clampSidebarWidth('bad')).toBe(SIDEBAR_DEFAULT_WIDTH)
  })

  it('LTR 向右拖动变宽，RTL 向右拖动变窄', () => {
    expect(computeResizedWidth(248, 40, false)).toBe(288)
    expect(computeResizedWidth(248, -40, false)).toBe(208)
    expect(computeResizedWidth(248, 40, true)).toBe(208)
    expect(computeResizedWidth(248, -40, true)).toBe(288)
  })

  it('换算后仍钳制在范围内', () => {
    expect(computeResizedWidth(400, 500, false)).toBe(SIDEBAR_MAX_WIDTH)
    expect(computeResizedWidth(210, -500, false)).toBe(SIDEBAR_MIN_WIDTH)
  })
})

describe('sidebarLayout — 排序与顺序表', () => {
  const items = [
    { key: 'a', name: 'A' },
    { key: 'b', name: 'B' },
    { key: 'c', name: 'C' },
  ]

  it('normalizeNavOrder 丢弃非法条目并去重', () => {
    expect(normalizeNavOrder(null)).toEqual({})
    expect(normalizeNavOrder([])).toEqual({})
    expect(
      normalizeNavOrder({
        access: ['c', 'a', 'c', 2, ''],
        bad: 'not-array',
        models: [],
      }),
    ).toEqual({ access: ['c', 'a'] })
  })

  it('applyNavOrder 按自定义顺序排列，未登记新项稳定追加在末尾', () => {
    const ordered = applyNavOrder(items, (it) => it.key, ['c', 'a'])
    expect(ordered.map((it) => it.key)).toEqual(['c', 'a', 'b'])
    expect(applyNavOrder(items, (it) => it.key, undefined).map((it) => it.key)).toEqual(['a', 'b', 'c'])
    expect(items.map((it) => it.key)).toEqual(['a', 'b', 'c'])
  })

  it('moveNavKey 支持插到目标前后', () => {
    expect(moveNavKey(['a', 'b', 'c'], 'a', 'c', true)).toEqual(['b', 'c', 'a'])
    expect(moveNavKey(['a', 'b', 'c'], 'c', 'a', false)).toEqual(['c', 'a', 'b'])
    expect(moveNavKey(['a', 'b', 'c'], 'b', 'b', true)).toEqual(['a', 'b', 'c'])
    expect(moveNavKey(['a', 'b'], 'x', 'a', true)).toEqual(['a', 'b'])
    expect(moveNavKey(['a', 'b'], 'a', 'x', true)).toEqual(['a', 'b'])
  })

  it('navKeyListEquals 逐项比较', () => {
    expect(navKeyListEquals(['a', 'b'], ['a', 'b'])).toBe(true)
    expect(navKeyListEquals(['a', 'b'], ['b', 'a'])).toBe(false)
    expect(navKeyListEquals(['a'], ['a', 'b'])).toBe(false)
  })
})
