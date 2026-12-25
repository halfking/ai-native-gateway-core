import { describe, expect, it, vi, beforeEach } from 'vitest'
import { mount, flushPromises } from '@vue/test-utils'
import { createI18n } from 'vue-i18n'
import { createRouter, createMemoryHistory } from 'vue-router'
import SaScopeSelector from './SaScopeSelector.vue'
import type { SaScope } from './SaScopeSelector.vue'
import sessionAnalyticsMessages from '../../../../locales/zh-CN/sessionAnalytics'
import { getTenantsAdmin, getOrgs } from '../../../../api'

// SaScopeSelector —— 多级看板范围选择器（2026-12-02 用户综合信息轮）判据：
//   ① 四级层级在位（site/tenant/org/user 的按钮都渲染）；
//   ② 角色自动收敛：user 档整体不渲染；tenant_admin 的 site 档禁用 + 租户锁；
//   ③ 切层级清细维度（site ⇒ tenant_id/org_id 清空）；
//   ④ 深链 presetOwner ⇒ 自动落 user 层；
//   ⑤ scope 变化 ⇒ update:modelValue 带全字段（页面据此重拉）。

const i18n = createI18n({
  legacy: false,
  locale: 'zh-CN',
  messages: { 'zh-CN': { sessionAnalytics: sessionAnalyticsMessages } },
  missingWarn: false,
  fallbackWarn: false,
})

const getTenantsAdminMock = vi.fn()
const getOrgsMock = vi.fn()
vi.mock('../../../../api', () => ({
  getTenantsAdmin: (...args: unknown[]) => getTenantsAdminMock(...args),
  getOrgs: (...args: unknown[]) => getOrgsMock(...args),
}))

let actorRole = 'super_admin'
vi.mock('../../../../store', () => ({
  store: {
    get userInfo() {
      return { id: 1, tenant_id: 'default', username: '[REDACTED:account]', role: actorRole, enabled: true }
    },
  },
}))

const router = createRouter({
  history: createMemoryHistory(),
  routes: [{ path: '/', component: { template: '<div/>' } }],
})

function mountSelector(scope: SaScope, presetOwner?: string) {
  return mount(SaScopeSelector, {
    props: { modelValue: scope, presetOwner },
    global: { plugins: [i18n, router] },
  })
}

const SUPER_SITE: SaScope = { level: 'site' }

beforeEach(() => {
  actorRole = 'super_admin'
  getTenantsAdminMock.mockReset().mockResolvedValue([
    { code: 'default', name: '默认租户', status: 'active' },
    { code: 'chenb', name: '彪哥', status: 'active' },
  ])
  getOrgsMock.mockReset().mockResolvedValue([
    { id: 5, tenant_id: 'chenb', code: 'rd', name: '研发一组', enabled: true },
  ])
})

describe('SaScopeSelector 多级看板范围选择器（2026-12-02）', () => {
  it('超级管理员可直接选择租户，并清掉原租户的组织与用户筛选', async () => {
    const w = mountSelector({ level: 'user', tenant_id: 'default', org_id: '7', owner: 'ada' })
    await flushPromises()
    const select = w.get('[data-testid="sa-scope-tenant-select"]')
    expect(select.findAll('option').map(o => o.attributes('value'))).toEqual(['', 'default', 'chenb'])
    await select.setValue('chenb')
    expect(w.emitted('update:modelValue')?.at(-1)?.[0]).toEqual({ level: 'user', tenant_id: 'chenb' })
  })

  it('先选的租户响应迟到时保留新的组织列表', async () => {
    let finish!: (orgs: unknown[]) => void
    getOrgsMock.mockImplementationOnce(() => new Promise(resolve => { finish = resolve }))
    const w = mountSelector({ level: 'org', tenant_id: 'default' })
    await w.setProps({ modelValue: { level: 'org', tenant_id: 'chenb' } })
    await flushPromises()
    finish([{ id: 8, code: 'old', name: '旧组织' }])
    await flushPromises()
    const options = w.get('[data-testid="sa-scope-org-select"]').text()
    expect(options).toContain('研发一组')
    expect(options).not.toContain('旧组织')
  })

  it('super_admin：四级层级按钮齐全，site 层为激活态', async () => {
    const w = mountSelector({ ...SUPER_SITE })
    await flushPromises()
    for (const lv of ['site', 'tenant', 'org', 'user']) {
      expect(w.find(`[data-testid="sa-scope-${lv}"]`).exists()).toBe(true)
    }
    expect(w.find('[data-testid="sa-scope-site"]').classes()).toContain('active')
    // site 层无租户下拉
    expect(w.find('[data-testid="sa-scope-tenant-select"]').exists()).toBe(false)
  })

  it('user 档（普通用户）：选择器整体不渲染（页面已按本人收窄）', async () => {
    actorRole = 'user'
    const w = mountSelector({ level: 'user' })
    await flushPromises()
    expect(w.find('[data-testid="sa-scope-selector"]').exists()).toBe(false)
  })

  it('tenant_admin：site 档禁用（不能看全站），租户下拉锁定本租户', async () => {
    actorRole = 'tenant_admin'
    // tenant_admin 的租户恒 = 本人租户（mock 的 store.userInfo.tenant_id = default）。
    const w = mountSelector({ level: 'tenant', tenant_id: 'default' })
    await flushPromises()
    const siteBtn = w.find('[data-testid="sa-scope-site"]')
    expect(siteBtn.classes()).toContain('disabled')
    const tenantSel = w.find('[data-testid="sa-scope-tenant-select"]')
    expect((tenantSel.element as HTMLSelectElement).disabled).toBe(true)
    expect(tenantSel.text()).toContain('default')
    expect(tenantSel.text()).toContain('本租户')
  })

  it('切到 site 层：update:modelValue 的 tenant_id 被清空（全站口径不带租户过滤）', async () => {
    const w = mountSelector({ level: 'tenant', tenant_id: 'chenb' })
    await flushPromises()
    await w.find('[data-testid="sa-scope-site"]').trigger('click')
    await flushPromises()
    const emitted = w.emitted('update:modelValue')?.at(-1)?.[0] as SaScope
    expect(emitted.level).toBe('site')
    expect(emitted.tenant_id).toBeUndefined()
  })

  it('切到 user 层：保留 tenant 上下文，owner 沿用旧值', async () => {
    const w = mountSelector({ level: 'tenant', tenant_id: 'chenb', owner: 'zhangsan' })
    await flushPromises()
    await w.find('[data-testid="sa-scope-user"]').trigger('click')
    await flushPromises()
    const emitted = w.emitted('update:modelValue')?.at(-1)?.[0] as SaScope
    expect(emitted.level).toBe('user')
    expect(emitted.tenant_id).toBe('chenb')
    expect(emitted.owner).toBe('zhangsan')
  })

  it('深链 presetOwner：挂载即自动落 user 层（/users「全量信息」入口跳过来）', async () => {
    const w = mountSelector({ ...SUPER_SITE }, 'zhangsan')
    await flushPromises()
    const emitted = w.emitted('update:modelValue')?.at(-1)?.[0] as SaScope
    expect(emitted.level).toBe('user')
    expect(emitted.owner).toBe('zhangsan')
  })

  it('user 层渲染 owner 输入框；输入即 emit', async () => {
    const w = mountSelector({ level: 'user', tenant_id: 'chenb' })
    await flushPromises()
    const input = w.find('[data-testid="sa-scope-owner"]')
    expect(input.exists()).toBe(true)
    await input.setValue('lisi')
    await flushPromises()
    const emitted = w.emitted('update:modelValue')?.at(-1)?.[0] as SaScope
    expect(emitted.owner).toBe('lisi')
  })

  it('org 层渲染组织下拉（消费 getOrgs）并带全部组织选项', async () => {
    const w = mountSelector({ level: 'org', tenant_id: 'chenb' })
    await flushPromises()
    expect(getOrgsMock).toHaveBeenCalledWith('chenb')
    const orgSel = w.find('[data-testid="sa-scope-org-select"]')
    expect(orgSel.exists()).toBe(true)
    const options = orgSel.findAll('option').map((o) => (o.element as HTMLOptionElement).value)
    expect(options).toContain('5')
  })

  it('组织下拉加载失败：下拉为空但不炸（「加载失败」≠「没有组织」由空态呈现）', async () => {
    getOrgsMock.mockRejectedValue(new Error('boom'))
    const w = mountSelector({ level: 'org', tenant_id: 'chenb' })
    await flushPromises()
    expect(w.find('[data-testid="sa-scope-org-select"]').exists()).toBe(true)
  })
})
