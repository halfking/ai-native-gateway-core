// The live diagram alone enters fullscreen, including its request docks and controls.
import { describe, expect, it, vi, beforeAll, beforeEach, afterEach } from 'vitest'
import { mount, flushPromises } from '@vue/test-utils'
import { createI18n } from 'vue-i18n'
import { createRouter, createMemoryHistory } from 'vue-router'
import LiveTopologyView from './LiveTopologyView.vue'
import liveStageTree from '../locales/zh-CN/liveStageTree'
import zhCN from '../locales/zh-CN/liveTopology'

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
  getProvidersToday: vi.fn().mockResolvedValue({ day_utc: '2026-10-17', totals: {}, items: [] }),
  getTopologyModelsToday: vi.fn().mockResolvedValue({ day_utc: '2026-10-17', items: [] }),
  getTopologyProviderKinds: vi.fn().mockResolvedValue({ items: [] }),
  getTopologyPlugins: vi.fn().mockResolvedValue({ builtin: [], external: [] }),
}))

vi.mock('../components/live-topology/StatsPanel.vue', () => ({
  default: {
  name: 'StatsPanelStub',
  props: ['activeClient', 'activeProvider', 'activeModel', 'inFlight', 'queueDepth'],
  template: '<div class="rail-stub"></div>',
},
}))

const i18n = createI18n({
  legacy: false,
  locale: 'zh-CN',
  messages: { 'zh-CN': { liveTopology: zhCN as never, liveStageTree: liveStageTree as never } },
})

/** jsdom 没有 Fullscreen API：桩掉并在触发后模拟 UA状态翻转 +事件派发。 */
let fullscreenTarget: Element | null = null
const listeners: Array<() => void> = []

beforeAll(() => {
  HTMLCanvasElement.prototype.getContext = (() => null) as unknown as HTMLCanvasElement['getContext']
  Object.defineProperty(document, 'fullscreenElement', {
  configurable: true,
  get: () => fullscreenTarget,
})
  ;(document as unknown as { requestFullscreen?: unknown }).requestFullscreen = undefined
  Element.prototype.requestFullscreen = vi.fn(function (this: Element) {
  fullscreenTarget = this
  queueMicrotask(() => {
  for (const fn of listeners) fn()
})
  return Promise.resolve()
})
  document.exitFullscreen = vi.fn(() => {
  fullscreenTarget = null
  queueMicrotask(() => {
  for (const fn of listeners) fn()
})
  return Promise.resolve()
})
})

beforeEach(() => {
  listeners.length =0
  fullscreenTarget = null
  const origAdd = document.addEventListener.bind(document)
  vi.spyOn(document, 'addEventListener').mockImplementation(((type: string, cb: EventListenerOrEventListenerObject) => {
  if (type === 'fullscreenchange') listeners.push(() => {
  if (typeof cb === 'function') cb(new Event('fullscreenchange'))
})
  return origAdd(type, cb)
}) as typeof document.addEventListener)
})

const mounted: Array<{ unmount: () => void }> = []

afterEach(() => {
  while (mounted.length) {
  const w = mounted.pop()
  try {
  w?.unmount()
} catch {
  // 已卸载过 —— 清理是卫生问题不是判据问题
}
}
  vi.restoreAllMocks()
  fullscreenTarget = null
})

async function mountView() {
  const router = createRouter({
  history: createMemoryHistory(),
  routes: [{ path: '/live', component: LiveTopologyView }],
})
  await router.push('/live')
  await router.isReady()
  const wrapper = mount(LiveTopologyView, { global: { plugins: [i18n, router] } })
  mounted.push(wrapper)
  await flushPromises()
  return wrapper
}

describe('中央动态图全屏（Fullscreen API）', () => {
  it('F1常驻全屏按钮存在（无过滤激活也渲染，i18n 文案 = 进入全屏）', async () => {
  const wrapper = await mountView()
  const btn = wrapper.find('[data-testid="fullscreen-enter"]')
  expect(btn.exists()).toBe(true)
  expect(btn.text()).toBe('进入全屏')
})

  it('F2 点按钮 → 仅对中央动态图调 requestFullscreen', async () => {
  const wrapper = await mountView()
  const root = wrapper.get('.flow-stage')
  await wrapper.find('[data-testid="fullscreen-enter"]').trigger('click')
  await flushPromises()
  expect(fullscreenTarget).toBe(root.element)
  expect(wrapper.find('.live-topology__bar [data-testid=fullscreen-enter]').exists()).toBe(false)
})

  it('F3 全屏后：动态图带 is-fullscreen 类、按钮文案切「退出全屏」', async () => {
  const wrapper = await mountView()
  await wrapper.find('[data-testid="fullscreen-enter"]').trigger('click')
  await flushPromises()
  expect(wrapper.find('.flow-stage.is-fullscreen').exists()).toBe(true)
  const exit = wrapper.find('[data-testid="fullscreen-exit"]')
  expect(exit.exists()).toBe(true)
  expect(exit.text()).toBe('退出全屏')
})

  it('F4 全屏态再点按钮 → exitFullscreen 且状态复位', async () => {
  const wrapper = await mountView()
  await wrapper.find('[data-testid="fullscreen-enter"]').trigger('click')
  await flushPromises()
  await wrapper.find('[data-testid="fullscreen-exit"]').trigger('click')
  await flushPromises()
  expect(document.exitFullscreen).toHaveBeenCalled()
  expect(wrapper.find('.flow-stage.is-fullscreen').exists()).toBe(false)
  expect(wrapper.find('[data-testid="fullscreen-enter"]').exists()).toBe(true)
})

  it('F5 全屏态卸载组件 →主动退出全屏（不带全屏态回壳布局）', async () => {
  const wrapper = await mountView()
  await wrapper.find('[data-testid="fullscreen-enter"]').trigger('click')
  await flushPromises()
  expect(fullscreenTarget).toBe(wrapper.get('.flow-stage').element)
  wrapper.unmount()
  expect(fullscreenTarget).toBeNull()
  expect(document.exitFullscreen).toHaveBeenCalled()
})
})

describe('图内全屏', () => {
  it('只放大图，保留图层、列表和其他操作，退出后复用原节点', async () => {
    const wrapper = await mountView()
    const diagram = wrapper.get('.flow-stage')
    const toggle = diagram.get('[data-flow-fullscreen]')
    const dock = diagram.get('[data-testid="flow-dock-left"]')
    await dock.trigger('click')
    expect(toggle.attributes('aria-label')).toBe('进入全屏')
    await toggle.trigger('click')
    await flushPromises()
    expect(fullscreenTarget).toBe(diagram.element)
    expect(wrapper.classes()).not.toContain('is-fullscreen')
    expect(toggle.attributes('aria-label')).toBe('退出全屏')
    expect(toggle.attributes('aria-pressed')).toBe('true')
    await toggle.trigger('click')
    await flushPromises()
    expect(fullscreenTarget).toBeNull()
    expect(toggle.attributes('aria-pressed')).toBe('false')
    expect(wrapper.get('.flow-stage').element).toBe(diagram.element)
    expect(dock.attributes('aria-expanded')).toBe('true')
  })

  it('浏览器取消全屏后同步按钮，卸载不退出其他元素的全屏', async () => {
    const wrapper = await mountView()
    const toggle = wrapper.get('[data-flow-fullscreen]')
    await toggle.trigger('click')
    await flushPromises()
    fullscreenTarget = null
    document.dispatchEvent(new Event('fullscreenchange'))
    await flushPromises()
    expect(toggle.attributes('aria-pressed')).toBe('false')
    fullscreenTarget = document.body
    wrapper.unmount()
    expect(fullscreenTarget).toBe(document.body)
  })

  it.each(['missing', 'rejected'])('原生全屏 %s 时占满视口，按 Escape 恢复', async reason => {
    const wrapper = await mountView()
    const diagram = wrapper.get('.flow-stage')
    const toggle = diagram.get('[data-flow-fullscreen]')
    Object.defineProperty(diagram.element, 'requestFullscreen', {
      value: reason === 'missing' ? undefined : () => Promise.reject(new Error('denied')),
    })
    await toggle.trigger('click')
    await flushPromises()
    expect(fullscreenTarget).toBeNull()
    expect(diagram.classes()).toContain('viewport-fullscreen')
    expect(toggle.attributes('aria-pressed')).toBe('true')
    document.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape' }))
    await flushPromises()
    expect(diagram.classes()).not.toContain('viewport-fullscreen')
    expect(toggle.attributes('aria-pressed')).toBe('false')
  })
})

it('全屏中五个辅助模块可点，任务识别、错误、会话与探测数据各自独立', async () => {
  const { requestsRef, actionsRef } = await import('../composables/liveStreamStore')
  const req = { ts: new Date().toISOString(), request_id: 'service-demo', agent_name: 'codex',
    gw_session_id: 'private-session', model: 'example', status: 'failure' as const, error_kind: 'no_candidate',
    is_auto_request: true, task_type: 'code' }
  requestsRef.value.push(req)
  actionsRef.value.set('service-demo', [
    { action: 'approval_decided', detail: { decision: 'pass' } },
    { action: 'route_resolved', detail: { auto_task_type: 'code', auto_confidence: '0.88' } },
  ])
  const view = await mountView()
  const diagram = view.get('.flow-stage')
  await diagram.get('[data-flow-fullscreen]').trigger('click')
  await flushPromises()
  expect(diagram.findAll('[data-service]')).toHaveLength(5)
  for (const [key, expected] of [
    ['governance', '放行'], ['intent', '88%'], ['analysis', 'no_candidate'],
    ['memora', '已关联会话'], ['probe', '已隐藏'],
  ]) {
    const target = diagram.get('[data-service=' + key + ']')
    await target.trigger('click')
    const panel = diagram.get('[data-flow-detail]')
    expect(panel.text()).toContain(expected)
    expect(panel.text()).not.toContain('private-session')
    await panel.get('header button').trigger('click')
  }
  await diagram.get('[data-service=probe]').trigger('click')
  await diagram.get('[data-service-probes]').trigger('click')
  await flushPromises()
  expect(diagram.get('[data-service=probe]').text()).not.toContain('已隐藏')
  expect(fullscreenTarget).toBe(diagram.element)
  requestsRef.value.splice(0)
  actionsRef.value.clear()
})
