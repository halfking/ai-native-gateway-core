import { flushPromises, mount } from '@vue/test-utils'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { createI18n } from 'vue-i18n'
import common from '../locales/zh-CN/common'

const routeState: { params: Record<string, string>; query: Record<string, string> } = {
  params: { orgId: '16' },
  query: { org: 'default_default_org' },
}
const getUserQuotasByOrgMock = vi.fn(async (..._args: unknown[]) => [])
const getUsageStatsMock = vi.fn(async (..._args: unknown[]) => ({}))

vi.mock('vue-router', () => ({ useRoute: () => routeState }))
vi.mock('../api/windowQuota', () => ({
  getUserQuotasByOrg: (...args: unknown[]) => getUserQuotasByOrgMock(...args),
}))
vi.mock('../api/usageStats', () => ({
  getUsageStats: (...args: unknown[]) => getUsageStatsMock(...args),
}))

const i18n = createI18n({
  legacy: false,
  globalInjection: true,
  locale: 'zh-CN',
  missingWarn: false,
  fallbackWarn: false,
  messages: {
    'zh-CN': {
      common: {
        users: '用户',
        terms: common.terms,
        noData: '暂无数据',
        loading: '加载中',
        actions: '操作',
        view: '查看',
        username: '用户名',
      },
      windowQuota: {
        orgUsersSubtitle: '配额说明',
        balance: '余额',
        limit: '限额',
        utilization: '使用率',
      },
    },
  },
})

async function renderView() {
  const View = (await import('./OrganizationUsersView.vue')).default
  return mount(View, {
    global: {
      plugins: [i18n],
      directives: { loading: () => {} },
      stubs: {
        UsageStatsCard: true,
        ElButton: true,
        ElTable: true,
        ElTableColumn: true,
        ElEmpty: { props: ['description'], template: '<div class="el-empty-stub">{{ description }}</div>' },
      },
    },
  })
}

describe('OrganizationUsersView', () => {
  beforeEach(() => {
    vi.clearAllMocks()
    routeState.params = { orgId: '16' }
    routeState.query = { org: 'default_default_org' }
  })

  it('从路由 query.org 读取组织名并渲染标题（修复恒显示 Organization）', async () => {
    const w = await renderView()
    await flushPromises()
    expect(w.find('h2').text()).toContain('default_default_org')
    expect(w.find('h2').text()).not.toContain('Organization')
    expect(getUserQuotasByOrgMock).toHaveBeenCalledWith(16)
  })

  it('缺少 query.org 时回落到 i18n 组织名', async () => {
    routeState.query = {}
    const w = await renderView()
    await flushPromises()
    expect(w.find('h2').text()).toContain('组织')
  })
})
