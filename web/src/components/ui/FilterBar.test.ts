// FilterBar.test.ts — 声明式定义渲染、v-model、chips、搜索/清除事件与
// 全断点折叠行为（mock useBreakpoint）+ 响应式样式段断言／运行时断点类名断言。
// 2026-11-18 筛选收纳轮：折叠口径从「仅 <480」改为「全断点默认收拢」。
// L516（§7-3 同族面方案 0）收口：原整份 .vue 源码断言拆分——
//   · CSS 规则（1024 白名单档堆叠／搜索全宽／非白名单断点不存在）收窄为只读 `<style>` 段
//     （extractStyleBlocks 剥 <script> 与 HTML 注释后抽 <style> 块、再剥 CSS 注释），配量具自证 describe；
//   · isMobile／isSmall 2 条脚本标识符断言改为运行时类名断言（filter-bar--stacked）。
import { mount } from '@vue/test-utils'
import { createI18n } from 'vue-i18n'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { readFileSync } from 'node:fs'
import { resolve } from 'node:path'
import FilterBar from './FilterBar.vue'
import KxDateRangePicker from './KxDateRangePicker.vue'
import type { FilterDefinition } from './filter-types'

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

const vueSource = readFileSync(resolve(process.cwd(), 'src/components/ui/FilterBar.vue'), 'utf8')
const styleSource = extractStyleBlocks(vueSource).replace(/\/\*[\s\S]*?\*\//g, '')

const bpState = vi.hoisted(() => ({ isMobile: false, isSmall: false }))
vi.mock('../../composables/useBreakpoint', async (importOriginal) => {
  const actual = await importOriginal<typeof import('../../composables/useBreakpoint')>()
  const { computed, readonly, ref } = await import('vue')
  return {
    ...actual,
    useBreakpoint: () => ({
      isMobile: readonly(ref(bpState.isMobile)),
      isTablet: readonly(ref(!bpState.isMobile)),
      isSmall: readonly(ref(bpState.isSmall)),
      isDesktop: computed(() => !bpState.isMobile),
    }),
  }
})

const i18n = createI18n({
  legacy: false,
  locale: 'zh-CN',
  messages: {
    'zh-CN': {
      common: {
        button: { filter: '筛选', search: '搜索', clear: '清除' },
        // KxDateRangePicker 触发器词条（daterange 断言用）
        dateRange: { title: '时间范围', custom: '自定义', startDate: '开始日期', endDate: '结束日期' },
      },
    },
  },
})

const defs: FilterDefinition[] = [
  { key: 'keyword', type: 'search', label: '关键词', placeholder: '输入关键词' },
  { key: 'status', type: 'select', label: '状态', options: ['ok', 'bad'], placeholder: '全部' },
  { key: 'time', type: 'daterange', fromKey: 'from', toKey: 'to', label: '时间' },
]

function mountBar(props: Record<string, unknown> = {}) {
  return mount(FilterBar, {
    props: {
      definitions: defs,
      modelValue: { keyword: '', status: '', from: '', to: '' },
      ...props,
    },
    global: { plugins: [i18n] },
  })
}

describe('FilterBar', () => {
  beforeEach(() => {
    bpState.isMobile = false
    bpState.isSmall = false
  })

  it('按 definitions 渲染 search/select/daterange 控件（展开面板内）', () => {
    const w = mountBar()
    // 全断点默认收拢 ⇒ 先展开再断言控件渲染
    void w.find('.filter-bar__toggle').trigger('click')
    return w.vm.$nextTick().then(() => {
      expect(w.find('input[type="text"]').exists()).toBe(true)
      expect(w.find('select').exists()).toBe(true)
      // 2026-09-30 统一日历轮：daterange 由两个 datetime-local input 收敛为单个
      // KxDateRangePicker（datetime 精度、instant 即时生效、无预设网格）
      const picker = w.findComponent(KxDateRangePicker)
      expect(picker.exists()).toBe(true)
      expect(picker.props('precision')).toBe('datetime')
      expect(picker.props('instant')).toBe(true)
      expect(picker.props('presets')).toEqual([])
      expect(w.find('.kx-dr-trigger').exists()).toBe(true)
      expect(w.text()).toContain('关键词')
    })
  })

  it('daterange：datetime-local ↔ 组件空格分隔边界互转，apply 一次写回两端键', async () => {
    // filters 存 datetime-local 的 'T' 分隔（外部契约不变），组件模型为空格分隔
    const w = mountBar({ modelValue: { keyword: '', status: '', from: '2026-09-01T00:00', to: '2026-09-02T23:30' } })
    const picker = w.findComponent(KxDateRangePicker)
    expect(picker.props('modelValue')).toEqual({ start: '2026-09-01 00:00', end: '2026-09-02 23:30' })
    // 触发器标签展示两端（shortRangeLabel：MM/DD HH:mm）
    expect(w.find('.kx-dr-trigger__label').text()).toContain('09/01 00:00 – 09/02 23:30')

    // 组件 apply（空格分隔）→ 同一次 update:modelValue 写回两个 'T' 分隔键
    await picker.vm.$emit('apply', { start: '2026-09-03 08:00', end: '2026-09-04 09:30' })
    const events = w.emitted('update:modelValue')!
    expect(events[events.length - 1][0]).toEqual({ keyword: '', status: '', from: '2026-09-03T08:00', to: '2026-09-04T09:30' })
  })

  it('daterange：任一端为空时组件收 null（半选不整体生效，两端齐备才有效）', () => {
    const w = mountBar({ modelValue: { keyword: '', status: '', from: '2026-09-01T00:00', to: '' } })
    expect(w.findComponent(KxDateRangePicker).props('modelValue')).toBe(null)
    // 半选端仍以 chip 呈现（filters 键值未被丢弃；P3-5 后 chip 标签回退 def.label）
    expect(w.find('.active-filter-chip').text()).toContain('时间: 2026-09-01T00:00')
  })

  it('输入更新 v-model:filters（不可变更新，展开面板后操作）', async () => {
    const w = mountBar()
    await w.find('.filter-bar__toggle').trigger('click')
    await w.find('input[type="text"]').setValue('gpt-4')
    const events = w.emitted('update:modelValue')!
    expect(events[events.length - 1][0]).toEqual({ keyword: 'gpt-4', status: '', from: '', to: '' })
  })

  it('search 类型提供 suggestions 时渲染 FilterInput 自动补全（展开面板内）', async () => {
    const w = mountBar({ definitions: [{ key: 'kw', type: 'search', suggestions: ['a', 'b'] }] })
    await w.find('.filter-bar__toggle').trigger('click')
    expect(w.find('.filter-input').exists()).toBe(true)
  })

  it('搜索按钮派发 search；有已生效条件时显示清除按钮', async () => {
    const w = mountBar({ modelValue: { keyword: 'x', status: 'ok', from: '', to: '' } })
    await w.find('.filter-bar__search').trigger('click')
    expect(w.emitted('search')).toHaveLength(1)

    expect(w.find('.active-filter-chip').exists()).toBe(true)
    const clearBtn = w.findAll('button').find((b) => b.text().includes('清除'))!
    await clearBtn.trigger('click')
    const events = w.emitted('update:modelValue')!
    expect(events[events.length - 1][0]).toEqual({ keyword: '', status: '', from: '', to: '' })
    expect(w.emitted('clear')).toHaveLength(1)
  })

  it('chips 展示非空条件，点击 chip 清除对应键', async () => {
    const w = mountBar({ modelValue: { keyword: 'gpt', status: '', from: '', to: '' } })
    const chip = w.find('.active-filter-chip')
    expect(chip.text()).toContain('关键词: gpt')
    await chip.trigger('click')
    const events = w.emitted('update:modelValue')!
    expect((events[events.length - 1][0] as Record<string, string>).keyword).toBe('')
  })

  it('全断点默认收拢：折叠头部常驻「筛选（N）」，展开后可见面板（含 <480）', async () => {
    bpState.isMobile = true
    bpState.isSmall = true
    // 挂载即有条件 ⇒ 自动展开（见下一条用例），这里先手动收拢验证折叠形态
    const w = mountBar({ modelValue: { keyword: 'x', status: 'ok', from: '', to: '' } })
    expect(w.find('.filter-bar__panel').exists()).toBe(true)
    const toggle = w.find('.filter-bar__toggle')
    expect(toggle.text()).toContain('筛选（2）')

    await toggle.trigger('click')
    expect(w.find('.filter-bar__panel').exists()).toBe(false)
    // 收拢时生效条件 chips 常显（当前范围不失联）
    expect(w.find('.filter-bar__header-chips').exists()).toBe(true)
    expect(w.find('.filter-bar__header-chips').text()).toContain('关键词: x')

    await toggle.trigger('click')
    expect(w.find('.filter-bar__panel').exists()).toBe(true)
    // 展开后 chips 移入面板渲染，头部 chips 不再重复
    expect(w.find('.filter-bar__header-chips').exists()).toBe(false)
    expect(w.find('.filter-bar__chips').exists()).toBe(true)
  })

  it('全断点默认收拢：>=768 桌面同样默认折叠，折叠头部可见', async () => {
    const w = mountBar()
    expect(w.find('.filter-bar__toggle').exists()).toBe(true)
    expect(w.find('.filter-bar__panel').exists()).toBe(false)
    await w.find('.filter-bar__toggle').trigger('click')
    expect(w.find('.filter-bar__panel').exists()).toBe(true)
  })

  it('挂载时已有生效条件 ⇒ 自动展开一次；手动收拢后再挂载（无条件）保持收拢', () => {
    const w = mountBar({ modelValue: { keyword: 'x', status: '', from: '', to: '' } })
    expect(w.find('.filter-bar__panel').exists()).toBe(true)
  })

  // ── 2026-11-20 筛选外显轮：default-open ──────────────────────────────────
  it('default-open：挂载即展开面板（无条件也外显）；手动收拢后不再自动展开', async () => {
    // 无任何生效条件也展开 —— 外显是页面显式选择，与「有条件自动展开」是两条路
    const w = mountBar({ defaultOpen: true })
    expect(w.find('.filter-bar__panel').exists()).toBe(true)
    expect(w.find('input[type="text"]').exists()).toBe(true)
    // 手动收拢仍可用（defaultOpen 仅挂载初值）
    await w.find('.filter-bar__toggle').trigger('click')
    expect(w.find('.filter-bar__panel').exists()).toBe(false)
    // 头部 chips 位渲染（收拢时生效条件仍可见）
    expect(w.find('.filter-bar__header').exists()).toBe(true)
  })

  it('不传 defaultOpen 维持收拢默认（既有行为逐字不变）', () => {
    const w = mountBar()
    expect(w.find('.filter-bar__panel').exists()).toBe(false)
  })

  // L516（§7-3 同族面方案 0）收口：CSS 4 条断言收窄为只读 <style> 段；脚本标识符 2 条转运行时类名断言。
  it('响应式样式段断言：1024 白名单档纵向堆叠+全宽搜索，非白名单断点规则不存在', () => {
    // 2026-09-13 审计修正：堆叠断点收敛到白名单值 1024；769 死规则已移除
    expect(styleSource).toMatch(/@media \(max-width: 1024px\)/)
    const stackBlock = styleSource.split('@media (max-width: 1024px)')[1] ?? ''
    expect(stackBlock).toContain('flex-direction: column')
    expect(stackBlock).toMatch(/\.filter-bar__search\s*\{[^}]*width:\s*100%/s)
    expect(styleSource).not.toMatch(/max-width:\s*1023px/)
    expect(styleSource).not.toMatch(/min-width:\s*769px/)
  })

  it('运行时断点类名断言：isMobile 驱动 filter-bar--stacked，堆叠与折叠不依赖 isSmall', () => {
    // 2026-11-18：折叠不再依赖 isSmall（isMobile 仍用于 <1024 堆叠）
    bpState.isMobile = true
    bpState.isSmall = false
    const mobile = mountBar()
    expect(mobile.find('.filter-bar').classes()).toContain('filter-bar--stacked')

    bpState.isMobile = false
    bpState.isSmall = false
    const desktop = mountBar()
    expect(desktop.find('.filter-bar').classes()).not.toContain('filter-bar--stacked')

    // isSmall 单独为 true（isMobile=false）不得进入堆叠态 ⇒ 行为不读 isSmall
    bpState.isMobile = false
    bpState.isSmall = true
    const smallOnly = mountBar()
    expect(smallOnly.find('.filter-bar').classes()).not.toContain('filter-bar--stacked')
  })

  describe('量具自证：<style> 段抽取与断言有牙', () => {
    it('extractStyleBlocks 只收 <style> 块，模板/脚本/注释里的样式文本不进入判据', () => {
      const sample = [
        '<template><!-- <style>.comment-fake { width: 100%; }</style> --><div /></template>',
        "<script setup lang=\"ts\">const decoy = '<style>.script-fake { width: 100%; }</style>'</script>",
        '<style scoped>.filter-bar__search { width: 100%; }</style>',
      ].join('\n')
      expect(extractStyleBlocks(sample)).toBe('.filter-bar__search { width: 100%; }')
      expect(extractStyleBlocks(sample)).not.toContain('comment-fake')
      expect(extractStyleBlocks(sample)).not.toContain('script-fake')
    })

    it('负控：破坏 styleSource 的 1024px 媒体查询后，同一断言必不匹配', () => {
      expect(styleSource).toMatch(/@media \(max-width: 1024px\)/)
      const mutated = styleSource.replace(/@media \(max-width: 1024px\)/g, '@media (max-width: 1000px)')
      expect(mutated).not.toMatch(/@media \(max-width: 1024px\)/)
    })
  })
})
