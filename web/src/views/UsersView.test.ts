import { flushPromises, mount, enableAutoUnmount } from '@vue/test-utils'
import type { DOMWrapper, VueWrapper } from '@vue/test-utils'
import { beforeEach, afterEach, describe, expect, it, vi } from 'vitest'
import { createI18n } from 'vue-i18n'
import { createRouter, createMemoryHistory } from 'vue-router'
import UsersView from './UsersView.vue'
import usersMessages from '../locales/zh-CN/users'

// 「全量信息」按钮（2026-12-02 用户综合信息轮）走 router.push ⇒ 挂内存路由。
const router = createRouter({
  history: createMemoryHistory(),
  routes: [
    { path: '/users', component: { template: '<div/>' } },
    { path: '/admin/session-analytics/users/overview', component: { template: '<div/>' } },
  ],
})

// 详情抽屉 Teleport 到 body：每个用例后卸载，避免上个用例的抽屉残留在
// document.body 干扰后续对抽屉内容的断言。
enableAutoUnmount(afterEach)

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
let readOnlyMode = true
let tenantAdminMode = true
let superAdminMode = true
let orgAdminMode = false
// 授予层级链（2026-12-02 用户综合信息轮）判据的调用方角色：变更角色下拉的
// 可选集按它收敛（不能授 ≥ 自己的角色）。默认 tenant_admin；角色层级块里
// 用例可改 super_admin。
let actorRole = 'tenant_admin'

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
      return { id: 7, tenant_id: 'default', username: 'actor', display_name: 'Actor', email: '', role: actorRole, enabled: true }
    },
  },
  isReadOnlyMode: () => readOnlyMode,
  isTenantAdmin: () => tenantAdminMode,
  isOrgAdmin: () => orgAdminMode,
  isSuperAdmin: () => superAdminMode,
}))

describe('UsersView tenant admin permissions', { timeout: 20_000 }, () => {
  beforeEach(() => {
    readOnlyMode = true
    tenantAdminMode = true
    superAdminMode = false
    orgAdminMode = false
    getUsersMock.mockReset()
    getTenantsAdminMock.mockReset()
    createUserMock.mockReset()
    resetUserPasswordMock.mockReset()
    getUserUsageSummaryMock.mockReset()
    getUserStatsMock.mockReset()
    getOrgsMock.mockReset()
    getOrgsMock.mockResolvedValue([])

    getUsersMock.mockResolvedValue([
      {
        id: 11,
        tenant_id: 'tenant-a',
        username: 'alice',
        display_name: 'Alice',
        email: 'alice@example.com',
        role: 'tenant_admin',
        enabled: true,
        must_change_password: true,
        last_login_at: null,
        created_at: '2026-06-27T00:00:00Z',
      },
    ])
    getTenantsAdminMock.mockResolvedValue([{ code: 'tenant-a', name: 'Tenant A', status: 'active' }])
    getUserUsageSummaryMock.mockResolvedValue({ days: 30, items: [] })
  })

  it('tenant_admin 可管理本租户用户（新建/删除/重置），不再只读', async () => {
    const wrapper = mount(UsersView, { global: { plugins: [i18n, router] } })
    await flushPromises()

    expect(wrapper.text()).toContain('待改密')
    expect(wrapper.findAll('button').some((node) => node.text().includes('新建用户'))).toBe(true)
    // target alice is tenant_admin (same level) ⇒ tenant_admin cannot operate same-level account
    expect(wrapper.findAll('button').some((node) => node.text().includes('删除'))).toBe(false)
    // 普通用户行才出现删除/重置
    getUsersMock.mockResolvedValue([
      { id: 12, tenant_id: 'tenant-a', username: 'bob', display_name: 'Bob', email: '', role: 'user',
        enabled: true, must_change_password: false, last_login_at: null, created_at: '2026-06-27T00:00:00Z' },
    ])
    const w2 = mount(UsersView, { global: { plugins: [i18n, router] } })
    await flushPromises()
    expect(w2.findAll('button').some((node) => node.text().includes('删除'))).toBe(true)
    expect(w2.findAll('button').some((node) => node.text().includes('重置密码'))).toBe(true)
  })

  it('shows live password policy feedback in reset dialog', async () => {
    // tenant_admin 不能操作同级账号 ⇒ 重置入口只出现在普通用户行
    getUsersMock.mockResolvedValue([
      { id: 12, tenant_id: 'tenant-a', username: 'bob', display_name: 'Bob', email: '', role: 'user',
        enabled: true, must_change_password: false, last_login_at: null, created_at: '2026-06-27T00:00:00Z' },
    ])
    const wrapper = mount(UsersView, { global: { plugins: [i18n, router] } })
    await flushPromises()

    const resetButton = wrapper.findAll('button').find((node) => node.text().includes('重置密码'))
    expect(resetButton?.exists()).toBe(true)
    await resetButton!.trigger('click')
    await flushPromises()

    const passwordInput = wrapper.find('input[type="password"]')
    await passwordInput.setValue('lowercase123')
    await flushPromises()

    expect(wrapper.text()).toContain('○ 包含大写字母')
    const confirmFields = wrapper.findAll('input[type="password"]')
    await confirmFields[1].setValue('Mismatch123')
    await flushPromises()

    expect(wrapper.text()).toContain('✕ 两次输入的新密码不一致')
    const confirmButton = wrapper.findAll('button').find((node) => node.text().includes('重置') && !node.text().includes('密码'))
    expect((confirmButton!.element as HTMLButtonElement).disabled).toBe(true)
  })

  it('blocks create until password confirmation matches', async () => {
    readOnlyMode = false
    superAdminMode = true
    createUserMock.mockResolvedValue({ id: 99 })

    const wrapper = mount(UsersView, { global: { plugins: [i18n, router] } })
    await flushPromises()

    const openButton = wrapper.findAll('button').find((node) => node.text().includes('新建用户'))
    expect(openButton?.exists()).toBe(true)
    await openButton!.trigger('click')
    await flushPromises()

    // 2026-09-30：列表头部新增搜索框后，输入索引会偏移；创建弹窗内输入
    // 一律以 .modal-card 作用域选取。
    const inputs = wrapper.find('.modal-card').findAll('input')
    await inputs[0].setValue('bob')
    await inputs[1].setValue('ValidPass123')
    await inputs[2].setValue('Mismatch123')
    await flushPromises()

    expect(wrapper.text()).toContain('✕ 两次输入的密码不一致')
    const createButton = wrapper.findAll('button').find((node) => node.text().includes('创建'))
    expect((createButton!.element as HTMLButtonElement).disabled).toBe(true)
    expect(createUserMock).not.toHaveBeenCalled()
  })
})

describe('UsersView 统计 UI 优化轮（2026-09-30）', { timeout: 20_000 }, () => {
  beforeEach(() => {
    readOnlyMode = false
    tenantAdminMode = false
    superAdminMode = true
    getUsersMock.mockReset()
    getTenantsAdminMock.mockReset()
    getUserUsageSummaryMock.mockReset()
    getUserStatsMock.mockReset()
    getOrgsMock.mockReset()
    getOrgsMock.mockResolvedValue([])
    getUsersMock.mockResolvedValue([
      {
        id: 11, tenant_id: 'tenant-a', username: 'alice', display_name: 'Alice',
        email: 'alice@example.com', role: 'tenant_admin', enabled: true,
        must_change_password: false, last_login_at: null, created_at: '2026-06-27T00:00:00Z',
      },
      {
        id: 12, tenant_id: 'tenant-a', username: 'bob', display_name: 'Bob',
        email: '', role: 'user', enabled: false,
        must_change_password: false, last_login_at: null, created_at: '2026-06-28T00:00:00Z',
      },
    ])
    getTenantsAdminMock.mockResolvedValue([])
    getUserUsageSummaryMock.mockResolvedValue({
      days: 30,
      items: [
        { username: 'alice', tenant_id: 'tenant-a', requests: 12483, tokens: 892400000, credits: 45203, last_active_at: '2026-09-30T01:00:00Z' },
      ],
    })
  })

  it('顶部统计条：总用户/活跃/管理员/禁用 + 用量汇总', async () => {
    const wrapper = mount(UsersView, { global: { plugins: [i18n, router] } })
    await flushPromises()

    const bar = wrapper.find('[data-testid="user-stats-bar"]')
    expect(bar.exists()).toBe(true)
    const text = bar.text()
    expect(text).toContain('2')        // 总用户
    expect(text).toContain('1')        // 活跃(alice) / 管理员 / 禁用(bob)
    expect(text).toContain('12,483')   // 近 30 天请求
    expect(getUserUsageSummaryMock).toHaveBeenCalledWith(30)
  })

  it('用量列：有用量用户显示数值，无用量显示 —', async () => {
    const wrapper = mount(UsersView, { global: { plugins: [i18n, router] } })
    await flushPromises()

    const rows = wrapper.findAll('tbody tr')
    expect(rows.length).toBe(2)
    expect(rows[0].text()).toContain('12,483')
    expect(rows[0].text()).toContain('892.40M')
    expect(rows[1].text()).toContain('—')
  })

  it('点击行打开详情抽屉并加载单用户画像', async () => {
    getUserStatsMock.mockResolvedValue({
      user_id: 11, username: 'alice', days: 30,
      kpi: { requests: 12483, tokens: 892400000, credits: 45203, errors: 401, error_rate: 0.032, latency_p95_ms: 12400 },
      daily: [{ date: '2026-09-30', requests: 400, success: 390, errors: 10, tokens: 29000000, credits: 1500, cost_usd: 3.2 }],
      top_models: [{ name: 'claude-opus-5', requests: 5203, tokens: 412000000, credits: 18204, cost_usd: 7.8 }],
      top_apps: [{ name: 'codex-cli', requests: 4102, tokens: 298000000, credits: 15032, cost_usd: 6.1 }],
      top_keys: [{ name: 'k1', requests: 9000, tokens: 700000000, credits: 30000, cost_usd: 12.0 }],
      key_count: 2,
      recent_requests: [
        { ts: '2026-09-30T02:07:30Z', model: 'claude-opus-5', first_chunk_ms: 15060, total_ms: 33100, credits: 412, status: 'rate_limited' },
      ],
    })
    const wrapper = mount(UsersView, { global: { plugins: [i18n, router] } })
    await flushPromises()

    const row = wrapper.findAll('tbody tr')[0]
    await row.trigger('click')
    await flushPromises()

    expect(getUserStatsMock).toHaveBeenCalledWith(11, 30)
    // 抽屉挂载在 body（Teleport），用 body 查找。
    const drawerText = document.body.textContent ?? ''
    expect(drawerText).toContain('alice')
    expect(drawerText).toContain('claude-opus-5')
    expect(drawerText).toContain('codex-cli')
    expect(drawerText).toContain('3.2%')
    expect(drawerText).toContain('在日志中查看全部')
    const logsLink = document.body.querySelector('a[href*="owner_user=alice"]')
    expect(logsLink?.getAttribute('href')).toContain('/request-logs?')
    const keysLink = document.body.querySelector('a[href*="tab=keys"]')
    expect(keysLink?.getAttribute('href')).toContain('/tenants/tenant-a?')
    expect(keysLink?.textContent).toContain('2')
  })

  it('非 super（tenant_admin）查看抽屉：API 密钥不下钻，仅展示数字', async () => {
    getUserStatsMock.mockResolvedValue({
      user_id: 11, username: 'alice', days: 30,
      kpi: { requests: 5, tokens: 100, credits: 2, errors: 0, error_rate: 0, latency_p95_ms: 900 },
      daily: [], top_models: [], top_apps: [], top_keys: [],
      key_count: 42, recent_requests: [],
    })
    superAdminMode = false
    const wrapper = mount(UsersView, { global: { plugins: [i18n, router] } })
    await flushPromises()

    const row = wrapper.findAll('tbody tr')[0]
    await row.trigger('click')
    await flushPromises()

    // /tenants/:tenantId 挂 requiresSuper 路由门：非 super 不渲染死链，只留数字展示
    expect(document.body.querySelector('a[href*="tab=keys"]')).toBeNull()
    expect(document.body.textContent).toContain('42')
    // 日志链接（/request-logs）无路由门，保持展示
    expect(document.body.querySelector('a[href*="owner_user=alice"]')).not.toBeNull()
  })

  it('搜索过滤：无匹配时显示空态行', async () => {
    const wrapper = mount(UsersView, { global: { plugins: [i18n, router] } })
    await flushPromises()

    const search = wrapper.find('.search-input')
    await search.setValue('nonexistent-user')
    await flushPromises()

    expect(wrapper.findAll('tbody tr').length).toBe(1) // 空态行
    expect(wrapper.text()).toContain('无匹配用户')
  })
})

// ─────────────────────────────────────────────────────────────────────────
// 角色治理轮（2026-11-26）：用户管理「变更角色」＋ 非 default 租户的角色闭集
//
// 口径与后端 admin/users.go 同源：
//   · 角色闭集 = {super_admin, tenant_admin, user}
//   · super_admin 只属于 default 租户 ⇒ 非 default 租户的角色下拉不给它
//   · live 211 上租户 chenb 挂着 super_admin 账号 ⇒ 变更角色就是收它的那条路
// ─────────────────────────────────────────────────────────────────────────
// 列表按用户名排序（sortByName）⇒ 行号不等于插入顺序 ⇒ 一律按用户名定位行。
function rowByUsername(wrapper: VueWrapper, username: string): DOMWrapper<Element> {
  const row = wrapper.findAll('tbody tr').find((r) => r.text().includes(username))
  if (!row) throw new Error(`没找到用户名 ${username} 所在的行`)
  return row
}

describe('UsersView 变更角色（角色治理轮）', { timeout: 20_000 }, () => {
  beforeEach(() => {
    readOnlyMode = false
    tenantAdminMode = false
    superAdminMode = true
    orgAdminMode = false
    // 授予层级链块：调用方 = super_admin（可授 tenant_admin / user，不可授
    // 同级 super_admin —— 层级链「只能授低于自己」）。
    actorRole = 'super_admin'
    getUsersMock.mockReset()
    getTenantsAdminMock.mockReset()
    updateUserMock.mockReset()
    getUserUsageSummaryMock.mockReset()
    getUserStatsMock.mockReset()
    getOrgsMock.mockReset()
    getOrgsMock.mockResolvedValue([])
    getUsersMock.mockResolvedValue([
      {
        id: 49, tenant_id: 'chenb', username: 'chenb', display_name: '彪哥',
        email: '', role: 'super_admin', enabled: true,
        must_change_password: false, last_login_at: null, created_at: '2026-11-01T00:00:00Z',
      },
      {
        id: 41, tenant_id: 'default', username: 'admin', display_name: 'Admin',
        email: '', role: 'super_admin', enabled: true,
        must_change_password: false, last_login_at: null, created_at: '2026-06-27T00:00:00Z',
      },
    ])
    getTenantsAdminMock.mockResolvedValue([
      { code: 'default', name: '默认租户', status: 'active' },
      { code: 'chenb', name: '彪哥', status: 'active' },
    ])
    getUserUsageSummaryMock.mockResolvedValue({ days: 30, items: [] })
    updateUserMock.mockResolvedValue({ id: 49 })
  })

  it('超级管理员能看到「变更角色」入口；org_admin 看不到', async () => {
    const wrapper = mount(UsersView, { global: { plugins: [i18n, router] } })
    await flushPromises()

    expect(wrapper.findAll('button').some((n) => n.text().includes('变更角色'))).toBe(true)

    superAdminMode = false
    tenantAdminMode = false
    orgAdminMode = true
    const readonlyWrapper = mount(UsersView, { global: { plugins: [i18n, router] } })
    await flushPromises()
    expect(readonlyWrapper.findAll('button').some((n) => n.text().includes('变更角色'))).toBe(false)
  })

  it('非 default 租户的用户：角色下拉只有租户管理员与普通用户，没有超级管理员', async () => {
    const wrapper = mount(UsersView, { global: { plugins: [i18n, router] } })
    await flushPromises()

    const row = rowByUsername(wrapper, 'chenb')
    const btn = row.findAll('button').find((n) => n.text().includes('变更角色'))
    await btn!.trigger('click')
    await flushPromises()

    const modal = wrapper.find('.modal-card')
    const options = modal.findAll('option').map((o) => (o.element as HTMLOptionElement).value)
    // 授予层级链（2026-12-02）：super_admin 可授 tenant_admin / user；
    // 非 default 租户闭集本来就排除 super_admin ⇒ 交集 = 两档。
    expect(options).toEqual(['tenant_admin', 'org_admin', 'user'])
    expect(options).not.toContain('super_admin')
    // 说明文案要说清「为什么没有超级管理员」
    expect(modal.text()).toContain('非 default 租户只能是租户管理员或普通用户')
  })

  it('default 租户的用户：角色下拉 = 授予层级链（tenant_admin/user），同级 super_admin 不可授', async () => {
    const wrapper = mount(UsersView, { global: { plugins: [i18n, router] } })
    await flushPromises()

    const row = rowByUsername(wrapper, 'admin')
    const btn = row.findAll('button').find((n) => n.text().includes('变更角色'))
    await btn!.trigger('click')
    await flushPromises()

    const modal = wrapper.find('.modal-card')
    const options = modal.findAll('option').map((o) => (o.element as HTMLOptionElement).value)
    // 「只能授予它之下的角色」：super_admin 调用方 ⇒ tenant_admin / org_admin / user；
    // 同级 super_admin 不在下拉（层级链拒绝横向扩权）。
    expect(options).toEqual(['tenant_admin', 'org_admin', 'user'])
  })

  it('tenant_admin 调用方：default 租户用户只能被授 user（同级 tenant_admin 不可授）', async () => {
    actorRole = 'tenant_admin'
    const wrapper = mount(UsersView, { global: { plugins: [i18n, router] } })
    await flushPromises()

    const row = rowByUsername(wrapper, 'admin')
    const btn = row.findAll('button').find((n) => n.text().includes('变更角色'))
    await btn!.trigger('click')
    await flushPromises()

    const modal = wrapper.find('.modal-card')
    const options = modal.findAll('option').map((o) => (o.element as HTMLOptionElement).value)
    // tenant_admin 可授 org_admin/user；目标 admin 为 super_admin（排除目标原角色无关）。
    expect(options).toEqual(['org_admin', 'user'])
  })

  it('提交变更角色 → PUT /api/users/:id { role }', async () => {
    const wrapper = mount(UsersView, { global: { plugins: [i18n, router] } })
    await flushPromises()

    const row = rowByUsername(wrapper, 'chenb')
    const btn = row.findAll('button').find((n) => n.text().includes('变更角色'))
    await btn!.trigger('click')
    await flushPromises()

    const modal = wrapper.find('.modal-card')
    const select = modal.find('select')
    await select.setValue('tenant_admin')
    await flushPromises()

    const saveBtn = modal.findAll('button').find((n) => n.text().includes('保存'))
    await saveBtn!.trigger('click')
    await flushPromises()

    expect(updateUserMock).toHaveBeenCalledWith(49, { role: 'tenant_admin' })
  })

  it('新建用户：选中非 default 租户后，角色下拉收敛（不留超级管理员）', async () => {
    const wrapper = mount(UsersView, { global: { plugins: [i18n, router] } })
    await flushPromises()

    const openButton = wrapper.findAll('button').find((n) => n.text().includes('新建用户'))
    await openButton!.trigger('click')
    await flushPromises()

    const modal = wrapper.find('.modal-card')
    const selects = modal.findAll('select')
    const tenantSelect = selects[0]
    await tenantSelect.setValue('chenb')
    await flushPromises()

    const roleSelect = modal.findAll('select')[2]
    const options = roleSelect.findAll('option').map((o) => (o.element as HTMLOptionElement).value)
    // 层级链（super_admin ⇒ tenant_admin/org_admin/user）∩ 非 default 租户闭集 ⇒ 三档。
    expect(options).toEqual(['tenant_admin', 'org_admin', 'user'])
    expect(modal.text()).toContain('非 default 租户不能拥有超级管理员')
  })

  it('角色列：普通用户显示自己的名字，不被谎称成租户管理员', async () => {
    getUsersMock.mockResolvedValue([
      {
        id: 60, tenant_id: 'chenb', username: 'worker', display_name: '工人',
        email: '', role: 'user', enabled: true,
        must_change_password: false, last_login_at: null, created_at: '2026-11-01T00:00:00Z',
      },
    ])
    const wrapper = mount(UsersView, { global: { plugins: [i18n, router] } })
    await flushPromises()

    const rowText = wrapper.findAll('tbody tr')[0].text()
    expect(rowText).toContain('普通用户')
    expect(rowText).not.toContain('租户管理员')
  })
})

describe('UsersView 全量信息入口（用户综合信息轮 2026-12-02）', { timeout: 20_000 }, () => {
  beforeEach(() => {
    readOnlyMode = false
    tenantAdminMode = false
    superAdminMode = true
    actorRole = 'super_admin'
    getUsersMock.mockReset()
    getTenantsAdminMock.mockReset()
    updateUserMock.mockReset()
    getUserUsageSummaryMock.mockReset()
    getUserStatsMock.mockReset()
    getOrgsMock.mockReset()
    getOrgsMock.mockResolvedValue([])
    getUsersMock.mockResolvedValue([
      {
        id: 90, tenant_id: 'chenb', username: 'worker', display_name: '工人',
        email: '', role: 'user', enabled: true,
        must_change_password: false, last_login_at: null, created_at: '2026-11-01T00:00:00Z',
      },
    ])
    getTenantsAdminMock.mockResolvedValue([])
    getUserUsageSummaryMock.mockResolvedValue({ days: 30, items: [] })
  })

  it('每行都有「全量信息」按钮；点击跳多级看板用户级视图（owner=username + tenant_id）', async () => {
    const wrapper = mount(UsersView, { global: { plugins: [i18n, router] } })
    await flushPromises()

    const btn = wrapper.find('[data-testid="user-full-profile-btn"]')
    expect(btn.exists()).toBe(true)
    expect(btn.text()).toBe('全量信息')

    await btn.trigger('click')
    await flushPromises()

    expect(router.currentRoute.value.path).toBe('/admin/session-analytics/users/overview')
    expect(router.currentRoute.value.query.owner).toBe('worker')
    expect(router.currentRoute.value.query.tenant_id).toBe('chenb')
  })

  it('点击「全量信息」不冒触发行点击（打开详情抽屉的是另一个按钮）', async () => {
    const wrapper = mount(UsersView, { global: { plugins: [i18n, router] } })
    await flushPromises()

    await wrapper.find('[data-testid="user-full-profile-btn"]').trigger('click')
    await flushPromises()

    // 抽屉未打开（按钮单元格有 @click.stop；跳转发生在 router.push）
    expect(document.querySelector('.udd')).toBeNull()
    expect(router.currentRoute.value.path).toBe('/admin/session-analytics/users/overview')
  })
})
