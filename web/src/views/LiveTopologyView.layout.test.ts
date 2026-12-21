// LiveTopologyView.layout.test.ts — /live 版面契约（2026-12-21 图内两侧轮）
//
// 这一轮把统计分类明细从图外左右栏搬进中央图 plot 内，并让「客户端请求 /
// 供应商响应」两张浮层卡的总数改吃统计区间（5m / 1h / day）：
//   ① 标题下一行工具栏：过滤栏 + 统计条件 + 总计（靠右）；口径行留在标题行。
//   ② 图内两侧：请求/响应卡（FlowDock）+ 统计分类卡（FlowStatsDock）都是
//      .plot 内的绝对定位浮层；主区不再有 rail 三栏，中央图占满整行。
//   ③ 点统计卡展开抽屉里的明细（stats-group-*），点行仍与过滤 / URL 收敛。
//   ④ 请求/响应卡的总数、状态分段、面板表头都用统计区间总数，与「当天 /
//      5分钟 / 1小时」切换一致；抽屉里的逐条列表明示「实时明细 N 条」。
//   ⑤ 折叠只收图内统计浮层：总计与条件常驻；<1024 默认收起；降级与假零保留。
//
// mock 工厂会被提升到文件顶部 ⇒ 夹具用 vi.hoisted 在工厂前初始化。

import { describe, expect, it, vi, beforeAll, beforeEach, afterEach } from 'vitest'
import { mount, flushPromises } from '@vue/test-utils'
import { createI18n } from 'vue-i18n'
import { createRouter, createMemoryHistory } from 'vue-router'
import LiveTopologyView from './LiveTopologyView.vue'
import zhCN from '../locales/zh-CN/liveTopology'

type Frame = Record<string, unknown>

const FIX = vi.hoisted(() => {
  const totals = {
    requests: 30, success: 27, failure: 2, rate_limited: 1,
    prompt_tokens: 1500, completion_tokens: 600,
    cache_read_tokens: 200, cache_write_tokens: 100,
    total_tokens: 2100, credits_charged: 30, cost_usd: 0.2,
  }
  const clientsDay = {
    day_utc: '2026-12-21',
    total_requests: 30,
    items: [
      {
        client_key: 'claude-code', requests: 20, success: 18, failure: 2, rate_limited: 0,
        prompt_tokens: 1000, completion_tokens: 400, cache_read_tokens: 120, cache_write_tokens: 60,
        total_tokens: 1400, credits_charged: 20, cost_usd: 0.14, share: 0.6667,
      },
      {
        client_key: 'codex', requests: 10, success: 9, failure: 0, rate_limited: 1,
        prompt_tokens: 500, completion_tokens: 200, cache_read_tokens: 80, cache_write_tokens: 40,
        total_tokens: 700, credits_charged: 10, cost_usd: 0.06, share: 0.3333,
      },
    ],
  }
  const providersDay = {
    day_utc: '2026-12-21',
    source_high_watermark: '2026-12-21T05:00:00Z',
    totals,
    items: [
      {
        provider_id: 12, catalog_code: 'deepseek', display_name: 'DeepSeek', enabled: true, known: true,
        requests: 20, success: 18, failure: 2, rate_limited: 0,
        prompt_tokens: 1000, completion_tokens: 400, cache_read_tokens: 120, cache_write_tokens: 60,
        total_tokens: 1400, credits_charged: 20, cost_usd: 0.14, share: 0.6667,
      },
      {
        provider_id: 13, catalog_code: 'moonshot', display_name: 'Moonshot', enabled: true, known: true,
        requests: 10, success: 9, failure: 0, rate_limited: 1,
        prompt_tokens: 500, completion_tokens: 200, cache_read_tokens: 80, cache_write_tokens: 40,
        total_tokens: 700, credits_charged: 10, cost_usd: 0.06, share: 0.3333,
      },
    ],
  }
  const modelsDay = {
    day_utc: '2026-12-21',
    total_requests: 30,
    items: [
      {
        canonical_id: 1, canonical_name: 'deepseek-chat', raw_model_name: 'deepseek-chat',
        requests: 20, success: 18, failure: 2, rate_limited: 0,
        prompt_tokens: 1000, completion_tokens: 400, cache_read_tokens: 120, cache_write_tokens: 60,
        total_tokens: 1400, credits_charged: 20, cost_usd: 0.14, share: 0.6667,
        providers: [{
          provider_id: 12, catalog_code: 'deepseek', display_name: 'DeepSeek', known: true,
          requests: 20, success: 18, failure: 2, rate_limited: 0, share: 1,
        }],
      },
      {
        canonical_id: 2, canonical_name: 'moonshot-v1-128k', raw_model_name: 'moonshot-v1-128k',
        requests: 10, success: 9, failure: 0, rate_limited: 1,
        prompt_tokens: 500, completion_tokens: 200, cache_read_tokens: 80, cache_write_tokens: 40,
        total_tokens: 700, credits_charged: 10, cost_usd: 0.06, share: 0.3333,
        providers: [],
      },
    ],
  }
  return { totals, clientsDay, providersDay, modelsDay }
})

vi.mock('../composables/liveStreamStore', async () => {
  const { computed, ref } = await import('vue')
  const requestsRef = ref<Frame[]>([])
  const nodesRef = ref<Frame[]>([])
  const queueRef = ref<unknown>(null)
  const actionsMap = new Map<string, Frame[]>()
  const actionsRef = computed(() => actionsMap)
  const connectionRef = ref('open')
  const initialDataReceivedRef = ref(true)
  const redisHealthyRef = ref(true)
  const redisErrorRef = ref('')
  const liveDataRevision = ref(0)
  return {
    requestsRef,
    nodesRef,
    queueRef,
    actionsRef,
    connectionRef,
    initialDataReceivedRef,
    redisHealthyRef,
    redisErrorRef,
    liveDataRevision,
    setLiveStreamWantProbe: vi.fn(),
  }
})

vi.mock('../composables/useLiveStream', async () => {
  const { computed } = await import('vue')
  const store = await import('../composables/liveStreamStore')
  return {
    useLiveStream: () => ({
      requests: computed(() => store.requestsRef.value),
      connection: computed(() => store.connectionRef.value),
      initialDataReceived: computed(() => store.initialDataReceivedRef.value),
    }),
  }
})

vi.mock('../api/topology', () => ({
  getClientsToday: vi.fn().mockResolvedValue(FIX.clientsDay),
  getProvidersToday: vi.fn().mockResolvedValue(FIX.providersDay),
  getTopologyModelsToday: vi.fn().mockResolvedValue(FIX.modelsDay),
  getTopologyProviderKinds: vi.fn().mockResolvedValue({ items: [] }),
  getTopologyPlugins: vi.fn().mockResolvedValue({ builtin: [], external: [] }),
}))

import * as topologyApi from '../api/topology'
import { requestsRef } from '../composables/liveStreamStore'

const clientsMock = vi.mocked(topologyApi.getClientsToday)
const providersMock = vi.mocked(topologyApi.getProvidersToday)
const modelsMock = vi.mocked(topologyApi.getTopologyModelsToday)
const kindsMock = vi.mocked(topologyApi.getTopologyProviderKinds)
const pluginsMock = vi.mocked(topologyApi.getTopologyPlugins)
const liveRequests = requestsRef as unknown as { value: Frame[] }

const i18n = createI18n({
  legacy: false,
  locale: 'zh-CN',
  messages: { 'zh-CN': { liveTopology: zhCN as never } },
})

const mounted: Array<{ unmount: () => void }> = []

beforeAll(() => {
  HTMLCanvasElement.prototype.getContext = (() => null) as unknown as HTMLCanvasElement['getContext']
})

beforeEach(() => {
  liveRequests.value = []
  clientsMock.mockReset().mockResolvedValue(FIX.clientsDay as never)
  providersMock.mockReset().mockResolvedValue(FIX.providersDay as never)
  modelsMock.mockReset().mockResolvedValue(FIX.modelsDay as never)
  kindsMock.mockReset().mockResolvedValue({ items: [] } as never)
  pluginsMock.mockReset().mockResolvedValue({ builtin: [], external: [] } as never)
})

afterEach(() => {
  while (mounted.length) {
    try {
      mounted.pop()?.unmount()
    } catch {
      // 已卸载 —— 清理是卫生问题不是判据问题
    }
  }
})

async function mountView(initialPath = '/live', width = 1440) {
  const router = createRouter({
    history: createMemoryHistory(),
    routes: [
      { path: '/live', component: LiveTopologyView },
      { path: '/live2', component: { template: '<div />' } },
    ],
  })
  await router.push(initialPath)
  await router.isReady()
  // defaultCollapsed 只在 setup 读一次 innerWidth；挂载时钉在指定宽度。
  const prev = window.innerWidth
  Object.defineProperty(window, 'innerWidth', { value: width, configurable: true })
  let wrapper: ReturnType<typeof mount>
  try {
    wrapper = mount(LiveTopologyView, { global: { plugins: [i18n, router] }, attachTo: document.body })
  } finally {
    Object.defineProperty(window, 'innerWidth', { value: prev, configurable: true })
  }
  mounted.push(wrapper)
  await flushPromises()
  return { wrapper, router }
}

function plotOf(wrapper: Awaited<ReturnType<typeof mountView>>['wrapper']) {
  return wrapper.get('.live-topology__body .flow-stage .plot')
}

describe('LiveTopologyView 统计浮层版面', () => {
  it('把统计条件并入标题下一行工具栏，总计靠右，口径行留在标题行', async () => {
    const { wrapper } = await mountView()
    const toolbar = wrapper.get('.live-topology__toolbar')
    expect(toolbar.find('[data-testid="filter-clients"]').exists()).toBe(true)
    expect(toolbar.find('[data-testid="stats-controls"]').exists()).toBe(true)
    expect(toolbar.find('[data-testid="stats-toggle"]').exists()).toBe(true)
    expect((toolbar.get('[data-testid="stats-interval"]').element as HTMLSelectElement).value).toBe('day')
    expect(toolbar.find('[data-testid="stats-totals-row"]').exists()).toBe(true)

    // DOM 顺序：过滤栏 → 统计条件 → 总计；三者同处工具栏。
    const kids = Array.from((toolbar.element as HTMLElement).children)
    const at = (selector: string) => kids.findIndex((el) => el.matches(selector))
    expect(at('.live-topology__filters')).toBeGreaterThanOrEqual(0)
    expect(at('.ls-controls')).toBeGreaterThan(at('.live-topology__filters'))
    expect(at('.ls-totals')).toBeGreaterThan(at('.ls-controls'))

    const totals = toolbar.get('[data-testid="stats-totals"]').text()
    expect(totals).toContain('30')
    expect(totals).toContain('90.0%')
    expect(totals).toContain('1.5K tok')

    const note = wrapper.get('.live-topology__bar [data-testid="stats-note"]')
    expect(note.text()).toContain('2026-12-21')
    expect(toolbar.find('[data-testid="stats-note"]').exists()).toBe(false)

    // 旧整块统计面板不再出现在 /live（/live2 仍保留 StatsPanel）。
    expect(wrapper.find('[data-testid="stats-panel"]').exists()).toBe(false)
    expect(wrapper.find('.live-topology__rail').exists()).toBe(false)
  })

  it('三组统计分类浮层放进中央图两侧：左客户端、右模型+供应商，明细收在可展开抽屉里', async () => {
    const { wrapper } = await mountView()
    const body = wrapper.get('.live-topology__body')
    const bodyKids = Array.from((body.element as HTMLElement).children).map((el) => el.className)
    expect(bodyKids).toHaveLength(1)
    expect(bodyKids[0]).toContain('live-topology__stage')

    const plot = plotOf(wrapper)
    expect(plot.find('[data-testid="flow-dock-left"]').exists()).toBe(true)
    expect(plot.find('[data-testid="flow-dock-right"]').exists()).toBe(true)

    const clients = plot.get('[data-testid="flow-stats-clients"]')
    const models = plot.get('[data-testid="flow-stats-models"]')
    const providers = plot.get('[data-testid="flow-stats-providers"]')
    expect(clients.element.closest('.stat-slot')?.className).toContain('clients')
    expect(models.element.closest('.stat-slot')?.className).toContain('models')
    expect(providers.element.closest('.stat-slot')?.className).toContain('providers')

    for (const card of [clients, models, providers]) {
      expect(card.attributes('aria-expanded')).toBe('false')
      expect(card.get('.total').text()).toBe('30')
    }
    expect(clients.attributes('aria-label')).toContain('当天')
    expect(models.attributes('aria-label')).toContain('当天')
    expect(providers.attributes('aria-label')).toContain('当天')

    // 三组明细默认收在抽屉里（v-show）：点卡才展开。
    expect(plot.find('[data-testid="stats-group-clients"]').isVisible()).toBe(false)
    await clients.trigger('click')
    expect(clients.attributes('aria-expanded')).toBe('true')
    const clientDrawer = plot.get('[data-testid="stats-group-clients"]')
    expect(clientDrawer.isVisible()).toBe(true)
    expect(clientDrawer.text()).toContain('Claude Code')
    expect(clientDrawer.findAll('.ls-group__row')).toHaveLength(2)
    expect(clientDrawer.get('.ls-group__share').attributes('style') ?? '').toContain('--share')

    // 单开抽屉：打开模型卡会收起客户端抽屉；模型行内供应商展开仍可用。
    await models.trigger('click')
    expect(clients.attributes('aria-expanded')).toBe('false')
    expect(models.attributes('aria-expanded')).toBe('true')
    const modelsCard = plot.get('[data-testid="stats-group-models"]')
    expect(modelsCard.text()).toContain('deepseek-chat')
    expect(modelsCard.findAll('[data-testid="stats-model-providers"]')).toHaveLength(0)
    await modelsCard.get('[data-testid="stats-model-expand"]').trigger('click')
    expect(modelsCard.get('[data-testid="stats-model-providers"]').text()).toContain('DeepSeek')

    // Escape 关闭当前抽屉并把展开态复位。
    await modelsCard.trigger('keydown', { key: 'Escape' })
    expect(models.attributes('aria-expanded')).toBe('false')
    expect(plot.get('[data-testid="stats-group-models"]').isVisible()).toBe(false)

    await providers.trigger('click')
    const providersCard = plot.get('[data-testid="stats-group-providers"]')
    expect(providersCard.isVisible()).toBe(true)
    expect(providersCard.text()).toContain('DeepSeek')
    expect(providersCard.text()).toContain('Moonshot')
  })

  it('折叠只收起图内统计浮层；统计条件与总计常驻；再展开恢复', async () => {
    const { wrapper } = await mountView()
    const plot = plotOf(wrapper)
    expect(plot.find('[data-testid="flow-stats-clients"]').exists()).toBe(true)

    await wrapper.get('[data-testid="stats-toggle"]').trigger('click')
    expect(wrapper.classes()).toContain('is-stats-collapsed')
    expect(plot.find('[data-testid="flow-stats-clients"]').exists()).toBe(false)
    expect(plot.find('[data-testid="flow-stats-models"]').exists()).toBe(false)
    expect(plot.find('[data-testid="flow-stats-providers"]').exists()).toBe(false)
    // 请求/响应浮层仍在（只是统计浮层折叠）。
    expect(plot.find('[data-testid="flow-dock-left"]').exists()).toBe(true)
    expect(wrapper.get('[data-testid="stats-toggle"]').attributes('aria-expanded')).toBe('false')
    expect(wrapper.get('.live-topology__toolbar [data-testid="stats-totals"]').text()).toContain('90.0%')

    await wrapper.get('[data-testid="stats-toggle"]').trigger('click')
    expect(wrapper.classes()).not.toContain('is-stats-collapsed')
    expect(plot.find('[data-testid="flow-stats-clients"]').exists()).toBe(true)
    expect(wrapper.get('[data-testid="stats-toggle"]').attributes('aria-expanded')).toBe('true')
  })

  it('窄视口（<1024）统计浮层默认收起，展开后仍在图内两侧；总计保留', async () => {
    const { wrapper } = await mountView('/live', 800)
    expect(wrapper.classes()).toContain('is-stats-collapsed')
    expect(wrapper.find('[data-testid="flow-stats-clients"]').exists()).toBe(false)
    expect(wrapper.get('[data-testid="stats-toggle"]').attributes('aria-expanded')).toBe('false')
    expect(wrapper.find('[data-testid="stats-totals"]').exists()).toBe(true)
    expect(wrapper.find('[data-testid="flow-dock-left"]').exists()).toBe(true)

    await wrapper.get('[data-testid="stats-toggle"]').trigger('click')
    expect(wrapper.classes()).not.toContain('is-stats-collapsed')
    expect(wrapper.find('.flow-stage .plot [data-testid="flow-stats-clients"]').exists()).toBe(true)
  })
})

describe('LiveTopologyView 请求总数与统计区间一致', () => {
  it('切换区间时请求/响应卡、统计卡与面板表头一起改用同一区间总数', async () => {
    clientsMock.mockImplementation((opts?: { window?: '5m' | '1h' }) =>
      Promise.resolve((opts?.window
        ? {
            ...FIX.clientsDay,
            window: opts.window,
            total_requests: 6,
            items: [{ ...FIX.clientsDay.items[0], requests: 6, success: 5, failure: 0, rate_limited: 1, share: 1 }],
          }
        : FIX.clientsDay) as never))
    providersMock.mockImplementation((opts?: { window?: '5m' | '1h' }) =>
      Promise.resolve((opts?.window
        ? {
            window: opts.window,
            totals: {
              ...FIX.totals,
              requests: 6, success: 5, failure: 0, rate_limited: 1,
              prompt_tokens: 200, completion_tokens: 100,
              cache_read_tokens: 0, cache_write_tokens: 0, total_tokens: 300,
            },
            items: [{ ...FIX.providersDay.items[0], requests: 6, success: 5, failure: 0, rate_limited: 1, share: 1 }],
          }
        : FIX.providersDay) as never))
    modelsMock.mockImplementation((opts?: { window?: '5m' | '1h'; byProvider?: boolean }) =>
      Promise.resolve((opts?.window
        ? {
            window: opts.window,
            total_requests: 6,
            items: [{ ...FIX.modelsDay.items[0], requests: 6, success: 5, failure: 0, rate_limited: 1, share: 1, providers: [] }],
          }
        : FIX.modelsDay) as never))

    const { wrapper } = await mountView()
    expect(providersMock).toHaveBeenCalledTimes(1)
    expect(modelsMock.mock.calls[0]?.[0]).toMatchObject({ byProvider: true })
    expect(modelsMock.mock.calls[0]?.[0]?.window).toBeUndefined()

    const plot = plotOf(wrapper)
    // 默认当天：三张统计卡与两张请求/响应卡总数一致（30），面板表头同源。
    for (const id of ['flow-stats-clients', 'flow-stats-models', 'flow-stats-providers', 'flow-dock-left', 'flow-dock-right']) {
      expect(plot.get(`[data-testid="${id}"] .total`).text()).toBe('30')
    }
    expect(wrapper.get('[data-testid="client-request-count"]').text().trim()).toBe('30')
    expect(wrapper.get('[data-testid="client-request-scope"]').text()).toBe('当天')
    expect(wrapper.get('[data-testid="provider-response-count"]').text().trim()).toBe('30')
    expect(wrapper.get('[data-testid="provider-response-scope"]').text()).toBe('当天')

    await wrapper.get('[data-testid="stats-interval"]').setValue('5m')
    await flushPromises()

    expect(clientsMock).toHaveBeenLastCalledWith(expect.objectContaining({ window: '5m' }))
    expect(providersMock).toHaveBeenLastCalledWith(expect.objectContaining({ window: '5m' }))
    expect(modelsMock).toHaveBeenLastCalledWith(expect.objectContaining({ byProvider: false, window: '5m' }))
    for (const id of ['flow-stats-clients', 'flow-stats-models', 'flow-stats-providers', 'flow-dock-left', 'flow-dock-right']) {
      expect(plot.get(`[data-testid="${id}"] .total`).text()).toBe('6')
    }
    expect(plot.get('[data-testid="flow-dock-left"]').attributes('aria-label')).toContain('5分钟')
    expect(wrapper.get('.live-topology__bar [data-testid="stats-note"]').text()).toContain('5分钟')
    expect(wrapper.get('[data-testid="client-request-count"]').text().trim()).toBe('6')
    expect(wrapper.get('[data-testid="client-request-scope"]').text()).toBe('5分钟')
    expect(wrapper.get('[data-testid="provider-response-count"]').text().trim()).toBe('6')
    expect(wrapper.get('[data-testid="provider-response-scope"]').text()).toBe('5分钟')
  })

  it('抽屉里的实时列表明示「实时明细 N 条」，与区间总数分开标注', async () => {
    liveRequests.value = [{
      ts: new Date().toISOString(), request_id: 'r-live-1', status: 'success',
      provider_code: 'deepseek', credential_id: 12, canonical_name: 'deepseek-chat',
      agent_name: 'claude-code', total_tokens: 12,
    }]
    const { wrapper } = await mountView()
    await wrapper.get('[data-testid="flow-dock-left"]').trigger('click')
    await wrapper.get('[data-testid="flow-dock-right"]').trigger('click')

    expect(wrapper.get('[data-testid="client-request-count"]').text().trim()).toBe('30')
    expect(wrapper.get('[data-testid="client-request-scope"]').text()).toBe('当天')
    expect(wrapper.get('[data-testid="client-request-pager"]').text()).toContain('实时明细 1 条')
    expect(wrapper.get('[data-testid="client-request-pager"]').text()).not.toContain('共 1 条')

    expect(wrapper.get('[data-testid="provider-response-count"]').text().trim()).toBe('30')
    expect(wrapper.get('[data-testid="provider-response-scope"]').text()).toBe('当天')
    expect(wrapper.get('[data-testid="provider-response-pager"]').text()).toContain('实时明细 1 条')
    expect(wrapper.get('[data-testid="provider-response-pager"]').text()).not.toContain('共 1 条')
  })

  it('分组合计基于完整过滤集而不是 Top14 切片', async () => {
    const items = Array.from({ length: 16 }, (_, i) => ({
      client_key: `client-${i}`, requests: 10, success: 9, failure: 1, rate_limited: 0,
      prompt_tokens: 1, completion_tokens: 1, cache_read_tokens: 0, cache_write_tokens: 0,
      total_tokens: 2, credits_charged: 0, cost_usd: 0, share: 1 / 16,
    }))
    clientsMock.mockResolvedValue({ day_utc: '2026-12-21', total_requests: 160, items } as never)
    providersMock.mockResolvedValue({
      ...FIX.providersDay,
      totals: { ...FIX.totals, requests: 160, success: 144, failure: 16, rate_limited: 0 },
    } as never)

    const { wrapper } = await mountView()
    const plot = plotOf(wrapper)
    expect(plot.get('[data-testid="flow-stats-clients"] .total').text()).toBe('160')
    expect(plot.get('[data-testid="flow-dock-left"] .total').text()).toBe('160')
    await plot.get('[data-testid="flow-stats-clients"]').trigger('click')
    expect(plot.get('[data-testid="stats-group-clients"]').findAll('.ls-group__row')).toHaveLength(14)
    expect(plot.get('[data-testid="stats-group-clients"] .ls-group__sum').text()).toContain('160')
  })

  it('点图内统计抽屉的明细行仍与顶部过滤、URL 收敛到同一子集', async () => {
    const { wrapper, router } = await mountView()
    const plot = plotOf(wrapper)

    await plot.get('[data-testid="flow-stats-clients"]').trigger('click')
    await plot.get('[data-testid="stats-group-clients"] .ls-group__row-btn').trigger('click')
    await flushPromises()
    expect(router.currentRoute.value.query.client).toBe('claude-code')
    expect(plot.get('[data-testid="stats-group-clients"] .ls-group__row').classes()).toContain('is-active')

    await plot.get('[data-testid="flow-stats-providers"]').trigger('click')
    await plot.get('[data-testid="stats-group-providers"] .ls-group__row-btn').trigger('click')
    await flushPromises()
    expect(router.currentRoute.value.query.provider).toBe('deepseek')
    expect(plot.get('[data-testid="stats-group-providers"] .ls-group__row').classes()).toContain('is-active')

    await plot.get('[data-testid="flow-stats-models"]').trigger('click')
    await plot.get('[data-testid="stats-group-models"] .ls-group__row-btn').trigger('click')
    await flushPromises()
    expect(router.currentRoute.value.query.model).toBe('deepseek-chat')
    expect(plot.get('[data-testid="stats-group-models"] .ls-group__row').classes()).toContain('is-active')
  })

  it('降级与假零口径保留：日桶未初始化说清楚，0 请求成功率是「—」，卡片不冒充 0', async () => {
    providersMock.mockResolvedValue({ day_utc: '2026-12-21', degraded: true, totals: FIX.totals, items: [] } as never)
    const degraded = await mountView()
    const degradedPlot = plotOf(degraded.wrapper)
    expect(degraded.wrapper.find('[data-testid="stats-totals"]').exists()).toBe(false)
    expect(degraded.wrapper.get('[data-testid="stats-totals-down"]').text()).toContain('聚合统计尚未初始化')
    expect(degradedPlot.get('[data-testid="flow-stats-providers"]').text()).toContain('聚合统计尚未初始化')
    expect(degradedPlot.get('[data-testid="flow-stats-providers"] .total').text()).toBe('—')
    expect(degradedPlot.get('[data-testid="flow-dock-right"] .total').text()).toBe('—')
    expect(degradedPlot.get('[data-testid="flow-dock-right"]').text()).toContain('聚合统计尚未初始化')
    // 客户端/模型组不跟着降级。
    expect(degradedPlot.get('[data-testid="flow-stats-clients"] .total').text()).toBe('30')
    expect(degradedPlot.get('[data-testid="flow-stats-models"] .total').text()).toBe('30')

    providersMock.mockResolvedValue({
      ...FIX.providersDay,
      totals: {
        ...FIX.totals,
        requests: 0, success: 0, failure: 0, rate_limited: 0,
        prompt_tokens: 0, completion_tokens: 0,
        cache_read_tokens: 0, cache_write_tokens: 0, total_tokens: 0,
      },
      items: [],
    } as never)
    const zero = await mountView()
    const totalsText = zero.wrapper.get('[data-testid="stats-totals"]').text()
    expect(totalsText).toContain('—')
    expect(totalsText).not.toContain('0.0%')
    expect(plotOf(zero.wrapper).get('[data-testid="flow-dock-right"] .total').text()).toBe('0')
    expect(plotOf(zero.wrapper).get('[data-testid="flow-stats-providers"] .total').text()).toBe('0')
  })

  it('供应商请求失败时总计行、供应商统计卡与响应卡都显式报不可用', async () => {
    providersMock.mockRejectedValue(new Error('stats down'))
    const { wrapper } = await mountView()
    const plot = plotOf(wrapper)
    expect(wrapper.find('[data-testid="stats-totals"]').exists()).toBe(false)
    expect(wrapper.get('[data-testid="stats-totals-down"]').text()).toContain('统计服务不可用')
    expect(plot.get('[data-testid="flow-stats-providers"]').text()).toContain('统计服务不可用')
    expect(plot.get('[data-testid="flow-stats-providers"] .total').text()).toBe('—')
    expect(plot.get('[data-testid="flow-dock-right"]').text()).toContain('统计服务不可用')
    expect(plot.get('[data-testid="flow-dock-right"] .total').text()).toBe('—')
    // 其他组不受影响。
    expect(plot.get('[data-testid="flow-dock-left"] .total').text()).toBe('30')
  })
})
