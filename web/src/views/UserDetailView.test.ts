// UserDetailView.test.ts — 用户详情页回归门（2026-12-23 三级额度与用量轮）。
// 覆盖：账号信息加载 + 编辑（含更新所属组织）· org_admin 只读组织 · 统一额度面板挂载契约。
import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest'
import { mount, VueWrapper, flushPromises } from '@vue/test-utils'
import { testI18n } from '../test-utils/i18n'

const routeObj = { params: { userId: '42' } }
const pushMock = vi.fn()
vi.mock('vue-router', () => ({
  useRoute: () => routeObj,
  useRouter: () => ({ push: pushMock }),
}))

const getUserDetailMock = vi.fn()
const getOrgsMock = vi.fn()
const updateUserMock = vi.fn()
vi.mock('../api', () => ({
  getUserDetail: (...args: unknown[]) => getUserDetailMock(...args),
  getOrgs: (...args: unknown[]) => getOrgsMock(...args),
  updateUser: (...args: unknown[]) => updateUserMock(...args),
}))

let orgAdminMode = false
vi.mock('../store', () => ({
  isOrgAdmin: () => orgAdminMode,
}))

import UserDetailView from './UserDetailView.vue'

const userPayload = {
  id: 42,
  tenant_id: 'acme',
  username: 'alice',
  display_name: 'Alice',
  email: 'alice@acme.test',
  role: 'user',
  enabled: true,
  org: { id: 7, code: 'acme-org', name: 'Acme Org' },
}
const orgsPayload = [
  { id: 7, code: 'acme-org', name: 'Acme Org' },
  { id: 8, code: 'beta', name: 'Beta' },
]

describe('UserDetailView 用户详情 + 统一额度面板', () => {
  let wrapper: VueWrapper

  beforeEach(() => {
    vi.clearAllMocks()
    orgAdminMode = false
    getUserDetailMock.mockResolvedValue(userPayload)
    getOrgsMock.mockResolvedValue(orgsPayload)
    updateUserMock.mockResolvedValue({ ...userPayload, display_name: 'Alice B', org: { id: 8, code: 'beta', name: 'Beta' } })
  })

  afterEach(() => {
    wrapper?.unmount()
  })

  function mountView() {
    return mount(UserDetailView, {
      global: {
        plugins: [testI18n],
        stubs: { QuotaUsagePanel: true },
      },
    })
  }

  it('加载用户详情与组织列表，并挂载 user 作用域统一额度面板', async () => {
    wrapper = mountView()
    await flushPromises()
    expect(getUserDetailMock).toHaveBeenCalledWith(42)
    expect(getOrgsMock).toHaveBeenCalledWith('acme')
    const panel = wrapper.findComponent({ name: 'QuotaUsagePanel' })
    expect(panel.exists()).toBe(true)
    expect(panel.props('scope')).toBe('user')
    expect(panel.props('subjectKey')).toBe('42')
    expect(panel.props('tenantId')).toBe('acme')
    expect(panel.props('userId')).toBe(42)
    expect(panel.props('canManage')).toBe(true)
  })

  it('tenant_admin 可改显示名/邮箱/所属组织并提交 org_id', async () => {
    wrapper = mountView()
    await flushPromises()
    expect((wrapper.find('[data-testid="user-edit-display-name"]').element as HTMLInputElement).value).toBe('Alice')
    await wrapper.find('[data-testid="user-edit-display-name"]').setValue('Alice B')
    await wrapper.find('[data-testid="user-edit-org"]').setValue(8)
    await wrapper.find('[data-testid="user-account-section"] form').trigger('submit')
    await flushPromises()
    expect(updateUserMock).toHaveBeenCalledWith(42, {
      display_name: 'Alice B',
      email: 'alice@acme.test',
      org_id: 8,
    })
  })

  it('org_admin：所属组织只读（无选择器），提交体不含 org_id', async () => {
    orgAdminMode = true
    wrapper = mountView()
    await flushPromises()
    expect(wrapper.find('[data-testid="user-edit-org"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="user-account-section"]').text()).toContain('Acme Org (acme-org)')
    await wrapper.find('[data-testid="user-account-section"] form').trigger('submit')
    await flushPromises()
    expect(updateUserMock).toHaveBeenCalledWith(42, {
      display_name: 'Alice',
      email: 'alice@acme.test',
    })
  })

  it('返回按钮跳转 /users', async () => {
    wrapper = mountView()
    await flushPromises()
    await wrapper.find('[data-testid="user-detail-back"]').trigger('click')
    expect(pushMock).toHaveBeenCalledWith('/users')
  })
})
