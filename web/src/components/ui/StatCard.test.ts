// StatCard.test.ts — 结构 class、tone/compact 变体、插槽优先级与响应式样式段断言。
import { mount } from '@vue/test-utils'
import { describe, expect, it } from 'vitest'
import { readFileSync } from 'node:fs'
import { resolve } from 'node:path'
import StatCard from './StatCard.vue'

// L513（§7-3 同族面方案 0）收口：
//   · 480px 断点与 ::before 状态点断言由整份 StatCard.vue 收窄为只读 <style> 块
//     （extractStyleBlocks 先剥 <script> 与 HTML 注释、再抽 <style> 块并剥 CSS 注释），并配量具自证 describe。
//   · 为什么 CSS 断言不能改成 computed-style：jsdom 不注入 SFC <style scoped>、也不做布局
//     （L510 实测：style 标签 0 / cssRules 0 / getComputedStyle 为空串）；真实渲染由真机/浏览器验收。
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

const vueSource = readFileSync(resolve(process.cwd(), 'src/components/ui/StatCard.vue'), 'utf8')
const styleSource = extractStyleBlocks(vueSource).replace(/\/\*[\s\S]*?\*\//g, '')

describe('StatCard', () => {
  it('renders label/value/sub in the global .stat-card structure', () => {
    const w = mount(StatCard, { props: { label: '总请求数', value: 1234, sub: '近 24h' } })
    expect(w.find('.stat-card').exists()).toBe(true)
    expect(w.find('.app-stat-card__label').text()).toBe('总请求数')
    expect(w.find('.app-stat-card__value').text()).toBe('1234')
    expect(w.find('.app-stat-card__sub').text()).toBe('近 24h')
  })

  it('omits the sub row when no sub prop and no sub slot', () => {
    const w = mount(StatCard, { props: { label: 'l', value: 1 } })
    expect(w.find('.app-stat-card__sub').exists()).toBe(false)
  })

  it('applies the compact modifier class', () => {
    const w = mount(StatCard, { props: { label: 'l', compact: true } })
    expect(w.find('.stat-card--compact').exists()).toBe(true)
  })

  it.each([
    ['success', 'app-stat-card--success'],
    ['warning', 'app-stat-card--warning'],
    ['danger', 'app-stat-card--danger'],
  ] as const)('applies the %s tone class', (tone, cls) => {
    const w = mount(StatCard, { props: { label: 'l', tone } })
    expect(w.find(`.${cls}`).exists()).toBe(true)
  })

  it('neutral tone adds no tone class', () => {
    const w = mount(StatCard, { props: { label: 'l', tone: 'neutral' } })
    expect(w.find('.app-stat-card--success').exists()).toBe(false)
    expect(w.find('.app-stat-card--warning').exists()).toBe(false)
    expect(w.find('.app-stat-card--danger').exists()).toBe(false)
  })

  it('prefers the #value slot over the value prop', () => {
    const w = mount(StatCard, {
      props: { label: 'l', value: 'prop' },
      slots: { value: '<strong>slot</strong>' },
    })
    expect(w.find('.app-stat-card__value').text()).toBe('slot')
  })

  it('keeps the small-screen value scale-down under 480px (responsive style-block assertion)', () => {
    expect(styleSource).toMatch(/@media \(max-width: 480px\)/)
    const mobileBlock = styleSource.split('@media (max-width: 480px)')[1] ?? ''
    // ★ 2026-10-27 第 23 增量：断言从「字面 18px」改成「**降档语义**」——
    //   小屏值必须（a）小于桌面基准 `--kx-text-2xl` = 24px，（b）落在 DESIGN.md §4 的角色阶上。
    //   写死 18px 会在字号阶调整时假红；「小于 24 且在阶上」才是这条断言真正的意图。
    const m = mobileBlock.match(/font-size:\s*(\d+(?:\.\d+)?)px/)
    expect(m).not.toBeNull()
    const mobilePx = Number(m![1])
    expect(mobilePx).toBeLessThan(24)
    expect([11, 12, 13, 14, 16, 20, 24, 30, 38]).toContain(mobilePx)
    // ★ 2026-10-25：这里原来断言 source 含 'border-inline-start'，
    //   注释写「tone 色条使用逻辑属性，RTL 下自动镜像」。
    //   ★ 但那条彩色侧边条本身是 craft-floor 的**硬禁项**（卡片上 >1px 的
    //   彩色 border-left/right）⇒ 旧断言在要求一个被禁的形态，必然红。
    //   现形态是「形状 + 颜色」双通道：tone 标记改成标签前的**状态点**，
    //   色盲也能看出这张卡带标记；圆点不涉及方向，旧断言关心的 RTL 镜像
    //   随之消失（新的断言改为反向钉住「不要再长出侧边条」）。
    expect(styleSource).toContain('.app-stat-card__label::before')
    expect(styleSource).not.toContain('border-inline-start')
  })

  describe('量具自证：<style> 段抽取与断言有牙', () => {
    it('extractStyleBlocks 只收 <style> 块，模板/脚本/注释里的样式文本不进入判据', () => {
      const sample = [
        '<template><!-- <style>.comment-fake { border-inline-start: 2px solid red; }</style> --><div /></template>',
        "<script setup lang=\"ts\">const decoy = '<style>.script-fake { border-inline-start: 2px solid red; }</style>'</script>",
        '<style scoped>@media (max-width: 480px) { .app-stat-card__value { font-size: 16px; } }</style>',
      ].join('\n')
      expect(extractStyleBlocks(sample)).toBe(
        '@media (max-width: 480px) { .app-stat-card__value { font-size: 16px; } }',
      )
      expect(extractStyleBlocks(sample)).not.toContain('comment-fake')
      expect(extractStyleBlocks(sample)).not.toContain('script-fake')
      expect(extractStyleBlocks(sample)).not.toContain('border-inline-start')
    })

    it('负控：破坏 styleSource 的 480px 断点后，同一断言必不匹配', () => {
      expect(styleSource).toMatch(/@media \(max-width: 480px\)/)
      const mutated = styleSource.replace(/@media \(max-width: 480px\)/g, '@media (max-width: 400px)')
      expect(mutated).not.toMatch(/@media \(max-width: 480px\)/)
    })

    it('负控：styleSource 注入被禁的 border-inline-start 后，反向断言必失败', () => {
      expect(styleSource).not.toContain('border-inline-start')
      const mutated = styleSource.replace(/\.app-stat-card__label::before/, '.app-stat-card__label { border-inline-start: 2px solid red; }')
      expect(mutated).toContain('border-inline-start')
    })
  })
})
