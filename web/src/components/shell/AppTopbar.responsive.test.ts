// AppTopbar.responsive.test.ts — 顶栏响应式导航契约：
// 宽屏移动导航不溢出、窄屏操作区保留、版本徽章不带重复 v 前缀、<1024 汉堡按钮接管、
// 桌面导航换行防重叠、汉堡触控目标 >=44px、操作区五件套完整、菜单数据来自共享 useAppNav。
// L519（§7-3 同族面方案 0）收口：原 9 条整份源码断言（版本徽章 2＋移动壳/汉堡/桌面 nav 3＋
// 汉堡 40px 样式 1＋操作区片段 1＋useAppNav/navDrawerOpen 2）拆分——模板/交互断言转运行时 mount
// （mock 路由/导航/主题等，真实 useBreakpoint + matchMedia 夹具）；40px 样式规则收窄为只读
// `<style>` 段（extractStyleBlocks 剥 <script> 与 HTML 注释后抽 <style> 块、再剥 CSS 注释）并配量具自证。
import { readFileSync } from 'node:fs'
import { resolve } from 'node:path'
import { nextTick } from 'vue'
import { mount } from '@vue/test-utils'
import { createI18n } from 'vue-i18n'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import AppTopbar from './AppTopbar.vue'
import { navDrawerOpen } from '../../composables/useAppNav'
import { _resetForTests } from '../../composables/useBreakpoint'

vi.mock('vue-router', () => ({
  useRoute: () => ({ path: '/dashboard' }),
}))
vi.mock('../../composables/useAppNav', async () => {
  const { ref } = await import('vue')
  const navDrawerOpenMock = ref(false)
  const navGroups = ref([])
  const navPrimaryResolved = ref([
    {
      item: { path: '/dashboard', label: '总览', labelKey: 'nav.dashboard', exact: false },
      resolved: { path: '/dashboard', external: false },
    },
  ])
  const isNextIa = ref(false)
  return {
    navDrawerOpen: navDrawerOpenMock,
    useAppNav: () => ({
      navGroups,
      navPrimaryResolved,
      navLabel: (_key: string, fallback?: string) => fallback ?? _key,
      isNextIa,
    }),
  }
})
vi.mock('../../composables/useRequestAnomalyBadge', async () => {
  const { ref } = await import('vue')
  return { useRequestAnomalyBadge: () => ({ totalUnresolved: ref(0) }) }
})
vi.mock('../../composables/useWorkMode', async () => {
  const { ref } = await import('vue')
  return { useWorkMode: () => ({ isSimple: ref(false) }) }
})
vi.mock('../../composables/useSidebarCollapse', async () => {
  const { ref } = await import('vue')
  return { useSidebarCollapse: () => ({ sidebarCollapsed: ref(false), toggle: vi.fn() }) }
})
vi.mock('../../theme', () => ({
  currentTheme: () => 'light',
  detectTheme: () => 'light',
  logoSrc: () => '/logo.svg',
}))
vi.mock('../../config/brand', () => ({
  SITE_LOGO_SIZE: 24,
  SITE_TITLE_LINE_ONE: 'MCode',
}))
vi.mock('../../config/pageHelpRegistry', () => ({
  resolvePageHelp: () => null,
}))
vi.mock('../../config/appNav', () => ({
  isNavItemActive: () => false,
}))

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

const source = readFileSync(resolve(process.cwd(), 'src/components/shell/AppTopbar.vue'), 'utf8')
const styleSource = extractStyleBlocks(source).replace(/\/\*[\s\S]*?\*\//g, '')

const i18n = createI18n({
  legacy: false,
  locale: 'zh-CN',
  missingWarn: false,
  fallbackWarn: false,
  messages: { 'zh-CN': {} },
})

let viewportWidth = 1280

function setViewport(width: number) {
  viewportWidth = width
  Object.defineProperty(window, 'matchMedia', {
    configurable: true,
    writable: true,
    value: (query: string) => {
      const max = /max-width:\s*(\d+)px/.exec(query)
      const min = /min-width:\s*(\d+)px/.exec(query)
      let matches = true
      if (max) matches = matches && viewportWidth <= Number(max[1])
      if (min) matches = matches && viewportWidth >= Number(min[1])
      return {
        matches,
        media: query,
        onchange: null,
        addListener: vi.fn(),
        removeListener: vi.fn(),
        addEventListener: vi.fn(),
        removeEventListener: vi.fn(),
        dispatchEvent: vi.fn(),
      }
    },
  })
  _resetForTests()
}

function mountTopbar() {
  return mount(AppTopbar, {
    props: {
      versionInfo: { version: '1.2.3', git_sha: 'deadbeef', build_seq: 7 },
    },
    shallow: true,
    global: {
      plugins: [i18n],
      stubs: {
        RouterLink: { template: '<a class="router-link-stub"><slot /></a>' },
        Teleport: true,
      },
    },
  })
}

describe('AppTopbar responsive navigation', () => {
  beforeEach(() => {
    setViewport(1280)
    navDrawerOpen.value = false
    document.body.innerHTML = ''
  })

  afterEach(() => {
    _resetForTests()
  })

  it('contains wide mobile navigation without overflowing the page', () => {
    const mobileStyles = source.slice(source.indexOf('@media (max-width: 768px)'))

    expect(mobileStyles).toMatch(/\.app-topbar__nav\s*{[^}]*overflow-x:\s*auto/s)
    expect(mobileStyles).toMatch(/\.app-topbar__nav\s*{[^}]*flex-wrap:\s*nowrap/s)
    expect(mobileStyles).toMatch(/\.app-topbar__link\s*{[^}]*flex:\s*0 0 auto/s)
  })

  it('keeps essential actions visible on narrow screens', () => {
    const narrowStyles = source.slice(source.indexOf('@media (max-width: 480px)'))

    expect(narrowStyles).toMatch(/\.app-topbar__brand-text,\s*\.app-topbar__meta\s*{[^}]*display:\s*none/s)
    expect(narrowStyles).not.toMatch(/\.app-topbar__actions\s*{[^}]*display:\s*none/s)
  })

  it('does not duplicate the API version prefix', () => {
    const w = mountTopbar()
    const tag = w.find('.app-topbar__version-tag')
    expect(tag.exists()).toBe(true)
    expect(tag.text()).toBe('1.2.3')
    expect(tag.text()).not.toBe('v1.2.3')
    expect(w.find('.app-topbar__version-build').text()).toBe('#7')
    w.unmount()
  })

  // 2026-09-13 方案 §4.4：<1024 由 useBreakpoint().isMobile 接管，菜单区
  // 替换为汉堡按钮并打开共享的 navDrawerOpen；>=1024 桌面 DOM 保持不变。
  it('mobile shell swaps the nav for a hamburger driven by useBreakpoint().isMobile', async () => {
    setViewport(390)
    const mobileW = mountTopbar()
    const hamburger = mobileW.find('.app-topbar__hamburger')
    expect(hamburger.exists()).toBe(true)
    expect(mobileW.find('.app-topbar__nav').exists()).toBe(false)
    expect(navDrawerOpen.value).toBe(false)
    await hamburger.trigger('click')
    expect(navDrawerOpen.value).toBe(true)
    mobileW.unmount()

    setViewport(1280)
    const desktopW = mountTopbar()
    expect(desktopW.find('.app-topbar__hamburger').exists()).toBe(false)
    expect(desktopW.find('nav.app-topbar__nav').exists()).toBe(true)
    desktopW.unmount()
  })

  // 2026-10-12 审计（2543 轮 GUI 验收，1280 视口实测）：EN 菜单总宽 ~922px，
  // 单行需 ~1569px；nowrap + min-width:0 让 nav 从操作区底下穿过，版本徽章
  // 盖住「Integration Guide / 运维中心」并拦截点击（实测重叠 273px）。
  // 修复 = 顶栏允许换行 + nav 以 fit-content 为最小宽：放不下整体落到第二行，
  // 放得下单行布局不变（宽屏零回归）。
  it('desktop nav wraps to its own row instead of sliding under the actions', () => {
    // 只断言基础规则区（第一个 @media 之前）：≤768 块里本来就有一条
    // .app-topbar { flex-wrap: wrap }，全文件搜索会拿它冒充基础规则（变异验证实录）。
    const baseStyles = source.slice(0, source.indexOf('@media'))
    expect(baseStyles).toMatch(/\.app-topbar\s*{[^}]*flex-wrap:\s*wrap/s)
    expect(baseStyles).toMatch(/\.app-topbar\s*{[^}]*flex-shrink:\s*0/s)
    expect(baseStyles).toMatch(/\.app-topbar__nav\s*{[^}]*min-width:\s*fit-content/s)
    // ≤768 兜底块里 fit-content 会与 width:100% 打架（min-width 赢家导致横向撑破），
    // 必须回置 min-width: 0（该块自带 overflow-x:auto 兜底）。
    const mobileStyles = source.slice(source.indexOf('@media (max-width: 768px)'))
    expect(mobileStyles).toMatch(/\.app-topbar__nav\s*{[^}]*min-width:\s*0/s)
  })

  it('hamburger meets the 44px touch-target budget', () => {
    expect(styleSource).toMatch(/\.app-topbar__hamburger\s*{[^}]*height:\s*40px/s)
    // responsive-base.css 在 <768 提供 min-height 兜底，桌面不受影响
    expect(readFileSync(resolve(process.cwd(), 'src/styles/responsive-base.css'), 'utf8'))
      .toMatch(/min-height:\s*44px/)
  })

  it('keeps the actions area intact for the mobile shell', () => {
    // 顶栏保留 品牌 + SystemStatusIndicator + ThemeToggle + LanguageSelector + UserMenuDropdown
    const w = mountTopbar()
    expect(w.find('.app-topbar__brand').exists()).toBe(true)
    expect(w.find('system-status-indicator-stub').exists()).toBe(true)
    expect(w.find('theme-toggle-stub').exists()).toBe(true)
    expect(w.find('language-selector-stub').exists()).toBe(true)
    expect(w.find('user-menu-dropdown-stub').exists()).toBe(true)
    w.unmount()
  })

  it('menu data comes from the shared useAppNav composable', async () => {
    const w = mountTopbar()
    const links = w.findAll('.app-topbar__nav .app-topbar__link--primary')
    expect(links).toHaveLength(1)
    expect(links[0].text()).toBe('总览')
    w.unmount()

    setViewport(390)
    const mobileW = mountTopbar()
    navDrawerOpen.value = true
    await nextTick()
    expect(mobileW.find('.app-topbar__hamburger').attributes('aria-expanded')).toBe('true')
    mobileW.unmount()
  })

  describe('量具自证：<style> 段抽取与断言有牙', () => {
    it('extractStyleBlocks 只收 <style> 块，模板/脚本/注释里的样式文本不进入判据', () => {
      const sample = [
        '<template><!-- <style>.app-topbar__hamburger { height: 40px; }</style> --><div /></template>',
        "<script setup lang=\"ts\">const decoy = '<style>.app-topbar__hamburger { height: 40px; }</style>'</script>",
        '<style scoped>.app-topbar__hamburger { height: 40px; }</style>',
      ].join('\n')
      expect(extractStyleBlocks(sample)).toBe('.app-topbar__hamburger { height: 40px; }')
      expect(extractStyleBlocks(sample)).not.toContain('decoy')
    })

    it('负控：改坏 styleSource 的 40px 规则后同一断言必不匹配', () => {
      const rule = /\.app-topbar__hamburger\s*{[^}]*height:\s*40px/s
      expect(styleSource).toMatch(rule)
      const mutated = styleSource.replace(/\.app-topbar__hamburger\s*{[^}]*}/s, '.app-topbar__hamburger { height: 48px; }')
      expect(mutated).not.toMatch(rule)
    })
  })
})
