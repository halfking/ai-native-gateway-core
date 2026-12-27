// TenantDetailView.test.ts — 租户详情页契约：
// 账单审计维度、租户切换状态清理、账单筛选刷新、合并额度/目录深链、创建用户与角色变更对话框。
// L520（§7-3 同族面方案 0）收口：原 34 条整份 .vue 源码断言全部转运行时：
// mock api/store/vue-router/i18n/composables 与 element-plus 组件，mount 视图后以 DOM/组件 props/
// 交互（打开对话框、表单输入、提交、切换 tenant/query）断言；i18n 消息用 ASCII 令牌，对话框
// 「无硬编码 CJK」直接检查渲染 DOM 文本。
import { mount, flushPromises } from '@vue/test-utils'
import { createI18n } from 'vue-i18n'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { defineComponent, h, nextTick, type Ref } from 'vue'
import TenantDetailView from './TenantDetailView.vue'
import * as routerModule from 'vue-router'

const api = vi.hoisted(() => ({
  getTenant: vi.fn(),
  getTenantUsers: vi.fn(),
  getTenantKeys: vi.fn(),
  getTenantStats: vi.fn(),
  updateUser: vi.fn(),
  createUser: vi.fn(),
  getAdminMaasWallet: vi.fn(),
  getAdminMaasLedger: vi.fn(),
  adjustAdminMaasCredits: vi.fn(),
  grantAdminMaasCredits: vi.fn(),
  getAdminMaasTenantOrders: vi.fn(),
  confirmAdminMaasOrder: vi.fn(),
  getAdminMaasConsumptionDetail: vi.fn(),
  getTenantWallet: vi.fn(),
  updateTenantWallet: vi.fn(),
  getOrgs: vi.fn(),
  createOrg: vi.fn(),
  deleteOrg: vi.fn(),
  TENANT_STATUS_COLORS: { active: 'badge-green', suspended: 'badge-red' },
}))
const usageStatsApi = vi.hoisted(() => ({ getUsageStats: vi.fn() }))
const storeState = vi.hoisted(() => ({
  superAdmin: true,
  tenantAdmin: false,
  platformOps: false,
  jwtToken: 'tok' as string | null,
  apiKey: '',
  userId: 'me',
}))
const routeState = vi.hoisted(() => ({
  params: { tenantId: 'default' } as Record<string, string>,
  query: {} as Record<string, string>,
}))

vi.mock('../api', () => api)
vi.mock('../api/usageStats', () => usageStatsApi)
vi.mock('../store', () => ({
  isPlatformOpsView: () => storeState.platformOps,
  isSuperAdmin: () => storeState.superAdmin,
  isTenantAdmin: () => storeState.tenantAdmin,
  store: {
    get jwtToken() {
      return storeState.jwtToken
    },
    get apiKey() {
      return storeState.apiKey
    },
    get userInfo() {
      return { id: storeState.userId }
    },
  },
}))
vi.mock('vue-router', async () => {
  const { reactive } = await import('vue')
  const route = reactive(routeState)
  const router = {
    replace: vi.fn(async (loc: { query?: Record<string, string> }) => {
      if (loc?.query) route.query = { ...loc.query }
    }),
    push: vi.fn(),
  }
  return {
    useRoute: () => route,
    useRouter: () => router,
    RouterLink: { template: '<a><slot /></a>' },
    __route: route,
    __router: router,
  }
})
vi.mock('../i18n', () => ({ localeRef: { value: 'zh-CN' } }))
vi.mock('../i18n/errorSurface', () => ({
  surfaceError: (e: unknown, opts?: { key?: string }) => `${opts?.key ?? 'error'}: ${(e as Error)?.message ?? ''}`,
}))
vi.mock('../composables/useSpanDaysRange', async () => {
  const { ref } = await import('vue')
  return {
    useSpanDaysRange: () => ({
      presets: ref([]),
      rangeValue: ref(null),
      applyRange: vi.fn(),
    }),
  }
})
vi.mock('../composables/useChart', () => ({
  chartColors: { blue: '#1', red: '#2', orange: '#3' },
  createComboChartConfig: vi.fn(() => ({})),
  useChart: () => ({
    initChart: vi.fn(),
    destroyChart: vi.fn(),
    isDisposed: () => false,
  }),
}))
vi.mock('../composables/useRaceGuard', () => ({
  useRaceGuard: () => ({ begin: () => 1, stale: () => false }),
}))
vi.mock('../composables/useEnumLabel', () => ({
  useEnumLabel: () => (prefix: string, value: string) => `${prefix}${value}`,
}))
vi.mock('../composables/useTenantStatusLabel', () => ({
  useTenantStatusLabel: () => ({ tenantStatusLabel: (s: string) => `STATUS_${s}` }),
}))
vi.mock('../composables/useConfirmDialog', () => ({
  confirmDialog: vi.fn(async () => true),
}))
vi.mock('@element-plus/icons-vue', async () => {
  const { defineComponent } = await import('vue')
  const icon = defineComponent({ name: 'IconStub', template: '<span />' })
  return { Clock: icon, Cpu: icon, CreditCard: icon, Document: icon, Message: icon, Money: icon, TrendCharts: icon, Wallet: icon }
})

// element-plus：轻量具名组件桩（保留 props/attrs/插槽/事件），既验证显式 import 的组件
// 在弹窗中真实可解析，也让 form/input/select/button 可交互。
vi.mock('element-plus', async () => {
  const { defineComponent, h } = await import('vue')
  const ElButton = defineComponent({
    name: 'ElButton',
    props: ['type', 'loading'],
    emits: ['click'],
    setup(_props, { emit, slots }) {
      return () => h('button', { class: 'el-button-stub', onClick: (e: MouseEvent) => emit('click', e) }, slots.default?.())
    },
  })
  const ElDialog = defineComponent({
    name: 'ElDialog',
    props: ['modelValue', 'title', 'width'],
    setup(props, { slots, attrs }) {
      return () =>
        h(
          'div',
          {
            ...attrs,
            class: 'el-dialog-stub',
            'data-title': props.title,
            'data-open': String(props.modelValue),
            style: attrs.style,
          },
          [slots.default?.(), slots.footer?.()],
        )
    },
  })
  const ElForm = defineComponent({
    name: 'ElForm',
    props: ['model', 'labelWidth'],
    setup(_props, { slots }) {
      return () => h('div', { class: 'el-form-stub' }, slots.default?.())
    },
  })
  const ElFormItem = defineComponent({
    name: 'ElFormItem',
    props: ['label', 'required', 'labelPosition'],
    setup(props, { slots }) {
      return () =>
        h('div', { class: 'el-form-item-stub' }, [
          props.label ? h('label', { class: 'el-form-item-label' }, props.label) : null,
          slots.default?.(),
        ])
    },
  })
  const ElInput = defineComponent({
    name: 'ElInput',
    props: ['modelValue', 'type', 'placeholder', 'showPassword'],
    emits: ['update:modelValue'],
    setup(props, { emit }) {
      return () =>
        h('input', {
          class: 'el-input-stub',
          type: props.type || 'text',
          value: props.modelValue ?? '',
          placeholder: props.placeholder,
          onInput: (e: Event) => emit('update:modelValue', (e.target as HTMLInputElement).value),
        })
    },
  })
  const ElSelect = defineComponent({
    name: 'ElSelect',
    props: ['modelValue', 'placeholder', 'loading', 'clearable'],
    emits: ['update:modelValue'],
    setup(props, { slots, attrs }) {
      return () => h('div', { ...attrs, class: 'el-select-stub', 'data-value': props.modelValue }, slots.default?.())
    },
  })
  const ElOption = defineComponent({
    name: 'ElOption',
    props: ['label', 'value'],
    setup(props) {
      return () => h('div', { class: 'el-option-stub', 'data-value': props.value }, props.label)
    },
  })
  return { ElButton, ElDialog, ElForm, ElFormItem, ElInput, ElSelect, ElOption }
})

// 子组件轻量桩：避免整棵页面组件树依赖，同时保留契约所需 props/插槽。
vi.mock('../components/UsageStatsCard.vue', async () => {
  const { defineComponent } = await import('vue')
  return { default: defineComponent({ name: 'UsageStatsCard', template: '<div />' }) }
})
vi.mock('./TenantEditDialog.vue', async () => {
  const { defineComponent } = await import('vue')
  return { default: defineComponent({ name: 'TenantEditDialog', template: '<div />' }) }
})
vi.mock('../components/FeeCostCell.vue', async () => {
  const { defineComponent } = await import('vue')
  return { default: defineComponent({ name: 'FeeCostCell', template: '<span />' }) }
})
vi.mock('../components/TenantModelPolicyPanel.vue', async () => {
  const { defineComponent } = await import('vue')
  return { default: defineComponent({ name: 'TenantModelPolicyPanel', template: '<div />' }) }
})
vi.mock('../components/ui/StatCard.vue', async () => {
  const { defineComponent } = await import('vue')
  return { default: defineComponent({ name: 'StatCard', template: '<div />' }) }
})
vi.mock('../components/ui/BarCell.vue', async () => {
  const { defineComponent } = await import('vue')
  return { default: defineComponent({ name: 'BarCell', template: '<div />' }) }
})
vi.mock('../components/ui/SparkBars.vue', async () => {
  const { defineComponent } = await import('vue')
  return { default: defineComponent({ name: 'SparkBars', template: '<div />' }) }
})
vi.mock('../components/ui/KxDateRangePicker.vue', async () => {
  const { defineComponent } = await import('vue')
  return {
    default: defineComponent({
      name: 'KxDateRangePicker',
      props: ['modelValue', 'presets', 'maxSpanDays', 'presetsOnly'],
      emits: ['apply'],
      template: '<div class="kx-range-stub" />',
    }),
  }
})
vi.mock('../components/ScopeDirectory.vue', async () => {
  const { defineComponent } = await import('vue')
  return {
    default: defineComponent({
      name: 'ScopeDirectory',
      props: ['tenant', 'initialOrg', 'manage', 'quota'],
      emits: ['remove'],
      template: '<div class="scope-dir-stub" />',
    }),
  }
})
vi.mock('../components/ScopePath.vue', async () => {
  const { defineComponent } = await import('vue')
  return { default: defineComponent({ name: 'ScopePath', template: '<div />' }) }
})
vi.mock('../components/ScopeReports.vue', async () => {
  const { defineComponent } = await import('vue')
  return { default: defineComponent({ name: 'ScopeReports', template: '<div />' }) }
})
vi.mock('../components/McpAccessPanel.vue', async () => {
  const { defineComponent } = await import('vue')
  return { default: defineComponent({ name: 'McpAccessPanel', template: '<div />' }) }
})
vi.mock('../components/QuotaUsagePanel.vue', async () => {
  const { defineComponent } = await import('vue')
  return {
    default: defineComponent({
      name: 'QuotaUsagePanel',
      props: ['scope', 'subjectKey', 'subjectName', 'tenantId', 'canManage', 'canFund'],
      template: '<div class="quota-panel-stub"><slot /></div>',
    }),
  }
})

const route = (routerModule as unknown as { __route: { params: Record<string, string>; query: Record<string, string> } }).__route

const i18n = createI18n({
  legacy: false,
  locale: 'zh-CN',
  missingWarn: false,
  fallbackWarn: false,
  messages: {
    'zh-CN': {
      tenants: {
        detail: {
          usernameRequired: 'ERR_USERNAME_REQUIRED',
          passwordTooShort: 'ERR_PASSWORD_TOO_SHORT',
          createUserBtn: 'CREATE_USER_BTN',
          changeRoleBtn: 'CHANGE_ROLE_BTN',
          createUserTitle: 'CREATE_USER_TITLE',
          usernameLabel: 'USERNAME_LABEL',
          passwordLabel: 'PASSWORD_LABEL',
          displayNameLabel: 'DISPLAY_NAME_LABEL',
          emailLabel: 'EMAIL_LABEL',
          roleLabel: 'ROLE_LABEL',
          cancel: 'CANCEL_BTN',
          create: 'CREATE_BTN',
          changeRoleTitle: 'CHANGE_ROLE_TITLE',
          currentRoleLabel: 'CURRENT_ROLE_LABEL',
          usernamePlaceholder: 'USERNAME_HINT',
          passwordPlaceholder: 'PASSWORD_HINT',
          displayNamePlaceholder: 'DISPLAY_NAME_HINT',
          emailPlaceholder: 'EMAIL_HINT',
          roleSuperAdmin: 'ROLE_SUPER_ADMIN',
          roleTenantAdmin: 'ROLE_TENANT_ADMIN',
          roleUser: 'ROLE_USER',
          userBalanceCol: 'USER_BAL',
          orgBalanceCol: 'ORG_BAL',
          lastLoginCol: 'LAST_LOGIN',
          tabs: { overview: 'OVERVIEW', users: 'USERS', keys: 'KEYS', stats: 'STATS', billing: 'BILLING', wallet: 'WALLET', ledger: 'LEDGER', orders: 'ORDERS' },
        },
      },
      quotaUsage: {
        title: 'QUOTA_TITLE',
        tabs: { policies: 'POLICIES', quota: 'QUOTA_TAB' },
        role: { org_admin: 'ROLE_ORG_ADMIN' },
        user: { org: 'ORG_LABEL', orgAuto: 'ORG_AUTO' },
      },
      scope: { directory: 'DIRECTORY', mcpAccess: 'MCP_ACCESS', sessions: 'SESSIONS', reconcile: 'RECONCILE', more: 'MORE' },
      common: { cancel: 'COMMON_CANCEL', save: 'COMMON_SAVE', status: { enabled: 'ENABLED', disabled: 'DISABLED' }, button: { edit: 'EDIT' } },
    },
  },
})

function tenantFixture(overrides: Record<string, unknown> = {}) {
  return {
    code: 'default',
    name: 'Default Tenant',
    status: 'active',
    contact_email: 'ops@example.test',
    created_at: '2026-01-01T00:00:00Z',
    description: '',
    user_count: 1,
    api_key_count: 2,
    requests_7d: 10,
    tokens_7d: 1000,
    credits_7d: 5,
    cost_7d_usd: 0.5,
    total_requests: 100,
    ...overrides,
  }
}

function billingFixture(rows: Record<string, unknown>[] = []) {
  return {
    source: 'billing_orders',
    rows,
  }
}

function billingRowFixture(overrides: Record<string, unknown> = {}) {
  return {
    provider_id: 1,
    provider_name: 'ProviderA',
    credential_id: 2,
    credential_label: 'cred-A',
    canonical_id: 'canon-1',
    owner_user: 'alice',
    model: 'model-x',
    requests: 3,
    prompt_tokens: 10,
    completion_tokens: 20,
    cache_read_tokens: 123,
    cache_write_tokens: 456,
    credits_charged: 7,
    upstream_cost_usd: 0.5,
    tenant_revenue_usd: 1,
    gross_margin_usd: 0.5,
    gross_margin_rate: 0.25,
    cancelled_billed_requests: 0,
    cost_rows_without_usd_evidence: 0,
    billed_without_cancellation_evidence: 0,
    ...overrides,
  }
}

function userFixture(overrides: Record<string, unknown> = {}) {
  return {
    id: 7,
    username: 'bob',
    display_name: 'Bob',
    email: 'bob@example.test',
    role: 'tenant_admin',
    enabled: true,
    org: null,
    wallet: null,
    org_wallet: null,
    last_login_at: '2026-01-01T00:00:00Z',
    ...overrides,
  }
}

function resetMocks() {
  Object.values(api).forEach((v) => {
    if (typeof v === 'function' && 'mockReset' in v) (v as ReturnType<typeof vi.fn>).mockReset()
  })
  api.getTenant.mockResolvedValue(tenantFixture())
  api.getTenantUsers.mockResolvedValue([userFixture()])
  api.getTenantKeys.mockResolvedValue([])
  api.getTenantStats.mockResolvedValue({
    total_requests: 0,
    total_tokens: 0,
    total_credits: 0,
    total_cost_usd: 0,
    unique_keys: 0,
    unique_models: 0,
    unique_apps: 0,
    avg_latency_ms: 0,
    days: 7,
    window_end: '',
    daily: [],
    by_model: [],
    by_application: [],
  })
  api.updateUser.mockResolvedValue({})
  api.createUser.mockResolvedValue({})
  api.getAdminMaasWallet.mockResolvedValue(null)
  api.getAdminMaasLedger.mockResolvedValue({ items: [] })
  api.getAdminMaasTenantOrders.mockResolvedValue({ items: [] })
  api.getAdminMaasConsumptionDetail.mockResolvedValue(billingFixture())
  api.getTenantWallet.mockResolvedValue({ wallet: { balance_credits: 0, credit_limit_credits: null, credit_policy: 'warn' } })
  api.getOrgs.mockResolvedValue([])
  usageStatsApi.getUsageStats.mockResolvedValue({})
  storeState.superAdmin = true
  storeState.tenantAdmin = false
  storeState.platformOps = false
  storeState.jwtToken = 'tok'
  storeState.apiKey = ''
  storeState.userId = 'me'
  route.params = { tenantId: 'default' }
  route.query = {}
}

async function mountView() {
  const w = mount(TenantDetailView, {
    global: {
      plugins: [i18n],
      stubs: {
        ScopeDirectory: {
          name: 'ScopeDirectory',
          props: ['tenant', 'initialOrg', 'manage', 'quota'],
          template: '<div class="scope-dir-stub" />',
        },
        QuotaUsagePanel: {
          name: 'QuotaUsagePanel',
          props: ['scope', 'subjectKey', 'subjectName', 'tenantId', 'canManage', 'canFund'],
          template: '<div class="quota-panel-stub"><slot /></div>',
        },
      },
    },
  })
  await flushPromises()
  return w
}

async function openCreateUserDialog(w: Awaited<ReturnType<typeof mountView>>) {
  const btn = w.findAll('button').find((b) => b.text().includes('CREATE_USER_BTN'))
  expect(btn, '创建用户入口按钮必须存在').toBeTruthy()
  await btn!.trigger('click')
  await flushPromises()
}

function createDialog(w: Awaited<ReturnType<typeof mountView>>) {
  return w.findAllComponents({ name: 'ElDialog' })[0]
}

function createDialogInputs(w: Awaited<ReturnType<typeof mountView>>) {
  return createDialog(w).findAllComponents({ name: 'ElInput' })
}

function createDialogButtons(w: Awaited<ReturnType<typeof mountView>>) {
  return createDialog(w).findAllComponents({ name: 'ElButton' })
}

function createDialogOptions(w: Awaited<ReturnType<typeof mountView>>) {
  return createDialog(w).findAllComponents({ name: 'ElOption' })
}

function roleOptionValues(w: Awaited<ReturnType<typeof mountView>>): string[] {
  return createDialog(w)
    .findAllComponents({ name: 'ElOption' })
    .map((o) => String(o.props('value')))
}

describe('tenant billing audit contract', () => {
  beforeEach(() => {
    resetMocks()
  })

  it('uses the provider, credential, model, token, and margin dimensions', async () => {
    api.getAdminMaasConsumptionDetail.mockResolvedValue(
      billingFixture([billingRowFixture()]),
    )
    route.query = { tab: 'billing' }
    const w = await mountView()

    expect(w.find('.billing-table').exists()).toBe(true)
    expect(w.find('.billing-table').text()).toContain('cred-A')
    expect(w.find('.billing-table').text()).toContain('model-x')
    expect(w.find('.billing-table').text()).toContain('ProviderA')
    expect(w.find('.billing-table').text()).toContain('123 / 456')
    expect(w.find('.billing-table').text()).toContain('25.0%')
    expect(w.find('#billing-owner-user').exists()).toBe(true)
    expect(api.getAdminMaasConsumptionDetail).toHaveBeenCalledWith('default', 7, '')
    w.unmount()
  })

  it('clears per-tenant state when navigating to a different tenant', async () => {
    api.getTenant.mockImplementation(async (code: string) =>
      tenantFixture({ code, name: `Tenant ${code}` }),
    )
    api.getAdminMaasConsumptionDetail.mockImplementation(async (code: string) =>
      billingFixture([billingRowFixture({ credential_label: `cred-${code}`, owner_user: code })]),
    )
    api.getTenantUsers.mockImplementation(async (code: string) => [
      userFixture({ id: code === 'alpha' ? 7 : 8, username: `user-${code}` }),
    ])
    route.params = { tenantId: 'alpha' }
    route.query = { tab: 'billing' }
    const w = await mountView()
    expect(w.find('.billing-table').text()).toContain('cred-alpha')

    route.params = { tenantId: 'beta' }
    await nextTick()
    await flushPromises()
    // 新租户重新拉取主体，旧租户 billing 状态被 resetTenantScopedState 清空后按当前
    // query.tab 重新拉取，表格里不得残留旧租户的合同行
    expect(api.getTenant).toHaveBeenCalledWith('beta')
    expect(api.getAdminMaasConsumptionDetail).toHaveBeenCalledWith('beta', 7, '')
    expect(w.find('.billing-table').text()).toContain('cred-beta')
    expect(w.find('.billing-table').text()).not.toContain('cred-alpha')

    // 用户列表同样被清理并重新按新租户加载（旧租户用户不得残留）
    route.query = { tab: 'users' }
    await nextTick()
    await flushPromises()
    expect(api.getTenantUsers).toHaveBeenCalledWith('beta')
    expect(w.find('.tenant-users').text()).toContain('user-beta')
    expect(w.find('.tenant-users').text()).not.toContain('user-alpha')

    // 切回原租户时仍重新拉取，不回放缓存的旧行
    route.params = { tenantId: 'alpha' }
    await nextTick()
    await flushPromises()
    expect(api.getTenant).toHaveBeenCalledWith('alpha')
    expect(api.getTenantUsers).toHaveBeenCalledWith('alpha')
    w.unmount()
  })

  it('refreshes billing data when filters change', async () => {
    api.getAdminMaasConsumptionDetail.mockResolvedValue(billingFixture([billingRowFixture()]))
    route.query = { tab: 'billing' }
    const w = await mountView()
    const callsBefore = api.getAdminMaasConsumptionDetail.mock.calls.length

    await w.find('#billing-owner-user').setValue('alice')
    await w.find('#billing-owner-user').trigger('keyup.enter')
    await flushPromises()
    expect(api.getAdminMaasConsumptionDetail.mock.calls.length).toBe(callsBefore + 1)
    expect(api.getAdminMaasConsumptionDetail).toHaveBeenLastCalledWith('default', 7, 'alice')

    const picker = w.findComponent({ name: 'KxDateRangePicker' })
    expect(picker.exists()).toBe(true)
    picker.vm.$emit('apply', { start: '2026-01-01', end: '2026-01-07' })
    await flushPromises()
    expect(api.getAdminMaasConsumptionDetail.mock.calls.length).toBe(callsBefore + 2)
    w.unmount()
  })
})

describe('merged quota and scoped tenant controls', () => {
  beforeEach(() => {
    resetMocks()
  })

  it('retains the old deep link without a second quota tab or a truncated user list', async () => {
    api.getTenantUsers.mockResolvedValue(
      Array.from({ length: 25 }, (_, i) => userFixture({ id: i + 1, username: `user-${i + 1}` })),
    )
    route.query = { tab: 'org-quotas' }
    const w = await mountView()

    // org-quotas 旧深链映射到 quota 页签；不存在第二个 quota 页签
    expect(w.find('[data-testid="tenant-pane-quota"]').exists()).toBe(true)
    expect(w.find('[data-testid="tenant-tab-quota"]').exists()).toBe(true)
    expect(w.find('[data-testid="tenant-tab-org-quotas"]').exists()).toBe(false)
    expect(w.find('[data-testid="tenant-tab-quota"]').classes()).toContain('active')

    // 共享过滤/目录组件与 can-fund 透传
    expect(w.findComponent({ name: 'ScopeDirectory' }).exists()).toBe(true)
    expect(w.findComponent({ name: 'QuotaUsagePanel' }).props('canFund')).toBe(true)

    // sessions / reconcile / mcp 页签按钮齐备
    for (const tab of ['sessions', 'reconcile', 'mcp']) {
      expect(w.find(`[data-testid="tenant-tab-${tab}"]`).exists()).toBe(true)
    }

    // 用户列表完整渲染 25 行（不得截断到 20）
    route.query = { tab: 'users' }
    await nextTick()
    await flushPromises()
    expect(w.findAll('.tenant-users tbody tr')).toHaveLength(25)
    w.unmount()
  })
})

describe('tenant create-user dialog contract', () => {
  beforeEach(() => {
    resetMocks()
    route.query = { tab: 'users' }
  })

  it('explicitly imports the element-plus components it uses', async () => {
    const w = await mountView()
    await openCreateUserDialog(w)
    expect(w.findAllComponents({ name: 'ElDialog' })).toHaveLength(2)
    expect(w.findAllComponents({ name: 'ElForm' }).length).toBeGreaterThanOrEqual(2)
    expect(w.findAllComponents({ name: 'ElFormItem' }).length).toBeGreaterThanOrEqual(4)
    expect(w.findAllComponents({ name: 'ElInput' })).toHaveLength(4)
    expect(w.findAllComponents({ name: 'ElSelect' }).length).toBeGreaterThanOrEqual(3)
    expect(w.findAllComponents({ name: 'ElOption' }).length).toBeGreaterThanOrEqual(2)
    expect(w.findAllComponents({ name: 'ElButton' })).toHaveLength(4)
    w.unmount()
  })

  it('clamps the dialog height and binds tenant_id to the viewed tenant', async () => {
    route.params = { tenantId: 'acme' }
    api.getTenant.mockResolvedValue(tenantFixture({ code: 'acme', name: 'Acme' }))
    const w = await mountView()
    const dialogs = w.findAllComponents({ name: 'ElDialog' })
    expect(dialogs).toHaveLength(2)
    for (const d of dialogs) {
      expect(d.attributes('style') ?? '').toMatch(/max-height:\s*80vh/)
    }

    await openCreateUserDialog(w)
    const inputs = createDialogInputs(w)
    inputs[0].vm.$emit('update:modelValue', 'alice')
    inputs[1].vm.$emit('update:modelValue', 'longenough')
    const submit = createDialogButtons(w)[1]
    await submit.trigger('click')
    await flushPromises()
    expect(api.createUser).toHaveBeenCalledWith(
      expect.objectContaining({
        username: 'alice',
        password: 'longenough',
        tenant_id: 'acme',
      }),
    )
    w.unmount()
  })

  it('validates before submit and offers only the backend closed role set', async () => {
    const w = await mountView()
    await openCreateUserDialog(w)

    // 空用户名 / 短密码优先拦下（不调用 createUser）
    await createDialogButtons(w)[1].trigger('click')
    await flushPromises()
    expect(api.createUser).not.toHaveBeenCalled()
    expect(w.text()).toContain('ERR_USERNAME_REQUIRED')

    const inputs = createDialogInputs(w)
    inputs[0].vm.$emit('update:modelValue', 'alice')
    inputs[1].vm.$emit('update:modelValue', 'short')
    await nextTick()
    await createDialogButtons(w)[1].trigger('click')
    await flushPromises()
    expect(api.createUser).not.toHaveBeenCalled()
    expect(w.text()).toContain('ERR_PASSWORD_TOO_SHORT')

    // 闭集角色（默认租户 superAdmin：tenant_admin / org_admin / user，含 ROLE_USER）
    expect(roleOptionValues(w)).toEqual(['tenant_admin', 'org_admin', 'user'])

    inputs[1].vm.$emit('update:modelValue', 'longenough')
    await nextTick()
    await createDialogButtons(w)[1].trigger('click')
    await flushPromises()
    expect(api.createUser).toHaveBeenCalledWith(
      expect.objectContaining({ username: 'alice', password: 'longenough', role: 'user', tenant_id: 'default' }),
    )
    w.unmount()
  })

  it('does not offer super_admin to a non-default tenant', async () => {
    // 默认租户 + 非 legacy key：不含 super_admin
    const wDefault = await mountView()
    expect(roleOptionValues(wDefault)).toEqual(['tenant_admin', 'org_admin', 'user'])
    expect(roleOptionValues(wDefault)).not.toContain('super_admin')
    wDefault.unmount()

    // 默认租户 + legacy key（无 jwt + apiKey + default）：super_admin 在闭集内
    resetMocks()
    storeState.jwtToken = null
    storeState.apiKey = 'sk-legacy'
    route.query = { tab: 'users' }
    const wLegacy = await mountView()
    expect(roleOptionValues(wLegacy)).toEqual(['super_admin', 'tenant_admin', 'org_admin', 'user'])
    wLegacy.unmount()

    // 非 default 租户即便带 legacy key 也不给 super_admin
    resetMocks()
    storeState.jwtToken = null
    storeState.apiKey = 'sk-legacy'
    route.params = { tenantId: 'acme' }
    route.query = { tab: 'users' }
    api.getTenant.mockResolvedValue(tenantFixture({ code: 'acme', name: 'Acme' }))
    const wAcme = await mountView()
    expect(roleOptionValues(wAcme)).toEqual(['tenant_admin', 'org_admin', 'user'])
    expect(roleOptionValues(wAcme)).not.toContain('super_admin')
    wAcme.unmount()

    // 非 superAdmin（租户管理员视角）：闭集再收窄为 org_admin / user
    resetMocks()
    storeState.superAdmin = false
    storeState.tenantAdmin = true
    route.query = { tab: 'users' }
    const wTenantAdmin = await mountView()
    expect(roleOptionValues(wTenantAdmin)).toEqual(['org_admin', 'user'])
    wTenantAdmin.unmount()
  })

  it('offers role change from the tenant user table', async () => {
    api.getTenantUsers.mockResolvedValue([userFixture({ id: 7, username: 'bob', role: 'tenant_admin' })])
    const w = await mountView()
    const roleBtn = w.find('[data-testid="tenant-user-change-role-btn"]')
    expect(roleBtn.exists()).toBe(true)
    expect(roleBtn.text()).toContain('CHANGE_ROLE_BTN')

    await roleBtn.trigger('click')
    await flushPromises()
    const roleDialog = w.findAllComponents({ name: 'ElDialog' })[1]
    expect(roleDialog.props('modelValue')).toBe(true)

    const roleSelect = roleDialog.find('[data-testid="tenant-user-role-select"]')
    expect(roleSelect.exists()).toBe(true)
    const roleSelectComp = roleDialog.findAllComponents({ name: 'ElSelect' })[0]
    roleSelectComp.vm.$emit('update:modelValue', 'org_admin')
    await nextTick()
    await roleDialog.find('[data-testid="tenant-user-role-save"]').trigger('click')
    await flushPromises()
    expect(api.updateUser).toHaveBeenCalledWith(7, { role: 'org_admin' })
    w.unmount()
  })

  it('keeps the dialog fully i18n-ed (no hardcoded CJK in the new markup)', async () => {
    const w = await mountView()
    await openCreateUserDialog(w)
    const dialogText = w.findAll('.el-dialog-stub').map((d) => d.text()).join('\n')
    expect(dialogText.length).toBeGreaterThan(0)
    expect(dialogText).not.toMatch(/[\u4e00-\u9fff]/)
    // 入口按钮在 Users Tab 头部（对话框之外），也走 i18n
    const createBtn = w.findAll('button').find((b) => b.text().includes('CREATE_USER_BTN'))
    expect(createBtn).toBeTruthy()
    w.unmount()
  })
})
