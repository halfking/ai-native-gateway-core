import { readFileSync } from 'node:fs'
import { resolve } from 'node:path'
import { describe, expect, it } from 'vitest'

/**
 * Element Plus 语义色 ↔ 应用令牌桥接的回归门（2026-12-21 配色审计 T-06）。
 *
 * 背景：审计实测 EP 自带默认色在应用里大量泄漏且不达 WCAG AA：
 *   亮色 el-tag success #67c23a on #f0f9eb = 2.08（107 处）
 *   亮色 el-tabs 激活 #409eff on #f4f6f9 = 2.57
 *   亮色 el-alert 标题 #e6a23c on #fdf6ec = 2.04
 *   亮色 placeholder #a8abb2 on #fff = 2.30
 *   暗色 el-radio-button 激活 白字 on #409eff = 2.78
 *
 * 修法：把 --el-color-success/warning/danger/error/info 与 placeholder/secondary
 * 映射到应用自己的 --kx-* 令牌（**亮暗两套主题都做**）。
 *
 * ⇒ 本门钉三件事：
 *   ① 映射**存在**（六个语义色 + 两个文字色）；
 *   ② 映射**两套主题都在**（亮色侧曾整体缺失 —— 那正是 491 个亮色失败的来源）；
 *   ③ 映射的**目标**是应用令牌（不是又写死一组 hex —— 写死会与主题漂移）。
 */
const semanticCss = readFileSync(
  resolve(process.cwd(), 'src/styles/element-semantic.css'),
  'utf8',
)
const mainTs = readFileSync(resolve(process.cwd(), 'src/main.ts'), 'utf8')

describe('Element Plus semantic color bridging (T-06)', () => {
  it('the bridge stylesheet is imported by main.ts', () => {
    expect(mainTs).toContain("'./styles/element-semantic.css'")
  })

  it('the bridge is loaded after the EP dark css-vars (specificity + order)', () => {
    // element-semantic.css 用 html[data-theme='…']（0,1,1）；
    // element-dark.css 用 html.dark[data-theme='dark']（0,2,1）压住 primary 一族。
    // ⇒ 本文件必须晚于 EP 的 dark css-vars 加载。
    const epIdx = mainTs.indexOf("'element-plus/theme-chalk/dark/css-vars.css'")
    const bridgeIdx = mainTs.indexOf("'./styles/element-semantic.css'")
    expect(epIdx).toBeGreaterThan(-1)
    expect(bridgeIdx).toBeGreaterThan(epIdx)
  })

  const SEMANTIC_VARS = [
    '--el-color-success',
    '--el-color-warning',
    '--el-color-danger',
    '--el-color-error',
    '--el-color-info',
    '--el-text-color-placeholder',
    '--el-text-color-secondary',
  ]

  it.each(SEMANTIC_VARS)('%s is mapped to an app token in BOTH themes', (name) => {
    // 亮色块
    const lightBlock = semanticCss.match(/html\[data-theme='light'\]\s*\{([\s\S]*?)\n\}/)
    expect(lightBlock, 'missing light-theme bridge block').not.toBeNull()
    // 暗色块
    const darkBlock = semanticCss.match(/html\[data-theme='dark'\]\s*\{([\s\S]*?)\n\}/)
    expect(darkBlock, 'missing dark-theme bridge block').not.toBeNull()

    for (const [theme, block] of [
      ['light', lightBlock![1]],
      ['dark', darkBlock![1]],
    ] as const) {
      const re = new RegExp(`${name}:\\s*([^;]+);`)
      const m = block.match(re)
      expect(m, `${theme}: ${name} is not mapped`).not.toBeNull()
      // 目标是应用令牌，不是写死的 hex
      expect(m![1].trim(), `${theme}: ${name} must point at an app token`).toMatch(
        /var\(--kx-/,
      )
    }
  })

  it('primary is mapped in the light theme too (it was missing there)', () => {
    const lightBlock = semanticCss.match(/html\[data-theme='light'\]\s*\{([\s\S]*?)\n\}/)
    expect(lightBlock).not.toBeNull()
    expect(lightBlock![1]).toMatch(/--el-color-primary:\s*var\(--kx-primary\);/)
  })

  it('dark theme overrides white text on solid EP brand surfaces', () => {
    // 暗色主色是亮蓝 ⇒ EP 的 .el-button--primary / .el-radio-button__inner.is-active
    // 默认白字只有 2.69:1 ⇒ 必须覆盖成 --kx-text-on-primary（暗色=深墨）。
    expect(semanticCss).toMatch(/html\[data-theme='dark'\][\s\S]*?\.el-button--primary/)
    expect(semanticCss).toMatch(/html\[data-theme='dark'\][\s\S]*?\.el-radio-button__inner\.is-active/)
    expect(semanticCss).toMatch(/color:\s*var\(--kx-text-on-primary\);/)
  })

  it('light theme does not override EP solid-button text (white on dark blue passes)', () => {
    // 亮色主色 #1e4fd6 压白字 6.68:1 ⇒ 亮色侧零触碰（保持仓库既有「亮色侧零触碰」约定）。
    const lightBlock = semanticCss.match(/html\[data-theme='light'\]\s*\{([\s\S]*?)\n\}/)
    expect(lightBlock![1]).not.toMatch(/el-button--primary/)
  })

  // ★★ 下面两条是**线上实测打出来的**（2026-12-22 部署后复核）★★
  //
  // ① radio-button：EP 的 checked 选择器是
  //    `.el-radio-button.is-active .el-radio-button__original-radio:not(:disabled)+.el-radio-button__inner`
  //    —— 写成 `.el-radio-button__inner.is-active` 特异性不够 ⇒ 实测仍白字 2.69:1。
  // ⇒ 桥接必须用 EP 自己的变量 `--el-radio-button-checked-text-color`。
  it('radio-button checked text uses the EP variable, not a guessed selector', () => {
    expect(semanticCss).toMatch(
      /--el-radio-button-checked-text-color:\s*var\(--kx-text-on-primary\)/,
    )
    // 兜底选择器必须与 EP 的真实形态一致（is-active 在 .el-radio-button 上，不是 inner 上）
    expect(semanticCss).toMatch(
      /\.el-radio-button\.is-active \.el-radio-button__original-radio:not\(:disabled\) \+ \.el-radio-button__inner/,
    )
  })

  // ② el-button--primary 有**四个变体**：solid / plain / text / link。
  //    只有 solid 的底色是主色实底 ⇒ 只有它需要深墨字。
  //    无差别覆盖 ⇒ `<el-button type="primary" plain>` 变成「深墨字压深底」
  //    ⇒ 线上实测 1.01:1（几乎不可见）。
  it('only the solid el-button variant gets the ink override', () => {
    const solidRule = semanticCss.match(
      /\.el-button--primary:not\(\.is-plain\):not\(\.is-text\):not\(\.is-link\)/,
    )
    expect(solidRule, 'must exclude the plain/text/link variants').not.toBeNull()

    // 不得出现无差别覆盖（这正是打红线上那条链接的原因）
    const bare = semanticCss.match(/html\[data-theme='dark'\] \.el-button--primary\s*,/)
    expect(bare, 'bare .el-button--primary override must not exist').toBeNull()
  })
})
