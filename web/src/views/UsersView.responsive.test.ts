// UsersView.responsive.test.ts — /users 宽表治理（2026-12-28）
//
// 背景：1440 视口 + 左侧栏（内容区 1144px）下，235 用户数据把 <table> min-content
// 撑到 1351px（用户名/邮箱超长 + 操作列按钮被挤成多行、行高膨胀）⇒「变更角色」
// 落在横向滚动区外（211 验收 flow28 原锚点超时）。治理三条：
//   ① 长文本列（用户名/显示名/邮箱/组织）设宽上限 + 省略号，title 保留全文；
//   ② 操作列定宽 170px 允许按钮两列换行；
//   ③ 操作列 position: sticky 冻结在滚动容器 inline-end（LTR 右 / RTL 左），
//      横向滚动时操作仍可见可达。
//
// 门禁清单（运行时 DOM + CSSOM 声明，不读源码字符串）：
// A. DOM：13 列表头/每行末格挂 col-actions；用户名/邮箱/组织格挂上限类与全文 title；
//    操作按钮（变更角色/全量信息/详情页）仍在位，既有门锚不变。
// B. CSSOM：.col-actions = sticky + inset-inline-end:0 + 定宽 170px + 实色背景
//    （var(--bg)）＋悬停跟随行背景（var(--row-hover)）；长文本列 max-width +
//    overflow hidden + text-overflow ellipsis + nowrap；scoped 样式不新增 @media。
import { flushPromises, mount, enableAutoUnmount } from '@vue/test-utils'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { createI18n } from 'vue-i18n'
import { createRouter, createMemoryHistory } from 'vue-router'
import { readFileSync } from 'node:fs'
import { resolve } from 'node:path'
import UsersView from './UsersView.vue'
import usersMessages from '../locales/zh-CN/users'

enableAutoUnmount(afterEach)

const SOURCE = readFileSync(resolve(process.cwd(), 'src/views/UsersView.vue'), 'utf8')
const SCOPED_CSS = SOURCE.split('<style scoped>')[1]!.split('</style>')[0]!

function styleRules(rules: CSSRuleList): CSSStyleRule[] {
  return Array.from(rules).flatMap((entry) => {
    if (entry instanceof CSSStyleRule) return [entry]
    if ('cssRules' in entry) return styleRules((entry as CSSGroupingRule).cssRules)
    return []
  })
}

const injectedStyles: HTMLStyleElement[] = []
afterEach(() => {
  while (injectedStyles.length) injectedStyles.pop()!.remove()
})

/** 把 scoped 样式注入 document 走 CSSOM，返回「归一选择器 → 声明表」查询器。 */
function declarationsOf(css: string): (selector: string) => Record<string, string> {
  const style = document.createElement('style')
  style.textContent = css
  document.head.append(style)
  injectedStyles.push(style)
  const want = (selector: string) => selector.split(',').map((s) => s.trim()).sort().join(', ')
  const rules = styleRules(style.sheet!.cssRules)
  const find = (selector: string): Record<string, string> => {
    const hit = rules.find((entry) => entry.selectorText.split(',').map((s) => s.trim()).sort().join(', ') === want(selector))
    if (!hit) throw new Error(`CSSOM: 找不到规则 ${selector}`)
    const out: Record<string, string> = {}
    for (let i = 0; i < hit.style.length; i++) {
      const prop = hit.style[i]!
      out[prop] = hit.style.getPropertyValue(prop)
    }
    return out
  }
  return find
}

const router = createRouter({
  history: createMemoryHistory(),
  routes: [
    { path: '/users', component: { template: '<div/>' } },
    { path: '/orgs/:id', component: { template: '<div/>' } },
    { path: '/admin/session-analytics/users/overview', component: { template: '<div/>' } },
  ],
})

const i18n = createI18n({
  legacy: false,
  locale: 'zh-CN',
  messages: {
    'zh-CN': {
      users: usersMessages,
      common: {
        confirm: '确认',
        cancel: '取消',
        save: '保存',
      },
    },
  },
  missingWarn: false,
  fallbackWarn: false,
})

const getUsersMock = vi.fn()
const getTenantsAdminMock = vi.fn()
const createUserMock = vi.fn()
const updateUserMock = vi.fn()
const resetUserPasswordMock = vi.fn()
const getUserUsageSummaryMock = vi.fn()
const getUserStatsMock = vi.fn()
const getOrgsMock = vi.fn()

vi.mock('../api', () => ({
  getUsers: (...args: any[]) => getUsersMock(...args),
  createUser: (...args: any[]) => createUserMock(...args),
  updateUser: (...args: any[]) => updateUserMock(...args),
  deleteUser: vi.fn(),
  resetUserPassword: (...args: any[]) => resetUserPasswordMock(...args),
  getTenantsAdmin: (...args: any[]) => getTenantsAdminMock(...args),
  getUserUsageSummary: (...args: any[]) => getUserUsageSummaryMock(...args),
  getUserStats: (...args: any[]) => getUserStatsMock(...args),
  getOrgs: (...args: any[]) => getOrgsMock(...args),
}))

vi.mock('../store', () => ({
  store: {
    get userInfo() {
      return { id: 7, tenant_id: 'default', username: 'actor', display_name: 'Actor', email: '', role: 'super_admin', enabled: true }
    },
  },
  isReadOnlyMode: () => false,
  isTenantAdmin: () => false,
  isOrgAdmin: () => false,
  isSuperAdmin: () => true,
}))

// 211 实测形态的宽行：超长用户名 / 显示名 / 邮箱 / 组织名。
const LONG_USER = {
  id: 91,
  tenant_id: 'chenb',
  username: 'zhangsanfangzhou_admin_very_long_name',
  display_name: '张三丰舟管理员超长显示名称',
  email: 'zhangsanfangzhou.admin.very.long.email@example-company-domain.com',
  role: 'tenant_admin',
  enabled: true,
  must_change_password: false,
  last_login_at: '2026-12-27T13:00:00Z',
  created_at: '2026-11-01T00:00:00Z',
  org: { id: 5, code: 'east', name: '华东区域企业服务事业部平台运维中心' },
}

describe('UsersView 宽表治理（/users @1440＋侧栏）', { timeout: 20_000 }, () => {
  beforeEach(() => {
    getUsersMock.mockReset()
    getTenantsAdminMock.mockReset()
    getUserUsageSummaryMock.mockReset()
    getUserStatsMock.mockReset()
    getOrgsMock.mockReset()
    getUsersMock.mockResolvedValue([LONG_USER])
    getTenantsAdminMock.mockResolvedValue([])
    getOrgsMock.mockResolvedValue([])
    getUserUsageSummaryMock.mockResolvedValue({ days: 30, items: [] })
  })

  it('长文本列挂上限类并带全文 title；操作列（表头+每行末格）挂 col-actions；操作按钮仍在位', async () => {
    const wrapper = mount(UsersView, { global: { plugins: [i18n, router] } })
    await flushPromises()

    const headers = wrapper.findAll('thead th')
    expect(headers).toHaveLength(13)
    expect(headers[12].classes()).toContain('col-actions')

    const row = wrapper.findAll('tbody tr')[0]
    const cells = row.findAll('td')
    expect(cells).toHaveLength(13)

    // 用户名列：上限类 + strong/显示名 title 留全文
    expect(cells[0].classes()).toContain('col-user')
    expect(cells[0].find('.bar-cell').exists()).toBe(true)
    const strong = cells[0].find('strong')
    expect(strong.text()).toBe(LONG_USER.username)
    expect(strong.attributes('title')).toBe(LONG_USER.username)
    const sub = cells[0].find('.cell-sub')
    expect(sub.text()).toBe(LONG_USER.display_name)
    expect(sub.attributes('title')).toBe(LONG_USER.display_name)

    // 邮箱列：上限类 + title 留全文
    expect(cells[1].classes()).toContain('cell-clip')
    expect(cells[1].text()).toBe(LONG_USER.email)
    expect(cells[1].attributes('title')).toBe(LONG_USER.email)

    // 组织列：上限类 + title 留全文
    expect(cells[3].classes()).toContain('cell-clip')
    expect(cells[3].attributes('title')).toBe(LONG_USER.org.name)

    // 配额列与最后登录列：收窄字号类（不再用内联 font-size 0.85rem）
    expect(cells[9].classes()).toContain('quota-cell')
    expect(cells[10].classes()).toContain('mono-time')

    // 操作列：冻结类 + 既有门锚全部仍在位
    expect(cells[12].classes()).toContain('col-actions')
    expect(cells[12].find('[data-testid="user-change-role-btn"]').exists()).toBe(true)
    expect(cells[12].find('[data-testid="user-full-profile-btn"]').exists()).toBe(true)
    expect(cells[12].find('[data-testid="user-open-detail-page"]').exists()).toBe(true)
  })

  it('CSSOM：操作列 sticky 冻结 + 定宽 170px + 实色背景；长文本列 max-width/ellipsis；无新增 @media', () => {
    const find = declarationsOf(SCOPED_CSS)

    const actions = find('.col-actions')
    expect(actions.position).toBe('sticky')
    expect(actions['inset-inline-end']).toMatch(/^0(px)?$/)
    expect(actions['min-width']).toBe('170px')
    expect(actions['max-width']).toBe('170px')
    expect(actions['padding-inline']).toBe('6px') // 170−12=158px 内容宽 ⇒ 两个 74px 按钮同行
    expect(actions['white-space']).toBe('normal')
    expect(actions.background).toBe('var(--bg)')
    expect(actions['border-inline-start']).toContain('var(--border)')

    const hover = find('tbody tr:hover .col-actions')
    expect(hover.background).toBe('var(--row-hover)')

    for (const selector of ['.col-user strong', '.col-user .cell-sub', '.cell-clip']) {
      const rule = find(selector)
      expect(rule['max-width'], selector).toBe('100px')
      expect(rule.overflow, selector).toBe('hidden')
      expect(rule['text-overflow'], selector).toBe('ellipsis')
      expect(rule['white-space'], selector).toBe('nowrap')
    }

    // 2026-12-29 二次收窄（211 真机活数据注入实测 min-content 1122→1046）：
    // 用户名 BarCell min-width 140→100（否则覆盖 strong 上限也不缩列）、
    // 配额 .quota-cell 12px（原内联 0.85rem）、最后登录 .mono-time 12px。
    expect(find('.col-user .bar-cell')['min-width']).toBe('100px')
    expect(find('.quota-cell')['font-size']).toBe('12px')
    expect(find('.quota-cell').color).toBe('var(--muted)')
    expect(find('.mono-time')['font-size']).toBe('12px')

    // 2026-12-29 真机复测残余 58px 溢出：非定宽列横向 padding 12→8px
    // （211 实测 1202px ⇒ 10 个非定宽列各 -8px = −80px ⇒ 1122px ≤ 1144）；
    // 定宽 .col-actions 仍 6px。
    const tightPad = find('.table th:not(.col-actions), .table td:not(.col-actions)')
    expect(tightPad['padding-inline']).toBe('8px')
    expect(actions['padding-inline']).toBe('6px')

    // 断点白名单门（responsive-audit）：scoped 样式里的宽度断点只能落在白名单内；
    // 本轮治理规则不在任何 @media 内（宽表上限/冻结与断点无关，不新增断点）。
    const media = [...SCOPED_CSS.matchAll(/@media[^{]+/g)].map((m) => m[0].trim())
    for (const query of media) {
      const px = /(\d+)px/.exec(query)
      expect(px, query).not.toBeNull()
      expect([480, 640, 768, 1024, 1440], query).toContain(Number(px![1]))
    }
    expect(find('.col-actions').position).toBe('sticky') // 顶层规则（非 @media 内）
  })
})
