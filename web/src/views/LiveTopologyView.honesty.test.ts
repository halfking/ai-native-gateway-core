// LiveTopologyView.honesty.test.ts — 展示诚实性判据（2026-10-17 审计轮）
//
// 这一轮审计修掉的都是**同一族**缺陷：把「不知道」画成了「知道」。
// 共同形态有两种 ——
//   ① 数字层面：把命中/缺失塞进「失败」位，于是正常状态被涂成故障红；
//   ② 呈现层面：算出来的量没人消费（窗口丢弃数），或容器没定位基准
//      （放大面板逃出本列压住别的区域）。
//
// 判据直接驱动真实组件 + mock 掉的 SSE 单例，不读源码。
// 每条判据都必须满足：**把被测逻辑改回审计前的形态，它立刻变红**。
//
// mock 工厂会被提升到文件顶部，refs 必须在工厂内部创建（hoist 报错经典形态）。

import { describe, expect, it, vi, beforeAll, beforeEach, afterEach } from 'vitest'
import { mount, flushPromises } from '@vue/test-utils'
import { createI18n } from 'vue-i18n'
import { createRouter, createMemoryHistory } from 'vue-router'
import { readFileSync } from 'node:fs'
import { resolve } from 'node:path'
import LiveTopologyView from './LiveTopologyView.vue'
import zhCN from '../locales/zh-CN/liveTopology'

/** 定位基准写在样式契约里，按仓库相对路径读（cwd = web/）。
 *  不用 import.meta.url：这套 vitest 配置下它不是 file scheme。 */
const readSrc = (rel: string) => readFileSync(resolve(process.cwd(), rel), 'utf8')

type Frame = Record<string, unknown>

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
    __test: {
      setRequests: (v: Frame[]) => (requestsRef.value = v),
      setNodes: (v: Frame[]) => (nodesRef.value = v),
      clearActions: () => actionsMap.clear(),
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
  getTopologyPlugins: vi.fn().mockResolvedValue({ builtin: [], external: [] }),
}))

import * as store from '../composables/liveStreamStore'

const testApi = (store as unknown as {
  __test: {
    setRequests: (v: Frame[]) => void
    setNodes: (v: Frame[]) => void
    clearActions: () => void
  }
}).__test

beforeAll(() => {
  HTMLCanvasElement.prototype.getContext = (() => null) as unknown as HTMLCanvasElement['getContext']
})

const i18n = createI18n({
  legacy: false,
  locale: 'zh-CN',
  messages: { 'zh-CN': { liveTopology: zhCN as never } },
})

const nowIso = () => new Date().toISOString()

/** 一小时前 —— 会被 5 分钟默认窗口丢掉。 */
const oldIso = () => new Date(Date.now() - 60 * 60_000).toISOString()

/** 已挂载的组件（★ 每个用例后统一 unmount ⇒ 见下面的 `afterEach`）。 */
const mounted: Array<{ unmount: () => void }> = []

afterEach(() => {
  // ★★ **必须 unmount**：★ 被测组件里有一个 `setInterval`（★ `LiveTopologyView.vue` 的 `spawnTimer`）
  //   ⇒ ⇒ 组件**只在 `onUnmounted` 里**清它 ⇒ ⇒ 测试不 unmount ⇒ ⇒ 定时器活过本文件
  //   ⇒ ⇒ ⇒ jsdom 环境销毁后再触发 ⇒ ⇒ `document is not defined` ⇒ ⇒ vitest 记【未捕获异常】
  //   ⇒ ⇒ ⇒ **用例本身全绿，但整包退出码 = 1**（★ 负载越高越容易撞上 ⇒ ⇒ **看起来像 flaky**）
  //   ⇒ ⇒ ⇒ 仓内先例：★ `src/composables/useLiveStreamUrl.test.ts` 逐个 `wrapper.unmount()`。
  while (mounted.length) {
    const w = mounted.pop()
    try {
      w?.unmount()
    } catch {
      // ★ 已经卸载过 ⇒ ⇒ 忽略（★ 清理是【卫生问题】，不该变成【判据问题】）
    }
  }
})

async function mountView(initialPath = '/live') {
  const router = createRouter({
    history: createMemoryHistory(),
    routes: [{ path: '/live', component: LiveTopologyView }],
  })
  await router.push(initialPath)
  await router.isReady()
  const wrapper = mount(LiveTopologyView, { global: { plugins: [i18n, router] } })
  mounted.push(wrapper)
  await flushPromises()
  return { wrapper, router }
}

/** 大方块里某个模块格的 DOM 文本（「模块名 + 计数」）。 */
function cellText(wrapper: Awaited<ReturnType<typeof mountView>>['wrapper'], prefix: string): string {
  const cell = wrapper.findAll('.gw__cell').find((c) => c.attributes('aria-label')?.startsWith(prefix))
  return cell?.get('.gw__cell-count').text() ?? ''
}

function cellClasses(wrapper: Awaited<ReturnType<typeof mountView>>['wrapper'], prefix: string): string[] {
  const cell = wrapper.findAll('.gw__cell').find((c) => c.attributes('aria-label')?.startsWith(prefix))
  return cell?.classes() ?? []
}

describe('LiveTopologyView 展示诚实性（本轮审计修复）', () => {
  beforeEach(() => {
    testApi.setNodes([
      { credential_id: 7, provider_code: 'deepseek', health_status: 'healthy' },
      { credential_id: 8, provider_code: 'moonshot', health_status: 'healthy' },
    ])
    testApi.clearActions()
  })

  it('★ 缓存命中时「缓存」格绝不显示为故障红', async () => {
    // 审计前的形态：命中数累加进 errors，而 GatewayCoreBox 用 errors>0 画红
    // ⇒ 缓存工作正常反而显示成「缓存故障」。
    testApi.setRequests([
      {
        ts: nowIso(), request_id: 'r-1', status: 'success',
        provider_code: 'deepseek', credential_id: 7, canonical_name: 'glm-4.5',
        agent_name: 'claude-code', cache_read_tokens: 2048, total_tokens: 3000,
      },
    ])
    const { wrapper } = await mountView()
    expect(cellClasses(wrapper, '缓存')).not.toContain('is-error')
    expect(cellClasses(wrapper, '缓存')).toContain('is-active')
    // 命中数照常显示（不是被「修」成 0）
    expect(cellText(wrapper, '缓存')).toBe('1')
  })

  it('★ 成功与在途流量不会让任何模块格变红', async () => {
    testApi.setRequests([
      { ts: nowIso(), request_id: 'a', status: 'success', provider_code: 'deepseek', credential_id: 7, agent_name: 'x', cache_read_tokens: 10 },
      { ts: nowIso(), request_id: 'b', status: 'in_progress', provider_code: 'deepseek', credential_id: 7, agent_name: 'x' },
    ])
    const { wrapper } = await mountView()
    for (const cell of wrapper.findAll('.gw__cell')) {
      expect(cell.classes(), `模块 ${cell.attributes('aria-label')} 不该变红`).not.toContain('is-error')
    }
  })

  it('★ 真失败仍然要把「错误记录」格标红（别把判据写得过宽）', async () => {
    testApi.setRequests([
      { ts: nowIso(), request_id: 'f1', status: 'failure', provider_code: 'deepseek', credential_id: 7, agent_name: 'x', error_kind: 'upstream_timeout' },
    ])
    const { wrapper } = await mountView()
    expect(cellClasses(wrapper, '错误记录')).toContain('is-error')
  })

  it('★ 窗口丢弃的请求必须说出来，不能让图静默变空', async () => {
    // droppedByWindow 之前只在 buildTopology 里累加、全仓无人消费：
    // 窗口调小后图变空，用户分不清「没流量」还是「被窗口丢了」。
    testApi.setRequests([
      { ts: nowIso(), request_id: 'fresh', status: 'success', provider_code: 'deepseek', credential_id: 7, agent_name: 'x' },
      { ts: oldIso(), request_id: 'stale-1', status: 'success', provider_code: 'deepseek', credential_id: 7, agent_name: 'x' },
      { ts: oldIso(), request_id: 'stale-2', status: 'success', provider_code: 'moonshot', credential_id: 8, agent_name: 'x' },
    ])
    const { wrapper } = await mountView()
    const banners = wrapper.findAll('.live-topology__banner').map((b) => b.text()).join(' ')
    expect(banners).toContain('2')
    expect(banners).toMatch(/窗口/)
  })

  it('★ 没有丢弃时不该凭空出现该提示', async () => {
    testApi.setRequests([
      { ts: nowIso(), request_id: 'fresh', status: 'success', provider_code: 'deepseek', credential_id: 7, agent_name: 'x' },
    ])
    const { wrapper } = await mountView()
    const banners = wrapper.findAll('.live-topology__banner').map((b) => b.text()).join(' ')
    expect(banners).not.toMatch(/落在当前时间窗口之外/)
  })

  it('★ 节点过滤收窄时「节点状态管理」格必须跟着收敛', async () => {
    // 审计前的形态：这格直接显示全局节点数（2），而旁边八格都是过滤后的量
    // ⇒ 筛到单一节点后，这格说「管 2 个节点」，图上却只有 1 个。
    testApi.setRequests([
      { ts: nowIso(), request_id: 'r-7', status: 'success', provider_code: 'deepseek', credential_id: 7, agent_name: 'x' },
      { ts: nowIso(), request_id: 'r-8', status: 'success', provider_code: 'moonshot', credential_id: 8, agent_name: 'x' },
    ])
    const { wrapper } = await mountView()
    expect(cellText(wrapper, '节点状态管理')).toBe('2')

    await wrapper.vm.$router.push('/live?node=cred%3A7')
    await flushPromises()
    expect(cellText(wrapper, '节点状态管理')).toBe('1')
  })

  it('floats the two summaries over the same plot, with both lists initially collapsed', async () => {
    const { wrapper } = await mountView()
    const plot = wrapper.get('.live-topology__body .flow-stage .plot')
    for (const side of ['left', 'right']) {
      const toggle = plot.get(`[data-testid="flow-dock-${side}"]`)
      expect(toggle.attributes('aria-expanded')).toBe('false')
      expect(plot.get('#' + toggle.attributes('aria-controls')).isVisible()).toBe(false)
    }
  })

  it('keeps both lists, stat docks and zoom details out of the stage layout at all breakpoints', () => {
    const view = readSrc('src/views/LiveTopologyView.vue')
    const dock = readSrc('src/components/live-topology/FlowDock.vue')
    const statsDock = readSrc('src/components/live-topology/FlowStatsDock.vue')
    // 2026-12-21 图内两侧轮：主区不再有图外 rail 三栏 —— body/stage 是单列
    // flex，中央图占满整行；请求/响应卡（FlowDock）、统计分类卡
    // （FlowStatsDock）和摘要浮层都是 plot 内的绝对定位浮层，不参与图的行高。
    expect(view).toMatch(/\.live-topology__body\s*\{[^}]*display:\s*flex/)
    expect(view).toMatch(/\.live-topology__stage\s*\{[^}]*display:\s*flex/)
    expect(view).not.toMatch(/\.live-topology__rail/)
    expect(view).not.toMatch(/grid-template-areas:\s*'clients stage outputs'/)
    expect(dock).toMatch(/\.docks\s*\{[^}]*position:\s*absolute/)
    expect(dock).toMatch(/\.drawer\s*\{[^}]*position:\s*absolute/)
    expect(dock).toMatch(/\.drawer\s*\{[^}]*height:\s*min\([^}]*100%/)
    expect(statsDock).toMatch(/\.stats-docks\s*\{[^}]*position:\s*absolute/)
    expect(statsDock).toMatch(/\.drawer\s*\{[^}]*position:\s*absolute/)
    expect(statsDock).toMatch(/height:\s*min\([^}]*100%/)
    expect(readSrc('src/components/live-topology/RequestZoomPanel.vue')).toMatch(/\.zoom\s*\{[^}]*position:\s*absolute/)
  })

  it('collapsing a list dismisses its summary and preserves the selected trace for replay', async () => {
    testApi.setRequests([{ ts: nowIso(), request_id: 'keep-selected', status: 'success', credential_id: 7, provider_code: 'deepseek', agent_name: 'x' }])
    const { wrapper } = await mountView()
    const toggle = wrapper.get('[data-testid="flow-dock-left"]')
    await toggle.trigger('click')
    await wrapper.get('.cp__item').trigger('click')
    expect(wrapper.get('.live-topology__left .zoom').isVisible()).toBe(true)
    await toggle.trigger('click')
    expect(wrapper.find('.zoom').exists()).toBe(false)
    expect(wrapper.getComponent({ name: 'FlowStage' }).props('selectedRequestId')).toBe('keep-selected')
    await toggle.trigger('click')
    expect(wrapper.get('.cp__row.is-active').isVisible()).toBe(true)
    expect(wrapper.find('.zoom').exists()).toBe(false)
  })

  it('★ 两步交互：点行弹摘要浮层且不开新窗；浮层里「查看全景」才开新窗', async () => {
    // owner 2026-10-27 口径：点行 → 内联摘要浮层（本页不跳转、不开新窗）；
    // 浮层里的「查看全景」→ 全页详情开新窗。2026-10-23 曾把点行直接开新窗，
    // 本条判据把两步流钉成事实 —— 点行若直接开窗，第一段断言立刻变红。
    const openSpy = vi.spyOn(window, 'open').mockReturnValue(null)
    testApi.setRequests([
      { ts: nowIso(), request_id: 'r-zoom', status: 'success', provider_code: 'deepseek', credential_id: 7, agent_name: 'claude-code' },
    ])
    const { wrapper } = await mountView()

    await wrapper.get('[data-testid="flow-dock-left"]').trigger('click')
    // 第一步：点左侧面板行 → 摘要浮层出现，**没有**开新窗
    expect(wrapper.find('.zoom').exists()).toBe(false)
    await wrapper.get('.cp__item').trigger('click')
    expect(wrapper.find('.zoom').exists()).toBe(true)
    expect(openSpy).not.toHaveBeenCalled()

    // 第二步：浮层里点「查看全景」→ 全页详情开新窗
    await wrapper.get('[data-testid="zoom-open-page"]').trigger('click')
    expect(openSpy).toHaveBeenCalledTimes(1)

    // 浮层 ✕ 关闭后回到无浮层状态
    await wrapper.get('.zoom__close').trigger('click')
    expect(wrapper.find('.zoom').exists()).toBe(false)

    openSpy.mockRestore()
  })

  it('★ 浮层出现即滚入视野：点行 → scrollIntoView({block:"nearest"})（2026-11-01 量具盲区轮）', async () => {
    // 浮层锚在列的 bottom 角；「列高=内容高」的布局形态下锚点可能离点击点
    // 很远 —— 用户点行了却看不见摘要（连报 6 轮的「旧行为」体感来源之一）。
    // 这条判据把「点行 = 看得见摘要」钉成行为事实：浮层一出现就必须滚入视野。
    testApi.setRequests([
      { ts: nowIso(), request_id: 'r-zoom-scroll', status: 'success', provider_code: 'deepseek', credential_id: 7, agent_name: 'claude-code' },
    ])
    const scrollSpy = vi.spyOn(Element.prototype, 'scrollIntoView').mockImplementation(() => {})
    const { wrapper } = await mountView()

    await wrapper.get('[data-testid="flow-dock-left"]').trigger('click')
    expect(scrollSpy).not.toHaveBeenCalled()
    await wrapper.get('.cp__item').trigger('click')
    expect(wrapper.find('.zoom').exists()).toBe(true)
    // ★ nearest：已可见时是 no-op —— 不许把用户已经摆好的滚动位置拽走。
    expect(scrollSpy).toHaveBeenCalledWith({ block: 'nearest' })

    // ✕ 关闭 → 再点另一行：重新滚入（浮层是 v-if 重建的，每次都要保证可见）。
    scrollSpy.mockClear()
    await wrapper.get('.zoom__close').trigger('click')
    await wrapper.get('.cp__item').trigger('click')
    expect(wrapper.find('.zoom').exists()).toBe(true)
    expect(scrollSpy).toHaveBeenCalledWith({ block: 'nearest' })

    scrollSpy.mockRestore()
  })
})
