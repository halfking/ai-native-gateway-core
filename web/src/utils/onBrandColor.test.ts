import { readFileSync } from 'node:fs'
import { resolve } from 'node:path'
import { describe, expect, it } from 'vitest'

import { BRAND_INK, BRAND_WHITE, contrastRatio, onBrandColor, onBrandStyle } from './onBrandColor'

/**
 * onBrandColor 的契约门（2026-12-21 配色审计 C-02）。
 *
 * 这个模块决定「压在字面量实底色上的文字是白还是深墨」⇒ 一旦判错，
 * 徽章文字就看不见（审计实测过 1.24:1 这种量级）。
 * ⇒ 门要钉住三件事：
 *   ① **选择正确**：对每一档实测色板，选出来的颜色必须 ≥ 4.5:1；
 *   ② **不会更差**：选出来的对比度必须 **≥** 另一个候选 ⇒ 即「取最大值」；
 *   ③ **与令牌层一致**：BRAND_INK / BRAND_WHITE 必须等于 style.css 里
 *      --kx-text-on-primary 的两个取值（暗/亮）—— 否则代码与设计令牌会各说各话。
 */
describe('onBrandColor', () => {
  // 实测色板：来自审计报告里判红的那几处
  const PALETTE = [
    '#22c55e', // 相关系数 正强
    '#ef4444', // 相关系数 负强 / 不可达
    '#84cc16', // 相关系数 正中
    '#f97316', // 相关系数 负中
    '#eab308', // 相关系数 弱
    '#888', // 相关系数 无
    '#10b981', // 凭据热力图 就绪
    '#f59e0b', // 凭据热力图 降级
    '#dc2626', // 凭据热力图 鉴权失败
    '#6b7280', // 凭据热力图 手动停用
    '#e5e7eb', // 凭据热力图 无数据
    '#9ca3af', // 兜底灰
  ]

  it.each(PALETTE)('%s: chosen text color reaches WCAG AA 4.5:1', (bg) => {
    const fg = onBrandColor(bg)
    expect(contrastRatio(fg, bg)).toBeGreaterThanOrEqual(4.5)
  })

  it.each(PALETTE)('%s: never picks a worse option than the alternative', (bg) => {
    const chosen = contrastRatio(onBrandColor(bg), bg)
    const other = onBrandColor(bg) === BRAND_WHITE
      ? contrastRatio(BRAND_INK, bg)
      : contrastRatio(BRAND_WHITE, bg)
    expect(chosen).toBeGreaterThanOrEqual(other)
  })

  it('picks ink on light backgrounds and white on dark backgrounds', () => {
    // 亮黄底 → 深墨；深红底 → 白
    expect(onBrandColor('#eab308')).toBe(BRAND_INK)
    expect(onBrandColor('#dc2626')).toBe(BRAND_WHITE)
  })

  it('onBrandStyle keeps the background and attaches the computed text color', () => {
    expect(onBrandStyle('#e5e7eb')).toEqual({
      backgroundColor: '#e5e7eb',
      color: BRAND_INK,
    })
    // 无 # 前缀时补上
    expect(onBrandStyle('e5e7eb').backgroundColor).toBe('#e5e7eb')
  })

  it('the two candidates match the --kx-text-on-primary token values', () => {
    const styleCss = readFileSync(resolve(process.cwd(), 'src/style.css'), 'utf8')
    const decls = [...styleCss.matchAll(/--kx-text-on-primary:\s*(#[0-9a-f]{3,8})\s*;/gi)].map(
      (m) => m[1].toLowerCase(),
    )
    expect(decls).toContain(BRAND_WHITE)
    expect(decls).toContain(BRAND_INK)
  })
})
