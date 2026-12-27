// TenantDashboardView.test.ts — 租户看板降级态契约：degradedHint 计算、非阻塞蓝色 info 横幅、
// 横幅位于 alert-danger 之前。
// L518（§7-3 同族面方案 0）收口：原 7 条整份 .vue 源码断言（degradedHint computed 正则、
// info banner 模板串、源码 indexOf 先后顺序）全部转运行时：mock api/store/i18n/router 后 mount
// 视图（shallow 桩化子组件），断言 DOM 上横幅的存在、文案、data-testid、role 与先后顺序。
import { mount, flushPromises } from '@vue/test-utils'
import { createI18n } from 'vue-i18n'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { readFile } from 'node:fs/promises'
import { resolve } from 'node:path'
import TenantDashboardView from './TenantDashboardView.vue'

const api = vi.hoisted(() => ({
  getMaasUsageSummary: vi.fn(),
  getMaasWallet: vi.fn(),
  getMaasUsageRequests: vi.fn(),
}))

vi.mock('../api', () => ({
  getMaasUsageSummary: api.getMaasUsageSummary,
  getMaasWallet: api.getMaasWallet,
  getMaasUsageRequests: api.getMaasUsageRequests,
}))
vi.mock('../store', () => ({ getCurrentTenantId: () => 'default' }))
vi.mock('vue-router', () => ({
  useRouter: () => ({ push: vi.fn() }),
  RouterLink: { template: '<a><slot /></a>' },
}))
// i18n index 与 errorSurface 隔离：避免真实 i18n 模块在 jsdom 里读 localStorage
vi.mock('../i18n', () => ({ localeRef: { value: 'zh-CN' } }))
vi.mock('../i18n/errorSurface', () => ({
  surfaceError: (e: unknown, opts?: { key?: string }) => `${opts?.key ?? 'error'}: ${(e as Error)?.message ?? ''}`,
}))
vi.mock('../i18n/useFormat', () => ({ fmtDateShort: () => '01/01' }))
vi.mock('../composables/liveStreamPreferences', () => ({
  dashboardPreferenceStorageKey: (k: string) => `llm:${k}`,
}))
vi.mock('../utils/openRequestDetailPage', () => ({ openRequestDetailPage: vi.fn() }))

const i18n = createI18n({
  legacy: false,
  locale: 'zh-CN',
  missingWarn: false,
  fallbackWarn: false,
  messages: {
    'zh-CN': {
      tenants: {
        dashboard: {
          title: '租户看板',
          tenantLabel: '租户 {id}',
          degradedFallback: '数据视图降级：{view}',
          degradedViewLabel: '降级视图：{view}',
          range: { today: '今日', last7d: '近 7 天', last30d: '近 30 天' },
          refresh: '刷新',
        },
      },
      dashboard: { tabs: { liveStream: '实时流', sessionStats: '会话统计' } },
      common: { button: { retry: '重试' } },
    },
  },
})

function summaryFixture(overrides: Record<string, unknown> = {}) {
  return {
    degraded: false,
    by_model: [],
    trend: [],
    total_requests: 0,
    success_count: 0,
    avg_latency_ms: 0,
    unique_models: 0,
    ...overrides,
  }
}

function mountView() {
  return mount(TenantDashboardView, {
    shallow: true,
    global: { plugins: [i18n] },
  })
}

describe('tenant dashboard degraded-mode contract', () => {
  beforeEach(() => {
    api.getMaasUsageSummary.mockReset()
    api.getMaasWallet.mockReset()
    api.getMaasUsageRequests.mockReset()
    api.getMaasWallet.mockResolvedValue({})
  })

  it('exposes degraded markers via MaasUsageSummary type', async () => {
    const maasTs = await readFile(
      resolve(process.cwd(), 'web/src/api/maas.ts'),
      'utf8',
    ).catch(() => readFile(resolve(process.cwd(), 'src/api/maas.ts'), 'utf8'))
    expect(maasTs).toContain('export interface MaasUsageSummary')
    expect(maasTs).toMatch(/MaasUsageSummary[\s\S]*?degraded\?:\s*boolean/)
    expect(maasTs).toMatch(/MaasUsageSummary[\s\S]*?missing_view\?:\s*string/)
    expect(maasTs).toMatch(/MaasUsageSummary[\s\S]*?hint\?:\s*string/)
  })

  it('computes degradedHint from summary.degraded（hint 优先，缺失回退 missing_view）', async () => {
    api.getMaasUsageSummary.mockResolvedValue(
      summaryFixture({ degraded: true, hint: '数据视图暂不可用', missing_view: 'usage' }),
    )
    const w = mountView()
    await flushPromises()
    const hint = w.find('[data-testid="tenant-dashboard-degraded-hint"]')
    expect(hint.exists()).toBe(true)
    expect(hint.text()).toContain('数据视图暂不可用')
    expect(hint.find('.alert-meta').text()).toContain('降级视图：usage')
    w.unmount()

    // hint 缺失时回退 degradedFallback（missing_view）
    api.getMaasUsageSummary.mockResolvedValue(
      summaryFixture({ degraded: true, missing_view: 'overview' }),
    )
    const w2 = mountView()
    await flushPromises()
    expect(w2.find('[data-testid="tenant-dashboard-degraded-hint"]').text()).toContain('数据视图降级：overview')
    w2.unmount()

    // 非降级不出横幅
    api.getMaasUsageSummary.mockResolvedValue(summaryFixture({ degraded: false }))
    const w3 = mountView()
    await flushPromises()
    expect(w3.find('[data-testid="tenant-dashboard-degraded-hint"]').exists()).toBe(false)
    w3.unmount()
  })

  it('renders the degraded hint as a non-blocking info banner', async () => {
    api.getMaasUsageSummary.mockResolvedValue(
      summaryFixture({ degraded: true, hint: '数据视图暂不可用', missing_view: 'usage' }),
    )
    const w = mountView()
    await flushPromises()
    const banner = w.find('.alert.alert-info')
    expect(banner.exists()).toBe(true)
    expect(banner.attributes('role')).toBe('status')
    expect(banner.attributes('data-testid')).toBe('tenant-dashboard-degraded-hint')
    expect(banner.find('.alert-meta').exists()).toBe(true)
    w.unmount()
  })

  it('places the degraded banner BEFORE the alert-danger so the layout stays intact', async () => {
    api.getMaasUsageSummary.mockResolvedValue(
      summaryFixture({ degraded: true, hint: '数据视图暂不可用', missing_view: 'usage' }),
    )
    const w = mountView()
    await flushPromises()
    // 刷新触发一次失败加载：error 置位而 summary 仍保留 ⇒ info 与 danger 同屏可比先后
    api.getMaasUsageSummary.mockRejectedValue(new Error('boom'))
    await w.find('.btn-refresh').trigger('click')
    await flushPromises()
    expect(w.find('.alert.alert-info').exists()).toBe(true)
    expect(w.find('.alert.alert-danger').exists()).toBe(true)
    const alerts = w.findAll('.alert')
    const infoIdx = alerts.findIndex((el) => el.classes().includes('alert-info'))
    const dangerIdx = alerts.findIndex((el) => el.classes().includes('alert-danger'))
    expect(infoIdx).toBeGreaterThan(-1)
    expect(dangerIdx).toBeGreaterThan(-1)
    expect(infoIdx).toBeLessThan(dangerIdx)
    w.unmount()
  })
})
