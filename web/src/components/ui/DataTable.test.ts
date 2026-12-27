// DataTable.test.ts — loading/空态/插槽透传（包裹模式，方案 §4.5.5 姿势 1）。
import { mount } from '@vue/test-utils'
import { describe, expect, it } from 'vitest'
import { readFileSync } from 'node:fs'
import { resolve } from 'node:path'
import DataTable from './DataTable.vue'

// L513（§7-3 同族面方案 0）收口：
//   · `:slotted(table)` 与 `overflow-x: auto` 两条 CSS 断言由整份 DataTable.vue 收窄为只读 <style> 块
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

const vueSource = readFileSync(resolve(process.cwd(), 'src/components/ui/DataTable.vue'), 'utf8')
const styleSource = extractStyleBlocks(vueSource).replace(/\/\*[\s\S]*?\*\//g, '')

const tableSlot = '<table class="demo-table"><thead><tr><th>A</th></tr></thead><tbody><tr><td>1</td></tr></tbody></table>'

function mountTable(props: Record<string, unknown> = {}) {
  return mount(DataTable, {
    props,
    slots: { default: tableSlot },
  })
}

describe('DataTable', () => {
  it('默认渲染横向滚动容器并透传表格插槽', () => {
    const w = mountTable()
    expect(w.find('.app-data-table__scroller--scroll').exists()).toBe(true)
    expect(w.find('.demo-table').exists()).toBe(true)
    expect(w.text()).toContain('1')
  })

  it('loading 时以 AppSpinner 替换表格区域', () => {
    const w = mountTable({ loading: true })
    expect(w.find('.app-spinner').exists()).toBe(true)
    expect(w.find('.demo-table').exists()).toBe(false)
  })

  it('empty 时以 EmptyState 替换表格区域并显示文案', () => {
    const w = mountTable({ empty: true, emptyText: '暂无数据' })
    expect(w.find('.app-empty-state').exists()).toBe(true)
    expect(w.text()).toContain('暂无数据')
    expect(w.find('.demo-table').exists()).toBe(false)
    // loading 优先于 empty
    const w2 = mountTable({ loading: true, empty: true, emptyText: 'x' })
    expect(w2.find('.app-spinner').exists()).toBe(true)
  })

  it('scrollable=false 时不启用滚动容器与 min-width', () => {
    const w = mountTable({ scrollable: false })
    expect(w.find('.app-data-table__scroller--scroll').exists()).toBe(false)
    expect(w.find('.demo-table').exists()).toBe(true)
  })

  it('minWidth 映射为 CSS 变量（样式段断言 :slotted 列宽保护）', () => {
    const w = mountTable({ minWidth: '960px' })
    const style = w.find('.app-data-table__scroller').attributes('style') ?? ''
    expect(style).toContain('--dt-min-width: 960px')
    expect(styleSource).toContain(':slotted(table)')
    expect(styleSource).toContain('overflow-x: auto')
  })

  describe('量具自证：<style> 段抽取与断言有牙', () => {
    it('extractStyleBlocks 只收 <style> 块，模板/脚本/注释里的样式文本不进入判据', () => {
      const sample = [
        '<template><!-- <style>.comment-fake { overflow-x: auto; }</style> --><div /></template>',
        "<script setup lang=\"ts\">const decoy = '<style>.script-fake:slotted(table) { min-width: 0; }</style>'</script>",
        '<style scoped>.app-data-table__scroller { overflow-x: auto; }</style>',
      ].join('\n')
      expect(extractStyleBlocks(sample)).toBe('.app-data-table__scroller { overflow-x: auto; }')
      expect(extractStyleBlocks(sample)).not.toContain('comment-fake')
      expect(extractStyleBlocks(sample)).not.toContain('script-fake')
    })

    it('负控：破坏 styleSource 的滚动声明后，同一断言必不匹配', () => {
      expect(styleSource).toContain('overflow-x: auto')
      const mutated = styleSource.replace(/overflow-x:\s*auto/g, 'overflow-x: hidden')
      expect(mutated).not.toContain('overflow-x: auto')
    })
  })
})
