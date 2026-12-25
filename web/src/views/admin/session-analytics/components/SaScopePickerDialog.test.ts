import { describe, expect, it, vi, beforeEach } from 'vitest'
import { mount, flushPromises } from '@vue/test-utils'
import { createI18n } from 'vue-i18n'
import { createRouter, createMemoryHistory } from 'vue-router'
import SaScopePickerDialog from './SaScopePickerDialog.vue'
import type { SaScope } from './SaScopeSelector.vue'
import sessionAnalyticsMessages from '../../../../locales/zh-CN/sessionAnalytics'
import commonMessages from '../../../../locales/zh-CN/common'
import { getTenantsAdmin, getOrgs, getUsers } from '../../../../api'

// SaScopePickerDialog —— 看板范围弹窗选择器（2026-12-02 会话分析弹窗选择器轮）判据：
//   ① 弹窗形态：AppModal 壳 + 「选择范围」语义 —— 打开才加载列表、
//      草稿态（取消/关闭不污染当前 scope）；
//   ② 组织/用户列表点选：点选高亮、再点取消（反选）；
//   ③ 用户搜索：用户名/显示名/邮箱子串过滤；
//   ④ 确认回填：apply 带完整 scope（层级 = 最细选中层 + 全字段），弹窗关闭；
//   ⑤ 层级收窄：换租户 ⇒ 组织/用户草稿清掉（不能带着旧 org/owner 切租户）；
//   ⑥ 角色收敛：tenant_admin 租户恒锁（不渲染下拉、草稿租户恒本租户）。
//
// 渲染口径：AppModal 内部 Teleport to="body" ⇒ 沿 OperationAgreementDialog.test.ts
// 的既有做法（Teleport stub 内联 + attachTo），否则 jsdom 里面板查不到。

const i18n = createI18n({
  legacy: false,
  locale: 'zh-CN',
  messages: { 'zh-CN': { sessionAnalytics: sessionAnalyticsMessages, common: commonMessages } },
  missingWarn: false,
  fallbackWarn: false,
})

const getTenantsAdminMock = vi.fn()
const getOrgsMock = vi.fn()
const getUsersMock = vi.fn()
vi.mock('../../../../api', () => ({
  getTenantsAdmin: (...args: unknown[]) => getTenantsAdminMock(...args),
  getOrgs: (...args: unknown[]) => getOrgsMock(...args),
  getUsers: (...args: unknown[]) => getUsersMock(...args),
}))

let actorRole = 'super_admin'
vi.mock('../../../../store', () => ({
  store: {
    get userInfo() {
      return { id: 1, tenant_id: 'default', username: '[REDACTED:account]', role: actorRole, enabled: true }
    },
  },
}))

// SaScopePickerDialog 走 AppModal（内部用 useBreakpoint/useFocusTrap/useOverlayStack）。
vi.mock('../../../../composables/useBreakpoint', () => ({
  useBreakpoint: () => ({ isSmall: { value: false } }),
}))
vi.mock('../../../../composables/useFocusTrap', () => ({
  useFocusTrap: () => ({ activate: vi.fn(), deactivate: vi.fn(), trapTab: vi.fn() }),
}))

const router = createRouter({
  history: createMemoryHistory(),
  routes: [{ path: '/', component: { template: '<div/>' } }],
})

const USERS = [
  { id: 1, tenant_id: 'default', org: { id: 6 }, username: 'alice', display_name: '爱丽丝', email: 'alice@x', role: 'user', enabled: true },
  { id: 2, tenant_id: 'default', org: { id: 5 }, username: 'bob', display_name: '鲍勃', email: 'bob@y', role: 'user', enabled: true },
  { id: 3, tenant_id: 'chenb', username: 'carol', display_name: '', email: '', role: 'user', enabled: true },
]

function mountDialog(open: boolean, scope: SaScope) {
  return mount(SaScopePickerDialog, {
    props: { open, scope },
    global: { plugins: [i18n, router], stubs: { Teleport: true } },
    attachTo: document.body,
  })
}

beforeEach(() => {
  actorRole = 'super_admin'
  getTenantsAdminMock.mockReset().mockResolvedValue([
    { code: 'default', name: '默认租户', status: 'active' },
    { code: 'chenb', name: '彪哥', status: 'active' },
  ])
  // 组织/用户**按租户**返回（真实后端语义）——同一份列表回给所有租户会把
  // 「换租户 ⇒ 细层草稿清掉」的判据变成假红（旧组织在新租户列表里还在）。
  getOrgsMock.mockReset().mockImplementation((tenant?: string) => {
    if (tenant === 'chenb') return Promise.resolve([])
    return Promise.resolve([
      { id: 5, tenant_id: 'default', code: 'rd', name: '研发一组', enabled: true },
      { id: 6, tenant_id: 'default', code: 'ops', name: '运维组', enabled: true },
    ])
  })
  getUsersMock.mockReset().mockResolvedValue(USERS)
})

describe('SaScopePickerDialog 看板范围弹窗选择器（2026-12-02）', () => {
  it('选中组织仅列出该组织成员，换组织时清空不匹配的用户', async () => {
    getUsersMock.mockResolvedValueOnce(USERS.map((u, i) => ({ ...u, org: { id: i + 5 } })))
    const w = mountDialog(true, { level: 'tenant', tenant_id: 'default' })
    await flushPromises()
    await w.get('[data-testid="sa-picker-org-5"]').trigger('click')
    expect(w.find('[data-testid="sa-picker-owner-2"]').exists()).toBe(false)
    await w.get('[data-testid="sa-picker-owner-1"]').trigger('click')
    await w.get('[data-testid="sa-picker-org-6"]').trigger('click')
    expect(w.find('[data-testid="sa-picker-owner-chip"]').exists()).toBe(false)
    expect(w.find('[data-testid="sa-picker-owner-2"]').exists()).toBe(true)
  })

  it('关闭后重新打开时，旧请求不能覆盖新租户的成员', async () => {
    let finish!: (list: unknown[]) => void
    getOrgsMock.mockImplementationOnce(() => new Promise(resolve => { finish = resolve }))
    const w = mountDialog(true, { level: 'tenant', tenant_id: 'default' })
    await w.setProps({ open: false })
    await w.setProps({ open: true, scope: { level: 'tenant', tenant_id: 'chenb' } })
    await flushPromises()
    finish([])
    await flushPromises()
    expect(w.get('[data-testid="sa-picker-owner-list"]').text()).toContain('carol')
    expect(w.find('[data-testid="sa-picker-owner-1"]').exists()).toBe(false)
  })

  it('① 关闭时不渲染面板；打开后草稿来自 props.scope 且列表加载', async () => {
    const w = mountDialog(false, { level: 'tenant', tenant_id: 'default' })
    expect(w.find('.app-modal__panel').exists()).toBe(false)
    await w.setProps({ open: true })
    await flushPromises()
    expect(w.find('.app-modal__panel').exists()).toBe(true)
    expect(getOrgsMock).toHaveBeenCalledWith('default')
    // 草稿租户回显：下拉选中 default
    const tenantSel = w.find('[data-testid="sa-picker-tenant"]')
    expect((tenantSel.element as HTMLSelectElement).value).toBe('default')
  })

  it('② 组织点选高亮、再点反选；点选后 chip 出现（回填前可见草稿）', async () => {
    const w = mountDialog(true, { level: 'org', tenant_id: 'default' })
    await flushPromises()
    await w.find('[data-testid="sa-picker-org-5"]').trigger('click')
    // ★ 触发点击后 DOM 已重渲 ⇒ 必须重新 find（旧 wrapper 是渲染前快照）。
    expect(w.find('[data-testid="sa-picker-org-5"]').classes()).toContain('chosen')
    expect(w.find('[data-testid="sa-picker-org-chip"]').exists()).toBe(true)
    // 再点同一个 = 反选
    await w.find('[data-testid="sa-picker-org-5"]').trigger('click')
    expect(w.find('[data-testid="sa-picker-org-5"]').classes()).not.toContain('chosen')
    expect(w.find('[data-testid="sa-picker-org-chip"]').exists()).toBe(false)
  })

  it('③ 用户搜索：用户名子串过滤（bob 命中、alice 不出现）', async () => {
    const w = mountDialog(true, { level: 'tenant', tenant_id: 'default' })
    await flushPromises()
    await w.find('[data-testid="sa-picker-owner-search"]').setValue('bob')
    const names = w.findAll('[data-testid="sa-picker-owner-list"] .ssp-item__name').map((n) => n.text())
    expect(names).toContain('鲍勃')
    expect(names).not.toContain('爱丽丝')
  })

  it('④ 确认回填：选组织+用户 ⇒ apply 带 user 层全字段且弹窗关闭', async () => {
    const w = mountDialog(true, { level: 'tenant', tenant_id: 'default' })
    await flushPromises()
    await w.find('[data-testid="sa-picker-org-5"]').trigger('click')
    await w.find('[data-testid="sa-picker-owner-search"]').setValue('')
    const bobBtn = w.findAll('[data-testid="sa-picker-owner-list"] .ssp-item').find((b) => b.text().includes('bob'))!
    await bobBtn.trigger('click')
    await w.find('[data-testid="sa-picker-apply"]').trigger('click')
    const applied = w.emitted('apply')?.at(-1)?.[0] as SaScope
    expect(applied.level).toBe('user')
    expect(applied.tenant_id).toBe('default')
    expect(applied.org_id).toBe('5')
    expect(applied.owner).toBe('bob')
    expect(w.emitted('update:open')?.at(-1)?.[0]).toBe(false)
  })

  it('④b 只选组织 ⇒ org 层；只选租户 ⇒ tenant 层；全空 ⇒ site 层（super）', async () => {
    const w = mountDialog(false, { level: 'site' })
    // ★ 草稿是打开时复制的 ⇒ 每轮先换 scope 再开弹窗（open false→true 才有 watch 触发）。
    await w.setProps({ scope: { level: 'site' }, open: true })
    await flushPromises()
    // 全空 + super ⇒ site
    await w.find('[data-testid="sa-picker-apply"]').trigger('click')
    expect((w.emitted('apply')?.at(-1)?.[0] as SaScope).level).toBe('site')

    await w.setProps({ open: false })
    await flushPromises()
    await w.setProps({ scope: { level: 'tenant', tenant_id: 'chenb' }, open: true })
    await flushPromises()
    await w.find('[data-testid="sa-picker-apply"]').trigger('click')
    expect((w.emitted('apply')?.at(-1)?.[0] as SaScope).level).toBe('tenant')

    await w.setProps({ open: false })
    await flushPromises()
    await w.setProps({ scope: { level: 'org', tenant_id: 'default', org_id: '6' }, open: true })
    await flushPromises()
    await w.find('[data-testid="sa-picker-apply"]').trigger('click')
    const applied = w.emitted('apply')?.at(-1)?.[0] as SaScope
    expect(applied.level).toBe('org')
    expect(applied.org_id).toBe('6')
  })

  it('⑤ 换租户 ⇒ 组织/用户草稿清掉且列表按新租户重载（层级收窄）', async () => {
    const w = mountDialog(true, { level: 'org', tenant_id: 'default', org_id: '5' })
    await flushPromises()
    expect(w.find('[data-testid="sa-picker-org-5"]').classes()).toContain('chosen')
    await w.find('[data-testid="sa-picker-tenant"]').setValue('chenb')
    await flushPromises()
    expect(w.find('[data-testid="sa-picker-org-5"]').exists()).toBe(false)
    expect(getOrgsMock).toHaveBeenLastCalledWith('chenb')
    // chenb 租户只有 carol：用户列表前端按租户再收一层
    const names = w.findAll('[data-testid="sa-picker-owner-list"] .ssp-item__name').map((n) => n.text())
    expect(names).toContain('carol')
    expect(names).not.toContain('爱丽丝')
  })

  it('⑥ tenant_admin：租户恒锁（无下拉、草稿恒本租户），user 档不出现', async () => {
    actorRole = 'tenant_admin'
    const w = mountDialog(true, { level: 'tenant' })
    await flushPromises()
    expect(w.find('[data-testid="sa-picker-tenant"]').exists()).toBe(false)
    expect(w.find('[data-testid="sa-picker-tenant-locked"]').text()).toContain('default')
    // 锁定租户 ⇒ getUsers 过滤只留本租户
    const names = w.findAll('[data-testid="sa-picker-owner-list"] .ssp-item__name').map((n) => n.text())
    expect(names).not.toContain('carol')
  })

  it('⑦ 取消关闭：apply 不发（草稿丢弃、不污染当前 scope）', async () => {
    const w = mountDialog(true, { level: 'tenant', tenant_id: 'default' })
    await flushPromises()
    await w.find('[data-testid="sa-picker-org-5"]').trigger('click')
    await w.find('[data-testid="sa-picker-cancel"]').trigger('click')
    expect(w.emitted('apply')).toBeUndefined()
    expect(w.emitted('update:open')?.at(-1)?.[0]).toBe(false)
  })

  it('⑧ 列表加载失败：显式错误提示（不伪装成「没有组织」）', async () => {
    getOrgsMock.mockReset().mockRejectedValue(new Error('boom'))
    const w = mountDialog(true, { level: 'org', tenant_id: 'default' })
    await flushPromises()
    const text = w.find('[data-testid="sa-picker-org-list"]').text()
    expect(text).toContain(t8().loadFailed)
    // 且不是「没有组织」的空态文案（加载失败 ≠ 空列表）
    expect(text).not.toContain(t8().noOrgs)
  })
})

/** zh-CN 词条直读（断言对齐真实文案而不是键名——测试 i18n 实例只装了本命名空间）。 */
function t8(): { loadFailed: string; noOrgs: string } {
  return {
    loadFailed: sessionAnalyticsMessages.scope.loadFailed,
    noOrgs: sessionAnalyticsMessages.scope.noOrgs,
  }
}
