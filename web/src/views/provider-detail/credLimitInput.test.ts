import { describe, expect, it } from 'vitest'
import { rpmLimitForPatch } from './credLimitInput'

// 2026-12-29 低危收口：输入 0 不得被折叠成 null（省略 ⇒ 后端保留旧值）。
describe('rpmLimitForPatch', () => {
  it('keeps an explicit 0 so clearing the limit actually reaches the server', () => {
    expect(rpmLimitForPatch(0)).toBe(0)
  })
  it('passes positive finite numbers through', () => {
    expect(rpmLimitForPatch(30)).toBe(30)
  })
  it('maps cleared / missing input to null (omitted from PATCH)', () => {
    expect(rpmLimitForPatch(null)).toBeNull()
    expect(rpmLimitForPatch(undefined)).toBeNull()
    expect(rpmLimitForPatch('')).toBeNull()
    expect(rpmLimitForPatch('abc')).toBeNull()
    expect(rpmLimitForPatch(Number.NaN)).toBeNull()
    expect(rpmLimitForPatch(Number.POSITIVE_INFINITY)).toBeNull()
  })
})
