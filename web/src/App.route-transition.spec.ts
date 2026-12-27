// App.route-transition.spec.ts — compact 路由转场门禁（docs/UI规范/12 §7，2026-10-05）。
//
// 断言的是契约，不是动画本身（jsdom 无真实渲染管线）：
// 1. 已登录 RouterView 用 v-slot + Transition，name 由 isCompact 三元裁决 ——
//    compact = page-fade（160ms 纯 opacity），medium+ = page-none（无 CSS ⇒ 瞬时）。
// 2. :key 只在 compact 绑定 route.path；桌面仅在租户详情切换对象时重新挂载，其他路由维持「同组件不重挂」
//    的既有行为 —— 桌面零回归红线（00 F11）在 DOM 与行为两层都不得破。
// 3. page-fade 规则只允许 opacity（GPU 合成）；出现 layout 属性即红。
// 4. page-none 刻意无规则 —— 若有人「补全」它，桌面就被悄悄改了，必须红。
// 5. page-fade 不得进 styles/hyper.css：死选择器门禁要求类名在 src/ 有实义引用，
//    Transition 运行时生成的类名做不到，进 hyper.css 必打空（10 §4.6.2 D6 同族）。
import { readFileSync } from 'node:fs'
import { resolve } from 'node:path'
import { describe, expect, it } from 'vitest'

const source = readFileSync(resolve(process.cwd(), 'src/App.vue'), 'utf8')
/** 剥掉全部注释后再做源码断言（本仓既有教训：不剥会把注释里的词误判成违规）。 */
const codeOnly = source
  .replace(/\/\*[\s\S]*?\*\//g, '')
  .replace(/<!--[\s\S]*?-->/g, '')
  .replace(/(^|[^:'"`\\])\/\/[^\n]*/g, '$1')

// L514（§7-3 同族面方案 0）收口：
//   · page-fade 的动效/断点/reduced-motion/page-none 断言由整份 App.vue 收窄为只读 <style> 块
//     （extractStyleBlocks 先剥 <script> 与 HTML 注释、再抽 <style> 块并剥 CSS 注释），并配量具自证 describe。
//   · 模板层断言（RouterView / Transition / guest-main）仍走 codeOnly（那本来就不是 CSS 断言）。
//   · 为什么 CSS 断言不能改成 computed-style：jsdom 不注入 SFC <style scoped>、也不做布局
//     （L510 实测：style 标签 0 / cssRules 0 / getComputedStyle 为空串）；真实动效/手感由真机/浏览器验收。
function extractStyleBlocks(sfc: string): string {
  const withoutScripts = sfc.replace(/<script\b[^>]*>[\s\S]*?<\/script>/gi, '')
  const withoutHtmlComments = withoutScripts.replace(/<!--[\s\S]*?-->/g, '')
  const blocks: string[] = []
  const re = /<style\b[^>]*>([\s\S]*?)<\/style>/gi
  let m: RegExpExecArray | null
  while ((m = re.exec(withoutHtmlComments)) !== null) {
    blocks.push(m[1])
  }
  return blocks.join('\n')
}

const styleSource = extractStyleBlocks(source).replace(/\/\*[\s\S]*?\*\//g, '')

/** 抽出 .page-fade-* 规则块内的声明文本（从名字出现处到下一个右花括号）。 */
function fadeRuleDeclarations(): string {
  const out: string[] = []
  const re = /\.page-fade-[a-z-]+\s*\{([^}]*)\}/g
  let m: RegExpExecArray | null
  while ((m = re.exec(styleSource))) out.push(m[1])
  return out.join('\n')
}

describe('App.vue：compact 路由转场（12 §7）', () => {
  it('已登录 RouterView 用 v-slot + Transition + out-in，name 由 isCompact 裁决', () => {
    expect(codeOnly).toMatch(/<RouterView v-slot="\{ Component \}">/)
    expect(codeOnly).toMatch(/<Transition :name="isCompact \? 'page-fade' : 'page-none'" mode="out-in">/)
    expect(codeOnly).toMatch(/<component :is="Component" :key="isCompact \? route\.path : tenantEditorKey" \/>/)
    expect(codeOnly).toContain("route.meta.requiresTenantManage && typeof route.params.tenantId === 'string'")
  })

  it('未登录 RouterView 不加转场 —— guest 体系保持原貌（登记于 12 §7，不是遗漏）', () => {
    const guestArea = codeOnly.slice(codeOnly.lastIndexOf('<main class="guest-main">'))
    expect(guestArea).toMatch(/<RouterView \/>/)
    expect(guestArea).not.toMatch(/<Transition/)
  })

  it('page-fade 只允许动 opacity —— 出现任何 layout/transform 声明即违规', () => {
    const decls = fadeRuleDeclarations()
    expect(decls).toContain('opacity')
    const banned = /\b(transform|translate|margin|padding|top|left|right|bottom|width|height|filter|backdrop|box-shadow|background|color)\s*:/
    const offending = decls.split('\n').filter((l) => banned.test(l))
    expect(offending, `page-fade 规则里出现禁动属性：${offending.join(' | ')}`).toEqual([])
  })

  it('时长 160ms 且缓动是那条指数减速曲线（超过 250ms 即手感拖沓）', () => {
    // ★ 2026-10-27 第 26 增量（状态过渡必须以指数减速到达）：缓动从 `ease` 改成
    //   `var(--kx-motion-ease-out)` —— `ease` 是 cubic-bezier(0.25,0.1,0.25,1)，y1=0.1
    //   ⇒ **慢起手** ⇒ 看起来像机器在启动；指数减速是「起步即快、末尾减速」⇒ 像人一把按到位。
    //   ★ 原注释里的「与 web-mobile 对齐」**不再成立**：移动端是 Material 设计体系
    //   （缓动族是 cubic-bezier(0.2, 0, 0, 1)）⇒ 两端各用自己的判据，不是同一条曲线。
    //     详见 `scripts/design-motion-decisions.json` 的 notDone。
    expect(styleSource).toMatch(/transition:\s*opacity 160ms var\(--kx-motion-ease-out\)/)
  })

  it('prefers-reduced-motion 下转场取消（12 §4 契约）', () => {
    const reduced = styleSource.match(/@media \(prefers-reduced-motion: reduce\)\s*\{[\s\S]*?\}\s*\}/)
    expect(reduced).toBeTruthy()
    expect(reduced![0]).toMatch(/transition:\s*none/)
  })

  it('page-none 刻意无任何规则 —— 被「补全」即桌面被改', () => {
    expect(styleSource).not.toMatch(/\.page-none/)
  })

  it('page-fade 不进 styles/hyper.css（死选择器门禁约束：运行时类名无法在 src/ 立实义引用）', () => {
    const hyperCss = readFileSync(resolve(process.cwd(), 'src/styles/hyper.css'), 'utf8')
    expect(hyperCss).not.toContain('page-fade')
  })

  describe('量具自证：<style> 段抽取与断言有牙', () => {
    it('extractStyleBlocks 只收 <style> 块，模板/脚本/注释里的样式文本不进入判据', () => {
      const sample = [
        '<template><!-- <style>.comment-fake { transition: opacity 200ms ease; }</style> --><div /></template>',
        "<script setup lang=\"ts\">const decoy = '<style>.script-fake { transition: opacity 200ms ease; }</style>'</script>",
        '<style scoped>.page-fade-enter-active { transition: opacity 160ms var(--kx-motion-ease-out); }</style>',
      ].join('\n')
      expect(extractStyleBlocks(sample)).toBe(
        '.page-fade-enter-active { transition: opacity 160ms var(--kx-motion-ease-out); }',
      )
      expect(extractStyleBlocks(sample)).not.toContain('comment-fake')
      expect(extractStyleBlocks(sample)).not.toContain('script-fake')
    })

    it('负控：破坏 styleSource 的时长后，同一断言必不匹配', () => {
      expect(styleSource).toMatch(/transition:\s*opacity 160ms var\(--kx-motion-ease-out\)/)
      const mutated = styleSource.replace(
        /transition:\s*opacity 160ms var\(--kx-motion-ease-out\)/g,
        'transition: opacity 200ms var(--kx-motion-ease-out)',
      )
      expect(mutated).not.toMatch(/transition:\s*opacity 160ms var\(--kx-motion-ease-out\)/)
    })
  })
})
