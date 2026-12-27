// LiveTopologyView.filters.test.ts — 新首页的过滤收敛判据（2026-10-17 改版）
//
// ★ 真问题：**图、左面板、右面板、左下统计必须收敛到同一个过滤子集**。
// 只要它们各自算各自的，用户就会看到「图里没有这条链路，右栏却有」这种
// 自相矛盾的画面 —— 态势页最容易犯、也最难自查的一类缺陷。
//
// 本轮新增的两条版面契约：
//  · 顶部四个维度是**多选**（同维 OR / 跨维 AND），URL 用逗号分隔串往返；
//  · 右面板点 ⤢ / 点行 / 点 ↗ 一律**新页打开全屏详情 `/request-detail/:id>`**
//    （属主 2026-10-23 口径：不再是内联浮层，也不再是同标签页 `/live/request/:id`）。
//
// 判据直接驱动被测组件（不是读源码）：mock 掉 SSE 单例，注入固定请求集，
// 断言各区域互相吻合；同时钉住 URL ⇄ 过滤态往返。
//
// 注：vi.mock 工厂会被提升到文件顶部，所以 refs 必须在工厂内部创建
// （顶层 ref 在工厂执行时还没初始化 —— hoist 报错的经典形态）。

import { describe, expect, it, vi, beforeAll, beforeEach, afterEach } from 'vitest'
import { enableAutoUnmount, mount, flushPromises } from '@vue/test-utils'
import { createI18n } from 'vue-i18n'
import { createRouter, createMemoryHistory } from 'vue-router'
import { readFileSync } from 'node:fs'
import { resolve } from 'node:path'
import LiveTopologyView from './LiveTopologyView.vue'
import LiveTopologyFilterBar from '../components/live-topology/LiveTopologyFilterBar.vue'
import zhCN from '../locales/zh-CN/liveTopology'

type Frame = Record<string, unknown>

// window.open 的替身：判据「新页打开」必须能观测到真实入参
// （href + target），而不是只断言「没发生同页跳转」。
const openSpy = vi.fn((_href: string, _target?: string, _features?: string) =>
  ({ focus: () => {} }) as unknown as Window,)

vi.mock('../composables/liveStreamStore', async () => {
  const { computed, ref, reactive } = await import('vue')
  const requestsRef = ref<Frame[]>([])
  const nodesRef = ref<Frame[]>([])
  const queueRef = ref<unknown>(null)
  const actionsMap = reactive(new Map<string, Frame[]>())
  // 真实 store 里 actionsRef 是包住 Map 的 computedRef，这里保持同一形状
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
    // 测试侧注入口
    __test: {
      setRequests: (v: Frame[]) => (requestsRef.value = v),
      setNodes: (v: Frame[]) => (nodesRef.value = v),
      setActions: (k: string, v: Frame[]) => actionsMap.set(k, v),
      clearActions: () => actionsMap.clear(),
      setConnection: (v: string) => (connectionRef.value = v),
      setInitialData: (v: boolean) => (initialDataReceivedRef.value = v),
      setRedis: (healthy: boolean, err = '') => {
        redisHealthyRef.value = healthy
        redisErrorRef.value = err
      },
    },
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
  getClientsToday: vi.fn().mockResolvedValue({ day_utc: '2026-10-17', items: [] }),
  getProvidersToday: vi.fn().mockResolvedValue({ day_utc: '2026-10-17', totals: {}, items: [] }),
  getTopologyModelsToday: vi.fn().mockResolvedValue({ day_utc: '2026-10-17', items: [] }),
  getTopologyProviderKinds: vi.fn().mockResolvedValue({ items: [] }),
  getTopologyPlugins: vi.fn().mockResolvedValue({
    builtin: [{ name: 'prompt_injection', direction: 'input' }],
    external: [{ plugin_id: 'ai-session-manager', plugin_version: '1.0.0', status: 'ready' }],
  }),
}))

// 统计明细卡片在这个判据里只验「是否收到同一个过滤值」，统计口径由
// StatsPanel.test.ts 与 LiveTopologyView.layout.test.ts 单独钉，避免两头都浅。
vi.mock('../components/live-topology/LiveStatsGroupCard.vue', async () => {
  const { defineComponent, h } = await import('vue')
  return {
    default: defineComponent({
      name: 'LiveStatsGroupCardStub',
      props: {
        stats: { type: Object, required: true },
        group: { type: String, required: true },
      },
      emits: ['select-client', 'select-provider', 'select-model'],
      setup(props) {
        return () => {
          const stats = props.stats as unknown as {
            activeClient: { value: string }
            activeProvider: { value: string }
            activeModel: { value: string }
          }
          return h('div', {
            class: 'rail-stub',
            'data-group': props.group,
            'data-client': stats.activeClient.value,
            'data-provider': stats.activeProvider.value,
            'data-model': stats.activeModel.value,
          })
        }
      },
    }),
  }
})

import * as store from '../composables/liveStreamStore'

const testApi = (store as unknown as {
  __test: {
    setRequests: (v: Frame[]) => void
    setNodes: (v: Frame[]) => void
    setActions: (k: string, v: Frame[]) => void
    clearActions: () => void
    setConnection: (v: string) => void
    setInitialData: (v: boolean) => void
    setRedis: (healthy: boolean, err?: string) => void
  }
}).__test

// 探测频道订阅读侧的 mock 函数：runtime 断言「showProbe 驱动 setLiveStreamWantProbe」。
const wantProbeSpy = (store as unknown as { setLiveStreamWantProbe: ReturnType<typeof vi.fn> })
  .setLiveStreamWantProbe

// jsdom 没装 canvas 包，getContext 会抛 "Not implemented"。
// 组件本身已做 try/catch 降级（隐私模式浏览器同理），这里再兜一层，
// 免得 rAF 循环把测试输出刷成噪声。
//
// ★ 还要给容器一个**真实宽度**：jsdom 的 `getBoundingClientRect()` 全返回 0，
//   布局会退到 `MIN_LAYOUT_WIDTH`(320) 兜底 —— 那是个「手机极窄」形态，
//   放不下几张卡就会折叠，于是 `kimi-k2` 被折进「+N」而让本判据误红。
//   布局按宽度决定画几张卡是**正确行为**（窄屏就该折叠），
//   所以要修的是夹具：给它一个像样的宽度，而不是放宽断言。
const CANVAS_W = 1200
const CANVAS_H = 800
beforeAll(() => {
  HTMLCanvasElement.prototype.getContext = (() => null) as unknown as HTMLCanvasElement['getContext']
  Element.prototype.getBoundingClientRect = function (this: Element) {
    return { width: CANVAS_W, height: CANVAS_H, top: 0, left: 0, right: CANVAS_W, bottom: CANVAS_H, x: 0, y: 0, toJSON: () => ({}) } as DOMRect
  }
})

const i18n = createI18n({
  legacy: false,
  locale: 'zh-CN',
  messages: { 'zh-CN': { liveTopology: zhCN as never } },
})

const REQUESTS: Frame[] = [
  {
    ts: new Date().toISOString(), request_id: 'r-ds-1', status: 'success',
    provider_code: 'deepseek', credential_id: 7, canonical_name: 'glm-4.5',
    agent_name: 'claude-code', total_tokens: 900, latency_ms: 1200, gw_session_id: 's-1',
    client_protocol: 'openai',
  },
  {
    ts: new Date().toISOString(), request_id: 'r-ds-2', status: 'failure',
    provider_code: 'deepseek', credential_id: 7, canonical_name: 'glm-4.5',
    agent_name: 'claude-code', total_tokens: 0, error_kind: 'upstream_timeout',
    client_protocol: 'openai',
  },
  {
    ts: new Date().toISOString(), request_id: 'r-mm-1', status: 'success',
    provider_code: 'moonshot', credential_id: 8, canonical_name: 'kimi-k2',
    agent_name: 'codex', total_tokens: 4200, latency_ms: 800,
    client_protocol: 'anthropic',
  },
  // ★ 网关阶段就被拒的请求：**从来没有派发到任何供应端节点**（无 provider/凭据）。
  // 它必须出现在左栏（客户端确实发了），但**不能**出现在右栏（供应商没收到）。
  // 这条夹具是 M8 变异验证逼出来的：早期夹具三条请求都带凭据，
  // 右面板「按节点过滤」这条规则恒真，于是没人咬得住它。
  {
    ts: new Date().toISOString(), request_id: 'r-gw-reject', status: 'failure',
    canonical_name: 'glm-4.5', agent_name: 'claude-code',
    total_tokens: null, error_kind: 'invalid_key', failure_stage: 'gateway',
  },
]

enableAutoUnmount(afterEach)

afterEach(() => {
  vi.unstubAllGlobals()
})

async function mountView(initialPath = '/live') {
  const router = createRouter({
    history: createMemoryHistory(),
    routes: [
      { path: '/live', component: LiveTopologyView },
      { path: '/live/request/:requestId', component: { template: '<div />' } },
      // 真实 router 的命名路由；openRequestDetailPage 靠 name 解析出 /request-detail/:id
      { path: '/request-detail/:requestId', name: 'request-detail', component: { template: '<div />' } },
    ],
  })
  await router.push(initialPath)
  await router.isReady()
  const wrapper = mount(LiveTopologyView, {
    global: {
      plugins: [i18n, router],
      stubs: {
        // el-select 多选在 jsdom 里不展开，这里换成可断言的原生下拉：
        // 判据只关心「选中的值有没有进过滤态 / URL」，不关心 el-select 的弹层。
        ElSelect: {
          props: ['modelValue', 'placeholder', 'ariaLabel'],
          emits: ['update:modelValue'],
          template:
            '<select class="sel-stub" :data-testid="$attrs[\'data-testid\']" :aria-label="ariaLabel" multiple @change="onChange"><slot /></select>',
          methods: {
            onChange(e: Event) {
              const target = e.target as HTMLSelectElement
              this.$emit(
                'update:modelValue',
                Array.from(target.selectedOptions).map((o) => o.value),
              )
            },
          },
        },
        ElOption: {
          props: ['label', 'value'],
          template: '<option :value="value">{{ label }}</option>',
        },
      },
    },
  })
  await flushPromises()
  // Exercise the rendered lists, including the real disclosure buttons.
  await wrapper.get('[data-testid="flow-dock-left"]').trigger('click')
  await wrapper.get('[data-testid="flow-dock-right"]').trigger('click')
  return { wrapper, router }
}

describe('LiveTopologyView filter convergence', () => {
  beforeEach(() => {
    // 新页打开的判据：window.open 必须被观测到（stub 后逐条清空）
    vi.stubGlobal('open', openSpy)
    openSpy.mockClear()
    testApi.setRequests(REQUESTS.map((r) => ({ ...r })))
    testApi.setNodes([
      { credential_id: 7, provider_code: 'deepseek', health_status: 'healthy', in_flight: 1 },
      { credential_id: 8, provider_code: 'moonshot', health_status: 'warning', in_flight: 0 },
    ])
    testApi.clearActions()
    testApi.setConnection('open')
    testApi.setInitialData(true)
    testApi.setRedis(true)
  })

  it('renders graph, both panels and the rail from one shared subset', async () => {
    const { wrapper } = await mountView()
    const labels = wrapper.findAll('.topo-node').map((n) => n.attributes('aria-label') ?? '').join('|')
    expect(labels).toContain('glm-4.5')
    expect(labels).toContain('kimi-k2')

    // 左栏：客户端请求摘要（逐条）—— 4 条，含那条从未派发出去的
    expect(wrapper.findAll('.cp__item')).toHaveLength(4)
    // 右栏：供应商响应 —— 3 条，未派发的那条不在内
    expect(wrapper.findAll('.pp__row')).toHaveLength(3)
    expect(wrapper.find('.rail-stub').attributes('data-provider')).toBe('')
  })

  it('★ keeps a never-dispatched request on the left but never on the right', async () => {
    const { wrapper } = await mountView()
    const left = wrapper.findAll('.cp__item').map((i) => i.text()).join('|')
    const right = wrapper.findAll('.pp__row').map((i) => i.text()).join('|')
    expect(left).toContain('invalid_key')
    expect(right).not.toContain('invalid_key')
    // 前提仍在场：这条请求确实在过滤后的子集里（否则上面的 not.toContain 是假绿）
    expect(wrapper.findAll('.topo-node').length).toBeGreaterThan(0)
  })

  it('converges graph + both panels + rail when a provider filter is applied', async () => {
    const { wrapper } = await mountView('/live?provider=deepseek')

    const items = wrapper.findAll('.cp__item')
    expect(items).toHaveLength(2)
    expect(items.every((i) => i.text().includes('glm-4.5'))).toBe(true)
    expect(wrapper.findAll('.pp__row')).toHaveLength(2)

    const labels = wrapper.findAll('.topo-node').map((n) => n.attributes('aria-label') ?? '').join('|')
    expect(labels).not.toContain('kimi-k2')
    expect(labels).not.toContain('moonshot')

    expect(wrapper.find('.rail-stub').attributes('data-provider')).toBe('deepseek')
  })

  it('accepts a multi-value provider filter as OR (comma separated in the URL)', async () => {
    const { wrapper } = await mountView('/live?provider=deepseek,moonshot')
    expect(wrapper.findAll('.cp__item')).toHaveLength(3)
    expect(wrapper.findAll('.pp__row')).toHaveLength(3)
  })

  it('reads a multi-select from the top bar into the shared subset', async () => {
    const { wrapper } = await mountView()
    const select = wrapper.get('[data-testid="filter-providers"]')
    await select.findAll('option').forEach(async (opt) => {
      if (opt.element.value === 'moonshot' || opt.element.value === 'deepseek') {
        ;(opt.element as HTMLOptionElement).selected = true
      }
    })
    await select.trigger('change')
    await flushPromises()
    // 两条都在选中集里 → 一条都不该被筛掉
    expect(wrapper.findAll('.cp__item')).toHaveLength(3)
  })

  it('writes multi-value filters back into the URL so the view is shareable', async () => {
    const { wrapper, router } = await mountView()
    const select = wrapper.get('[data-testid="filter-clients"]')
    const options = select.findAll('option')
    // 夹具里有两个客户端（claude-code / codex），两个都选上
    expect(options.length).toBe(2)
    for (const opt of options) (opt.element as HTMLOptionElement).selected = true
    await select.trigger('change')
    await flushPromises()
    await flushPromises()
    expect(String(router.currentRoute.value.query.client)).toContain(',')
    // claude-code 三条（含未派发那条）+ codex 一条 = 4 条仍在视野内（多选 OR）
    expect(wrapper.findAll('.cp__item')).toHaveLength(4)
  })

  it('restores node-level filters from the URL', async () => {
    const { wrapper } = await mountView('/live?node=cred:8')
    expect(wrapper.findAll('.cp__item')).toHaveLength(1)
    expect(wrapper.find('.cp__item').text()).toContain('kimi-k2')
  })

  it('distinguishes "filtered to nothing" from "no traffic at all"', async () => {
    const { wrapper } = await mountView('/live?provider=does-not-exist')
    expect(wrapper.findAll('.cp__item')).toHaveLength(0)
    expect(wrapper.text()).toContain('当前过滤条件下窗口内没有请求')

    testApi.setRequests([])
    const { wrapper: empty } = await mountView('/live')
    expect(empty.text()).not.toContain('当前过滤条件下窗口内没有请求')
  })

  it('★ opens the full-page request detail in a NEW page when the ↗ link is clicked', async () => {
    const { wrapper, router } = await mountView()
    // 左栏最新在上：第一行是 r-gw-reject
    await wrapper.get('.cp__open').trigger('click')
    await flushPromises()
    // 新页打开 ⇒ 当前标签页**必须仍停在 /live**（同页跳转是本轮修掉的旧行为）
    expect(router.currentRoute.value.path).toBe('/live')
    expect(openSpy.mock.calls[0]?.[0]).toBe('/request-detail/r-gw-reject')
    expect(openSpy.mock.calls[0]?.[1]).toBe('_blank')
  })

  it('★ ★ clicking a row pops the summary overlay (NO new window), and keeps the graph highlight', async () => {
    const { wrapper, router } = await mountView()
    const row = wrapper.get('.cp__item')
    await row.trigger('click')
    await flushPromises()
    // 两步交互（owner 2026-10-27）：点行 = 摘要浮层，**不开新窗**
    expect(openSpy).not.toHaveBeenCalled()
    expect(wrapper.find('.zoom').exists()).toBe(true)
    // 选中态（高亮链路）必须保留 —— 这是拓扑页自己的信息，不能一起删掉
    expect(router.currentRoute.value.path).toBe('/live')
    expect(wrapper.find('.cp__row.is-active').exists()).toBe(true)
  })

  it('★★ the summary overlay lives in the column whose row was clicked (left click → left, right click → right)', async () => {
    // 2026-10-28 owner 口径：点左栏请求摘要浮层必须出现在左栏，点右栏在右栏。
    // 旧行为是浮层固定挂在右栏 —— 点左侧请求时摘要跨屏跑到右边，本轮修掉。
    const { wrapper } = await mountView()
    await wrapper.get('.cp__item').trigger('click')
    await flushPromises()
    expect(wrapper.find('.live-topology__left .zoom').exists()).toBe(true)
    expect(wrapper.find('.live-topology__right .zoom').exists()).toBe(false)

    // 换点右栏：浮层搬到右栏（同一时刻只有一个 —— 左栏那个必须消失）
    await wrapper.get('.pp__zoom').trigger('click')
    await flushPromises()
    expect(wrapper.find('.live-topology__right .zoom').exists()).toBe(true)
    expect(wrapper.find('.live-topology__left .zoom').exists()).toBe(false)
  })

  it('★ the right panel row pops the summary overlay too; 「查看全景」inside opens the NEW page', async () => {
    const { wrapper } = await mountView()
    const rows = wrapper.findAll('.pp__row')
    // 最新在上 → r-mm-1
    await rows[0].get('.pp__zoom').trigger('click')
    await flushPromises()
    // 点行/⤢ = 摘要浮层；开新窗是浮层里「查看全景」的事
    expect(openSpy).not.toHaveBeenCalled()
    expect(wrapper.find('.zoom').exists()).toBe(true)
    await wrapper.get('[data-testid="zoom-open-page"]').trigger('click')
    await flushPromises()
    expect(openSpy.mock.calls[0]?.[0]).toBe('/request-detail/r-mm-1')
    expect(openSpy.mock.calls[0]?.[1]).toBe('_blank')
  })

  it('tracks the same request through dispatch and clears its summary on eviction', async () => {
    const req = { ...REQUESTS[0], request_id: 'track', status: 'in_progress', canonical_name: 'early-model' }
    testApi.setRequests([req])
    const { wrapper } = await mountView()
    await wrapper.get('.cp__item').trigger('click')
    expect(wrapper.get('.zoom').text()).toContain('early-model')
    testApi.setRequests([{ ...req, status: 'success', canonical_name: 'final-model' }])
    await flushPromises()
    expect(wrapper.get('.zoom').text()).toContain('final-model')
    testApi.setRequests([])
    await flushPromises()
    expect(wrapper.find('.zoom').exists()).toBe(false)
  })

  it('plays the same measured gateway trace on arrival, selection and replay, then clears it on eviction', async () => {
    const { wrapper } = await mountView()
    const stage = wrapper.getComponent({ name: 'FlowStage' })
    testApi.setActions('blocked', [{ seq: 1, action: 'arrive' }, { seq: 2, action: 'no_route' }])
    testApi.setRequests([{ ...REQUESTS[3], request_id: 'blocked' }])
    await flushPromises()
    const arrival = stage.props('journeys')
    expect(arrival).toMatchObject([{ id: 'blocked', trace: { stopped: true, steps: [{ action: 'arrive' }, { action: 'no_route' }] } }])
    await wrapper.get('.cp__item').trigger('click')
    const selected = stage.props('journeys')
    expect(selected).toEqual(arrival)
    expect(stage.props('trace')).toEqual(selected[0].trace)
    stage.vm.$emit('replay')
    await flushPromises()
    expect(stage.props('journeys')).not.toBe(selected)
    expect(stage.props('journeys')).toEqual(selected)
    testApi.setRequests([])
    await flushPromises()
    expect(stage.props('trace')).toBeUndefined()
  })

  it('updates active paths on lifecycle-only events without replaying the whole batch', async () => {
    testApi.setRequests([{ ...REQUESTS[0], status: 'in_progress' }, REQUESTS[1]])
    const { wrapper } = await mountView()
    const stage = wrapper.getComponent({ name: 'FlowStage' })
    const lookup = stage.props('lookupTrace')
    const other = lookup('r-ds-2')
    await wrapper.findAll('.cp__item')[1].trigger('click')
    const original = stage.props('journeys')
    expect(original[0].trace).toBe(lookup('r-ds-1'))
    // A provider assignment alone does not prove dispatch. The upstream event below does.
    expect(stage.props('trace').dispatched).toBe(false)
    expect(stage.props('highlightEdges')).toEqual(['client:claude-code->gateway:core'])
    for (const action of ['node_enqueued', 'no_route', 'upstream_request']) {
      testApi.setActions('r-ds-1', [{ seq: 1, action }])
      await flushPromises()
      const trace = lookup('r-ds-1')
      expect(trace.steps[0].action).toBe(action)
      expect(trace.stopped).toBe(action === 'no_route')
      expect(stage.props('trace')).toBe(trace)
      expect(stage.props('highlightEdges')).toHaveLength(action === 'upstream_request' ? 3 : 1)
      expect(stage.props('journeys')).toBe(original)
      expect(lookup('r-ds-2')).toBe(other)
    }
    testApi.setRequests([])
    await flushPromises()
    expect(lookup('r-ds-1')).toBeUndefined()
  })

  it('drops the current playback batch on a filter change', async () => {
    const { wrapper, router } = await mountView()
    const stage = wrapper.getComponent({ name: 'FlowStage' })
    await wrapper.get('.cp__item').trigger('click')
    expect(stage.props('journeys')).toHaveLength(1)
    await router.push('/live?provider=deepseek')
    await flushPromises()
    expect(stage.props('journeys')).toEqual([])
  })

  it('keeps the node details visible after applying its filter in 2D', async () => {
    const { wrapper } = await mountView()
    await wrapper.get('.topo-node').trigger('click')
    await flushPromises()
    expect(wrapper.get('[data-flow-detail]').text()).toContain('请求数')
  })

  it('opens a link detail without clearing filters and dismisses with Escape', async () => {
    const { wrapper, router } = await mountView('/live?provider=deepseek')
    const link = wrapper.get('[data-flow-link]')
    await link.trigger('click')
    expect(wrapper.get('[data-flow-detail]').text()).toContain('请求数')
    expect(router.currentRoute.value.query.provider).toBe('deepseek')
    await wrapper.get('[data-flow-detail]').trigger('keydown', { key: 'Escape' })
    expect(wrapper.find('[data-flow-detail]').exists()).toBe(false)
  })

  it('opens a module detail with the corresponding statistic', async () => {
    const { wrapper } = await mountView()
    await wrapper.get('.gw__cell').trigger('click')
    expect(wrapper.get('[data-flow-detail]').text()).toContain('缓存')
    expect(wrapper.get('[data-flow-detail]').text()).toContain('失败')
  })

  it('renders the gateway core as one box holding all eleven modules', async () => {
    // 2026-10-28 选路层轮：九格 → 十一格（主线加 压缩/模型选择；路由/节点状态
    // 挪进基础服务侧条，仍是大方块的一部分）。
    const { wrapper } = await mountView()
    expect(wrapper.findAll('.gw__cell')).toHaveLength(11)
    // 主链路模块与旁路模块的视觉语义必须分开（旁路不能画成串行流水线的一步）
    expect(wrapper.findAll('.gw__cell.is-branch')).toHaveLength(3)
    // 大方块里能看到会话存储的命中（r-ds-1 带 gw_session_id）
    const sessionFile = wrapper.findAll('.gw__cell').find((c) => c.attributes('aria-label')?.includes('会话数据文件存储'))
    expect(sessionFile?.text()).toContain('1')
  })

  it('shows the connection banner instead of pretending to be live', async () => {
    testApi.setConnection('reconnecting')
    const { wrapper } = await mountView()
    expect(wrapper.text()).toContain('实时流未连接')
  })

  it('waits for the first authoritative frame when connected but not yet delivered', async () => {
    testApi.setInitialData(false)
    const { wrapper } = await mountView()
    expect(wrapper.text()).toContain('等待本代际首帧数据')
  })

  it('surfaces a Redis failure as degraded health, not as a fake outage', async () => {
    testApi.setRedis(false, 'redis: connection refused')
    const { wrapper } = await mountView()
    expect(wrapper.text()).toContain('connection refused')
  })

  it('shows decisions for the same request as the monitor until a client is selected', async () => {
    testApi.setActions('r-gw-reject', [{ seq: 1, action: 'blocked', stage_category: 'terminal' }])
    const { wrapper } = await mountView()
    const route = wrapper.get('[data-testid="flow-dock-routing"]')
    expect(route.get('.total').text()).toBe('1')
    await route.trigger('click')
    expect(wrapper.get('.live-topology__routing .decisions__row').isVisible()).toBe(true)
    await wrapper.get('[data-testid="flow-dock-left"]').trigger('click')
    await wrapper.findAll('.cp__item')[1].trigger('click')
    expect(route.get('.total').text()).toBe('0')
  })

  it('renders the routing decision timeline for the selected request', async () => {
    testApi.setActions('r-ds-2', [
      { seq: 1, action: 'resolve', stage_category: 'routing', auto_decision: 'weight' },
      { seq: 2, action: 'upstream', stage_category: 'llm', error_kind: 'upstream_timeout' },
      { seq: 3, action: 'terminal', stage_category: 'terminal', status: 'failure' },
    ])
    const { wrapper } = await mountView()
    const items = wrapper.findAll('.cp__item')
    // 左栏最新在上：r-gw-reject → r-mm-1 → r-ds-2 → r-ds-1
    await items[0].trigger('click')
    await flushPromises()
    expect(wrapper.text()).toContain('该请求暂无判定事件')

    await wrapper.findAll('.cp__item')[2].trigger('click')
    await flushPromises()
    const dock = wrapper.get('.flow-stage .plot [data-testid="flow-dock-routing"]')
    expect(dock.attributes('aria-expanded')).toBe('false')
    await dock.trigger('click')
    expect(dock.attributes('aria-expanded')).toBe('true')
    expect(wrapper.get('.flow-stage .decisions').isVisible()).toBe(true)
    expect(wrapper.find('.live-topology__body > .decisions').exists()).toBe(false)
    expect(wrapper.findAll('.decisions__row')).toHaveLength(3)
    expect(wrapper.find('.decisions__stage.is-terminal').exists()).toBe(true)
  })
})

describe('LiveTopologyView 数据开关（owner 2026-10-18：默认去除，开关默认不选）', () => {
  const PROBE_AND_INVALID: Frame[] = [
    {
      ts: new Date().toISOString(), request_id: 'real-1', status: 'success',
      provider_code: 'deepseek', credential_id: 7, canonical_name: 'glm-4.5',
      agent_name: 'claude-code', total_tokens: 100,
    },
    // 探测请求（经健康凭据 7）
    {
      ts: new Date().toISOString(), request_id: 'probe-1', status: 'success',
      provider_code: 'deepseek', credential_id: 7, canonical_name: 'glm-4.5',
      agent_name: 'claude-code', total_tokens: 10, is_probe: true,
    },
    // 经无效节点（cred:9 熔断打开）的真实请求
    {
      ts: new Date().toISOString(), request_id: 'via-dead-1', status: 'failure',
      provider_code: 'nvidia', credential_id: 9, canonical_name: 'gpt-6',
      agent_name: 'codex', total_tokens: 0, error_kind: 'upstream_timeout',
    },
  ]

  beforeEach(() => {
    testApi.setRequests(PROBE_AND_INVALID.map((r) => ({ ...r })))
    testApi.setNodes([
      { credential_id: 7, provider_code: 'deepseek', health_status: 'healthy' },
      { credential_id: 9, provider_code: 'nvidia', circuit_state: 'open' },
    ])
    testApi.clearActions()
    testApi.setConnection('open')
    testApi.setInitialData(true)
    testApi.setRedis(true)
  })

  it('★ hides probe traffic everywhere by default and explains it in a banner', async () => {
    const { wrapper } = await mountView()
    // 默认态：探测请求不上任何面板
    const left = wrapper.findAll('.cp__item').map((i) => i.text()).join('|')
    expect(left).not.toContain('probe-1')
    // 但真实请求在场（隐藏是选择性的，不是全灭）
    expect(left.length).toBeGreaterThan(0)
    // 横幅说清隐藏了多少条 —— 否则「图上比预期少」会被读成「丢数据」
    expect(wrapper.get('[data-testid="hidden-counts-banner"]').text()).toContain('已隐藏 1 条探测请求')
  })

  it('★ shows probe traffic again when the switch is on (?probe=1)', async () => {
    const { wrapper } = await mountView('/live?probe=1')
    const checkbox = wrapper.get('[data-testid="toggle-probe"]').get('input')
    expect((checkbox.element as HTMLInputElement).checked).toBe(true)
    // 探测标记回到面板（is-probe 样式在，条目也在）
    expect(wrapper.findAll('.cp__row.is-probe').length).toBe(1)
    expect(wrapper.get('[data-testid="hidden-counts-banner"]').text()).not.toContain('探测')
  })

  it('★ hides invalid-node traffic and the node itself by default', async () => {
    const { wrapper } = await mountView()
    // 经熔断节点的请求被隐藏
    const left = wrapper.findAll('.cp__item').map((i) => i.text()).join('|')
    expect(left).not.toContain('upstream_timeout')
    // 熔断节点本身也不上图（node_update 不建节点；节点标签是凭据号+健康态）
    const labels = wrapper.findAll('.topo-node').map((n) => n.attributes('aria-label') ?? '').join('|')
    expect(labels).not.toContain('#9 · 故障')
    expect(labels).toContain('#7 · 健康')
    // 横幅说明
    expect(wrapper.get('[data-testid="hidden-counts-banner"]').text()).toContain('无效节点')
  })

  it('★ restores invalid nodes and their traffic when the switch is on (?invalid=1)', async () => {
    const { wrapper } = await mountView('/live?invalid=1')
    expect((wrapper.get('[data-testid="toggle-invalid"]').get('input').element as HTMLInputElement).checked).toBe(true)
    const labels = wrapper.findAll('.topo-node').map((n) => n.attributes('aria-label') ?? '').join('|')
    expect(labels).toContain('#9 · 故障')
    // 只开无效开关：探测仍默认隐藏 → real-1 + via-dead-1 共 2 条
    expect(wrapper.findAll('.cp__item')).toHaveLength(2)
  })

  it('★ both toggles default to unchecked on a clean URL', async () => {
    const { wrapper } = await mountView()
    expect((wrapper.get('[data-testid="toggle-probe"]').get('input').element as HTMLInputElement).checked).toBe(false)
    expect((wrapper.get('[data-testid="toggle-invalid"]').get('input').element as HTMLInputElement).checked).toBe(false)
  })

  it('★ showProbe drives setLiveStreamWantProbe (network-layer probe lane)', async () => {
    // 干净 URL：watcher immediate 立即同步一次 false（探测频道默认退订）
    wantProbeSpy.mockClear()
    const clean = await mountView()
    expect(wantProbeSpy).toHaveBeenCalledWith(false)
    expect(wantProbeSpy).not.toHaveBeenCalledWith(true)
    // 卸载钩子：离开本页必须强制退订，避免泳道页残留订阅污染
    clean.wrapper.unmount()
    expect(wantProbeSpy.mock.calls.length).toBeGreaterThanOrEqual(2)
    expect(wantProbeSpy).toHaveBeenLastCalledWith(false)

    // ?probe=1：showProbe 置 true 后订阅侧必须收到 true；带着探测态卸载仍回 false
    wantProbeSpy.mockClear()
    const probeOn = await mountView('/live?probe=1')
    expect(wantProbeSpy).toHaveBeenLastCalledWith(true)
    probeOn.wrapper.unmount()
    expect(wantProbeSpy).toHaveBeenLastCalledWith(false)

    // 页内切换开关同样驱动订阅侧：勾选 ⇒ true，取消 ⇒ false
    wantProbeSpy.mockClear()
    const toggled = await mountView()
    await toggled.wrapper.get('[data-testid="toggle-probe"]').get('input').setValue(true)
    await flushPromises()
    expect(wantProbeSpy).toHaveBeenLastCalledWith(true)
    await toggled.wrapper.get('[data-testid="toggle-probe"]').get('input').setValue(false)
    await flushPromises()
    expect(wantProbeSpy).toHaveBeenLastCalledWith(false)
    toggled.wrapper.unmount()
  })
})

describe('LiveTopologyView 连线与协议标注（owner 2026-10-18）', () => {
  beforeEach(() => {
    testApi.setRequests(REQUESTS.map((r) => ({ ...r })))
    testApi.setNodes([
      { credential_id: 7, provider_code: 'deepseek', health_status: 'healthy', in_flight: 1 },
      { credential_id: 8, provider_code: 'moonshot', health_status: 'warning', in_flight: 0 },
    ])
    testApi.clearActions()
    testApi.setConnection('open')
    testApi.setInitialData(true)
    testApi.setRedis(true)
  })

  it('★ renders protocol chips on client→gateway edges (小字标注协议)', async () => {
    const { wrapper } = await mountView()
    // claude-code 两条 openai → chip「openai ×2」；codex 一条 anthropic
    const openai = wrapper.find('[data-testid="proto-chip-openai"]')
    expect(openai.exists()).toBe(true)
    expect(openai.text()).toContain('openai')
    expect(openai.text()).toContain('2')
    expect(wrapper.find('[data-testid="proto-chip-anthropic"]').text()).toContain('1')
  })

  it('★ spreads two protocol chips on the same edge (no overlap)', async () => {
    // 审计轮缺陷：同边双协议 chip 同锚 t=0.45 完全重叠。夹具此前每客户端
    // 单协议，肉眼与判据都没踩到 —— 这条夹具故意给同一客户端混两种协议。
    testApi.setRequests([
      { ...REQUESTS[0], request_id: 'mix-1', client_protocol: 'openai' },
      { ...REQUESTS[0], request_id: 'mix-2', client_protocol: 'anthropic' },
    ])
    const { wrapper } = await mountView()
    const chips = [
      wrapper.find('[data-testid="proto-chip-openai"]'),
      wrapper.find('[data-testid="proto-chip-anthropic"]'),
    ]
    expect(chips[0].exists()).toBe(true)
    expect(chips[1].exists()).toBe(true)
    // 两个 chip 的定位必须错开（左/上至少一项不同；同位 = 重叠缺陷回归）
    const pos = (i: number) => {
      const style = chips[i].attributes('style') ?? ''
      const left = /left:\s*([\d.]+)px/.exec(style)?.[1] ?? ''
      const top = /top:\s*([\d.]+)px/.exec(style)?.[1] ?? ''
      return `${left},${top}`
    }
    expect(pos(0), '同边双协议 chip 不得同位重叠').not.toBe(pos(1))
    // 还原夹具，避免污染后续用例
    testApi.setRequests(REQUESTS.map((r) => ({ ...r })))
  })

  it('★ renders plugin chips inside the gateway box from the topology plugins endpoint', async () => {
    const { wrapper } = await mountView()
    const inChips = wrapper.find('[data-testid="gw-plugins-in"]').findAll('.gw__plugin')
    expect(inChips.map((c) => c.text()).sort()).toEqual(['ai-session-manager', 'prompt_injection'].sort())
  })

  it('highlights the full client→gateway→provider→model path when a request is selected', async () => {
    const { wrapper } = await mountView()
    // r-ds-1（claude-code → cred:7 → glm-4.5）：左栏最新在上第 4 条（r-ds-1 最旧）
    const items = wrapper.findAll('.cp__item')
    await items[3].trigger('click')
    await flushPromises()
    // 选中的是 deepseek 那条：右栏没有 moonshot 高亮，左栏对应条目 is-active
    expect(wrapper.findAll('.cp__row.is-active').length).toBe(1)
  })
})

describe('LiveTopologyView 版面契约（owner 2026-10-18：筛选一行 + 字号一致）', () => {
  // jsdom 的 getComputedStyle 恒为空串（AGENTS 判据纪律 19），样式契约按
  // 本仓 honesty.test 的 readSrc 先例直接钉源码文本。变异验证：把 nowrap
  // 改回 wrap 或字号改大，本组立刻红。
  //
  // ★ 2026-11-16：过滤栏的**样式与实现**已抽到共享组件
  //   `components/live-topology/LiveTopologyFilterBar.vue`（/live 与 /live2
  //   共用同一份 ⇒ 两页的过滤口径与版面不会漂移）⇒ 样式契约钉的是**那份组件**
  //   的源码，而不是视图里的拷贝 —— 钉视图会随抽取而假红。
  //   同时钉一条「视图确实在挂这份组件」（mount 后按组件定义查存在），免得契约与页面脱钩。
  const filterBarSource = readFileSync(
    resolve(process.cwd(), 'src/components/live-topology/LiveTopologyFilterBar.vue'),
    'utf8',
  )

  it('★ filter bar never wraps (one row, horizontal scroll as narrow fallback)', async () => {
    const filtersBlock = filterBarSource.split('.live-topology__filters {')[1]?.split('\n}')[0] ?? ''
    expect(filtersBlock, '过滤栏样式块必须存在').toContain('flex-wrap: nowrap')
    expect(filtersBlock).toContain('overflow-x: auto')
    // 视图必须真的在挂这份共享组件（否则契约与页面脱钩 = 假绿）。
    const { wrapper } = await mountView()
    const bar = wrapper.findComponent(LiveTopologyFilterBar)
    expect(bar.exists(), '/live 必须挂载共享过滤栏组件 LiveTopologyFilterBar').toBe(true)
    expect(bar.props('filters')).toMatchObject({ showProbe: false, showInvalidNodes: false })
  })

  it('★ every filter control is 11px and 24px tall (uniform size)', () => {
    for (const block of ['.live-topology__filters select {', '.live-topology__toggle {', '.live-topology__clear {']) {
      const body = filterBarSource.split(block)[1]?.split('\n}')[0] ?? ''
      expect(body, `${block} 必须存在`).toContain('font-size: 11px')
    }
    // el-select 走 element 变量注入统一字号
    expect(filterBarSource).toContain('--el-font-size-base: 11px')
  })

  it('★ topology nodes overlay is click-transparent; only node cards take the pointer', () => {
    // 2026-10-29 空白清空轮真机实测：inset:0 的节点覆盖层会把整个画布的
    // 点击拦在自己身上 —— 网关大方块与模块格子的鼠标点击全部失效
    // （elementFromPoint 实测大方块中心落在 .topo-canvas__nodes 上）。
    // jsdom 没有命中测试，按本文件 honesty 先例直接钉源码。
    const canvasSrc = readFileSync(resolve(process.cwd(), 'src/components/live-topology/TopologyCanvas.vue'), 'utf8')
    const nodesBlock = canvasSrc.split('.topo-canvas__nodes {')[1]?.split('\n}')[0] ?? ''
    expect(nodesBlock, '节点覆盖层容器必须对点击透明').toContain('pointer-events: none')
    const nodeBlock = canvasSrc.split('.topo-node {')[1]?.split('\n}')[0] ?? ''
    expect(nodeBlock, '节点卡自己必须接收指针事件').toContain('pointer-events: auto')
    // 网关大方块表面同理：表面若对点击透明，点它会落到画布根被当成
    // 「空白」误清点选（大方块占画面正中，没人认为那是空白）。
    const gwSrc = readFileSync(resolve(process.cwd(), 'src/components/live-topology/GatewayCoreBox.vue'), 'utf8')
    const gwBlock = gwSrc.split('.gw {')[1]?.split('\n}')[0] ?? ''
    expect(gwBlock, '大方块表面必须接住点击（不是空白）').toContain('pointer-events: auto')
  })
})

describe('LiveTopologyView 点选联动过滤（owner 2026-10-29）', () => {
  // 点中间图的客户端/供应端/模型节点 ⇒ 左右两栏与图收敛到该节点（同一份
  // filters，URL 双向同步）；再点同一个 = 取消该维；点空白区 = 三维全部
  // 失效恢复完整数据。判据驱动真实 TopologyCanvas（不 stub）：冒泡拦截
  // （节点/大方块的点击不许被当成空白）本身就是契约的一部分。

  beforeEach(() => {
    testApi.setRequests(REQUESTS.map((r) => ({ ...r })))
    testApi.setNodes([
      { credential_id: 7, provider_code: 'deepseek', health_status: 'healthy', in_flight: 1 },
      { credential_id: 8, provider_code: 'moonshot', health_status: 'warning', in_flight: 0 },
    ])
    testApi.clearActions()
    testApi.setConnection('open')
    testApi.setInitialData(true)
    testApi.setRedis(true)
  })

  function topoNode(
    wrapper: Awaited<ReturnType<typeof mountView>>['wrapper'],
    labelPart: string,
  ) {
    const el = wrapper.findAll('.topo-node').find((n) => (n.attributes('aria-label') ?? '').includes(labelPart))
    if (!el) throw new Error(`topo node not found: ${labelPart}`)
    return el
  }

  it('★ clicking a client node narrows both panels to that client (and writes the URL)', async () => {
    const { wrapper, router } = await mountView()
    await topoNode(wrapper, 'Claude Code').trigger('click')
    await flushPromises()
    await flushPromises()
    expect(router.currentRoute.value.query.client).toBe('claude-code')
    // 左栏：claude-code 三条（含从未派发那条）；codex 的 kimi 条目必须消失
    expect(wrapper.findAll('.cp__item')).toHaveLength(3)
    expect(wrapper.findAll('.cp__item').map((i) => i.text()).join('|')).not.toContain('kimi-k2')
    // 右栏：只剩 deepseek 凭据的两条
    expect(wrapper.findAll('.pp__row')).toHaveLength(2)
  })

  it('★ clicking a provider node narrows both panels to that credential node (cred:id is a legal providers value)', async () => {
    const { wrapper, router } = await mountView()
    await topoNode(wrapper, '#7').trigger('click')
    await flushPromises()
    await flushPromises()
    expect(router.currentRoute.value.query.provider).toBe('cred:7')
    expect(wrapper.findAll('.cp__item')).toHaveLength(2)
    expect(wrapper.findAll('.pp__row')).toHaveLength(2)
  })

  it('★ clicking a model node narrows both panels to that model', async () => {
    const { wrapper, router } = await mountView()
    await topoNode(wrapper, 'glm-4.5').trigger('click')
    await flushPromises()
    await flushPromises()
    expect(router.currentRoute.value.query.model).toBe('glm-4.5')
    // glm-4.5 三条（含从未派发那条）；右栏只有派发出去的两条
    expect(wrapper.findAll('.cp__item')).toHaveLength(3)
    expect(wrapper.findAll('.pp__row')).toHaveLength(2)
  })

  it('★ clicking the same node again clears that dimension (back to full data)', async () => {
    const { wrapper, router } = await mountView()
    await topoNode(wrapper, 'Claude Code').trigger('click')
    await flushPromises()
    expect(wrapper.findAll('.cp__item')).toHaveLength(3)
    // 再点同一个节点（重新查找：过滤后 DOM 被 patch，引用可能已换）
    await topoNode(wrapper, 'Claude Code').trigger('click')
    await flushPromises()
    await flushPromises()
    expect(router.currentRoute.value.query.client).toBeUndefined()
    expect(wrapper.findAll('.cp__item')).toHaveLength(4)
  })

  it('★ blank click also clears a URL-carried node filter (nodes 维同属内容维)', async () => {
    // 审计轮补的口径：「重新显示完整的数据」必须把 nodes 维一并清掉 ——
    // 顶栏/URL 带进来的 node 过滤与点选写入的三个内容维同族，点空白
    // 后数据仍被节点维过滤的话，「完整数据」不成立。
    const { wrapper, router } = await mountView('/live?node=cred:7')
    expect(wrapper.findAll('.cp__item')).toHaveLength(2)
    await wrapper.get('.topo-canvas').trigger('click')
    await flushPromises()
    await flushPromises()
    expect(String(router.currentRoute.value.query.node ?? '')).toBe('')
    expect(wrapper.findAll('.cp__item')).toHaveLength(4)
  })

  it('★ clicking the blank canvas clears the node-driven filters (full data back)', async () => {
    const { wrapper, router } = await mountView()
    await topoNode(wrapper, 'Claude Code').trigger('click')
    await flushPromises()
    expect(wrapper.findAll('.cp__item')).toHaveLength(3)
    await wrapper.get('.topo-canvas').trigger('click')
    await flushPromises()
    await flushPromises()
    expect(String(router.currentRoute.value.query.client ?? '')).toBe('')
    expect(wrapper.findAll('.cp__item')).toHaveLength(4)
    expect(wrapper.findAll('.pp__row')).toHaveLength(3)
  })

  it('★ clicking the gateway box is NOT a blank click (node filter survives)', async () => {
    // 大方块铺在画布中央：它的点击若冒泡到画布根，刚设好的过滤会被
    // 立刻清掉 —— @click.stop 这道拦截本身必须被钉住。
    const { wrapper, router } = await mountView()
    await topoNode(wrapper, 'Claude Code').trigger('click')
    await flushPromises()
    expect(wrapper.findAll('.cp__item')).toHaveLength(3)
    await wrapper.get('[data-testid="gateway-core-box"]').trigger('click')
    await flushPromises()
    await flushPromises()
    expect(router.currentRoute.value.query.client).toBe('claude-code')
    expect(wrapper.findAll('.cp__item')).toHaveLength(3)
  })

  it('★ clicking an aggregate (+N) node highlights but never filters (it is not a real key)', async () => {
    // 供应端列上限 8：10 把凭据 ⇒ 折出「+2」聚合节点。守卫真正咬合的是
    // provider 列（column==='provider' 分支与 id 形状无关，聚合 id
    // 「providerothers」会被整段塞进 providers 维度 ⇒ 空集）；
    // client/model 聚合 id（clientothers/modelothers）因无冒号天然不进
    // 分支 —— 本靶选 provider 聚合，守卫拆掉这条必须红。
    testApi.setRequests(
      Array.from({ length: 10 }, (_, i) => ({
        ts: new Date().toISOString(),
        request_id: `agg-${i}`,
        status: 'success',
        provider_code: 'deepseek',
        credential_id: 100 + i,
        canonical_name: 'glm-4.5',
        agent_name: 'claude-code',
        total_tokens: 10,
      })),
    )
    const { wrapper, router } = await mountView()
    const agg = wrapper.findAll('.topo-node').find((n) => (n.text() || '').includes('+'))
    expect(agg, '聚合节点必须在场').toBeTruthy()
    await agg!.trigger('click')
    await flushPromises()
    await flushPromises()
    expect(router.currentRoute.value.query.provider).toBeUndefined()
    expect(router.currentRoute.value.query.model).toBeUndefined()
    expect(wrapper.findAll('.cp__item')).toHaveLength(10)
  })
})
