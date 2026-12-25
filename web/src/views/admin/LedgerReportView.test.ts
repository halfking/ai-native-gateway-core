// LedgerReportView.test.ts — 统一台账页渲染与下钻入口（2026-12-23）。
import { flushPromises, mount } from '@vue/test-utils'
import { createI18n } from 'vue-i18n'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import LedgerReportView from './LedgerReportView.vue'
import ledgerMessages from '../../locales/zh-CN/ledger'
import scopeMessages from '../../locales/zh-CN/scope'

const { hstate } = vi.hoisted(() => ({
  hstate: {
    query: {} as Record<string, string>,
    push: vi.fn(),
    report: null as any,
    calls: [] as any[],
    fail: false,
  },
}))

vi.mock('vue-router', () => ({
  useRoute: () => ({ query: hstate.query }),
  useRouter: () => ({ push: hstate.push }),
}))

vi.mock('../../api/ledger', () => ({
  getLedgerReport: vi.fn(async (opts: any) => {
    hstate.calls.push(opts)
    if (hstate.fail) throw new Error('boom')
    return hstate.report
  }),
}))

vi.mock('../../utils/datetime', async (importOriginal) => {
  const actual = await importOriginal<typeof import('../../utils/datetime')>()
  return { ...actual, formatDateTime: (s: string) => 'DT(' + s + ')' }
})
vi.mock('../../i18n', () => ({ localeRef: { value: 'zh-CN' } }))
vi.mock('../../i18n/errorSurface', () => ({
  surfaceError: (e: unknown) => String((e as Error)?.message || e),
}))
vi.mock('../../components/ui/KxDateRangePicker.vue', () => ({ default: { template: '<div class="dr-stub" />' } }))

const i18n = createI18n({
  legacy: false,
  locale: 'zh-CN',
  messages: { 'zh-CN': { ledger: ledgerMessages, scope: scopeMessages } },
  missingWarn: false,
  fallbackWarn: false,
})

function baseSummary(over: Record<string, number> = {}) {
  return {
    opening_balance: 5000,
    topup_total: 0,
    consume_total: 385,
    adjust_total: 0,
    other_total: 0,
    closing_balance: 4615,
    current_balance: 4615,
    request_count: 8,
    prompt_tokens: 8666,
    completion_tokens: 5554,
    total_tokens: 14220,
    credits_charged: 385,
    ...over,
  }
}

function tenantReport() {
  return {
    level: 'tenant',
    tenant_id: 'acme',
    tenant_name: 'Acme',
    period: { from: '2026-12-01T00:00:00Z', to: '2026-12-23T00:00:00Z' },
    summary: baseSummary(),
    children: [
      {
        type: 'org', id: 44, name: 'a-main', code: 'sim3t-org-a-main',
        ...baseSummary({ opening_balance: 3000, topup_total: 500, consume_total: 320, closing_balance: 3180, current_balance: 3180 }),
      },
    ],
    requests_truncated: false,
    entries_truncated: false,
    requests: [
      {
        request_id: 'req-1', occurred_at: '2026-12-23T05:00:00Z', model: 'sim3t-alpha',
        prompt_tokens: 1000, completion_tokens: 500, cache_read_tokens: 0, cache_write_tokens: 0,
        total_tokens: 1500, credits_charged: 25, cost_usd: 0.0075, status: 'success', error_kind: '',
        api_key_id: '42', owner_user: 'sim3t-a1', user_id: 37, org_id: 44,
      },
    ],
    entries: [
      {
        id: 1, created_at: '2026-12-23T05:00:00Z', entry_type: 'topup', amount: 500, balance_after: 3180,
        pool: 'org_wallet', ref_type: 'wallet_patch', ref_id: 'admin', note: 'org_id:44', detail: {},
      },
      {
        id: 2, created_at: '2026-12-23T05:00:01Z', entry_type: 'consume', amount: -25, balance_after: 3155,
        pool: 'org_wallet', ref_type: 'request', ref_id: 'req-1', note: 'org_id:44', detail: {},
      },
    ],
    generated_at: '2026-12-23T05:00:02Z',
  }
}

async function factory() {
  const w = mount(LedgerReportView, { global: { plugins: [i18n] } })
  await flushPromises()
  return w
}

beforeEach(() => {
  hstate.query = { tenant: 'acme' }
  hstate.push.mockClear()
  hstate.calls = []
  hstate.fail = false
  hstate.report = tenantReport()
})

afterEach(() => vi.clearAllMocks())

describe('LedgerReportView 统一台账页', () => {
  it('渲染期初/充值/消耗/调整/期末汇总卡与组织子行、请求明细、流水', async () => {
    const w = await factory()
    const text = w.text()
    expect(text).toContain('积分台账')
    expect(text).toContain('期初余额')
    expect(text).toContain('5,000')
    expect(text).toContain('385')
    expect(text).toContain('4,615')
    expect(text).toContain('a-main')
    expect(text).toContain('3,180')
    expect(hstate.calls.length).toBe(1)
    expect(hstate.calls[0].tenant).toBe('acme')
    expect(hstate.calls[0].from).toBeTruthy()
    expect(hstate.calls[0].to).toBeTruthy()
    // 请求明细：模型 / tokens / 积分
    const reqTable = w.findAll('table')[1]
    expect(reqTable.text()).toContain('sim3t-alpha')
    expect(reqTable.text()).toContain('1,500')
    expect(reqTable.text()).toContain('25')
    // 流水：类型译名与带符号金额
    const entryTable = w.findAll('table')[2]
    expect(entryTable.text()).toContain('充值')
    expect(entryTable.text()).toContain('+500')
    expect(entryTable.text()).toContain('消耗')
    expect(entryTable.text()).toContain('-25')
  })

  it('点击子行「查看台账」按 org_id 下钻（带 tenant 参数）', async () => {
    const w = await factory()
    const btn = w.findAll('table')[0].findAll('button').find((b) => b.text() === '查看台账')
    expect(btn).toBeDefined()
    await btn!.trigger('click')
    expect(hstate.push).toHaveBeenCalledWith({
      path: '/admin/ledger',
      query: { tenant: 'acme', org_id: '44' },
    })
  })

  it('用户级台账隐藏下级表格并展示用户名面包屑', async () => {
    hstate.query = { tenant: 'acme', org_id: '44', user_id: '37' }
    hstate.report = {
      ...tenantReport(),
      level: 'user',
      org_id: 44,
      org_name: 'a-main',
      user_id: 37,
      username: 'sim3t-a1',
      children: [],
      summary: baseSummary({ opening_balance: 1000, topup_total: 300, consume_total: 80, closing_balance: 1220, current_balance: 1220 }),
    }
    const w = await factory()
    expect(w.text()).toContain('sim3t-a1')
    // 用户级不渲染下级台账 section：表格数 = 请求明细 + 流水
    expect(w.findAll('table').length).toBe(2)
    expect(w.find('.ledger-crumbs').text()).toContain('组织: a-main')
  })

  it('跨组织用户下钻只展示可归属的流水金额，隐藏钱包余额并说明原因', async () => {
    const rep = tenantReport()
    hstate.query = { tenant: 'acme', org_id: '44', user_id: '37' }
    hstate.report = {
      ...rep, level: 'user', org_id: 44, user_id: 37, children: [],
      summary: { ...baseSummary({ topup_total: 500 }), opening_balance: null, closing_balance: null, current_balance: null },
      entries: rep.entries.map(e => ({ ...e, balance_after: null })),
    }
    const w = await factory()
    expect(w.text()).toContain('无法按组织拆分')
    expect(w.find('.ledger-cards').text()).toContain('+500')
    for (const label of ['期初余额', '期末余额', '当前钱包余额', '变动后余额']) {
      expect(w.text()).not.toContain(label)
    }
  })

  it('组织子表区分跨组未分摊余额与真实零余额', async () => {
    const rep = tenantReport()
    hstate.report = {
      ...rep, level: 'org', org_id: 44,
      children: [
        { type: 'user', id: 37, name: 'moved', ...baseSummary(), opening_balance: null, closing_balance: null, current_balance: null },
        { type: 'user', id: 38, name: 'current', ...baseSummary({ opening_balance: 0, closing_balance: 0, current_balance: 0 }) },
      ],
    }
    const w = await factory()
    expect(w.text()).toContain('无法按组织拆分')
    const rows = w.find('table').findAll('tbody tr')
    for (const i of [2, 7]) {
      expect(rows[0].findAll('td')[i].text()).toBe('—')
      expect(rows[1].findAll('td')[i].text()).toBe('0')
    }
    expect(w.find('.ledger-cards').text()).toContain('期初余额')
  })

  it('接口失败时展示错误提示而不是空白页', async () => {
    hstate.fail = true
    const w = await factory()
    expect(w.find('.alert-danger').exists()).toBe(true)
    expect(w.text()).toContain('boom')
  })

  it('明细被截断时提示缩小时间范围', async () => {
    const rep = tenantReport()
    rep.requests_truncated = true
    rep.entries_truncated = true
    hstate.report = rep
    const w = await factory()
    expect(w.find('.truncated-note').exists()).toBe(true)
    expect(w.text()).toContain('仅展示最近 200 条')
  })
})
