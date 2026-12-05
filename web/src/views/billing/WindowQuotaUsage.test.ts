import { describe, it, expect, beforeEach, vi } from 'vitest'
import { mount, flushPromises } from '@vue/test-utils'
import WindowQuotaUsage from './WindowQuotaUsage.vue'
import * as windowQuotaApi from '../../api/windowQuota'
import { createI18n } from 'vue-i18n'

// Mock i18n
const i18n = createI18n({
  legacy: false,
  locale: 'en-US',
  messages: {
    'en-US': {
      windowQuota: {
        title: 'Window Quota Management',
        window: {
          fiveHour: '5-Hour Window',
   weekly: 'Weekly Window',
   monthly: 'Monthly Window',
        },
        label: {
   limitCredits: 'Credit Limit',
   overagePolicy: 'Overage Policy',
   used: 'Used',
          period: 'Period',
        },
        chart: {
   utilization: 'Utilization',
          period: 'Period',
   timeRemaining: 'Time Remaining',
 },
        unit: {
   credits: 'credits',
        },
        text: {
   unlimited: 'Unlimited',
        },
        policy: {
   bill: 'Bill',
   warn: 'Warn',
          block: 'Block',
 },
        button: {
          reset: 'Refresh',
        },
        error: {
   invalidPolicy: 'Invalid policy',
          saveFailed: 'Failed to save',
   notTokenPlanMode: 'Not in token_plan mode',
 },
        note: {
   configApplies: 'Configuration note',
 },
      },
    },
  },
})

// Mock useRoute
vi.mock('vue-router', () => ({
  useRoute: () => ({
    query: { tenant: 'test-tenant-123' },
    params: {},
  }),
}))

// Mock window quota API
vi.mock('../../api/windowQuota', () => ({
  getWindowQuotaUsageSummary: vi.fn(),
  formatWindowName: vi.fn((window, t) => window),
  formatOveragePolicy: vi.fn((policy, t) => policy),
  hasWindowLimit: vi.fn((usage) => usage.limit > 0),
  isWindowNearLimit: vi.fn((usage) => usage.utilization >= 80),
  isWindowOverLimit: vi.fn((usage) => usage.used > usage.limit),
}))

describe('WindowQuotaUsage.vue', () => {
  beforeEach(() => {
    vi.clearAllMocks()
  })

  it('renders component with mock data', async () => {
    const mockSummary = {
      tenant_id: 'test-tenant-123',
      five_hour: {
        tenant_id: 'test-tenant-123',
 window: 'five_hour' as const,
        limit: 1000,
        used: 300,
        remaining: 700,
 utilization: 30,
        overage_policy: 'warn' as const,
        period_start: new Date().toISOString(),
        period_end: new Date(Date.now() + 5 * 60 * 60 * 1000).toISOString(),
      },
      weekly: {
        tenant_id: 'test-tenant-123',
        window: 'weekly'as const,
 limit: 5000,
  used: 2000,
  remaining: 3000,
 utilization: 40,
       overage_policy: 'warn' as const,
       period_start: new Date(Date.now() - 7 * 24 * 60 * 60 * 1000).toISOString(),
        period_end: new Date().toISOString(),
      },
      monthly: {
 tenant_id: 'test-tenant-123',
 window: 'monthly' as const,
 limit: 10000,
       used: 4000,
       remaining: 6000,
 utilization: 40,
        overage_policy: 'bill' as const,
        period_start: new Date(Date.now() - 30 * 24 * 60 * 60 * 1000).toISOString(),
 period_end: new Date(Date.now() + 10 * 24 * 60 * 60 * 1000).toISOString(),
      },
      fetched_at: new Date().toISOString(),
    }

    vi.mocked(windowQuotaApi.getWindowQuotaUsageSummary).mockResolvedValue(mockSummary)

    const wrapper = mount(WindowQuotaUsage, {
      global: {
        plugins: [i18n],
 stubs: {
   'el-card': { template: '<div class="el-card"><slot /><slot name="header" /></div>' },
   'el-button': { template: '<button><slot /></button>' },
   'el-skeleton': { template: '<div>Loading...</div>' },
   'el-row': { template: '<div class="el-row"><slot /></div>' },
   'el-col': { template: '<div class="el-col"><slot /></div>' },
          'el-tag': { template: '<span class="el-tag"><slot /></span>' },
          'el-statistic': {
     template: '<div class="el-statistic">{{ title }}: {{ value }}</div>',
     props: ['title', 'value'],
          },
          'el-progress': {
     template: '<div class="el-progress"></div>',
     props: ['percentage', 'status'],
          },
          'el-alert': { template: '<div class="el-alert"></div>' },
   'el-empty': { template: '<div>Empty</div>' },
        },
      },
    })

    await flushPromises()
    expect((wrapper.vm as any).usageSummary).toEqual(mockSummary)
    expect(wrapper.text()).toContain('Window Quota Management')
  })

  it('displays unlimited text when remaining is -1', async () => {
    const mockSummary = {
      tenant_id: 'test-tenant-123',
      five_hour: {
 tenant_id: 'test-tenant-123',
        window: 'five_hour' as const,
 limit: 0, // 0 means unlimited
        used: 0,
        remaining: -1, // -1 is the sentinel for unlimited
 utilization: 0,
 overage_policy: 'bill' as const,
 period_start: new Date().toISOString(),
 period_end: new Date(Date.now() + 5 * 60 * 60 * 1000).toISOString(),
      },
      fetched_at: new Date().toISOString(),
    }

    vi.mocked(windowQuotaApi.getWindowQuotaUsageSummary).mockResolvedValue(mockSummary)

    const wrapper = mount(WindowQuotaUsage, {
      global: {
        plugins: [i18n],
 stubs: {
   'el-card': { template: '<div><slot /><slot name="header" /></div>' },
          'el-button': { template: '<button><slot /></button>' },
   'el-skeleton': { template: '<div>Loading</div>' },
   'el-row': { template: '<div><slot /></div>' },
          'el-col': { template: '<div><slot /></div>' },
          'el-tag': { template: '<span><slot /></span>' },
   'el-statistic': {
            template: '<div>{{ title }}: {{ value }}</div>',
     props: ['title', 'value'],
   },
   'el-progress': { template: '<div></div>' },
   'el-alert': { template: '<div></div>' },
   'el-empty': { template: '<div>Empty</div>' },
        },
      },
    })

    await flushPromises()
    expect(wrapper.text()).toContain('Unlimited')
  })

  it('handles API fetch error gracefully', async () => {
    vi.mocked(windowQuotaApi.getWindowQuotaUsageSummary).mockRejectedValue(
      new Error('API error')
    )

    const wrapper = mount(WindowQuotaUsage, {
      global: {
 plugins: [i18n],
        stubs: {
          'el-card': { template: '<div><slot /><slot name="header" /></div>' },
          'el-button': { template: '<button><slot /></button>' },
   'el-skeleton': { template: '<div>Loading</div>' },
   'el-row': { template: '<div><slot /></div>' },
   'el-col': { template: '<div><slot /></div>' },
          'el-tag': { template: '<span><slot /></span>' },
   'el-statistic': {
     template: '<div>{{ title }}: {{ value }}</div>',
     props: ['title', 'value'],
          },
          'el-progress': { template: '<div></div>' },
          'el-alert': { template: '<div></div>' },
   'el-empty': { template: '<div>Empty</div>' },
 },
      },
    })

    await flushPromises()
    // Component should not crash on API error
    expect(wrapper.exists()).toBe(true)
  })

  it('formats chart data correctly', () => {
    const wrapper = mount(WindowQuotaUsage, {
      global: {
 plugins: [i18n],
        stubs: {
          'el-card': { template: '<div><slot /><slot name="header" /></div>' },
   'el-button': { template: '<button><slot /></button>' },
   'el-skeleton': { template: '<div>Loading</div>' },
          'el-row': { template: '<div><slot /></div>' },
   'el-col': { template: '<div><slot /></div>' },
   'el-tag': { template: '<span><slot /></span>' },
   'el-statistic': {
     template: '<div>{{ title }}: {{ value }}</div>',
     props: ['title', 'value'],
          },
          'el-progress': { template: '<div></div>' },
          'el-alert': { template: '<div></div>' },
   'el-empty': { template: '<div>Empty</div>' },
        },
      },
    })

    const trendData = [
      {
        timestamp: '2026-12-01T00:00:00Z',
        five_hour: 100,
 weekly: 500,
        monthly: 2000,
      },
      {
        timestamp: '2026-12-02T00:00:00Z',
        five_hour: 150,
        weekly: 600,
        monthly: 2500,
      },
    ]

    const formatted = (wrapper.vm as any).formatChartData(trendData)

    expect(formatted.dates).toHaveLength(2)
    expect(formatted.five_hour).toEqual([100, 150])
    expect(formatted.weekly).toEqual([500, 600])
    expect(formatted.monthly).toEqual([2000, 2500])
  })

  it('determines progress status correctly', () => {
    const wrapper = mount(WindowQuotaUsage, {
      global: {
        plugins: [i18n],
        stubs: {
   'el-card': { template: '<div><slot /><slot name="header" /></div>' },
   'el-button': { template: '<button><slot /></button>' },
          'el-skeleton': { template: '<div>Loading</div>' },
   'el-row': { template: '<div><slot /></div>' },
          'el-col': { template: '<div><slot /></div>' },
   'el-tag': { template: '<span><slot /></span>' },
          'el-statistic': {
     template: '<div>{{ title }}: {{ value }}</div>',
            props: ['title', 'value'],
   },
   'el-progress': { template: '<div></div>' },
   'el-alert': { template: '<div></div>' },
          'el-empty': { template: '<div>Empty</div>' },
        },
      },
    })

    const usageNormal = {
      limit: 1000,
      used: 300,
      utilization: 30,
    } as any

    const usageWarning = {
      limit: 1000,
      used: 850,
      utilization: 85,
    } as any

    const usageException = {
      limit: 1000,
      used: 1200,
      utilization: 120,
    } as any

    expect((wrapper.vm as any).getProgressStatus(usageNormal)).toBe('success')
    expect((wrapper.vm as any).getProgressStatus(usageWarning)).toBe('warning')
    expect((wrapper.vm as any).getProgressStatus(usageException)).toBe('exception')
  })
})
