import { describe, expect, it } from 'vitest'

import { localDate, mergeRatchetBaseline } from '../scripts/lib/baseline-ratchet.mjs'

// 2026-11-03 12h 审计 P2-3：基线棘轮写回口径**此前没有任何门覆盖**——
// 两把运行时尺各写一份实现，只验「跑起来没报错」，不验语义。
// 本文件把三条口径钉死：棘轮只许降、新页按实测登记、未量到的页**保留**。

describe('mergeRatchetBaseline', () => {
  it('棘轮只许降：实测高于旧值时保持旧值', () => {
    const { next, keptHigher } = mergeRatchetBaseline({ a: 3 }, { a: 9 })
    expect(next.a).toBe(3)
    expect(keptHigher).toEqual([{ page: 'a', measured: 9, kept: 3 }])
  })

  it('实测低于旧值时按实测写回（可以降）', () => {
    const { next, keptHigher } = mergeRatchetBaseline({ a: 9 }, { a: 2 })
    expect(next.a).toBe(2)
    expect(keptHigher).toEqual([])
  })

  it('新页按实测值登记', () => {
    const { next, added } = mergeRatchetBaseline({ a: 3 }, { b: 4 })
    expect(next.b).toBe(4)
    expect(added).toEqual(['b'])
  })

  it('★ 未量到的页保留旧条目（删除基线条目 = 悄悄摘掉那页的约束）', () => {
    const { next, preserved, added } = mergeRatchetBaseline(
      { a: 3, gone: 5 },
      { a: 1 },
    )
    expect(next.gone).toBe(5)
    expect(preserved).toEqual(['gone'])
    // 保留的页不算「新登记」。
    expect(added).toEqual([])
  })

  it('空基线 + 空实测不炸', () => {
    expect(mergeRatchetBaseline().next).toEqual({})
    expect(mergeRatchetBaseline({}, {}).preserved).toEqual([])
  })
})

describe('localDate', () => {
  it('按本地时区取值（不是 UTC）', () => {
    // ★★★ 2026-11-30 双周审计轮 A6：★ 这条断言此前是**无条件**的
    // `expect(utcStamp).not.toBe('2026-11-03')` ⇒ ★ 它的前提是「runner 在
    // UTC+8」⇒ ★ ★ 但 GitHub runner 是 **UTC** ⇒ ★ ★ ⇒ 本地 00:30 = UTC 00:30
    // ★ ⇒ ⇒ ★ `toISOString()` 就是 `2026-11-03` ⇒ ⇒ ★ 断言**恒红**
    // ★ ⇒ ⇒ ★ 而本机是 Asia/Shanghai ⇒ ★ ★ ⇒ ★ **本地绿、CI 红**的经典形态
    // ★ ⇒ ⇒ ★ 本仓已有同款正确写法（`src/i18n/localeValueQuality.test.ts`
    // ★ 的「updated 必须是本地日期」用例）⇒ ★ ⇒ ★ 按同款形态补条件守卫。
    //
    // ★★★ 【★ 但「条件守卫」单独用会让判据在 UTC 下【★ 失去牙齿 ★】★★★
    // ★ 【实测的负控（★ 本轮做的第一版 ★）】★ ★ 若把 `localDate` 的实现改成
    // ★ UTC 口径（★ `d.toISOString().slice(0,10)` ★）⇒ ★ ★ 则
    // ★ · TZ=Asia/Shanghai ⇒ ★ 断言**红**（★ 有牙齿 ★）
    // ★ · TZ=UTC ⇒ ★断言**绿**（★ ★ ★ 没牙齿 ★ ★）⇒ ⇒ ★ 因为
    // ★ **在 UTC 时区里「本地日期」与「UTC 日期」本来就是同一个值**
    // ★ ⇒ ⇒ ★ 那条对照断言在 UTC 下**逻辑上不可能失败** ⇒ ⇒ ★
    // ★ ⇒ ★ 门在 CI 的真实时区（UTC）里成了**恒绿的门**⇒ ⇒ ★ 不接受。
    //
    // ★ 【本轮的修法：★ 判据内**自钉时区** ★】★ ★ Node 会在**运行时**读取
    // ★ `process.env.TZ`（★ 实测：赋值后新建的 Date 立即按新时区解释 ★）⇒ ⇒
    // ★ ★ 所以判据**自己**把 TZ 设成 UTC+8 ⇒ ⇒ ★ 于是在**任何** runner 上
    // ★ ★ 「本地日期 ≠ UTC 日期」这个前提都**恒成立** ⇒ ⇒ ★ 断言恒有牙齿 ⇒ ⇒
    // ★ ★ 且**不再依赖 runner 的时区**（★ 这才是「与机器无关」的正解 ★）。
    //
    // ★ 【★ 为什么不用「条件守卫」★】★ ★ 条件守卫（★ `if (utcStamp !== …)` ★）
    // ★ ★ 只能让门**不误红**，不能让它**有牙齿**⇒ ⇒ ★ 与本仓「量具有牙齿」
    // ★ ★ 那条纪律冲突 ⇒ ⇒ ★ 故不用。
    const prevTZ = process.env.TZ
    process.env.TZ = 'Asia/Shanghai'
    try {
      // 构造一个本地日期与 UTC 日期**不同**的瞬间：本地 2026-11-03 00:30
      // （UTC+8）= UTC 2026-11-02 16:30 ⇒ toISOString 会写成 11-02。
      const d = new Date(2026, 10, 3, 0, 30, 0)
      expect(localDate(d)).toBe('2026-11-03')
      // 与 UTC 口径对照：证明这正是原实现会写错的一天。
      // ★ 自钉 TZ=UTC+8 后，这个前提**恒成立** ⇒ 断言在**任何** runner 上都有效。
      expect(new Date(d).toISOString().slice(0, 10)).not.toBe('2026-11-03')
    } finally {
      if (prevTZ === undefined) delete process.env.TZ
      else process.env.TZ = prevTZ
    }
  })

  it('月份/日期补零', () => {
    expect(localDate(new Date(2026, 0, 5))).toBe('2026-01-05')
  })
})
