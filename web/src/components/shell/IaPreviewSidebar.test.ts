// IaPreviewSidebar.test.ts — 六种侧栏交互回归：
// 滑动选中指示器 / 折叠退场 / 手风琴 / 悬浮二级菜单 / 可调宽度 / 拖拽排序。
import { mount, type VueWrapper } from '@vue/test-utils'
import { createI18n } from 'vue-i18n'
import { createRouter, createMemoryHistory } from 'vue-router'
import { readFileSync } from 'node:fs'
import { resolve } from 'node:path'
import { nextTick } from 'vue'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import IaPreviewSidebar from './IaPreviewSidebar.vue'
import { useSidebarCollapse, _resetSidebarLayoutForTests } from '../../composables/useSidebarCollapse'

const source = readFileSync(
  resolve(process.cwd(), 'src/components/shell/IaPreviewSidebar.vue'),
  'utf8',
)

// L510 复审（§7-3 测试有效性缺口）+ L511 方案 0 收口：
//   · B 类 4 条「行为已被同文件 mount 用例覆盖」的源码断言已删除
//     （@dragstart / data-nav-key / role="separator" / requestOpenFlyout）；
//   · C 类 2 条（TransitionGroup / ia-flyout-enter-active）改运行时结构断言；
//   · A 类 12 条 CSS 表现层断言只读 <style> 块（不含模板/脚本/注释），并配量具自证。
//   · 为什么 CSS 断言不能改成 computed-style：jsdom 不注入 SFC <style scoped>、也不做布局
//     （L510 实测：style 标签 0 / cssRules 0 / getComputedStyle 为空串）；源码层只钉「样式表写了什么」，
//     真实渲染与动画手感由真机/浏览器验收兜底（同 ProvidersView.listLayout.test.ts 口径）。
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

const navData = vi.hoisted(() => ({
  primary: [
    { item: { path: '/dashboard', label: 'Dashboard', exact: true }, resolved: { path: '/dashboard' } },
    { item: { path: '/live', label: 'Live' }, resolved: { path: '/live' } },
  ],
  groups: [
    {
      id: 'access',
      label: 'Access',
      labelKey: 'nav.group.access',
      items: [
        { item: { path: '/keys', label: 'Keys' }, resolved: { path: '/keys' } },
        { item: { path: '/examples', label: 'Examples' }, resolved: { path: '/examples' } },
        { item: { path: '/chat', label: 'Chat' }, resolved: { path: '/chat' } },
      ],
    },
    {
      id: 'models',
      label: 'Models',
      labelKey: 'nav.group.modelsProviders',
      items: [
        { item: { path: '/models', label: 'Models' }, resolved: { path: '/models' } },
        { item: { path: '/providers', label: 'Providers' }, resolved: { path: '/providers' } },
      ],
    },
  ],
}))

vi.mock('../../composables/useAppNav', async () => {
  const { useRoute } = await import('vue-router')
  return {
    useAppNav: () => ({
      route: useRoute(),
      navPrimaryResolved: { value: navData.primary },
      navGroups: { value: navData.groups },
      navLabel: (key: string | undefined, fallback?: string) => fallback || key || '',
    }),
  }
})

vi.mock('../../composables/useRequestAnomalyBadge', () => ({
  useRequestAnomalyBadge: () => ({ totalUnresolved: { value: 0 } }),
}))

vi.mock('../../store', () => ({
  isSuperAdmin: () => true,
  isTenantAdmin: () => false,
  isOrgAdmin: () => false,
  isPlatformOpsView: () => true,
  isProviderConsoleView: () => true,
}))

vi.mock('../../api/plugins', () => ({ fetchPluginNav: async () => [] }))

vi.mock('../../config/edition', async (importOriginal) => {
  const actual = await importOriginal<typeof import('../../config/edition')>()
  return { ...actual, resolveOpsMenu: async () => null, onMaintainAvailabilityChange: () => () => {} }
})

const i18n = createI18n({
  legacy: false,
  locale: 'zh-CN',
  messages: {
    'zh-CN': {
      nav: {
        mainAria: '主导航',
        resizeSidebar: '调整侧边栏宽度',
        reorderItem: '拖动排序',
        item: { activateAction: '激活' },
      },
    },
  },
})

const routes = [
  { path: '/:pathMatch(.*)*', component: { template: '<div />' } },
]

const wrappers: VueWrapper[] = []

async function mountSidebar(path = '/keys') {
  _resetSidebarLayoutForTests()
  const router = createRouter({ history: createMemoryHistory(), routes })
  await router.push(path)
  await router.isReady()
  const w = mount(IaPreviewSidebar, {
    global: { plugins: [i18n, router], stubs: { Teleport: true } },
    attachTo: document.body,
  })
  wrappers.push(w)
  await nextTick()
  return { w, router }
}

function rect(top: number, height = 40, width = 200) {
  return {
    top,
    bottom: top + height,
    height,
    width,
    left: 0,
    right: width,
    x: 0,
    y: top,
    toJSON: () => ({}),
  } as DOMRect
}

function dragEvent(type: string, extra: Record<string, unknown> = {}) {
  const ev = new Event(type, { bubbles: true, cancelable: true })
  for (const [key, value] of Object.entries(extra)) {
    Object.defineProperty(ev, key, { configurable: true, value })
  }
  return ev
}

beforeEach(() => {
  localStorage.clear()
  document.body.innerHTML = ''
})

afterEach(() => {
  while (wrappers.length) wrappers.pop()?.unmount()
  document.body.innerHTML = ''
  document.body.style.cursor = ''
  document.body.style.userSelect = ''
  _resetSidebarLayoutForTests()
  vi.useRealTimers()
})

describe('IaPreviewSidebar：滑动式选中指示器', () => {
  it('指示器随路由切换从旧菜单项滑到新菜单项', async () => {
    const { w, router } = await mountSidebar('/keys')
    const nav = w.find('.ia-sidebar__nav').element as HTMLElement
    nav.getBoundingClientRect = () => rect(0, 600, 248)
    const linkByPath: Record<string, HTMLElement> = {}
    const tops: Record<string, number> = {
      '/keys': 120,
      '/examples': 164,
      '/chat': 208,
    }
    const rootEl = w.element as HTMLElement
    for (const el of Array.from(rootEl.querySelectorAll<HTMLAnchorElement>('.ia-sidebar__link'))) {
      const path = el.getAttribute('href') || ''
      const top = tops[path] ?? 20
      el.getBoundingClientRect = () => rect(top, 40, 200)
      linkByPath[path] = el
    }
    await new Promise((r) => setTimeout(r, 20))

    let indicator = w.find('[data-testid="ia-sidebar-active-indicator"]')
    expect(indicator.exists()).toBe(true)
    expect(indicator.classes()).toContain('ia-sidebar__indicator--ready')
    expect(indicator.attributes('style')).toContain('translate3d(0, 120px, 0)')

    await router.push('/examples')
    await nextTick()
    await nextTick()

    indicator = w.find('[data-testid="ia-sidebar-active-indicator"]')
    expect(indicator.attributes('style')).toContain('translate3d(0, 164px, 0)')
    expect(linkByPath['/examples'].classList.contains('active')).toBe(true)
  })

  it('手风琴收起激活组后，指示器落到所属分组按钮而不是隐藏的子项位置', async () => {
    const { w } = await mountSidebar('/keys')
    const nav = w.find('.ia-sidebar__nav').element as HTMLElement
    nav.getBoundingClientRect = () => rect(0, 600, 248)
    const rootEl = w.element as HTMLElement
    for (const el of Array.from(rootEl.querySelectorAll<HTMLElement>('.ia-sidebar__link'))) {
      el.getBoundingClientRect = () => rect(120, 40, 200)
    }
    const groupBtns = w.findAll('.ia-sidebar__group-btn')
    ;(groupBtns[0].element as HTMLElement).getBoundingClientRect = () => rect(100, 40, 232)
    ;(groupBtns[1].element as HTMLElement).getBoundingClientRect = () => rect(300, 40, 232)
    await new Promise((r) => setTimeout(r, 20))

    // 点击当前激活组（access）收起
    await groupBtns[0].trigger('click')
    await nextTick()
    const indicator = w.find('[data-testid="ia-sidebar-active-indicator"]')
    expect(indicator.attributes('style')).toContain('translate3d(0, 100px, 0)')
  })
})

describe('IaPreviewSidebar：折叠态文字退场与悬浮二级菜单', () => {
  it('折叠时加上 collapsed 类，文字/图标结构仍保留（CSS 负责自然退场）', async () => {
    const { w } = await mountSidebar('/keys')
    const { sidebarCollapsed } = useSidebarCollapse()
    sidebarCollapsed.value = true
    await nextTick()
    expect(w.find('.ia-sidebar').classes()).toContain('ia-sidebar--collapsed')
    // 文字节点仍在 DOM 中（不是 display:none 硬切），由 opacity/max-width 过渡退场
    expect(w.find('.ia-sidebar__link-text').exists()).toBe(true)
    expect(styleSource).toMatch(/\.ia-sidebar--collapsed \.ia-sidebar__link-text\s*\{[^}]*max-width:\s*0/s)
    expect(styleSource).toMatch(/\.ia-sidebar--collapsed \.ia-sidebar__link-text\s*\{[^}]*transform:\s*translateX\(-6px\)/s)
    expect(styleSource).toMatch(/transition:\s*width 0\.24s var\(--kx-motion-ease-out\)/)
  })

  it('折叠态点击图标直接唤出二级菜单，再次点击关闭', async () => {
    const { w } = await mountSidebar('/keys')
    const { sidebarCollapsed } = useSidebarCollapse()
    sidebarCollapsed.value = true
    await nextTick()

    const groupBtn = w.findAll('.ia-sidebar__group-btn')[0]
    await groupBtn.trigger('click')
    await nextTick()
    const flyout = w.find('[data-testid="ia-preview-sidebar-flyout"]')
    expect(flyout.exists()).toBe(true)
    expect(flyout.attributes('role')).toBe('menu')
    expect(flyout.findAll('.ia-sidebar__flyout-item')).toHaveLength(3)

    await groupBtn.trigger('click')
    await nextTick()
    expect(w.find('[data-testid="ia-preview-sidebar-flyout"]').exists()).toBe(false)
  })

  it('折叠态悬停图标唤出二级菜单，移出后延时收起', async () => {
    vi.useFakeTimers()
    const { w } = await mountSidebar('/keys')
    const { sidebarCollapsed } = useSidebarCollapse()
    sidebarCollapsed.value = true
    await nextTick()

    const groupBtn = w.findAll('.ia-sidebar__group-btn')[0]
    await groupBtn.trigger('mouseenter')
    await vi.advanceTimersByTimeAsync(90)
    await nextTick()
    expect(w.find('[data-testid="ia-preview-sidebar-flyout"]').exists()).toBe(true)

    await groupBtn.trigger('mouseleave')
    await vi.advanceTimersByTimeAsync(180)
    await nextTick()
    expect(w.find('[data-testid="ia-preview-sidebar-flyout"]').exists()).toBe(false)
  })
})

describe('IaPreviewSidebar：手风琴二级菜单', () => {
  it('当前组默认展开；点击其他组时旧组收合（单一展开）且箭头旋转', async () => {
    const { w } = await mountSidebar('/keys')
    let openGroups = w.findAll('.ia-sidebar__collapse.is-open')
    expect(openGroups).toHaveLength(1)
    let buttons = w.findAll('.ia-sidebar__group-btn')
    expect(buttons[0].attributes('aria-expanded')).toBe('true')
    expect(buttons[1].attributes('aria-expanded')).toBe('false')
    expect(buttons[0].find('.ia-sidebar__caret').classes()).toContain('is-open')
    expect(buttons[1].find('.ia-sidebar__caret').classes()).not.toContain('is-open')

    await buttons[1].trigger('click')
    await nextTick()
    openGroups = w.findAll('.ia-sidebar__collapse.is-open')
    expect(openGroups).toHaveLength(1)
    buttons = w.findAll('.ia-sidebar__group-btn')
    expect(buttons[0].attributes('aria-expanded')).toBe('false')
    expect(buttons[1].attributes('aria-expanded')).toBe('true')
    expect(buttons[1].find('.ia-sidebar__caret').classes()).toContain('is-open')

    // 再次点击当前组收起
    await buttons[1].trigger('click')
    await nextTick()
    expect(w.findAll('.ia-sidebar__collapse.is-open')).toHaveLength(0)
  })

  it('CSS 使用 grid-template-rows 展开 + 子项交错延迟，而不是突然撑开', () => {
    expect(styleSource).toMatch(/\.ia-sidebar__collapse\s*\{[^}]*grid-template-rows:\s*0fr/s)
    expect(styleSource).toMatch(/\.ia-sidebar__collapse\.is-open\s*\{[^}]*grid-template-rows:\s*1fr/s)
    expect(styleSource).toContain('transition-delay: calc(24ms + var(--i, 0) * 22ms)')
    expect(styleSource).toMatch(/\.ia-sidebar__caret\.is-open\s*\{[^}]*rotate\(90deg\)/s)
  })
})

describe('IaPreviewSidebar：可调整宽度的侧栏', () => {
  it('拖动手柄实时改宽度并持久化，键盘微调与双击复位', async () => {
    const { w } = await mountSidebar('/keys')
    const handle = w.find('[data-testid="ia-sidebar-resize-handle"]')
    expect(handle.exists()).toBe(true)
    expect(handle.attributes('role')).toBe('separator')
    const handleEl = handle.element as HTMLElement

    handleEl.dispatchEvent(new MouseEvent('pointerdown', { bubbles: true, cancelable: true, clientX: 248, button: 0 }))
    await nextTick()
    expect(w.find('.ia-sidebar').classes()).toContain('is-resizing')
    expect(document.body.style.cursor).toBe('col-resize')

    window.dispatchEvent(new MouseEvent('pointermove', { bubbles: true, cancelable: true, clientX: 338 }))
    await nextTick()
    expect(w.find('.ia-sidebar').attributes('style')).toContain('--ia-sidebar-w: 338px')
    expect(handle.attributes('aria-valuenow')).toBe('338')
    expect(localStorage.getItem('llm-gateway-sidebar-width')).toBe('338')

    window.dispatchEvent(new MouseEvent('pointerup', { bubbles: true, cancelable: true, clientX: 338 }))
    window.dispatchEvent(new MouseEvent('pointerup', { bubbles: true, cancelable: true, clientX: 338 }))
    await nextTick()
    expect(w.find('.ia-sidebar').classes()).not.toContain('is-resizing')
    expect(document.body.style.cursor).toBe('')

    await handle.trigger('keydown', { key: 'ArrowLeft' })
    await nextTick()
    expect(handle.attributes('aria-valuenow')).toBe('330')

    await handle.trigger('keydown', { key: 'ArrowRight', shiftKey: true })
    await nextTick()
    expect(handle.attributes('aria-valuenow')).toBe('354')

    await handle.trigger('dblclick')
    await nextTick()
    expect(handle.attributes('aria-valuenow')).toBe('248')
    expect(w.find('.ia-sidebar').attributes('style')).toContain('--ia-sidebar-w: 248px')
  })

  it('拖动超出上下界时钳制到 200–420', async () => {
    const { w } = await mountSidebar('/keys')
    const handleEl = w.find('[data-testid="ia-sidebar-resize-handle"]').element as HTMLElement
    handleEl.dispatchEvent(new MouseEvent('pointerdown', { bubbles: true, cancelable: true, clientX: 248, button: 0 }))
    window.dispatchEvent(new MouseEvent('pointermove', { bubbles: true, cancelable: true, clientX: 1000 }))
    await nextTick()
    expect(w.find('.ia-sidebar').attributes('style')).toContain('--ia-sidebar-w: 420px')
    window.dispatchEvent(new MouseEvent('pointermove', { bubbles: true, cancelable: true, clientX: 0 }))
    await nextTick()
    expect(w.find('.ia-sidebar').attributes('style')).toContain('--ia-sidebar-w: 200px')
    window.dispatchEvent(new MouseEvent('pointerup', { bubbles: true, cancelable: true }))
  })
})

describe('IaPreviewSidebar：拖拽排序', () => {
  async function childOrder(w: VueWrapper) {
    await nextTick()
    return w
      .findAll('.ia-sidebar__collapse.is-open .ia-sidebar__item')
      .map((el) => el.attributes('data-nav-key')?.split('::')[0])
  }

  it('拖起一项到另一项之后，其他项实时让位并在松手后持久化', async () => {
    const { w } = await mountSidebar('/keys')
    expect(await childOrder(w)).toEqual(['/keys', '/examples', '/chat'])
    let items = w.findAll('.ia-sidebar__collapse.is-open .ia-sidebar__item')
    const sourceItem = items[0]
    const targetItem = items[2]
    const targetEl = targetItem.element as HTMLElement
    targetEl.getBoundingClientRect = () => rect(100, 40, 200)

    sourceItem.element.dispatchEvent(
      dragEvent('dragstart', { dataTransfer: { effectAllowed: '', dropEffect: '', setData: () => {} } }),
    )
    await nextTick()
    expect(w.find('.ia-sidebar__collapse.is-open .ia-sidebar__item').classes()).toContain('is-dragging')

    targetItem.element.dispatchEvent(dragEvent('dragover', { clientY: 138 }))
    await nextTick()
    // 松手前其他项已经实时让位（FLIP 动画由 .ia-sort-move 接住）
    items = w.findAll('.ia-sidebar__collapse.is-open .ia-sidebar__item')
    expect(items.map((el) => el.attributes('data-nav-key')?.split('::')[0])).toEqual([
      '/examples',
      '/chat',
      '/keys',
    ])

    targetItem.element.dispatchEvent(dragEvent('drop'))
    sourceItem.element.dispatchEvent(dragEvent('dragend'))
    await nextTick()
    await nextTick()
    expect(await childOrder(w)).toEqual(['/examples', '/chat', '/keys'])
    expect(localStorage.getItem('llm-gateway-sidebar-order')).toContain('/examples')
    expect(w.find('.is-dragging').exists()).toBe(false)
  })

  it('拖拽被取消（未 drop）时还原原顺序', async () => {
    const { w } = await mountSidebar('/keys')
    const items = w.findAll('.ia-sidebar__collapse.is-open .ia-sidebar__item')
    const sourceEl = items[0].element as HTMLElement
    const targetEl = items[2].element as HTMLElement
    targetEl.getBoundingClientRect = () => rect(100, 40, 200)

    sourceEl.dispatchEvent(
      dragEvent('dragstart', { dataTransfer: { effectAllowed: '', dropEffect: '', setData: () => {} } }),
    )
    await nextTick()
    targetEl.dispatchEvent(dragEvent('dragover', { clientY: 138 }))
    await nextTick()
    expect((await childOrder(w))[2]).toBe('/keys')

    sourceEl.dispatchEvent(dragEvent('dragend'))
    await nextTick()
    expect(await childOrder(w)).toEqual(['/keys', '/examples', '/chat'])
  })

  it('拖拽列表由 TransitionGroup(name=ia-sort) 承载 FLIP 让位过渡', async () => {
    const { w } = await mountSidebar('/keys')
    const groups = w.findAllComponents({ name: 'TransitionGroup' })
    expect(groups.length).toBeGreaterThan(0)
    expect(groups.every((c) => c.props('name') === 'ia-sort')).toBe(true)
    expect(styleSource).toContain('ia-sort-move')
    expect(styleSource).toMatch(/\.ia-sort-move\s*\{\s*transition:\s*transform 220ms var\(--kx-motion-ease-out\)/)
  })
})

describe('IaPreviewSidebar：六项交互的关键实现守门', () => {
  it('所有动效使用统一指数减速曲线并带 reduced-motion 路径', async () => {
    expect(styleSource).toContain('var(--kx-motion-ease-out)')
    expect(styleSource).toContain('@media (prefers-reduced-motion: reduce)')
    expect(styleSource).not.toMatch(/transition:\s*all/)
    const { w } = await mountSidebar('/keys')
    const transitions = w.findAllComponents({ name: 'Transition' })
    expect(transitions.some((c) => c.props('name') === 'ia-flyout')).toBe(true)
  })
})

describe('量具自证：<style> 段抽取与断言有牙', () => {
  it('只抽 <style> 块（不含模板/脚本/注释），破坏样式声明后断言必红', () => {
    const sample =
      '<template><div class="probe-template-only" /></template>' +
      '<style>.probe-style { color: red; }</style>' +
      '<script>const s = "<style>.probe-in-script { color: blue; }</style>"</script>'
    const got = extractStyleBlocks(sample)
    expect(got).toContain('.probe-style { color: red; }')
    expect(got).not.toContain('probe-template-only')
    expect(got).not.toContain('probe-in-script')

    // 负控：把被钉的 grid-template-rows 声明改坏后，同一条正则必须不再匹配（证明不是恒真）
    expect(styleSource).toMatch(/\.ia-sidebar__collapse\s*\{[^}]*grid-template-rows:\s*0fr/s)
    const broken = styleSource.replace('grid-template-rows: 0fr', 'grid-template-rows: 1fr')
    expect(broken).not.toBe(styleSource)
    expect(broken).not.toMatch(/\.ia-sidebar__collapse\s*\{[^}]*grid-template-rows:\s*0fr/s)
  })
})
