// LogsTab.compactCount.test.ts —— 「共 N 条」在 compact（手机）形态下不许说假话。
//
// ★ 这条缺陷的来历（★ 2026-12-01 生产真载荷核验时当场读到 ★）：
//   顶部筛选条上的「共 N 条」绑的是 total ref；而 compact 路径不经过
//   load()（runQuery 在 isCompact 时直接 return）⇒ total 恒为 0
//   ⇒ 手机上永远显示「共 0 条」，而下面明明列着 50 张卡片。
//
// ★ 为什么值得钉：这条计数与成本统计条**同处一条筛选条**
//   ⇒ 成本数是真的、旁边那句「共 0 条」是假的 ⇒ 同一个栏里两个口径互相打脸。
//
// ★ 负控（变异）：把 fetchPage 里那行 `total.value = resp.total` 删掉
//   ⇒ 本条当场红。
import { flushPromises, mount } from '@vue/test-utils'
import { createI18n } from 'vue-i18n'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import LogsTab from './LogsTab.vue'
import providerDetailZhCN from '../../locales/zh-CN/providerDetail'
import modelsZhCN from '../../locales/zh-CN/models'
import { _resetForTests } from '../../composables/useWindowClass'
import { _resetDataViewModeForTests } from '../../composables/useDataViewMode'

const TOTAL = 4921

const { mockApi } = vi.hoisted(() => {
  const item = {
    ts: '2026-12-01T02:40:00.000Z',
    request_id: 'req-1',
    credential_id: 7,
    client_model: 'qwen3.5:4b',
    outbound_model: 'qwen3.5:4b',
    success: true,
    error_kind: null,
    prompt_tokens: 17,
    completion_tokens: 2,
    total_tokens: 19,
    cost_usd: 0,
    latency_ms: 2818,
    cache_read_tokens: 13,
    cache_write_tokens: 0,
    credits_charged: null,
    usage_source: 'llm',
  }
  const mockApi = () => ({
    getProviderLogs: vi.fn(async () => ({
      items: [item],
      total: TOTAL,
      page: 1,
      page_size: 50,
      stats: null,
      cost_top_pct: 0,
      cost_threshold_usd: null,
    })),
    getProviderCredentials: vi.fn(async () => [{ id: 7, label: 'key-a' }]),
  })
  return { mockApi }
})

vi.mock('../../api', () => mockApi())

// ★ 用**真实词条**（而不是手抄的最小子集）⇒ 断言的「共 {n} 条」形态
//   来自生产字典本身。
const i18n = createI18n({
  legacy: false,
  locale: 'zh-CN',
  messages: { 'zh-CN': { providerDetail: providerDetailZhCN, models: modelsZhCN } },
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
      return { matches, media: q, onchange: null, addEventListener: () => {}, removeListener: () => {}, addListener: () => {}, removeEventListener: () => {}, dispatchEvent: () => false }
    },
  })
}

async function factory() {
  const w = mount(LogsTab, { props: { providerId: 19 }, global: { plugins: [i18n] } })
  for (let i = 0; i < 6; i++) await flushPromises()
  return w
}

beforeEach(() => {
  _resetDataViewModeForTests()
  mockWindowClass('compact')
})

afterEach(() => vi.clearAllMocks())

describe('LogsTab：compact 形态的「共 N 条」', () => {
  it('手机形态显示真实的总条数，不是恒 0', async () => {
    const w = await factory()
    const meta = w.find('.compact-filter-bar .cf-meta')
    expect(meta.exists()).toBe(true)
    expect(meta.text()).toContain(String(TOTAL))
    expect(meta.text()).not.toContain('共 0 条')
  })

  it('桌面形态同样不受影响（走 load() 路径，计数照常）', async () => {
    mockWindowClass('expanded')
    const w = await factory()
    const meta = w.find('.compact-filter-bar .cf-meta')
    expect(meta.exists()).toBe(true)
    expect(meta.text()).toContain(String(TOTAL))
  })
})
