// useAppNav.test.ts — 静态菜单 + 角色过滤 + 运维中心远端菜单合并（mock）。
import { mount } from '@vue/test-utils'
import { createI18n } from 'vue-i18n'
import { createRouter, createMemoryHistory } from 'vue-router'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { navDrawerOpen, useAppNav, _resetUseAppNavForTests } from './useAppNav'
import { _resetIaPreviewForTests, setIaPreview } from './useIaPreview'

// 角色开关（可按用例切换）
const roleState = vi.hoisted(() => ({
  superAdmin: true,
  platformOps: true,
  providerConsole: true,
  tenantAdmin: false,
  orgAdmin: false,
}))
vi.mock('../store', () => ({
  isSuperAdmin: () => roleState.superAdmin,
  isTenantAdmin: () => roleState.tenantAdmin,
  isOrgAdmin: () => roleState.orgAdmin,
  isPlatformOpsView: () => roleState.platformOps,
  isProviderConsoleView: () => roleState.providerConsole,
}))

// 运维中心远端菜单（null = 未覆盖走本地；数组 = mergeRemoteOps 接管）
const opsState = vi.hoisted(() => ({
  remote: null as unknown,
  /** 中心节点（maintain 可达）开关；与 showOpsPlatform / isCoreNode 对齐 */
  showOps: false,
}))
vi.mock('../config/edition', async (importOriginal) => {
  const actual = await importOriginal<typeof import('../config/edition')>()
  return {
    ...actual,
    resolveOpsMenu: async () => opsState.remote as never,
    showOpsPlatform: () => opsState.showOps,
    isCoreNode: () => opsState.showOps,
    probeMaintainAvailable: async () => opsState.showOps,
  }
})

// 插件菜单固定为空，避免测试内真实 fetch
vi.mock('@/api/plugins', () => ({
  fetchPluginNav: async () => [],
}))

const i18n = createI18n({
  legacy: false,
  locale: 'zh-CN',
  messages: { 'zh-CN': { nav: { mainAria: '主导航', item: { activateAction: '激活' } } } },
})

const Host = {
  template: '<div />',
  setup() {
    const nav = useAppNav()
    return { nav }
  },
}

const router = createRouter({
  history: createMemoryHistory(),
  routes: [{ path: '/:pathMatch(.*)*', component: Host }],
})

function mountNav() {
  return mount(Host, { global: { plugins: [i18n, router] } })
}

describe('useAppNav', () => {
  beforeEach(() => {
    roleState.superAdmin = true
    roleState.platformOps = true
    roleState.providerConsole = true
    roleState.tenantAdmin = false
    roleState.orgAdmin = false
    opsState.remote = null
    opsState.showOps = false
    _resetUseAppNavForTests()
    _resetIaPreviewForTests()
    window.history.replaceState({}, '', '/')
  })

  afterEach(() => {
    _resetUseAppNavForTests()
    _resetIaPreviewForTests()
    window.history.replaceState({}, '', '/')
  })

  it('默认投影为新 IA（next）：超管/运维视图包含 next 分组并过滤 tenantOnly 与管理屏障', () => {
    const w = mountNav()
    const nav = w.vm.nav as ReturnType<typeof useAppNav>
    const groups = nav.navGroups.value
    const ids = groups.map((g) => g.id)
    // 新 IA 分组（默认入口，无需 ?ia=next）
    for (const id of ['overview', 'access', 'models-providers', 'identity', 'reliability', 'security', 'commerce', 'system', 'help']) {
      expect(ids, id).toContain(id)
    }
    expect(ids).not.toContain('operations') // 旧 IA 分组不再默认出现
    expect(ids).not.toContain('tenant-users')
    // tenantOnly 条目对平台视图过滤（/tenant/models 在 next 的 models-providers 组）
    const modelsProviders = groups.find((g) => g.id === 'models-providers')!
    expect(modelsProviders.items.map(({ item }) => item.path)).not.toContain('/tenant/models')
    expect(modelsProviders.items.map(({ item }) => item.path)).toContain('/models')
    // 本地 opsplatform 组带 opsPlatform 标记：维护服务未探测可达时隐藏
    expect(ids).not.toContain('opsplatform')
    expect(ids).not.toContain('extensions')
  })

  it('租户门户（默认 next）：仅可见租户/用户面条目，super 与 management 项被过滤', () => {
    roleState.superAdmin = false
    roleState.platformOps = false
    roleState.providerConsole = false
    const w = mountNav()
    const nav = w.vm.nav as ReturnType<typeof useAppNav>
    const ids = nav.navGroups.value.map((g) => g.id)
    // 新 IA 把 tenantOnly 项拆到 models-providers / usage-billing
    const usageBilling = nav.navGroups.value.find((g) => g.id === 'usage-billing')
    expect(usageBilling).toBeTruthy()
    // ★ 2026-11-27：/tenant/pricing 挂 navHidden；/my/usage 也挂隐藏清单；
    //   /admin/usage-trends 为 userFacing ⇒ 仍可见。
    expect(usageBilling!.items.map(({ item }) => item.path)).toEqual([
      '/tenant/usage', '/tenant/bills', '/tenant/account', '/admin/usage-trends',
    ])
    expect(ids).not.toContain('identity') // 全部需要 tenantAdmin/orgAdmin/super
    expect(ids).not.toContain('opsplatform')
    const access = nav.navGroups.value.find((g) => g.id === 'access')
    expect(access).toBeTruthy()
    // key-applications 为 super 项被过滤；/keys 等用户面入口保留。
    expect(access!.items.map(({ item }) => item.path)).toEqual([
      '/keys', '/examples', '/examples#auto-config', '/chat',
    ])
    // system 组仅剩未激活专属入口；管理项（system-config / proxy / modules 等）
    // 对租户门户隐藏。sanitize-rules 在 next 中归入 security 组且无角色门。
    const system = nav.navGroups.value.find((g) => g.id === 'system')
    expect(system).toBeTruthy()
    expect(system!.items.map(({ item }) => item.path)).not.toContain('/admin/system-config')
    expect(system!.items.map(({ item }) => item.path)).not.toContain('/admin/proxy')
    const security = nav.navGroups.value.find((g) => g.id === 'security')
    expect(security).toBeTruthy()
    const securityPaths = security!.items.map(({ item }) => item.path)
    expect(securityPaths).toContain('/admin/sanitize-rules')
    expect(securityPaths).not.toContain('/model-integrity')
  })

  it('tenant_admin / org_admin：identity 组按管理级别开放（next 默认投影）', () => {
    roleState.superAdmin = false
    roleState.platformOps = false
    roleState.providerConsole = false
    roleState.tenantAdmin = true
    roleState.orgAdmin = false
    const w = mountNav()
    const nav = w.vm.nav as ReturnType<typeof useAppNav>
    const identity = nav.navGroups.value.find((g) => g.id === 'identity')
    expect(identity).toBeTruthy()
    expect(identity!.items.map(({ item }) => item.path)).toEqual(['/tenants', '/orgs', '/users'])

    roleState.tenantAdmin = false
    roleState.orgAdmin = true
    const w2 = mountNav()
    const nav2 = w2.vm.nav as ReturnType<typeof useAppNav>
    const identity2 = nav2.navGroups.value.find((g) => g.id === 'identity')
    expect(identity2).toBeTruthy()
    expect(identity2!.items.map(({ item }) => item.path)).toEqual(['/orgs', '/users'])
  })

  it('显式回退旧 IA（?ia=current）仍使用 NAV_GROUPS：租户门户看到 operations 与密钥入口', () => {
    setIaPreview('current')
    roleState.superAdmin = false
    roleState.platformOps = false
    roleState.providerConsole = false
    const w = mountNav()
    const nav = w.vm.nav as ReturnType<typeof useAppNav>
    expect(nav.isNextIa.value).toBe(false)
    const ids = nav.navGroups.value.map((g) => g.id)
    expect(ids).toContain('operations')
    const operations = nav.navGroups.value.find((g) => g.id === 'operations')
    expect(operations!.items.map(({ item }) => item.path)).toEqual([
      '/tenant/models', '/tenant/usage', '/tenant/bills', '/tenant/account',
    ])
    expect(ids).not.toContain('opsplatform')
    const tenantUsers = nav.navGroups.value.find((g) => g.id === 'tenant-users')
    expect(tenantUsers).toBeTruthy()
    expect(tenantUsers!.items.map(({ item }) => item.path)).toEqual(['/keys'])
  })

  it('远端运维菜单合并：本地 opsplatform 组被远端条目替换', async () => {
    opsState.showOps = true
    opsState.remote = [
      {
        id: 'opsplatform',
        label: '运维中心(远端)',
        items: [
          {
            path: '/maintain/ops/remote-only',
            label: '远端专属',
            labelKey: undefined,
            icon: '🛰️',
            super: false,
            hide_for_tenant: false,
            external: true,
          },
        ],
      },
    ]
    const w = mountNav()
    // resolveOpsMenu 是异步覆盖：composable 启动后台加载，等待微任务刷新
    await new Promise((r) => setTimeout(r, 0))
    const nav = w.vm.nav as ReturnType<typeof useAppNav>
    const ops = nav.navGroups.value.find((g) => g.id === 'opsplatform')
    expect(ops).toBeTruthy()
    expect(ops!.items.map(({ item }) => item.path)).toContain('/maintain/ops/remote-only')
  })

  // 2026-11-23 owner 指令：隐藏「运维中心」下的「赞助与捐赠」。
  // 线上实测远端运维菜单含该条目（path=/maintain/ops/donations）⇒ 合并时按路径剔除。
  it('远端运维菜单合并：捐赠条目被隐藏，其余远端条目保留（管理视角）', async () => {
    opsState.showOps = true
    opsState.remote = [
      {
        id: 'opsplatform',
        label: '运维中心(远端)',
        items: [
          {
            path: '/maintain/ops/donations',
            label: '赞助与捐赠',
            labelKey: undefined,
            icon: '💖',
            super: true,
            hide_for_tenant: true,
            external: true,
          },
          {
            path: '/maintain/ops/faults',
            label: '故障管理',
            labelKey: undefined,
            icon: '⚠️',
            super: true,
            hide_for_tenant: true,
            external: true,
          },
        ],
      },
    ]
    const w = mountNav()
    // resolveOpsMenu 是异步覆盖：composable 启动后台加载，等待微任务刷新
    await new Promise((r) => setTimeout(r, 0))
    const nav = w.vm.nav as ReturnType<typeof useAppNav>
    const ops = nav.navGroups.value.find((g) => g.id === 'opsplatform')
    expect(ops).toBeTruthy()
    const paths = ops!.items.map(({ item }) => item.path)
    expect(paths).not.toContain('/maintain/ops/donations')
    expect(paths).toContain('/maintain/ops/faults')
  })

  // ★ 2026-11-27 非管理员菜单重构轮（owner 指令「非管理员不需要运维中心」）：
  //   远端运维菜单是后台无凭据拉取的整组管理面 ⇒ 非管理视角（tenant_admin /
  //   user / 非 default 租户）必须**整组不合并**，不能只靠逐条路径隐藏。
  //   同轮口径收敛：管理视角 = isPlatformOps（super ∧ default 租户），
  //   tenant_admin（哪怕在 default 租户）也算被裁剪对象。
  
  it('边缘节点：maintain 不可达时远端菜单不融合（中心门控）', async () => {
    opsState.showOps = false
    opsState.remote = [
      {
        id: 'opsplatform',
        label: '运维中心(远端)',
        items: [
          { path: '/maintain/ops/releases', label: '发版中心', labelKey: undefined, icon: '🚀', super: true, hide_for_tenant: true, external: true },
        ],
      },
    ]
    const w = mountNav()
    await new Promise((r) => setTimeout(r, 0))
    const nav = w.vm.nav as ReturnType<typeof useAppNav>
    expect(nav.navGroups.value.map((g) => g.id)).not.toContain('opsplatform')
  })

  it('中心节点：远端菜单融合后保留本地 VibeCoding，并含发版中心', async () => {
    opsState.showOps = true
    opsState.remote = [
      {
        id: 'opsplatform',
        label: '运维中心(远端)',
        items: [
          { path: '/maintain/ops/overview', label: '运维总览', labelKey: undefined, icon: '🧭', super: true, hide_for_tenant: true, external: true },
          { path: '/maintain/ops/releases', label: '发版中心', labelKey: undefined, icon: '🚀', super: true, hide_for_tenant: true, external: true },
        ],
      },
    ]
    const w = mountNav()
    await new Promise((r) => setTimeout(r, 0))
    const nav = w.vm.nav as ReturnType<typeof useAppNav>
    const ops = nav.navGroups.value.find((g) => g.id === 'opsplatform')
    expect(ops).toBeTruthy()
    const paths = ops!.items.map(({ item }) => item.path)
    expect(paths).toContain('/maintain/ops/releases')
    // 新 IA 把 /ops/vibecoding 归到 extensions 组（opsPlatform 门控仍保留）
    const extensions = nav.navGroups.value.find((g) => g.id === 'extensions')
    expect(extensions).toBeTruthy()
    expect(extensions!.items.map(({ item }) => item.path)).toContain('/ops/vibecoding')
  })

it('非管理视角：远端运维菜单整组不合并（tenant_admin 也不可见）', async () => {
    roleState.superAdmin = false
    roleState.platformOps = false
    roleState.providerConsole = false
    opsState.showOps = true
    opsState.remote = [
      {
        id: 'opsplatform',
        label: '运维中心(远端)',
        items: [
          { path: '/maintain/ops/faults', label: '故障管理', labelKey: undefined, icon: '⚠️', super: true, hide_for_tenant: true, external: true },
        ],
      },
    ]
    const w = mountNav()
    await new Promise((r) => setTimeout(r, 0))
    const nav = w.vm.nav as ReturnType<typeof useAppNav>
    // 远端组整组不合并 ⇒ 渲染面不含 opsplatform
    expect(nav.navGroups.value.map((g) => g.id)).not.toContain('opsplatform')
    // management 条目（凭据监控/自动路由闭环等）同轮对 tenant_admin 隐藏：
    // isManagementView = isPlatformOps，tenant_admin 不再是管理视角
    const reliability = nav.navGroups.value.find((g) => g.id === 'reliability')
    expect(reliability).toBeTruthy()
    expect(reliability!.items.map(({ item }) => item.path)).not.toContain('/routing-v2/credentials')
    expect(reliability!.items.map(({ item }) => item.path)).not.toContain('/routing-v2/auto-ops')
    expect(reliability!.items.map(({ item }) => item.path)).toContain('/routing-v2')
  })

  // ★ 2026-11-27：userFacing 穿透 —— /dashboard、/live 等条目对普通用户可见
  //   （旧角色闸 super/platformOps/hideForTenant 被 userFacing 压过；
  //   数据面由后端 requestStatsV2Scope 三档收窄）。
  //   注意：useAppNav 里顶层直链在 navPrimaryResolved（projected.direct），
  //   不进 navGroups 的任何分组（与 mergeNav 的 'primary' 组是两条链）。
  it('普通用户视角：总览与实时拓扑可见（userFacing 穿透旧角色闸）', () => {
    roleState.superAdmin = false
    roleState.platformOps = false
    roleState.providerConsole = false
    const w = mountNav()
    const nav = w.vm.nav as ReturnType<typeof useAppNav>
    const paths = nav.navPrimaryResolved.value.map(({ item }) => item.path)
    expect(paths).toContain('/dashboard')
    expect(paths).toContain('/live')
    // /live2 不带 userFacing ⇒ 平台运维专属，普通用户不可见
    expect(paths).not.toContain('/live2')
  })

  it('navDrawerOpen 为模块级共享开关：汉堡打开后任意消费方可读', () => {
    const w = mountNav()
    expect(navDrawerOpen.value).toBe(false)
    navDrawerOpen.value = true
    expect((w.vm.nav as ReturnType<typeof useAppNav>).isSuperAdmin.value).toBe(true)
    expect(navDrawerOpen.value).toBe(true)
    navDrawerOpen.value = false
  })
})
