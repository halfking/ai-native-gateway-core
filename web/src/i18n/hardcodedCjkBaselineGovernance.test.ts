// hardcodedCjkBaselineGovernance.test.ts — 「基线的治理字段不许被写盘路径弄丢」
//
// ★★ 2026-12-06（L378 轮审计 · D8）实测到的缺陷：
//   `hardcodedCjk.ts` 的 `writeBaseline()`（= CLI `i18n-cjk-count.mjs --update-baseline`
//   的**唯一**写盘出口）**整份覆盖**基线 JSON、只写 `{metric, count, updated}` ⇒
//   `lowerReason` / `lowerHistory` / `raiseHistory` 三个治理字段**被静默丢掉** ⇒
//   ⇒ 「基线为什么是今天这个数」的历史当场蒸发 ⇒
//   ⇒ 而这是**唯一合法的降额出口** ⇒ 等于「出口会毁掉纪律自己的证据」。
//   ★ 同族缺陷已在 `localeValueQuality.ts:489#writeBaseline` 修过一次 ⇒ 本处按同一口径修。
//
// ★ 本文件是那道修复的**可执行证据**：治理字段必须**穿过**写盘路径活下来。

import { describe, it, expect } from 'vitest'
import { mkdtempSync, writeFileSync, readFileSync, rmSync } from 'node:fs'
import { tmpdir } from 'node:os'
import { join } from 'node:path'
import { writeBaseline, readBaseline } from './hardcodedCjk'

function tmpBaseline(): { dir: string; file: string } {
  const dir = mkdtempSync(join(tmpdir(), 'mcode-cjk-baseline-'))
  return { dir, file: join(dir, 'i18n-cjk-baseline.json') }
}

describe('硬编码中文基线 · 治理字段不被写盘路径弄丢', () => {
  it('下调后：lowerReason / lowerHistory / raiseHistory 必须原样留存 ＋ 追加一条下调登记', () => {
    const { dir, file } = tmpBaseline()
    try {
      // 先造一份带治理字段的旧基线
      writeFileSync(
        file,
        JSON.stringify(
          {
            metric: 'm',
            count: 4498,
            updated: '2026-12-04',
            lowerReason: '历史下调理由',
            lowerHistory: [{ date: '2026-11-19', from: 4480, to: 4328, reason: 'i18n 化' }],
            raiseHistory: [{ date: '2026-12-03', from: 4369, to: 4374, reason: '上游新增' }],
          },
          null,
          2,
        ),
        'utf8',
      )

      const b = writeBaseline(4443, file, '本轮 i18n 化 org-quotas tab')
      expect(b.count).toBe(4443)

      // ★ 落盘后再读回来 ⇒ 证明它真的穿过了写盘路径
      const raw = JSON.parse(readFileSync(file, 'utf8'))
      expect(raw.lowerReason).toBe('历史下调理由')
      expect(raw.lowerHistory).toHaveLength(2)
      expect(raw.lowerHistory[0]).toMatchObject({ from: 4480, to: 4328 })
      expect(raw.lowerHistory[1]).toMatchObject({ from: 4498, to: 4443, reason: '本轮 i18n 化 org-quotas tab' })
      expect(raw.raiseHistory).toHaveLength(1)
      expect(raw.raiseHistory[0]).toMatchObject({ from: 4369, to: 4374 })
    } finally {
      rmSync(dir, { recursive: true, force: true })
    }
  })

  it('上调后：登记进 raiseHistory（而不是 lowerHistory），且历史条目不丢', () => {
    const { dir, file } = tmpBaseline()
    try {
      writeFileSync(
        file,
        JSON.stringify(
          { metric: 'm', count: 4443, updated: '2026-12-06', lowerHistory: [{ date: 'd', from: 1, to: 2 }] },
          null,
          2,
        ),
        'utf8',
      )
      writeBaseline(4500, file, '上游新增中文')
      const raw = JSON.parse(readFileSync(file, 'utf8'))
      expect(raw.count).toBe(4500)
      expect(raw.raiseHistory).toHaveLength(1)
      expect(raw.raiseHistory[0]).toMatchObject({ from: 4443, to: 4500, reason: '上游新增中文' })
      expect(raw.lowerHistory).toHaveLength(1)
    } finally {
      rmSync(dir, { recursive: true, force: true })
    }
  })

  it('没有旧文件时：只写三项指标，不凭空造治理字段', () => {
    const { dir, file } = tmpBaseline()
    try {
      const b = writeBaseline(100, file)
      expect(b.count).toBe(100)
      expect(b.lowerHistory).toBeUndefined()
      expect(b.raiseHistory).toBeUndefined()
      expect(readBaseline(file)?.count).toBe(100)
    } finally {
      rmSync(dir, { recursive: true, force: true })
    }
  })

  it('★ 回归断言：旧实现（整份覆盖）下本文件必红 ⇒ 证明这道修复有牙', () => {
    const { dir, file } = tmpBaseline()
    try {
      writeFileSync(
        file,
        JSON.stringify(
          { metric: 'm', count: 4498, updated: '2026-12-04', lowerReason: '历史下调理由', lowerHistory: [{ date: 'd' }] },
          null,
          2,
        ),
        'utf8',
      )
      writeBaseline(4443, file, 'x')
      const raw = JSON.parse(readFileSync(file, 'utf8'))
      // ★ 判据：治理字段必须**在场** ⇒ 旧实现（整份覆盖、只写三项指标）下这里会是 undefined ⇒ 本用例红。
      expect(raw.lowerReason).toBe('历史下调理由')
      expect(Array.isArray(raw.lowerHistory)).toBe(true)
    } finally {
      rmSync(dir, { recursive: true, force: true })
    }
  })
})
