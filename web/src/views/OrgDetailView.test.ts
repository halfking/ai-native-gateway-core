// OrgDetailView.test.ts — 组织详情页回归门（2026-12-23 权限层级 + 三级额度与用量轮）。
//
// 新结构：四个 tab（概览 / 成员 / 额度与用量 / 模型策略），权限：
//   - tenant_admin / super_admin：组织可写（编辑/启停/删除）、成员可增删改角色；
//   - org_admin：只读本组织（无编辑提交、无成员操作按钮，仍可看额度与用量 tab）；
// 旧「钱包三态」用例已迁移到 QuotaUsagePanel.test.ts（钱包表单搬到统一面板）。
import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest'
import { mount, VueWrapper, flushPromises } from '@vue/test-utils'
import { testI18n } from '../test-utils/i18n'

const routeObj = { params: { orgId: '7' } }
const pushMock = vi.fn()
vi.mock('vue-router', () => ({
  useRoute: () => routeObj,
  useRouter: () => ({ push: pushMock }),
}))

const getOrgMock = vi.fn()
const getUsersMock = vi.fn()
const addOrgMemberMock = vi.fn()
const updateOrgMemberMock = vi.fn()
const removeOrgMemberMock = vi.fn()
const updateOrgMock = vi.fn()
const deleteOrgMock = vi.fn()
const confirmDialogMock = vi.fn()
vi.mock('../api', () => ({
  getOrg: (...args: unknown[]) => getOrgMock(...args),
  getUsers: (...args: unknown[]) => getUsersMock(...args),
  addOrgMember: (...args: unknown[]) => addOrgMemberMock(...args),
  updateOrgMember: (...args: unknown[]) => updateOrgMemberMock(...args),
  removeOrgMember: (...args: unknown[]) => removeOrgMemberMock(...args),
  updateOrg: (...args: unknown[]) => updateOrgMock(...args),
  deleteOrg: (...args: unknown[]) => deleteOrgMock(...args),
}))
vi.mock('../composables/useConfirmDialog', () => ({
  confirmDialog: (...args: unknown[]) => confirmDialogMock(...args),
}))

let superAdminMode = false
let tenantAdminMode = true
let orgAdminMode = false
vi.mock('../store', () => ({
  isSuperAdmin: () => superAdminMode,
  isTenantAdmin: () => tenantAdminMode,
  isOrgAdmin: () => orgAdminMode,
}))

import OrgDetailView from './OrgDetailView.vue'

function orgPayload() {
  return {
    org: {
      id: 7,
      tenant_id: 'acme',
      code: 'acme-org',
      name: 'Acme Org',
      description: 'desc',
      enabled: true,
      wallet: { balance_credits: 10, credit_limit_credits: null, credit_policy: 'warn' },
    },
    members: [
      {
        id: 42,
        username: 'alice',
        display_name: 'Alice',
        role: 'user',
        enabled: true,
        user_wallet: { balance_credits: 5, credit_limit_credits: null, credit_policy: 'warn' },
        org_wallet: { balance_credits: 10, credit_limit_credits: null, credit_policy: 'warn' },
      },
      {
        id: 43,
        username: 'bob',
        display_name: 'Bob',
        role: 'org_admin',
        enabled: true,
        user_wallet: { balance_credits: 0, credit_limit_credits: 100, credit_policy: 'warn' },
        org_wallet: { balance_credits: 10, credit_limit_credits: null, credit_policy: 'warn' },
      },
    ],
  }
}

const candidateUsers = [
  { id: 50, tenant_id: 'acme', username: 'carol', display_name: 'Carol', role: 'user', enabled: true },
  { id: 51, tenant_id: 'other', username: 'dave', display_name: 'Dave', role: 'user', enabled: true },
  { id: 42, tenant_id: 'acme', username: 'alice', display_name: 'Alice', role: 'user', enabled: true },
]

describe('OrgDetailView 四 tab + 成员管理 + 权限', () => {
  let wrapper: VueWrapper

  beforeEach(() => {
    vi.clearAllMocks()
    superAdminMode = false
    tenantAdminMode = true
    orgAdminMode = false
    getOrgMock.mockResolvedValue(orgPayload())
    getUsersMock.mockResolvedValue(candidateUsers)
    confirmDialogMock.mockResolvedValue(true)
    updateOrgMock.mockResolvedValue(orgPayload())
    addOrgMemberMock.mockResolvedValue({ ok: true })
    updateOrgMemberMock.mockResolvedValue({ ok: true })
    removeOrgMemberMock.mockResolvedValue({ ok: true })
    deleteOrgMock.mockResolvedValue({ ok: true })
  })

  afterEach(() => {
    wrapper?.unmount()
  })

  function mountView() {
    return mount(OrgDetailView, {
      global: {
        plugins: [testI18n],
        stubs: { RouterLink: true, ScopeReports: true, McpAccessPanel: true, SubjectModelPolicyPanel: true, QuotaUsagePanel: true },
      },
    })
  }

  it('tenant_admin：概览可编辑组织并保存', async () => {
    wrapper = mountView()
    await flushPromises()
    const nameInput = wrapper.find('[data-testid="org-edit-name"]')
    expect((nameInput.element as HTMLInputElement).disabled).toBe(false)
    await nameInput.setValue('Renamed Org')
    const descInput = wrapper.find('[data-testid="org-edit-desc"]')
    await descInput.setValue('new desc')
    await wrapper.find('[data-testid="org-pane-overview"] form').trigger('submit')
    await flushPromises()
    expect(updateOrgMock).toHaveBeenCalledWith(7, { name: 'Renamed Org', description: 'new desc' })
  })

  it('tenant_admin：成员候选只含同租户且非成员，可添加/设管理员/移出', async () => {
    wrapper = mountView()
    await flushPromises()
    await wrapper.find('[data-testid="org-tab-members"]').trigger('click')

    const select = wrapper.find('[data-testid="org-member-select"]')
    const optionTexts = select.findAll('option').map(o => o.text())
    expect(optionTexts.some(t => t.includes('carol'))).toBe(true)
    expect(optionTexts.some(t => t.includes('dave'))).toBe(false)
    expect(optionTexts.some(t => t.includes('alice'))).toBe(false)

    await select.setValue(50)
    await wrapper.find('[data-testid="org-member-add"]').trigger('click')
    await flushPromises()
    expect(addOrgMemberMock).toHaveBeenCalledWith(7, { user_id: 50 })

    await wrapper.find('[data-testid="org-member-set-admin-42"]').trigger('click')
    await flushPromises()
    expect(updateOrgMemberMock).toHaveBeenCalledWith(7, 42, 'org_admin')

    await wrapper.find('[data-testid="org-member-set-user-43"]').trigger('click')
    await flushPromises()
    expect(updateOrgMemberMock).toHaveBeenCalledWith(7, 43, 'user')

    await wrapper.find('[data-testid="org-member-remove-42"]').trigger('click')
    await flushPromises()
    expect(confirmDialogMock).toHaveBeenCalled()
    expect(removeOrgMemberMock).toHaveBeenCalledWith(7, 42)
  })

  it('refreshes wallet labels and excludes privileged candidates including additional grants', async () => {
    getUsersMock.mockResolvedValue([
      { id: 50, tenant_id: 'acme', username: 'peer', role: 'tenant_admin' },
      { id: 51, tenant_id: 'acme', username: 'root', role: 'user', roles: ['super_admin'] },
    ])
    wrapper = mountView()
    await flushPromises()
    await wrapper.get('[data-testid="org-tab-quota"]').trigger('click')
    wrapper.getComponent({ name: 'QuotaUsagePanel' }).vm.$emit('walletChanged', { balance_credits: 417, credit_policy: 'warn', credit_limit_credits: 0 })
    await wrapper.get('[data-testid="org-tab-overview"]').trigger('click')
    expect(wrapper.get('[data-testid="org-pane-overview"]').text()).toContain('417')
    await wrapper.get('[data-testid="org-tab-members"]').trigger('click')
    expect(wrapper.text()).toContain('417')
    expect(wrapper.text()).not.toContain('peer')
    expect(wrapper.text()).not.toContain('root')
  })

  it('org_admin：只读本组织 —— 无保存/增员/角色/移出按钮，可切到额度 tab', async () => {
    superAdminMode = false
    tenantAdminMode = false
    orgAdminMode = true
    wrapper = mountView()
    await flushPromises()

    expect(wrapper.find('[data-testid="org-pane-overview"] form button[type="submit"]').exists()).toBe(false)
    expect((wrapper.find('[data-testid="org-edit-name"]').element as HTMLInputElement).disabled).toBe(true)
    expect(getUsersMock).not.toHaveBeenCalled()

    await wrapper.find('[data-testid="org-tab-members"]').trigger('click')
    expect(wrapper.find('[data-testid="org-member-select"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="org-member-set-admin-42"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="org-member-remove-42"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="org-member-detail"]').exists()).toBe(true)

    await wrapper.find('[data-testid="org-tab-quota"]').trigger('click')
    const panel = wrapper.findComponent({ name: 'QuotaUsagePanel' })
    expect(panel.exists()).toBe(true)
  })

  it('额度与用量 tab：QuotaUsagePanel 传 org 作用域与 canManage', async () => {
    wrapper = mountView()
    await flushPromises()
    await wrapper.find('[data-testid="org-tab-quota"]').trigger('click')
    const panel = wrapper.findComponent({ name: 'QuotaUsagePanel' })
    expect(panel.exists()).toBe(true)
    expect(panel.props('scope')).toBe('org')
    expect(panel.props('subjectKey')).toBe('7')
    expect(panel.props('orgId')).toBe(7)
    expect(panel.props('tenantId')).toBe('acme')
    expect(panel.props('canManage')).toBe(true)
  })

  it('tenant_admin：成员行「详情 / 额度」跳转 /users/:id；概览删除组织返回 /orgs', async () => {
    wrapper = mountView()
    await flushPromises()
    await wrapper.find('[data-testid="org-tab-members"]').trigger('click')
    await wrapper.find('[data-testid="org-member-detail"]').trigger('click')
    expect(pushMock).toHaveBeenCalledWith('/users/43')

    await wrapper.find('[data-testid="org-tab-overview"]').trigger('click')
    const deleteBtn = wrapper.findAll('.header-actions button').find(b => b.text().includes('删除'))
    expect(deleteBtn).toBeTruthy()
    await deleteBtn!.trigger('click')
    await flushPromises()
    expect(deleteOrgMock).toHaveBeenCalledWith(7)
    expect(pushMock).toHaveBeenCalledWith('/orgs')
  })
  it('keeps the subject in breadcrumbs, analytics, reconciliation and MCP', async () => {
    wrapper = mountView()
    await flushPromises()
    expect(wrapper.find('[data-testid="scope-path"]').exists()).toBe(true)
    for (const tab of ['sessions', 'reconcile', 'mcp']) {
      await wrapper.get('[data-testid="org-tab-' + tab + '"]').trigger('click')
      const target = wrapper.findComponent({ name: tab === 'mcp' ? 'McpAccessPanel' : 'ScopeReports' })
      expect(target.props('subject')).toMatchObject({ scope: 'org', org_id: '7' })
      if (tab !== 'mcp') expect(target.props('section')).toBe(tab)
    }
  })

  it('drops pending organization deletion after navigation', async () => {
    let finish!: (v: boolean) => void
    confirmDialogMock.mockReturnValueOnce(new Promise<boolean>(resolve => { finish = resolve }))
    wrapper = mountView()
    await flushPromises()
    await wrapper.findAll('.header-actions button').find(b => b.text().includes('删除'))!.trigger('click')
    wrapper.unmount()
    finish(true)
    await flushPromises()
    expect(deleteOrgMock).not.toHaveBeenCalled()
  })

})
