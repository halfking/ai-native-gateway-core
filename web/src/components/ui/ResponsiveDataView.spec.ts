// ResponsiveDataView.spec.ts — 双模板容器门禁（docs/UI规范/00 §5.4 · H3）。
//
// 三条不可省规则的验证：
// 1. compact 强制卡片且**不渲染**切换钮（v-if，不是 CSS 隐藏 —— 否则断言不到「不存在」）
// 2. 切换形态**不重新打接口**（L528 收口：脚本段收窄＋运行时 spy，本组件不发任何请求）
// 3. loading / empty 在两种形态之外统一裁定，不出现「表格有骨架、卡片空白」
import { h } from 'vue'
import { mount } from '@vue/test-utils'
import { createI18n } from 'vue-i18n'
import { readFileSync } from 'node:fs'
import { resolve } from 'node:path'
import { beforeEach, describe, expect, it } from 'vitest'
import ResponsiveDataView from './ResponsiveDataView.vue'
import { _resetForTests } from '../../composables/useWindowClass'
import { _resetDataViewModeForTests } from '../../composables/useDataViewMode'

const source = readFileSync(resolve(process.cwd(), 'src/components/ui/ResponsiveDataView.vue'), 'utf8')
/**
 * 剥掉**全部**注释后再做收窄段断言（L528 起只作用于 script／style 段，不再扫整份源码）。
 * 只剥块/模板注释是不够的：解释性 `//` 行注释里可能出现被禁的词，
 * 会被误判成违规（本仓既有教训）。行注释正则要避开 `://`。
 */
function stripComments(src: string): string {
  return src
    .replace(/\/\*[\s\S]*?\*\//g, '')
    .replace(/<!--[\s\S]*?-->/g, '')
    .replace(/(^|[^:'"`\\])\/\/[^\n]*/g, '$1')
}

/** 取 SFC 的 script／style 段并剥注释——收窄判据面。 */
function sectionOf(tag: 'script' | 'style'): string {
  const re = new RegExp(`<${tag}\\b[^>]*>[\\s\\S]*?<\\/${tag}>`, 'gi')
  return (source.match(re) ?? []).map(stripComments).join('\n')
}

function mockWindowClass(cls: 'compact' | 'medium' | 'expanded' | 'large'): void {
  _resetForTests()
  const lo = { compact: 0, medium: 768, expanded: 1024, large: 1440 }[cls]
  Object.defineProperty(window, 'matchMedia', {
    writable: true,
    configurable: true,
    value: (query: string) => {
      const min = query.match(/min-width:\s*([\d.]+)px/)
      const max = query.match(/max-width:\s*([\d.]+)px/)
      const matches = min ? lo >= parseFloat(min[1]) : max ? lo <= parseFloat(max[1]) : false
      return {
        matches,
        media: query,
        onchange: null,
        addEventListener: () => {},
        removeEventListener: () => {},
        addListener: () => {},
        removeListener: () => {},
        dispatchEvent: () => false,
      }
    },
  })
}

const i18n = createI18n({
  legacy: false,
  locale: 'zh-CN',
  messages: { 'zh-CN': { hyper: { dataView: { table: '表格', cards: '卡片' } }, common: { empty: { noResult: '暂无记录' } } } },
})

const ROWS = [
  { id: 1, name: 'alpha', status: 'ok' },
  { id: 2, name: 'beta', status: 'bad' },
]

function factory(props: Record<string, unknown> = {}) {
  return mount(ResponsiveDataView, {
    props: { rows: ROWS, titleKey: 'name', ...props },
    global: { plugins: [i18n] },
    slots: { table: '<table class="fake-table"><tbody><tr><td>表格</td></tr></tbody></table>' },
  })
}

beforeEach(() => {
  _resetDataViewModeForTests()
  mockWindowClass('expanded')
})

describe('ResponsiveDataView：非 compact 档', () => {
  it('默认渲染表格模板，切换钮存在', () => {
    const w = factory()
    expect(w.find('.fake-table').exists()).toBe(true)
    expect(w.find('[data-testid="card-list"]').exists()).toBe(false)
    expect(w.findAll('.responsive-data-view__switch-btn')).toHaveLength(2)
    expect(w.attributes('data-view')).toBe('table')
  })

  it('点「卡片」切到卡片模板，再点回表格', async () => {
    const w = factory()
    const [tableBtn, cardsBtn] = w.findAll('.responsive-data-view__switch-btn')

    await cardsBtn.trigger('click')
    expect(w.find('[data-testid="card-list"]').exists()).toBe(true)
    expect(w.find('.fake-table').exists()).toBe(false)
    expect(w.attributes('data-view')).toBe('cards')

    await tableBtn.trigger('click')
    expect(w.find('.fake-table').exists()).toBe(true)
    expect(w.find('[data-testid="card-list"]').exists()).toBe(false)
  })

  it('aria-pressed 反映当前形态', async () => {
    const w = factory()
    const [tableBtn, cardsBtn] = w.findAll('.responsive-data-view__switch-btn')
    expect(tableBtn.attributes('aria-pressed')).toBe('true')
    expect(cardsBtn.attributes('aria-pressed')).toBe('false')

    await cardsBtn.trigger('click')
    expect(w.findAll('.responsive-data-view__switch-btn')[0].attributes('aria-pressed')).toBe('false')
    expect(w.findAll('.responsive-data-view__switch-btn')[1].attributes('aria-pressed')).toBe('true')
  })

  it('allowSwitch=false 时桌面也不渲染切换钮', () => {
    const w = factory({ allowSwitch: false })
    expect(w.findAll('.responsive-data-view__switch-btn')).toHaveLength(0)
    expect(w.find('.fake-table').exists()).toBe(true)
  })
})

describe('ResponsiveDataView：compact 档', () => {
  beforeEach(() => mockWindowClass('compact'))

  it('强制卡片，切换钮**不渲染**', () => {
    const w = factory()
    expect(w.find('[data-testid="card-list"]').exists()).toBe(true)
    expect(w.find('.fake-table').exists()).toBe(false)
    expect(w.attributes('data-view')).toBe('cards')
    // v-if 而非 CSS 隐藏：DOM 里根本不该有这个节点
    expect(w.find('.responsive-data-view__switch').exists()).toBe(false)
  })

  it('即使存储里预置了 table，compact 仍渲染卡片', () => {
    localStorage.setItem('llmgw_data_view_mode', 'table')
    const w = factory()
    expect(w.find('[data-testid="card-list"]').exists()).toBe(true)
    expect(w.find('.fake-table').exists()).toBe(false)
  })

  it('allowSwitch=true 也救不回 compact 的切换入口', () => {
    const w = factory({ allowSwitch: true })
    expect(w.findAll('.responsive-data-view__switch-btn')).toHaveLength(0)
  })
})

describe('ResponsiveDataView：三态统一', () => {
  it('loading 时两种形态都不渲染，只出骨架', async () => {
    const w = factory({ loading: true })
    expect(w.find('.responsive-data-view__state').exists()).toBe(true)
    expect(w.find('.fake-table').exists()).toBe(false)
    expect(w.find('[data-testid="card-list"]').exists()).toBe(false)
  })

  it('loading 优先于 empty', () => {
    const w = factory({ loading: true, empty: true })
    expect(w.find('.responsive-data-view__state').exists()).toBe(true)
  })

  it('empty 态不渲染任何形态模板', () => {
    const w = factory({ empty: true })
    expect(w.find('.fake-table').exists()).toBe(false)
    expect(w.find('[data-testid="card-list"]').exists()).toBe(false)
    expect(w.text()).toContain('暂无记录')
  })

  it('emptyText 覆盖默认文案', () => {
    const w = factory({ empty: true, emptyText: '这个租户还没有请求' })
    expect(w.text()).toContain('这个租户还没有请求')
  })

  it('loading 解除后形态模板回来', async () => {
    const w = factory({ loading: true })
    await w.setProps({ loading: false })
    expect(w.find('.fake-table').exists()).toBe(true)
  })
})

describe('ResponsiveDataView：脚本／样式段收窄＋运行时约束', () => {
  it('组件内不得出现任何请求调用（切换形态不重新打接口）', async () => {
    const scriptOnly = sectionOf('script')
    for (const banned of ['fetch(', 'axios', 'XMLHttpRequest', 'useQuery', 'useFetch', 'api.']) {
      expect(scriptOnly, `ResponsiveDataView 脚本段不应直接发起请求，却出现了 ${banned}`).not.toContain(banned)
    }
    const calls: string[] = []
    const origFetch = globalThis.fetch
    const origXHR = globalThis.XMLHttpRequest
    globalThis.fetch = ((...args: unknown[]) => {
      calls.push(`fetch:${String(args[0])}`)
      return Promise.reject(new Error('ResponsiveDataView 不应发起请求'))
    }) as typeof globalThis.fetch
    class SpyXHR {
      open(method: string, url: string) { calls.push(`xhr:${method} ${url}`) }
      send() { calls.push('xhr:send') }
      setRequestHeader() {}
      abort() {}
    }
    globalThis.XMLHttpRequest = SpyXHR as unknown as typeof XMLHttpRequest
    try {
      const w = factory()
      const [, cardsBtn] = w.findAll('.responsive-data-view__switch-btn')
      await cardsBtn.trigger('click')
      expect(w.find('[data-testid="card-list"]').exists()).toBe(true)
      await w.findAll('.responsive-data-view__switch-btn')[0].trigger('click')
      expect(w.find('.fake-table').exists()).toBe(true)
      w.unmount()
    } finally {
      globalThis.fetch = origFetch
      globalThis.XMLHttpRequest = origXHR
    }
    expect(calls).toEqual([])
  })

  it('切换钮由 canSwitch 门控（v-if 渲染，不是 CSS 隐藏）', () => {
    expect(factory().findAll('.responsive-data-view__switch-btn')).toHaveLength(2)
    expect(factory({ allowSwitch: false }).find('.responsive-data-view__switch').exists()).toBe(false)

    _resetDataViewModeForTests()
    mockWindowClass('compact')
    expect(factory().find('.responsive-data-view__switch').exists()).toBe(false)

    // 切钮节点由 v-if 门控：样式段不得用 display:none 藏它（否则「compact 下不存在」不可断言）
    const styleOnly = sectionOf('style')
    const switchRuleDecls = [...styleOnly.matchAll(/([^{}]+)\{([^}]*)\}/g)]
      .filter(([, sel]) => /(?:^|,)\s*\.responsive-data-view__switch\s*$/.test(sel.trim()))
      .map(([, , decls]) => decls)
      .join(' ')
    expect(switchRuleDecls, '样式段应存在 .responsive-data-view__switch 规则').toMatch(/display:\s*flex/)
    expect(switchRuleDecls, '不得用 display:none 隐藏切换钮').not.toMatch(/display:\s*none/)
  })

  it('rows 是唯一数据来源：两个模板共用同一个 rows prop', async () => {
    const w = mount(ResponsiveDataView, {
      props: { rows: ROWS, titleKey: 'name' },
      global: { plugins: [i18n] },
      slots: {
        table: (slotProps: { rows: Record<string, unknown>[] }) =>
          h('div', { class: 'table-rows-probe' }, String(slotProps.rows.length)),
      },
    })
    expect(w.find('.table-rows-probe').text()).toBe(String(ROWS.length))
    const [, cardsBtn] = w.findAll('.responsive-data-view__switch-btn')
    await cardsBtn.trigger('click')
    expect(w.findAll('.card__title').map((n) => n.text())).toEqual(ROWS.map((r) => r.name))
  })
})
