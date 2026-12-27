// StatsRow.test.ts — 栅格容器列数配置与容器查询样式段断言。
import { mount } from '@vue/test-utils'
import { describe, expect, it } from 'vitest'
import { readFileSync } from 'node:fs'
import { resolve } from 'node:path'
import StatsRow from './StatsRow.vue'
import StatCard from './StatCard.vue'
import { BREAKPOINTS } from '../../config/breakpoints'

// L515（§7-3 同族面方案 0）收口：
//   · 4 条容器查询/grid 断言由整份 StatsRow.vue 收窄为只读 <style> 块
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

const vueSource = readFileSync(resolve(process.cwd(), 'src/components/ui/StatsRow.vue'), 'utf8')
const styleSource = extractStyleBlocks(vueSource).replace(/\/\*[\s\S]*?\*\//g, '')

function mountRow(props: Record<string, unknown> = {}) {
  return mount(StatsRow, {
    props,
    slots: {
      default: [
        '<StatCard label="A" value="1" />',
        '<StatCard label="B" value="2" />',
        '<StatCard label="C" value="3" />',
      ].join(''),
    },
    global: { components: { StatCard } },
  })
}

describe('StatsRow', () => {
  it('渲染插槽内的 StatCard 为栅格项', () => {
    const w = mountRow()
    expect(w.findAll('.app-stat-card').length).toBe(3)
    expect(w.find('.stats-row').exists()).toBe(true)
  })

  it('cols prop 映射为各档位 CSS 变量（默认 2/2/4）', () => {
    const w = mountRow()
    const style = w.find('.stats-row-outer').attributes('style') ?? ''
    expect(style).toContain('--sr-cols-mobile: 2')
    expect(style).toContain('--sr-cols-tablet: 2')
    expect(style).toContain('--sr-cols-desktop: 4')

    const w2 = mountRow({ cols: { mobile: 1, tablet: 3, desktop: 6 } })
    const style2 = w2.find('.stats-row-outer').attributes('style') ?? ''
    expect(style2).toContain('--sr-cols-mobile: 1')
    expect(style2).toContain('--sr-cols-tablet: 3')
    expect(style2).toContain('--sr-cols-desktop: 6')
  })

  it('响应式样式段断言：容器查询切换列数，切换点对齐 breakpoints.ts（768/1024）', () => {
    expect(BREAKPOINTS.tablet).toBe(768)
    expect(BREAKPOINTS.desktop).toBe(1024)
    expect(styleSource).toMatch(/@container \(min-width: 768px\)/)
    expect(styleSource).toMatch(/@container \(min-width: 1024px\)/)
    expect(styleSource).toMatch(/repeat\(var\(--sr-cols-mobile, 2\), minmax\(0, 1fr\)\)/)
    expect(styleSource).toContain('container-type: inline-size')
  })

  describe('量具自证：<style> 段抽取与断言有牙', () => {
    it('extractStyleBlocks 只收 <style> 块，模板/脚本/注释里的样式文本不进入判据', () => {
      const sample = [
        '<template><!-- <style>.comment-fake { container-type: inline-size; }</style> --><div /></template>',
        "<script setup lang=\"ts\">const decoy = '<style>.script-fake { container-type: inline-size; }</style>'</script>",
        '<style scoped>.stats-row { container-type: inline-size; }</style>',
      ].join('\n')
      expect(extractStyleBlocks(sample)).toBe('.stats-row { container-type: inline-size; }')
      expect(extractStyleBlocks(sample)).not.toContain('comment-fake')
      expect(extractStyleBlocks(sample)).not.toContain('script-fake')
    })

    it('负控：破坏 styleSource 的 768px 容器查询后，同一断言必不匹配', () => {
      expect(styleSource).toMatch(/@container \(min-width: 768px\)/)
      const mutated = styleSource.replace(/@container \(min-width: 768px\)/g, '@container (min-width: 720px)')
      expect(mutated).not.toMatch(/@container \(min-width: 768px\)/)
    })
  })
})
