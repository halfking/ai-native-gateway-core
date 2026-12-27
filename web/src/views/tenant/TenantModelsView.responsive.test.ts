// TenantModelsView.responsive.test.ts — H6 第九条垂直切片的门禁。
//
// 本页的形状是**第三种三态归属**（切片四~八是「桌面三态在页面里、容器只裁 compact」）：
// 桌面空态是 `v-else-if="!filtered.length"`，整个 `.card.model-card`（连标题带）
// 都被撤掉 ⇒ 容器挂在 `v-else` 分支里，**无数据时根本不挂载**，
// 于是既不传 `:empty` 也不传 `:loading`，两档共用本页自己的 `.empty`。
// 门禁要钉住这个形态，否则「给容器补一个 :empty」会变成桌面观感的静默变化。
//
// 另外两处与前几条不同：
// 1. `.table` **本页自带 `min-width: 720px`** ⇒ `table-min-width` 传 720 而不是 0。
// 2. 有 `.table-wrap`（自带 overflow-x）⇒ 必须删，否则与容器嵌套出双滚动条。
//
// 门禁清单：
// 1. 桌面零回归：8 列表头与顺序、模型名/标识/家族三行、上下文三档（K / M / 未设置）、
//    多模态徽章两支 + 模态标签、计费模式、4 个积分列的千分位与缓存回落
// 2. 搜索与多模态筛选（前端过滤 + 计数文案）
// 3. 空态：整块撤掉、无 `<table>`、无空表壳；compact 同样走本页 `.empty`
// 4. compact：出卡片不出表、字段走 format、多模态 tone 逐行、缓存回落、副标题条件挂载
// 5. 跨层契约：`:empty`/`:loading` 都不传、`table-min-width="720px"`、`.table-wrap` 已删、
//    字段政策只有一份、容器只挂在 v-else 分支
import { flushPromises, mount } from '@vue/test-utils'
import { createI18n } from 'vue-i18n'
import { readFileSync } from 'node:fs'
import { resolve } from 'node:path'
import { beforeEach, afterEach, describe, expect, it, vi } from 'vitest'
import TenantModelsView from './TenantModelsView.vue'
import ResponsiveDataView from '../../components/ui/ResponsiveDataView.vue'
import { _resetForTests } from '../../composables/useWindowClass'
import { _resetDataViewModeForTests } from '../../composables/useDataViewMode'

const source = readFileSync(resolve(process.cwd(), 'src/views/tenant/TenantModelsView.vue'), 'utf8')
const codeOnly = source
  .replace(/\/\*[\s\S]*?\*\//g, '')
  .replace(/<!--[\s\S]*?-->/g, '')
  .replace(/(^|[^:'"`\\])\/\/[^\n]*/g, '$1')
const scriptOnly = codeOnly.slice(0, codeOnly.indexOf('</script>'))
const styleOnly = codeOnly.slice(codeOnly.indexOf('<style'))

const { ctrl, getMaasModels } = vi.hoisted(() => {
  const ctrl = {
    fail: false,
    pending: false,
    resolvers: [] as Array<() => void>,
    reset() {
      ctrl.fail = false
      ctrl.pending = false
      ctrl.resolvers = []
    },
  }
  const getMaasModels = vi.fn()
  return { ctrl, getMaasModels }
})

/**
 * 三行覆盖三档上下文（`1_000_000` / `128_000` / `0`）与多模态两支；
 * 第 4 行 `family_display_name` 缺 ⇒ 验证副标题走 `—`；
 * 后两行的缓存价 `undefined` ⇒ 必须回落到入/出价。
 */
const MODELS = [
  {
    canonical_name: 'gpt-4o',
    display_name: 'GPT-4o',
    family: 'gpt-4',
    family_display_name: 'GPT-4 家族',
    modality: 'multimodal',
    billing_mode: 'per_token',
    context_window: 1_000_000,
    credits_per_1m_in: 12345,
    credits_per_1m_out: 24680,
    credits_per_1m_cache_in: 617,
    credits_per_1m_cache_out: 1234,
  },
  {
    canonical_name: 'claude-3-5-sonnet',
    display_name: 'Claude 3.5 Sonnet',
    family: 'claude-3',
    family_display_name: null,
    modality: 'text',
    billing_mode: 'per_request',
    context_window: 128_000,
    credits_per_1m_in: 3000,
    credits_per_1m_out: 15000,
    credits_per_1m_cache_in: undefined,
    credits_per_1m_cache_out: undefined,
  },
  {
    // ★ 显示名故意排到最前（'AAA Tiny'）：这样「按 canonical_name 排序」与
    //   「按默认候选（先 display_name）排序」给出**不同顺序** ⇒ 排序键被换掉能被抓住。
    canonical_name: 'tiny-model',
    display_name: 'AAA Tiny',
    family: 'tiny',
    family_display_name: null,
    modality: 'text',
    billing_mode: 'per_token',
    context_window: 0,
    credits_per_1m_in: 10,
    credits_per_1m_out: 20,
    credits_per_1m_cache_in: 1,
    credits_per_1m_cache_out: 2,
  },
  // ★ 落在 K 档阈值（1000）**与「阈值被挪到 2000」之间**：1500 在两种阈值下
  //   分别出 '2K' 与 '1500'。缺它时那条变异是行为等价的（台账上是一条无牙）。
  { canonical_name: 'zeta-vision', display_name: 'Zeta Vision', family: 'zeta', family_display_name: null,
    modality: 'vision', billing_mode: 'per_token', context_window: 1_500,
    credits_per_1m_in: 100, credits_per_1m_out: 200, credits_per_1m_cache_in: 10, credits_per_1m_cache_out: 20 },
  // ★ 1.5M 那种「除不尽」的上下文：一位小数 vs 0 位小数（'1.5M' vs '2M'）
  { canonical_name: 'zeta-audio', display_name: 'Zeta Audio', family: 'zeta', family_display_name: null,
    modality: 'audio', billing_mode: 'per_token', context_window: 1_500_000,
    credits_per_1m_in: 100, credits_per_1m_out: 200, credits_per_1m_cache_in: 10, credits_per_1m_cache_out: 20 },
]

vi.mock('../../api', () => ({ getMaasModels }))

getMaasModels.mockImplementation(async () => {
  if (ctrl.fail) throw new Error('models boom')
  const payload = { items: MODELS }
  if (ctrl.pending) return new Promise((resolve) => { ctrl.resolvers.push(() => resolve(payload)) })
  return payload
})

vi.mock('../../composables/useMaasTenantContext', () => ({
  useMaasTenantContext: () => ({
    tenantLabel: 'Acme',
    isAdminTenantView: { value: false },
    pageTitle: (s: string) => s,
    maasBackLink: () => null,
  }),
}))

vi.mock('../../components/PageBackLink.vue', () => ({ default: { template: '<a />' } }))

const i18n = createI18n({
  legacy: false,
  locale: 'zh-CN',
  messages: {
    'zh-CN': {
      common: { all: '全部', button: { clear: '清除', retry: '重试' } },
      models: { filter: { textSearchPlaceholder: '搜索' } },
      tenantModels: {
        page: {
          title: '模型目录', refresh: '刷新', loading: '加载中…', empty: '没有匹配的模型',
          loadFailed: '加载失败', desc: '说明', vendorSectionTitle: '可用模型', modelCount: '共 {n} 个',
          filterPlaceholder: '搜索模型',
        },
        columns: {
          model: '模型', contextWindow: '上下文', multimodal: '多模态', billingMode: '计费模式',
          inPrice: '输入价', outPrice: '输出价', cacheIn: '缓存入', cacheOut: '缓存出',
        },
        multimodal: { yes: '支持', no: '不支持' },
        billing: { per_token: '按 token', per_request: '按请求' },
        modalities: { multimodal: '多模态', text: '纯文本', vision: '视觉', audio: '音频' },
        context: { notSet: '未设置' },
        filterBar: { count: '{n} / {m}' },
      },
      hyper: { dataView: { table: '表格', cards: '卡片' } },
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
      return {
        matches, media: q, onchange: null,
        addEventListener: () => {}, removeEventListener: () => {},
        addListener: () => {}, removeListener: () => {}, dispatchEvent: () => false,
      }
    },
  })
}

async function factory() {
  const w = mount(TenantModelsView, { global: { plugins: [i18n] } })
  await flushPromises()
  await flushPromises()
  return w
}

function cardsOf(w: Awaited<ReturnType<typeof factory>>) {
  return w.findAll('[data-testid="card-list"] .card')
}

function fieldValue(card: ReturnType<typeof cardsOf>[number], label: string) {
  const hit = card.findAll('.card__field').find((f) => f.find('dt').text() === label)
  expect(hit, `卡片里找不到字段「${label}」，实际有：${card.findAll('.card__field').map((f) => f.find('dt').text()).join('/')}`).toBeTruthy()
  return hit!.find('dd')
}

beforeEach(() => {
  _resetDataViewModeForTests()
  ctrl.reset()
  mockWindowClass('expanded')
  localStorage.clear()
})

afterEach(() => vi.clearAllMocks())

describe('TenantModelsView：桌面模型目录表零回归', () => {
  it('8 列表头，文案与顺序不变（末 4 列带 num-col）', async () => {
    const w = await factory()
    const ths = w.findAll('.table thead th')
    expect(ths).toHaveLength(8)
    expect(ths.map((th) => th.text())).toEqual(['模型', '上下文', '多模态', '计费模式', '输入价', '输出价', '缓存入', '缓存出'])
    expect(ths.slice(4).every((th) => th.classes().includes('num-col'))).toBe(true)
  })

  it('首列三行：显示名 / 标识 / 家族（有才出）', async () => {
    const w = await factory()
    const rows = w.findAll('.table tbody tr')
    expect(rows).toHaveLength(5)
    // ★ 渲染序不是 fixture 序：本页按 `canonical_name` 排序（2026-10-03 加的
    //   `sortByName`），所以 claude → gpt-4o → tiny。第一版照抄 fixture 序 ⇒ 9 条红。
    expect(rows.map((tr) => tr.find('.model-code').text())).toEqual(['claude-3-5-sonnet', 'gpt-4o', 'tiny-model', 'zeta-audio', 'zeta-vision'])
    expect(rows[1]!.find('.model-name').text()).toBe('GPT-4o')
    expect(rows[1]!.find('.model-code').text()).toBe('gpt-4o')
    expect(rows[1]!.find('.model-family').text()).toBe('GPT-4 家族')
    // 家族为 null ⇒ 那一行不渲染 `.model-family`（桌面原本就是 v-if）
    expect(rows[0]!.find('.model-family').exists()).toBe(false)
  })

  it('上下文三档：1M / 128K / 未设置', async () => {
    const w = await factory()
    const cells = w.findAll('.table tbody tr').map((tr) => tr.findAll('td')[1]!.text())
    // 末两格是**故意**踩在阈值上的：1.5M（除不尽 ⇒ 保留一位小数）
    // 与 1500（落在 1000~2000 区间，阈值被挪就从 '2K' 变 '1500'）
    expect(cells).toEqual(['128K', '1M', '未设置', '1.5M', '2K'])
  })

  it('多模态：徽章两支 + 模态标签；计费模式走译名', async () => {
    const w = await factory()
    const rows = w.findAll('.table tbody tr')
    const badges = w.findAll('.table tbody .badge')
    expect(badges[0]!.text()).toBe('不支持') // claude（text）
    expect(badges[0]!.classes().join(' ')).toContain('badge-no')
    expect(badges[1]!.text()).toBe('支持')   // gpt-4o（multimodal）
    expect(badges[1]!.classes().join(' ')).toContain('badge-yes')
    expect(rows[1]!.find('.modality-tag').text()).toBe('多模态')
    expect(rows[1]!.findAll('td')[3]!.text()).toBe('按 token')
    expect(rows[0]!.findAll('td')[3]!.text()).toBe('按请求')
  })

  it('4 个积分列走千分位；缓存价 undefined 时回落到入/出价', async () => {
    const w = await factory()
    const rows = w.findAll('.table tbody tr')
    const nums = (i: number) => rows[i]!.findAll('td').slice(4).map((td) => td.text())
    expect(nums(1)).toEqual(['12,345', '24,680', '617', '1,234'])
    // cache_in/cache_out 为 undefined ⇒ 第 1 行（claude）显示 3,000 / 15,000
    expect(nums(0)).toEqual(['3,000', '15,000', '3,000', '15,000'])
  })

  /**
   * ★ 排序是这一页的真实产品行为（2026-10-03 加的 `sortByName`，
   *   老板要「有名称的列表按名称排序」），且**排序键必须与首列一致**
   *   （显式传 `['canonical_name']`，不用默认候选 —— 默认会先按中文显示名排）。
   *   我第一版的期望照抄了 fixture 序（gpt-4o 在前）⇒ 9 条红。红的是判据不是产品。
   */
  it('列表按 canonical_name 排序（与首列同一键，不是后端返回序）', async () => {
    const w = await factory()
    const codes = w.findAll('.table tbody .model-code').map((c) => c.text())
    expect(codes).toEqual([...codes].sort())
    // fixture 序是 gpt-4o / claude / tiny，渲染序不是它
    expect(codes[0]).not.toBe('gpt-4o')
  })

  /**
   * ★ 补这条是因为变异 M02 无牙：往 `v-else` 分支里塞一个 `.empty` 全绿。
   *   那个分支**只在有行时**渲染，所以塞进去的空态块会在桌面**有数据时**也出现 ——
   *   而当时门禁只断「无数据时的空态文案」，没断「有数据时没有空态块」。
   *   ⇒ **反向约束**：有行时容器分支里一个 `.empty` 都不许有。
   */
  it('有数据时容器分支里不出现任何空态块（反向约束）', async () => {
    const w = await factory()
    const card = w.find('.model-card')
    expect(card.exists()).toBe(true)
    expect(card.findAll('.empty')).toHaveLength(0)
    expect(card.findAll('.app-empty-state')).toHaveLength(0)
  })

  it('桌面不出卡片，也不出现连续加载尾部', async () => {
    const w = await factory()
    expect(w.find('[data-testid="card-list"]').exists()).toBe(false)
    expect(w.find('.hyper-load-more').exists()).toBe(false)
  })
})

describe('TenantModelsView：前端搜索与筛选', () => {
  it('搜索命中 model 名 / 标识 / 家族 / 模态', async () => {
    const w = await factory()
    const input = w.find('input[type="search"]')
    await input.setValue('gpt-4o')
    await flushPromises()
    expect(w.findAll('.table tbody tr')).toHaveLength(1)
    await input.setValue('claude-3')
    await flushPromises()
    expect(w.findAll('.table tbody tr')).toHaveLength(1)
    expect(w.find('.table tbody .model-code').text()).toBe('claude-3-5-sonnet')
  })

  it('多模态筛选 yes/no 两支', async () => {
    const w = await factory()
    const sel = w.find('.filter-bar__select')
    await sel.setValue('yes')
    await flushPromises()
    // multimodal / vision / audio 三支都算「支持」—— 缺 vision / audio 时这条会变 1
    const yes = w.findAll('.table tbody .model-code').map((c) => c.text())
    expect(yes).toEqual(['gpt-4o', 'zeta-audio', 'zeta-vision'])
    await sel.setValue('no')
    await flushPromises()
    expect(w.findAll('.table tbody tr')).toHaveLength(2)
  })

  it('清空按钮同时复位搜索词与多模态筛选', async () => {
    const w = await factory()
    await w.find('input[type="search"]').setValue('gpt-4o')
    await w.find('.filter-bar__select').setValue('yes')
    await flushPromises()
    expect(w.findAll('.table tbody tr')).toHaveLength(1)
    const btn = w.find('.link-btn')
    expect(btn.exists(), '有筛选时清空按钮应出现').toBe(true)
    await btn.trigger('click')
    await flushPromises()
    expect((w.find('input[type="search"]').element as HTMLInputElement).value).toBe('')
    expect((w.find('.filter-bar__select').element as HTMLSelectElement).value).toBe('all')
    expect(w.findAll('.table tbody tr')).toHaveLength(5)
  })

  it('筛选无命中：整块撤掉（无 table、无卡片），出本页 empty', async () => {
    const w = await factory()
    await w.find('input[type="search"]').setValue('zzz-no-such-model')
    await flushPromises()
    expect(w.find('table').exists()).toBe(false)
    expect(w.find('[data-testid="card-list"]').exists()).toBe(false)
    expect(w.find('.empty.card').text()).toBe('没有匹配的模型')
  })
})

describe('TenantModelsView：compact 卡片形态', () => {
  beforeEach(() => mockWindowClass('compact'))

  it('出卡片不出表；不渲染视图切换钮', async () => {
    const w = await factory()
    expect(cardsOf(w)).toHaveLength(5)
    expect(w.find('.table').exists()).toBe(false)
    expect(w.find('.responsive-data-view__switch').exists()).toBe(false)
  })

  it('卡头是显示名；副标题是家族（无家族那两张出破折号）', async () => {
    const w = await factory()
    const cards = cardsOf(w)
    expect(cards[0]!.find('.card__title').text()).toBe('Claude 3.5 Sonnet')
    expect(cards[0]!.find('.card__subtitle').text()).toContain('—')
    expect(cards[1]!.find('.card__title').text()).toBe('GPT-4o')
    expect(cards[1]!.find('.card__subtitle').text()).toContain('GPT-4 家族')
  })

  it('八个字段走 format：标识 / 上下文三档 / 缓存回落 / 积分千分位', async () => {
    const w = await factory()
    const cards = cardsOf(w)
    expect(cards[0]!.findAll('.card__field')).toHaveLength(8)
    expect(fieldValue(cards[1]!, '模型').text()).toBe('gpt-4o')
    expect(fieldValue(cards[1]!, '上下文').text()).toBe('1M')
    expect(fieldValue(cards[0]!, '上下文').text()).toBe('128K')
    expect(fieldValue(cards[2]!, '上下文').text()).toBe('未设置')
    expect(fieldValue(cards[1]!, '输入价').text()).toBe('12,345')
    // ★ 缓存价在源数据里是 undefined，卡片必须回落到入/出价而不是 0
    expect(fieldValue(cards[0]!, '缓存入').text()).toBe('3,000')
    expect(fieldValue(cards[0]!, '缓存出').text()).toBe('15,000')
  })

  it('多模态字段把「是/否 + 模态标签」合成一段，tone 逐行', async () => {
    const w = await factory()
    const cards = cardsOf(w)
    expect(fieldValue(cards[1]!, '多模态').text()).toBe('支持 · 多模态')
    expect(fieldValue(cards[1]!, '多模态').attributes('data-tone')).toBe('good')
    expect(fieldValue(cards[0]!, '多模态').text()).toBe('不支持')
    expect(fieldValue(cards[0]!, '多模态').attributes('data-tone')).toBe('neutral')
    expect(fieldValue(cards[1]!, '计费模式').text()).toBe('按 token')
  })

  it('筛选在卡片侧同样生效', async () => {
    const w = await factory()
    await w.find('.filter-bar__select').setValue('yes')
    await flushPromises()
    expect(cardsOf(w)).toHaveLength(3)
    await w.find('.filter-bar__select').setValue('no')
    await flushPromises()
    expect(cardsOf(w)).toHaveLength(2)
  })

  it('筛选无命中：两档都走本页的 .empty（容器不挂载）', async () => {
    const w = await factory()
    await w.find('input[type="search"]').setValue('zzz')
    await flushPromises()
    expect(cardsOf(w)).toHaveLength(0)
    expect(w.find('[data-testid="card-list"]').exists()).toBe(false)
    expect(w.find('.empty.card').text()).toBe('没有匹配的模型')
  })

  it('卡片里不出现 undefined / null 字面量', async () => {
    const w = await factory()
    for (const c of cardsOf(w)) {
      expect(c.text()).not.toContain('undefined')
      expect(c.text()).not.toContain('null')
    }
  })
})

describe('TenantModelsView：跨层契约', () => {
  it('第三种三态归属：容器挂在 v-else 分支（无数据时不挂载）', async () => {
    const w = await factory()
    const card = w.find('.card.model-card')
    expect(card.exists()).toBe(true)
    expect(card.findAllComponents(ResponsiveDataView)).toHaveLength(1)
    expect(card.find('.empty').exists()).toBe(false)
    expect(card.find('.app-empty-state').exists()).toBe(false)
    expect(w.find('.empty.card').exists()).toBe(false)
    expect(card.find('.table').exists()).toBe(true)
    w.unmount()

    // 首载在途：loading 且无数据 ⇒ 走加载空态分支，不挂容器
    ctrl.pending = true
    const initial = await factory()
    expect(initial.find('.card.model-card').exists()).toBe(false)
    expect(initial.findAllComponents(ResponsiveDataView)).toHaveLength(0)
    expect(initial.find('.empty').text()).toBe('加载中…')
    for (const r of ctrl.resolvers.splice(0)) r()
    await flushPromises()
    await flushPromises()
    expect(initial.find('.card.model-card').exists()).toBe(true)
    initial.unmount()

    // 筛空：整块 model-card 连标题一起撤掉，只剩本页 .empty.card（不是容器空态）
    ctrl.reset()
    const empty = await factory()
    await empty.find('input[type="search"]').setValue('zzz-no-such-model')
    await flushPromises()
    expect(empty.find('.card.model-card').exists()).toBe(false)
    expect(empty.findAllComponents(ResponsiveDataView)).toHaveLength(0)
    expect(empty.find('.empty.card').text()).toBe('没有匹配的模型')
    expect(empty.find('table').exists()).toBe(false)
    expect(empty.find('.app-empty-state').exists()).toBe(false)
    empty.unmount()

    // compact 同样走本页 .empty
    mockWindowClass('compact')
    const compact = await factory()
    expect(compact.findAllComponents(ResponsiveDataView)).toHaveLength(1)
    expect(cardsOf(compact)).toHaveLength(5)
    await compact.find('input[type="search"]').setValue('zzz')
    await flushPromises()
    expect(compact.findAllComponents(ResponsiveDataView)).toHaveLength(0)
    expect(compact.find('[data-testid="card-list"]').exists()).toBe(false)
    expect(compact.find('.empty.card').text()).toBe('没有匹配的模型')
    compact.unmount()
  })

  it('不传 :empty 也不传 :loading（容器不挂载，传了是死代码）', async () => {
    const w = await factory()
    const rdv0 = w.findComponent(ResponsiveDataView) as unknown as { props: (k: string) => unknown }
    expect(rdv0.props('empty')).toBe(false)
    expect(rdv0.props('loading')).toBe(false)
    expect(w.find('.responsive-data-view__state').exists()).toBe(false)

    // 刷新在途（保留旧数据）：容器仍挂载，loading 必须保持 false、旧表留屏
    ctrl.pending = true
    const refreshBtn = w.findAll('.page-header-actions button').find((b) => b.text() === '刷新')
    expect(refreshBtn).toBeTruthy()
    await refreshBtn!.trigger('click')
    await flushPromises()
    const rdv1 = w.findComponent(ResponsiveDataView) as unknown as { props: (k: string) => unknown }
    expect(rdv1.props('empty')).toBe(false)
    expect(rdv1.props('loading')).toBe(false)
    expect(w.find('.responsive-data-view__state').exists()).toBe(false)
    expect(w.find('.app-empty-state').exists()).toBe(false)
    expect(w.findAll('.table tbody tr')).toHaveLength(5)
    for (const r of ctrl.resolvers.splice(0)) r()
    await flushPromises()
    await flushPromises()
    expect(w.findAll('.table tbody tr')).toHaveLength(5)
    w.unmount()

    // 筛空后容器不挂载 ⇒ 不可能出现容器空态
    ctrl.reset()
    const empty = await factory()
    await empty.find('input[type="search"]').setValue('zzz')
    await flushPromises()
    expect(empty.findComponent(ResponsiveDataView).exists()).toBe(false)
    expect(empty.find('.app-empty-state').exists()).toBe(false)
    expect(empty.find('.empty.card').text()).toBe('没有匹配的模型')
    empty.unmount()
  })

  it('table-min-width 传 720px（.table 本页自带 min-width: 720px，传 0 会改小）', async () => {
    const w = await factory()
    const rdv = w.findComponent(ResponsiveDataView) as unknown as { props: (k: string) => unknown }
    expect(rdv.props('tableMinWidth')).toBe('720px')
    expect(w.find('.responsive-data-view').attributes('style') ?? '').toContain('--rdv-table-min-width: 720px')
    expect(styleOnly).toMatch(/\.table\s*\{[^}]*min-width:\s*720px;/)
    w.unmount()
  })

  it('.table-wrap 已删（容器自带 overflow-x，嵌套会出双滚动条）', async () => {
    const w = await factory()
    expect(w.find('.table-wrap').exists()).toBe(false)
    const table = w.find('table.table')
    expect(table.exists()).toBe(true)
    expect(
      table.element.parentElement?.classList.contains('responsive-data-view__table'),
      '表格只应由容器一层横滚包裹',
    ).toBe(true)
    w.unmount()

    mockWindowClass('compact')
    const compact = await factory()
    expect(compact.find('.table-wrap').exists()).toBe(false)
    expect(compact.find('.responsive-data-view__table').exists()).toBe(false)
    expect(cardsOf(compact)).toHaveLength(5)
    compact.unmount()
  })

  it('副标题键按「确有家族」条件挂载（否则整页一行破折号）', async () => {
    const w = await factory()
    const rdv = w.findComponent(ResponsiveDataView) as unknown as { props: (k: string) => unknown }
    expect(rdv.props('subtitleKeys')).toEqual(['family_display_name'])
    w.unmount()

    // 只剩无家族的行 ⇒ subtitleKeys 收起为 []，卡片不得渲染 .card__subtitle
    mockWindowClass('compact')
    const compact = await factory()
    expect(compact.findAll('.card__subtitle')).toHaveLength(5)
    await compact.find('input[type="search"]').setValue('claude-3-5-sonnet')
    await flushPromises()
    expect(cardsOf(compact)).toHaveLength(1)
    const rdvFiltered = compact.findComponent(ResponsiveDataView) as unknown as { props: (k: string) => unknown }
    expect(rdvFiltered.props('subtitleKeys')).toEqual([])
    expect(compact.findAll('.card__subtitle')).toHaveLength(0)
    compact.unmount()
  })

  it('本页不引入连续加载（getMaasModels 一次取回整段）', async () => {
    const desktop = await factory()
    expect(desktop.find('.hyper-load-more').exists()).toBe(false)
    desktop.unmount()
    mockWindowClass('compact')
    const compact = await factory()
    expect(cardsOf(compact)).toHaveLength(5)
    expect(compact.find('.hyper-load-more').exists()).toBe(false)
    compact.unmount()
    expect(scriptOnly).not.toContain('HyperLoadMore')
    expect(scriptOnly).not.toContain('createHyperPages')
  })

  it('表格与卡片共用同一套格式化函数（不写第二份）', async () => {
    expect((scriptOnly.match(/function fmtContext\(/g) ?? []).length).toBe(1)
    expect((scriptOnly.match(/function fmtCredits\(/g) ?? []).length).toBe(1)
    expect((scriptOnly.match(/function supportsMultimodal\(/g) ?? []).length).toBe(1)
    expect((scriptOnly.match(/function modalityLabel\(/g) ?? []).length).toBe(1)

    const desktop = await factory()
    const rows = desktop.findAll('.table tbody tr')
    expect(rows).toHaveLength(5)
    const tableValues = rows.map((tr) => {
      const tds = tr.findAll('td')
      const badge = tds[2]!.find('.badge').text()
      const tag = tds[2]!.find('.modality-tag').text()
      return {
        code: tr.find('.model-code').text(),
        context: tds[1]!.text(),
        multimodal: badge === '支持' ? `${badge} · ${tag}` : badge,
        billing: tds[3]!.text(),
        inPrice: tds[4]!.text(),
        outPrice: tds[5]!.text(),
        cacheIn: tds[6]!.text(),
        cacheOut: tds[7]!.text(),
      }
    })
    expect(tableValues.map((v) => v.code)).toEqual(['claude-3-5-sonnet', 'gpt-4o', 'tiny-model', 'zeta-audio', 'zeta-vision'])
    expect(tableValues.map((v) => v.context)).toEqual(['128K', '1M', '未设置', '1.5M', '2K'])
    expect(tableValues.map((v) => v.multimodal)).toEqual(['不支持', '支持 · 多模态', '不支持', '支持 · 音频', '支持 · 视觉'])
    expect(tableValues.map((v) => v.billing)).toEqual(['按请求', '按 token', '按 token', '按 token', '按 token'])
    expect(tableValues[1]!.inPrice).toBe('12,345')
    expect(tableValues[0]!.cacheIn).toBe('3,000')
    desktop.unmount()

    mockWindowClass('compact')
    const compact = await factory()
    const cards = cardsOf(compact)
    expect(cards).toHaveLength(5)
    const cardValues = cards.map((card) => ({
      code: fieldValue(card, '模型').text(),
      context: fieldValue(card, '上下文').text(),
      multimodal: fieldValue(card, '多模态').text(),
      billing: fieldValue(card, '计费模式').text(),
      inPrice: fieldValue(card, '输入价').text(),
      outPrice: fieldValue(card, '输出价').text(),
      cacheIn: fieldValue(card, '缓存入').text(),
      cacheOut: fieldValue(card, '缓存出').text(),
    }))
    expect(cardValues).toEqual(tableValues)
    // 绝对值再钉一次：千分位 / 三档上下文 / 缓存回落
    expect(cardValues[3]!.context).toBe('1.5M')
    expect(cardValues[1]!.outPrice).toBe('24,680')
    expect(cardValues[1]!.cacheOut).toBe('1,234')
    expect(cardValues[0]!.cacheIn).toBe('3,000')
    expect(cardValues[0]!.outPrice).toBe('15,000')
    compact.unmount()
  })

  it('页面没有硬编码中文文案（全部走 i18n）', () => {
    const cjk = codeOnly.match(/[一-鿿]/g)
    expect(cjk, `出现了硬编码中文：${cjk?.join('')}`).toBeNull()
  })

  it('没有新增请求端点（仍走 api 层的 getMaasModels）', async () => {
    for (const banned of ['fetch(', 'axios', 'XMLHttpRequest']) {
      expect(scriptOnly, `不应直接发起请求，却出现了 ${banned}`).not.toContain(banned)
    }
    const fetchSpy = vi.fn()
    const xhrSpy = vi.fn()
    vi.stubGlobal('fetch', fetchSpy)
    vi.stubGlobal('XMLHttpRequest', xhrSpy)
    try {
      getMaasModels.mockClear()
      const w = await factory()
      expect(getMaasModels, '首屏只应通过 api 层取模型目录').toHaveBeenCalledTimes(1)
      const refreshBtn = w.findAll('.page-header-actions button').find((b) => b.text() === '刷新')
      expect(refreshBtn).toBeTruthy()
      await refreshBtn!.trigger('click')
      await flushPromises()
      await flushPromises()
      expect(getMaasModels).toHaveBeenCalledTimes(2)
      expect(fetchSpy).not.toHaveBeenCalled()
      expect(xhrSpy).not.toHaveBeenCalled()
      w.unmount()
    } finally {
      vi.unstubAllGlobals()
    }
  })
})
