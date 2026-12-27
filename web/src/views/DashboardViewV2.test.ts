import { describe, expect, it, vi, beforeEach } from 'vitest'
import { readFile } from 'node:fs/promises'
import { resolve } from 'node:path'
import { defineComponent, inject, nextTick, ref, type Ref } from 'vue'
import { mount } from '@vue/test-utils'
import { createI18n } from 'vue-i18n'
import DashboardView from './DashboardView.vue'
import DashboardViewV2 from './DashboardViewV2.vue'
import BoardPanel from '../components/board/BoardPanel.vue'
import type { DashboardTabId } from './DashboardView.vue'

// L519（§7-3 同族面方案 0）收口：本文件前 4 个 it 的 9 条整份源码断言（DashboardView 默认
// stream＋readStoredTab 2 条；DashboardViewV2 看板页签条件 3 条、实时流 v-if 2 条；
// BoardPanel 缺失 operational 注入 2 条）全部转运行时：mock 路由/store/api/板状态 composable，
// mount 视图并以注入探针/浅桩断言渲染条件；后续 5 个 it 的跨文件源码断言沿用原样。

const routeState = vi.hoisted(() => ({ query: {} as Record<string, string> }))
const routerMock = vi.hoisted(() => ({ push: vi.fn(), replace: vi.fn() }))
const liveStreamSpy = vi.hoisted(() => vi.fn())

vi.mock('vue-router', () => ({
  useRoute: () => routeState,
  useRouter: () => routerMock,
  RouterLink: { template: '<a><slot /></a>' },
}))
vi.mock('../store', () => ({
  isDefaultTenant: () => true,
  isSuperAdmin: () => false,
  getCurrentTenantId: () => 'default',
  store: { jwtToken: null, userInfo: { id: 'u1' } },
}))
vi.mock('../api', () => ({
  getUsageByModel: vi.fn(async () => ({ degraded: false, items: [] })),
  getHotApiKeys: vi.fn(async () => ({ degraded: false, items: [] })),
}))
vi.mock('../composables/liveStreamPreferences', () => ({
  dashboardPreferenceStorageKey: (suffix: string) => `dash-pref:${suffix}`,
}))
vi.mock('../composables/useDashboardBoard', async () => {
  const { ref } = await import('vue')
  return {
    useDashboardBoard: () => ({
      board: ref(null),
      operational: ref(null),
      days: ref(1),
      timeRange: ref({ preset: 'today', days: 1 }),
      includeProbes: ref(false),
      loading: ref(false),
      error: ref(null),
      load: vi.fn(async () => {}),
      startAutoRefresh: vi.fn(async () => {}),
      stopAutoRefresh: vi.fn(),
      setTimeRange: vi.fn(),
      setIncludeProbes: vi.fn(),
    }),
  }
})
vi.mock('../utils/openRequestDetailPage', () => ({ openRequestDetailPage: vi.fn() }))
vi.mock('../composables/useLiveStream', () => ({ useLiveStream: liveStreamSpy }))

async function readViewSource(filename: string): Promise<string> {
  const candidates = [
    resolve(process.cwd(), 'web/src/views', filename),
    resolve(process.cwd(), 'src/views', filename),
  ]
  for (const path of candidates) {
    try {
      return await readFile(path, 'utf8')
    } catch {
      /* try next */
    }
  }
  throw new Error(`${filename} not found in candidate paths`)
}

const i18n = createI18n({
  legacy: false,
  locale: 'zh-CN',
  missingWarn: false,
  fallbackWarn: false,
  messages: {
    'zh-CN': {
      dashboard: {
        title: '仪表盘',
        tenantLabel: { default: '默认租户', super: '默认租户', tenant: '租户 {tenantId}' },
        tabs: { board: '看板', liveStream: '实时流', sessionStats: '会话统计', selfcheck: '系统监测' },
        v2: {
          refreshData: '刷新数据',
          retry: '重试',
          reloadAria: '重新加载',
          quickApiKey: 'API Key',
          quickApiKeyTitle: 'API Key',
          quickModels: '模型',
          quickModelsTitle: '模型',
        },
      },
      pageHelp: { button: { standards: '统计标准' } },
    },
  },
})

function mountV2(activeTab: Ref<DashboardTabId>) {
  return mount(DashboardViewV2, {
    shallow: true,
    global: {
      plugins: [i18n],
      provide: {
        dashboardBoard: {
          board: ref(null),
          days: ref(1),
          loading: ref(false),
          error: ref(null),
          load: vi.fn(async () => {}),
        },
        dashboardDrawer: {
          models: ref([]),
          hotKeys: ref([]),
          drawerLoading: ref(false),
          drawerDegraded: ref(''),
          loadDrawerData: vi.fn(async () => {}),
        },
        dashboardTab: { activeTab, switchTab: vi.fn() },
        dashboardActions: { refreshBoard: vi.fn(async () => {}) },
      },
      stubs: { RouterLink: { template: '<a><slot /></a>' } },
    },
  })
}

function mountDashboardWithProbe() {
  const ProbeV2 = defineComponent({
    name: 'DashboardViewV2',
    setup() {
      const dashboardTab = inject<{ activeTab: Ref<string> }>('dashboardTab')
      const activeTab = dashboardTab?.activeTab
      return { activeTab }
    },
    template: '<div class="probe-dashboard-tab">{{ activeTab ?? "MISSING" }}</div>',
  })
  return mount(DashboardView, {
    global: {
      stubs: { DashboardViewV2: ProbeV2, TenantDashboardView: true },
    },
  })
}

describe('dashboard board tab contract', () => {
  beforeEach(() => {
    routeState.query = {}
    localStorage.removeItem('dash-pref:default-tab')
    localStorage.removeItem('dashboard_active_tab')
    vi.mocked(liveStreamSpy).mockClear()
  })

  it('defaults to stream tab in DashboardView', async () => {
    const w = mountDashboardWithProbe()
    await nextTick()
    expect(w.find('.probe-dashboard-tab').text()).toBe('stream')
    expect(liveStreamSpy).not.toHaveBeenCalled()
    w.unmount()

    // 没有 query.tab 时回读持久化默认页签（readStoredTab）
    localStorage.setItem('dash-pref:default-tab', 'board')
    const w2 = mountDashboardWithProbe()
    await nextTick()
    expect(w2.find('.probe-dashboard-tab').text()).toBe('board')
    w2.unmount()
  })

  it('renders BoardPanel only on board tab', async () => {
    const activeTab = ref<DashboardTabId>('stream')
    const w = mountV2(activeTab)
    expect(w.find('board-panel-stub').exists()).toBe(false)
    expect(w.find('.stats-section').exists()).toBe(false)

    activeTab.value = 'board'
    await nextTick()
    expect(w.find('board-panel-stub').exists()).toBe(true)
    expect(w.find('.stats-section').exists()).toBe(false)

    activeTab.value = 'stats'
    await nextTick()
    expect(w.find('board-panel-stub').exists()).toBe(false)
    expect(w.find('.stats-section').exists()).toBe(false)
    w.unmount()
  })

  it('loads SSE only when stream tab is mounted via v-if', async () => {
    const activeTab = ref<DashboardTabId>('stream')
    const w = mountV2(activeTab)
    expect(w.find('live-request-stream-v2-stub').exists()).toBe(true)

    activeTab.value = 'board'
    await nextTick()
    expect(w.find('live-request-stream-v2-stub').exists()).toBe(false)

    activeTab.value = 'stream'
    await nextTick()
    expect(w.find('live-request-stream-v2-stub').exists()).toBe(true)
    w.unmount()

    // DashboardView 自身不订阅 SSE（useLiveStream 只在 V2 的 LiveRequestStreamV2 内）
    vi.mocked(liveStreamSpy).mockClear()
    const dashW = mount(DashboardView, {
      global: {
        stubs: {
          DashboardViewV2: defineComponent({ name: 'DashboardViewV2', template: '<div class="probe-v2" />' }),
          TenantDashboardView: true,
        },
      },
    })
    await nextTick()
    expect(liveStreamSpy).not.toHaveBeenCalled()
    dashW.unmount()
  })

  it('board panel tolerates missing operational inject', () => {
    const BoardOpsBarStub = defineComponent({
      name: 'BoardOpsBar',
      props: ['operational'],
      template: '<div class="board-ops-bar-stub" />',
    })
    const w = mount(BoardPanel, {
      global: {
        plugins: [i18n],
        provide: {
          dashboardBoard: {
            board: ref(null),
            days: ref(1),
            timeRange: ref({ preset: 'today', days: 1 }),
            loading: ref(false),
            load: vi.fn(async () => {}),
            setTimeRange: vi.fn(),
            startAutoRefresh: vi.fn(async () => {}),
          },
        },
        stubs: {
          BoardFilterBar: { template: '<div class="filter-bar-stub"><slot name="ops" /><slot name="help" /></div>' },
          BoardOpsBar: BoardOpsBarStub,
          BoardHeroRow: true,
          BoardMiniRow: true,
          BoardProviderSection: true,
          BoardModelDist: true,
          BoardUsageTrendSection: true,
          BoardDistGrid: true,
          PageHelpDrawer: true,
        },
      },
    })
    const ops = w.findComponent({ name: 'BoardOpsBar' })
    expect(ops.exists()).toBe(true)
    expect(ops.props('operational')).toBeNull()
    w.unmount()
  })

  it('reuses one detail drawer without loading provider statistics', async () => {
    const [logs, drawerShell, unified] = await Promise.all([
      readViewSource('RequestLogsView.vue'),
      readFile(
        resolve(process.cwd(), 'web/src/components/RequestLogDrawer.vue'),
        'utf8',
      ).catch(() => readFile(resolve(process.cwd(), 'src/components/RequestLogDrawer.vue'), 'utf8')),
      readFile(
        resolve(process.cwd(), 'web/src/components/detail/UnifiedRequestSessionDrawer.vue'),
        'utf8',
      ).catch(() => readFile(resolve(process.cwd(), 'src/components/detail/UnifiedRequestSessionDrawer.vue'), 'utf8')),
    ])

    expect(logs).toContain('<RequestLogDrawer')
    expect(logs).not.toContain('getRequestLogDetail')
    expect(drawerShell).toContain('UnifiedRequestSessionDrawer')
    // 2026-09-05 (F2-#5): the drawer migrated its loading logic to the shared
    // useRequestDetailLoader composable (per-request cache + seq guards), so
    // the contract is now "uses the shared loader" rather than importing the
    // raw endpoints itself.
    expect(unified).toContain('useRequestDetailLoader')
    expect(unified).not.toContain('getProviderRequestStats')
    expect(unified).not.toContain('providerStats')
  })

  it('delegates drawer shell to UnifiedRequestSessionDrawer', async () => {
    const drawer = await readFile(
      resolve(process.cwd(), 'web/src/components/RequestLogDrawer.vue'),
      'utf8',
    ).catch(() => readFile(resolve(process.cwd(), 'src/components/RequestLogDrawer.vue'), 'utf8'))

    expect(drawer).toContain('UnifiedRequestSessionDrawer')
    expect(drawer).toContain(':request-id="requestId"')
  })

  it('opens request details via the request log drawer from live stream and request logs', async () => {
    // DashboardViewLegacy.vue was removed (P2-7 dead code, 2026-09-01):
    // V2 实时流点击走 <RequestLogDrawer>，drawer header 提供「打开全页」按钮
    // 接入全屏详情页（openRequestDetailPage）；请求日志列表直接跳全屏详情。
    const [v2, logs, unified] = await Promise.all([
      readViewSource('DashboardViewV2.vue'),
      readViewSource('RequestLogsView.vue'),
      readFile(
        resolve(process.cwd(), 'web/src/components/detail/UnifiedRequestSessionDrawer.vue'),
        'utf8',
      ).catch(() => readFile(resolve(process.cwd(), 'src/components/detail/UnifiedRequestSessionDrawer.vue'), 'utf8')),
    ])

    expect(v2).toContain('<RequestLogDrawer')
    expect(v2).toContain('@open-request="openDrawerRequestFullscreen"')
    expect(v2).not.toContain('/admin/request-trace')
    expect(unified).toContain('openRequestDetailPage(')
    expect(unified).toContain('打开全页')
    // 请求日志列表同样新开全屏详情；抽屉可保留兼容其它入口，但列表点击不再写 activeRequestId。
    expect(logs).toContain('openRequestDetailPage(requestId')
    expect(logs).not.toContain('<RequestTraceModal')
    expect(logs).not.toContain('/admin/request-trace')
  })

  it('stats tab shows overview panel before drilldown and uses KPI row', async () => {
    const v2 = await readViewSource('DashboardViewV2.vue')
    const statsPanel = await readFile(
      resolve(process.cwd(), 'web/src/components/SessionStatsPanel.vue'),
      'utf8',
    ).catch(() => readFile(resolve(process.cwd(), 'src/components/SessionStatsPanel.vue'), 'utf8'))

    const statsIdx = v2.indexOf('SessionStatsPanel')
    const drillIdx = v2.indexOf('SessionDrilldownPanel')
    expect(statsIdx).toBeGreaterThan(-1)
    expect(drillIdx).toBeGreaterThan(-1)
    expect(statsIdx).toBeLessThan(drillIdx)

    expect(statsPanel).toContain('DashboardStatsRow')
    expect(statsPanel).toContain('cost_stats')
    expect(statsPanel).toContain('compliance_stats')
    expect(statsPanel).toContain('model_usage')
  })

  it('opens request details from queue journey, node drawer, and stats drilldown', async () => {
    const [journey, nodeActions, drill] = await Promise.all([
      readFile(resolve(process.cwd(), 'web/src/components/RequestJourneyQueues.vue'), 'utf8').catch(() =>
        readFile(resolve(process.cwd(), 'src/components/RequestJourneyQueues.vue'), 'utf8')),
      readFile(resolve(process.cwd(), 'web/src/composables/useNodeDetailDrawerActions.ts'), 'utf8').catch(() =>
        readFile(resolve(process.cwd(), 'src/composables/useNodeDetailDrawerActions.ts'), 'utf8')),
      readFile(resolve(process.cwd(), 'web/src/components/session/SessionDrilldownPanel.vue'), 'utf8').catch(() =>
        readFile(resolve(process.cwd(), 'src/components/session/SessionDrilldownPanel.vue'), 'utf8')),
    ])
    expect(journey).toContain('openRequestDetailPage(requestId')
    expect(nodeActions).toContain('openRequestDetailPage(rid')
    expect(drill).toContain('openRequestDetailPage(payload.requestId')
    expect(drill).toContain('@open-request="openRequest"')
  })

})
