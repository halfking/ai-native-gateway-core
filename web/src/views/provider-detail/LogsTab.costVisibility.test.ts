// LogsTab.costVisibility.test.ts —— 「请求列表看得到成本」这条能力的行为判据。
//
// ★ 这道测试钉什么（2026-11-30 成本可见性轮）：
//
// 用户诉求（原始口径）：「在请求列表里需要显示每个请求的成本及内部消耗的积分，
// 现在看不到每条请求的成本，并且还需要平均成本、p95 的成本，
// 并且能过滤成本在最高的 5% 的请求量」。
//
// ⇒ 四条可观测行为：
//   1. 统计条给出**平均成本**与 **P95 成本**（且与计价覆盖率并排）。
//   2. 「只看成本最高的 N%」真的把 cost_top_pct 传到 API（过滤在**后端**算）。
//   3. **未计价**（cost_usd = null）显示成「未计价」，**不是** $0.0000。
//   4. 行级返回**积分**与**缓存**两列。
//
// ★ 第 3 条是本轮最要紧的一条：把「未计价」渲染成 $0.0000 ⇒
//   一条**没有价格**的供应商会被读成「这一周成本是 $0」⇒ 一盏永远亮着的绿灯。
//
// ★ 负控（变异）：把 fmtCost 的 null 分支改回 '$0.0000' ⇒ 本条当场红。
import { flushPromises, mount } from '@vue/test-utils'
import { createI18n } from 'vue-i18n'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import LogsTab from './LogsTab.vue'
import { _resetForTests } from '../../composables/useWindowClass'
import { _resetDataViewModeForTests } from '../../composables/useDataViewMode'

const { calls, ctrl, mockApi } = vi.hoisted(() => {
  const calls: Array<Record<string, unknown>> = []
  const ctrl = { calls }
  const items = [
    {
      ts: '2026-10-04T01:00:00.000Z',
      request_id: 'req-1',
      credential_id: 7,
      client_model: 'claude-sonnet-5-5',
      outbound_model: 'claude-sonnet-5-5',
      success: true,
      error_kind: null,
      prompt_tokens: 100,
      completion_tokens: 10,
      total_tokens: 110,
      cost_usd: 0.25,
      latency_ms: 501,
      cache_read_tokens: 7,
      cache_write_tokens: 3,
      credits_charged: 11,
      usage_source: 'llm',
    },
    {
      ts: '2026-10-04T00:00:00.000Z',
      request_id: 'req-2',
      credential_id: 7,
      client_model: 'claude-sonnet-5-5',
      outbound_model: 'claude-sonnet-5-5',
      success: true,
      error_kind: null,
      prompt_tokens: 200,
      completion_tokens: 20,
      total_tokens: 220,
      // ★ 未计价：没有可用价格 ⇒ 必须是 null（不是 0）
      cost_usd: null,
      latency_ms: 502,
      cache_read_tokens: 0,
      cache_write_tokens: 0,
      credits_charged: null,
      usage_source: 'llm',
    },
  ]
  const stats = {
    requests: 2,
    priced_requests: 1,
    // ★ 三段口径：有价 1 ＋ 零值 0 ＋ 未计价 1 ＝ 总行数 2
    zero_cost_requests: 0,
    unpriced_requests: 1,
    total_cost_usd: 0.25,
    avg_cost_usd: 0.25,
    p50_cost_usd: 0.25,
    p95_cost_usd: 0.25,
    max_cost_usd: 0.25,
    credited_requests: 1,
    total_credits: 11,
    avg_credits: 11,
    cache_read_tokens: 7,
    cache_write_tokens: 3,
  }
  const mockApi = () => ({
    getProviderLogs: vi.fn(async (_id: number, body: Record<string, unknown> = {}) => {
      calls.push(body)
      return {
        items,
        total: items.length,
        page: Number(body.page ?? 1),
        page_size: Number(body.page_size ?? 50),
        stats,
        cost_top_pct: Number(body.cost_top_pct ?? 0),
        cost_threshold_usd: body.cost_top_pct ? 0.25 : null,
      }
    }),
    getProviderCredentials: vi.fn(async () => [{ id: 7, label: 'key-a' }]),
  })
  return { calls, ctrl, mockApi }
})

vi.mock('../../api', () => mockApi())

const i18n = createI18n({
  legacy: false,
  locale: 'zh-CN',
  messages: {
    'zh-CN': {
      providerDetail: {
        logs: {
          filterHintTitle: '提示', filterTitle: '筛选', hoursLabel: '时间',
          hours1: '1 小时', hours6: '6 小时', hours24: '24 小时', hours168: '7 天',
          modelPlaceholder: '模型', modelPickerTitle: '选模型',
          credentialTitle: '凭据', credentialAll: '全部凭据', resultAll: '全部',
          resultOk: '成功', resultFail: '失败', errorKindPlaceholder: '错误类型',
          searchLoading: '查询中', search: '查询', reset: '重置', total: '共 {n} 条',
          pagerPrev: '上一页', pagerNext: '下一页', empty: '没有日志', loadFailed: '加载失败',
          credentialTitleAttr: '凭据 {id}',
          unpriced: '未计价', costTopAll: '全部成本', costTopOption: '最高的 {n}%',
          costTopPctTitle: '按成本分位过滤', costThreshold: '门槛',
          statsAvgCost: '平均成本', statsP95Cost: 'P95 成本', statsMaxCost: '最高成本',
          statsTotalCost: '成本合计', statsCoverage: '计价覆盖', statsCredits: '积分合计',
          statsCache: '缓存 (读/写)',
          statsBreakdown: '成本构成', pricedShort: '有价', zeroShort: '零值',
          statsCreditsScope: '仅计费租户计量',
          table: { time: '时间', credential: '凭据', clientModel: '模型', result: '结果', errorKind: '错误', tokens: 'Token', cache: '缓存', cost: '费用', credits: '积分', latency: '延迟' },
        },
      },
      models: { modelIdentity: { client: '客户端', canonical: '标准', outbound: '出站' } },
    },
  },
})

function mockWindowClass(cls: 'compact' | 'expanded'): void {
  _resetForTests()
  const lo = cls === 'compact' ? 0 : 1280
  Object.defineProperty(window, 'matchMedia', {
    writable: true,
    configurable: true,
    value: (q: string) => {
      const min = q.match(/min-width:\s*([\d.]+)px/)
      const max = q.match(/max-width:\s*([\d.]+)px/)
      const matches = min ? lo >= parseFloat(min[1]) : max ? lo <= parseFloat(max[1]) : false
      return { matches, media: q, onchange: null, addEventListener: () => {}, removeEventListener: () => {}, addListener: () => {}, removeListener: () => {}, dispatchEvent: () => false }
    },
  })
}

async function factory() {
  const w = mount(LogsTab, { props: { providerId: 36 }, global: { plugins: [i18n] } })
  await flushPromises()
  await flushPromises()
  return w
}

beforeEach(() => {
  ctrl.calls.length = 0
  _resetDataViewModeForTests()
  // 桌面形态（本文件断言的是表格与统计条，不是卡片）
  mockWindowClass('expanded')
})

afterEach(() => vi.clearAllMocks())

describe('LogsTab：成本可见性', () => {
  it('统计条给出平均成本 / P95 / 计价覆盖率', async () => {
    const w = await factory()
    const bar = w.find('.cost-stats')
    expect(bar.exists()).toBe(true)
    expect(bar.text()).toContain('平均成本')
    expect(bar.text()).toContain('P95 成本')
    expect(bar.text()).toContain('计价覆盖')
    // 1 / 2 ⇒ 50.0%
    expect(bar.text()).toContain('1 / 2')
    expect(bar.text()).toContain('50.0')
    // 平均成本是**已计价行**的均值（0.25），不是把未计价当 0 的 0.125
    expect(bar.text()).toContain('$0.250000')
  })

  it('未计价的行显示「未计价」，不是 $0.0000', async () => {
    const w = await factory()
    const rows = w.findAll('table tbody tr')
    expect(rows).toHaveLength(2)
    // 第一行有价 ⇒ 显示金额
    expect(rows[0].text()).toContain('$0.2500')
    // 第二行未计价 ⇒ 「未计价」，且**不得**出现 $0.0000
    expect(rows[1].text()).toContain('未计价')
    expect(rows[1].text()).not.toContain('$0.0000')
  })

  it('统计条给出成本构成三段（有价/零值/未计价），把「覆盖率 50%」说完整', async () => {
    const w = await factory()
    const bar = w.find('.cost-stats')
    expect(bar.text()).toContain('成本构成')
    // ★ 三段必须都出现：否则「1 / 2」只说明有一半没计价，
    //   却不说明那另一半是「零值」还是「未计价」⇒ 读不懂。
    expect(bar.text()).toContain('1 有价')
    expect(bar.text()).toContain('0 零值')
    expect(bar.text()).toContain('1 未计价')
  })

  it('积分格标出「仅计费租户计量」（default 租户不扣积分，不是没有这个数）', async () => {
    const w = await factory()
    const bar = w.find('.cost-stats')
    expect(bar.text()).toContain('仅计费租户计量')
  })

  it('行里带积分与缓存两列', async () => {
    const w = await factory()
    const rows = w.findAll('table tbody tr')
    expect(rows[0].text()).toContain('11') // 积分
    expect(rows[0].text()).toContain('7 / 3') // 缓存 读/写
  })

  it('「只看成本最高的 5%」把 cost_top_pct 传到 API', async () => {
    const w = await factory()
    expect(ctrl.calls[0].cost_top_pct).toBeUndefined()

    const sel = w.find('select.cf-cost')
    expect(sel.exists()).toBe(true)
    await sel.setValue('5')
    await flushPromises()

    const last = ctrl.calls[ctrl.calls.length - 1]
    expect(last.cost_top_pct).toBe(5)
  })
})
