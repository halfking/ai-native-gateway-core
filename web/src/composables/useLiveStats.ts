// useLiveStats.ts — 实时拓扑区间统计的共享数据源（2026-12-21 /live 版面轮抽出）
//
// 为什么抽成 composable：/live 要把统计的「条件（区间 / 折叠）」「总计」「三组
// 明细」分别摆到标题下一行与中央网关工厂图的两侧（同一份数据、多个 DOM 位置）；
// /live2 的 StageTreeStatsOverlay 仍使用原 StatsPanel（单块布局）。两处必须
// 同一份口径与刷新逻辑，否则「两页统计不一样」迟早发生。本文件是唯一实现。
//
// 不变量（沿用 2026-10-28 头部统计轮 / 2026-10-29 单统计轮 / 同步轮）：
//   · 区间：当天 = stats_usage_daily 日桶（rollup 滞后 ≤1h，口径行显式展示）；
//     5 分钟 / 1 小时 = 同一端点 ?window= 直查 request_logs（实时、无 rollup 滞后）。
//     ★ 绝不用实时流（SSE）聚合短窗口：Redis 快照每泳道只留 100 条，会系统性低估。
//   · 三组独立加载（allSettled 语义）：一组失败 / 降级不拖垮另一组。
//   · 轮询兜底（短窗口 30s / 日桶 60s，后台标签页跳过 tick）+ dataRevision
//     尾沿防抖 4s 驱动「新请求落地 ⇒ 统计同步」，后台只记账、回前台补拉。
//   · 假零禁令：0 请求成功率显示「—」，不显示 0.0%；缺省 token 显示「—」不带单位。
//   · 口径行以响应自己的 window 字段为准（数据说话，不是选中态说话）。

import { computed, onMounted, onUnmounted, ref, toValue, watch, type MaybeRefOrGetter } from 'vue'
import { useI18n } from 'vue-i18n'
import {
  getClientsToday,
  getProvidersToday,
  getTopologyModelsToday,
  type TopologyClientsToday,
  type TopologyModelsToday,
  type TopologyProvidersToday,
} from '../api/topology'
import { clientDisplayName } from '../lib/liveTopologyGraph'

export type StatsInterval = '5m' | '1h' | 'day'
export type StatsGroupKey = 'clients' | 'providers' | 'models'

/** 浮在图上的统计摘要状态色键（与 FlowDock 的 class 契约一致）。 */
export type DockStatus = 'success' | 'inProgress' | 'failure' | 'rateLimited' | 'blockedHere' | 'loading' | 'unavailable'

export interface DockMetric {
  key: string
  n: number
  text: string
}

/** 图内浮层卡片的摘要：总数与状态计数全部来自统计区间（5m/1h/day）。 */
export interface DockSummary {
  title: string
  /** 已格式化的总数（如 1.8K）或「—」（未加载 / 不可用）。 */
  totalText: string
  /** 原始总数；未加载 / 不可用 = null（不冒充 0）。 */
  total: number | null
  status: DockStatus
  hint: string
  metrics: DockMetric[]
  detail: string
  unavailable: boolean
}

export interface StatsDockSummaries {
  clients: DockSummary
  models: DockSummary
  providers: DockSummary
}

export interface UseLiveStatsOptions {
  /** 当前过滤的客户端身份键（空 = 不过滤）。面板与图收敛到同一子集。 */
  activeClient?: MaybeRefOrGetter<string | undefined>
  /** 当前过滤的供应商 code（空 = 不过滤）。 */
  activeProvider?: MaybeRefOrGetter<string | undefined>
  /** 当前过滤的模型 canonical 名（空 = 不过滤）。 */
  activeModel?: MaybeRefOrGetter<string | undefined>
  /** 实时流数据修订号：请求集合每变动一次 +1，驱动尾沿防抖刷新。 */
  dataRevision?: MaybeRefOrGetter<number | undefined>
  /** 明细初始是否收起（只在 setup 读一次；缺省：窄视口 <1440 收起）。 */
  defaultCollapsed?: () => boolean
}

export function useLiveStats(options: UseLiveStatsOptions = {}) {
  const { t } = useI18n()

  const interval = ref<StatsInterval>('day')
  /** 折叠只收明细三组；总量行常驻（见文件头）。 */
  const collapsed = ref(options.defaultCollapsed ? options.defaultCollapsed() : typeof window !== 'undefined' && window.innerWidth < 1440)

  const clientsData = ref<TopologyClientsToday | null>(null)
  const providersData = ref<TopologyProvidersToday | null>(null)
  const modelsData = ref<TopologyModelsToday | null>(null)
  const clientsFailed = ref(false)
  const providersFailed = ref(false)
  const modelsFailed = ref(false)
  let timer: number | null = null
  let controller: AbortController | null = null
  /** 上一次 load 的发起时刻（回前台补拉用「数据多旧」判断，不用时间戳对表）。 */
  let lastLoadAt = 0

  const activeClient = computed(() => toValue(options.activeClient) ?? '')
  const activeProvider = computed(() => toValue(options.activeProvider) ?? '')
  const activeModel = computed(() => toValue(options.activeModel) ?? '')

  async function load() {
    controller?.abort()
    controller = new AbortController()
    lastLoadAt = Date.now()
    const win = interval.value === 'day' ? undefined : interval.value
    // 三组独立加载：一组失败/降级不拖垮另一组（allSettled 语义）。
    // ★ 客户端组恒走 request_logs 直查（clients-today）：stats 事件链不带客户端
    // 身份列 ⇒ 没有日桶；day 模式后端自行以 rollup 水位封顶，与日桶对账。
    // day 区间才带 ?by=provider 交叉展开（窗口口径后端不提供）。
    const [clientsRes, providersRes, modelsRes] = await Promise.allSettled([
      getClientsToday({ signal: controller.signal, window: win }),
      getProvidersToday({ signal: controller.signal, window: win }),
      getTopologyModelsToday({ signal: controller.signal, byProvider: !win, window: win }),
    ])
    if (clientsRes.status === 'fulfilled') {
      clientsData.value = clientsRes.value
      clientsFailed.value = false
    } else if ((clientsRes.reason as Error)?.name !== 'AbortError') {
      clientsFailed.value = true
    }
    if (providersRes.status === 'fulfilled') {
      providersData.value = providersRes.value
      providersFailed.value = false
    } else if ((providersRes.reason as Error)?.name !== 'AbortError') {
      providersFailed.value = true
    }
    if (modelsRes.status === 'fulfilled') {
      modelsData.value = modelsRes.value
      modelsFailed.value = false
    } else if ((modelsRes.reason as Error)?.name !== 'AbortError') {
      modelsFailed.value = true
    }
  }

  /** 短窗口 30s、日桶 60s（日桶本身每小时才重建，更快轮询是假动作）。 */
  const pollMs = computed(() => (interval.value === 'day' ? 60_000 : 30_000))

  // ── 新数据到达 → 统计同步刷新（2026-10-29 统计同步轮）────────────────
  // 轮询只是兜底（水位/日桶推进不依赖新流量）；「新请求落地」这条路径由
  // dataRevision 驱动：尾沿防抖把一次突发（几十条生命周期帧）合流成一次
  // 拉取；后台标签页只记账不拉取，回前台再补 —— 看不见的页面不打端点。
  const SYNC_DEBOUNCE_MS = 4_000
  let syncTimer: number | null = null
  let syncPendingWhileHidden = false

  function scheduleSyncLoad() {
    if (document.hidden) {
      syncPendingWhileHidden = true
      return
    }
    if (syncTimer) window.clearTimeout(syncTimer)
    syncTimer = window.setTimeout(() => {
      syncTimer = null
      // 排定时查过 hidden 还不够：武装在前、转隐藏在后这条时序下，到期
      // 这刻必须再查一次 —— 隐藏页不打端点，转成「挂起」等回前台补。
      if (document.hidden) {
        syncPendingWhileHidden = true
        return
      }
      void load()
    }, SYNC_DEBOUNCE_MS)
  }

  function onVisibilityChange() {
    if (document.hidden) return
    // 数据已旧过本区间的轮询周期 ⇒ 立即补一轮，并把挂起的防抖/记账一并
    // 消化（同一轮已覆盖，4 秒后不得再补打一轮）。
    if (Date.now() - lastLoadAt >= pollMs.value) {
      if (syncTimer) {
        window.clearTimeout(syncTimer)
        syncTimer = null
      }
      syncPendingWhileHidden = false
      void load()
      return
    }
    if (syncPendingWhileHidden) {
      syncPendingWhileHidden = false
      scheduleSyncLoad()
    }
  }

  watch(
    () => toValue(options.dataRevision),
    (after, before) => {
      // 挂载时的初值落地不算「新数据」——那是初始加载自己要干的事。
      if (before === undefined) return
      scheduleSyncLoad()
    },
  )

  function startTimer() {
    if (timer) window.clearInterval(timer)
    // 后台标签页跳过轮询 tick：看不见的页面不消耗端点与电量；
    // 回前台由 onVisibilityChange 按数据新旧补拉。
    timer = window.setInterval(() => {
      if (!document.hidden) void load()
    }, pollMs.value)
  }

  watch(interval, () => {
    void load()
    startTimer()
  })

  onMounted(() => {
    void load()
    startTimer()
    document.addEventListener('visibilitychange', onVisibilityChange)
  })

  onUnmounted(() => {
    if (timer) window.clearInterval(timer)
    if (syncTimer) window.clearTimeout(syncTimer)
    syncTimer = null
    controller?.abort()
    document.removeEventListener('visibilitychange', onVisibilityChange)
  })

  // ── 口径行：以响应自己的 window 字段为准（数据说自己是什么口径）────────
  const dataWindow = computed(() => providersData.value?.window ?? modelsData.value?.window ?? '')
  const isDayData = computed(() => !dataWindow.value)

  const watermark = computed(() => {
    if (!isDayData.value) return ''
    const raw = providersData.value?.source_high_watermark ?? modelsData.value?.source_high_watermark
    if (!raw) return ''
    const at = Date.parse(raw)
    return Number.isFinite(at) ? new Date(at).toLocaleTimeString() : ''
  })

  const dayUtc = computed(() =>
    isDayData.value ? (providersData.value?.day_utc ?? modelsData.value?.day_utc ?? '') : '',
  )

  const intervalText = computed(() =>
    dataWindow.value === '1h' ? t('liveTopology.stats.interval1h') : t('liveTopology.stats.interval5m'),
  )

  /** 区间标签（含 day）：给图内统计卡 / 请求面板标明当前数据的时间范围。
   *  与口径行同源：以响应自己的 window 字段为准，尚未拿到响应时默认当天。 */
  const intervalLabel = computed(() => {
    if (dataWindow.value === '1h') return t('liveTopology.stats.interval1h')
    if (dataWindow.value === '5m') return t('liveTopology.stats.interval5m')
    return t('liveTopology.stats.intervalDay')
  })

  const noteText = computed(() => {
    if (isDayData.value) {
      if (!dayUtc.value) return ''
      const base = t('liveTopology.rail.dayUtc', { day: dayUtc.value })
      return watermark.value ? `${base} · ${t('liveTopology.rail.watermark', { time: watermark.value })}` : base
    }
    return t('liveTopology.stats.realtimeNote', { window: intervalText.value })
  })

  /** 空态文案：day 与短窗口分开说（点名缺的是什么、哪个区间）。 */
  const emptyText = computed(() =>
    isDayData.value ? t('liveTopology.rail.empty') : t('liveTopology.stats.emptyNoResultWindow', { window: intervalText.value }),
  )

  // ── 总量行（常驻）───────────────────────────────────────────────────
  // 总账取 provider 维度聚合的 totals（含 provider_id=0 未知桶 —— 客户端侧
  // 被拒/未归因的流量不丢，只标未知；两口径的 handler 都算这份 totals）。
  const totals = computed(() => providersData.value?.totals ?? null)

  /** 失败 = failure ∪ rate_limited —— 与页面其它失败口径一致。 */
  const failureCount = computed(() => (totals.value ? totals.value.failure + totals.value.rate_limited : 0))

  const successRateText = computed(() => {
    const v = totals.value
    if (!v || !v.requests) return '—'
    return `${((v.success / v.requests) * 100).toFixed(1)}%`
  })

  const clientsUnavailable = computed(() => clientsFailed.value || clientsData.value?.degraded === true)
  const providersUnavailable = computed(() => providersFailed.value || providersData.value?.degraded === true)
  const modelsUnavailable = computed(() => modelsFailed.value || modelsData.value?.degraded === true)

  /** 总量行的降级文案：day 日桶未初始化与「服务不可用」是两句话。 */
  const totalsDownText = computed(() =>
    providersFailed.value || !isDayData.value
      ? t('liveTopology.rail.unavailable')
      : t('liveTopology.rail.degraded'),
  )

  // ── 明细三组（折叠目标；2026-10-29 单一统计轮：clients 并入）────────
  const groupOpen = ref({ clients: true, providers: true, models: true })

  function toggleGroup(key: StatsGroupKey) {
    groupOpen.value = { ...groupOpen.value, [key]: !groupOpen.value[key] }
  }

  function toggleCollapsed() {
    collapsed.value = !collapsed.value
  }

  /** 客户端行显示名：品牌映射（clientDisplayName）+ unknown 走 i18n。 */
  function clientName(key: string): string {
    return key === 'unknown' ? t('liveTopology.client.unknown') : clientDisplayName(key)
  }

  /** 过滤后的完整明细（未截断）：合计与图内统计卡要用全量，不能拿 Top14 求和。 */
  const clientFiltered = computed(() => {
    const list = clientsData.value?.items ?? []
    const active = activeClient.value
    return active ? list.filter((i) => i.client_key === active) : list
  })

  const providerFiltered = computed(() => {
    const list = providersData.value?.items ?? []
    const active = activeProvider.value
    return active
      ? list.filter((i) => i.catalog_code === active || `cred:${i.provider_id}` === active)
      : list
  })

  const modelFiltered = computed(() => {
    const list = modelsData.value?.items ?? []
    const active = activeModel.value
    return active ? list.filter((i) => modelName(i) === active) : list
  })

  const clientItems = computed(() => clientFiltered.value.slice(0, 14))
  const providerItems = computed(() => providerFiltered.value.slice(0, 14))
  const modelItems = computed(() => modelFiltered.value.slice(0, 14))

  /** 模型行显示名：canonical 优先、raw 兜底（与拓扑图 modelKeyOf 同一口径）。 */
  function modelName(item: { canonical_name?: string; raw_model_name?: string }): string {
    return (item.canonical_name ?? '').trim() || (item.raw_model_name ?? '').trim() || '—'
  }

  // ── 模型行内供应商展开（day 区间 ?by=provider 交叉展开）──────────────
  // 展开态按模型行的 key 记（轮询重载后保持展开，不闪回）。
  const expandedModels = ref(new Set<string>())

  function modelRowKey(item: { canonical_id?: number; raw_model_name?: string }): string {
    return String(item.canonical_id || item.raw_model_name || '')
  }

  function toggleModelProviders(item: { canonical_id?: number; raw_model_name?: string }) {
    const key = modelRowKey(item)
    const next = new Set(expandedModels.value)
    if (next.has(key)) next.delete(key)
    else next.add(key)
    expandedModels.value = next
  }

  function modelProvidersExpanded(item: { canonical_id?: number; raw_model_name?: string }): boolean {
    return expandedModels.value.has(modelRowKey(item))
  }

  /** 子行供应商显示名：display_name → catalog_code → 未知桶。 */
  function providerName(item: { display_name?: string; catalog_code?: string }): string {
    return (
      (item.display_name ?? '').trim() ||
      (item.catalog_code ?? '').trim() ||
      t('liveTopology.rail.unknownProvider')
    )
  }

  const clientTotals = computed(() =>
    clientFiltered.value.reduce(
      (acc, i) => ({
        requests: acc.requests + i.requests,
        success: acc.success + i.success,
        failure: acc.failure + i.failure,
        rate_limited: acc.rate_limited + i.rate_limited,
        total_tokens: acc.total_tokens + i.total_tokens,
        cache_read_tokens: acc.cache_read_tokens + i.cache_read_tokens,
        cache_write_tokens: acc.cache_write_tokens + i.cache_write_tokens,
      }),
      { requests: 0, success: 0, failure: 0, rate_limited: 0, total_tokens: 0, cache_read_tokens: 0, cache_write_tokens: 0 },
    ),
  )

  const providerTotals = computed(() => {
    const raw = providersData.value?.totals
    if (!raw) return null
    if (!activeProvider.value) return raw
    const sum = providerFiltered.value.reduce(
      (acc, i) => ({
        requests: acc.requests + i.requests,
        success: acc.success + i.success,
        failure: acc.failure + i.failure,
        rate_limited: acc.rate_limited + i.rate_limited,
        prompt_tokens: acc.prompt_tokens + (i.prompt_tokens ?? 0),
        completion_tokens: acc.completion_tokens + (i.completion_tokens ?? 0),
        total_tokens: acc.total_tokens + i.total_tokens,
        cache_read_tokens: acc.cache_read_tokens + (i.cache_read_tokens ?? 0),
        cache_write_tokens: acc.cache_write_tokens + (i.cache_write_tokens ?? 0),
        credits_charged: acc.credits_charged + (i.credits_charged ?? 0),
        cost_usd: acc.cost_usd + (i.cost_usd ?? 0),
      }),
      {
        requests: 0, success: 0, failure: 0, rate_limited: 0,
        prompt_tokens: 0, completion_tokens: 0, total_tokens: 0,
        cache_read_tokens: 0, cache_write_tokens: 0, credits_charged: 0, cost_usd: 0,
      },
    )
    return { ...sum } as typeof raw
  })

  const modelTotals = computed(() =>
    modelFiltered.value.reduce(
      (acc, i) => ({
        requests: acc.requests + i.requests,
        success: acc.success + i.success,
        failure: acc.failure + i.failure,
        rate_limited: acc.rate_limited + i.rate_limited,
        total_tokens: acc.total_tokens + i.total_tokens,
        cache_read_tokens: acc.cache_read_tokens + i.cache_read_tokens,
        cache_write_tokens: acc.cache_write_tokens + i.cache_write_tokens,
      }),
      { requests: 0, success: 0, failure: 0, rate_limited: 0, total_tokens: 0, cache_read_tokens: 0, cache_write_tokens: 0 },
    ),
  )

  function compactNumber(value: number): string {
    if (!Number.isFinite(value)) return '—'
    if (value >= 1e9) return `${(value / 1e9).toFixed(2)}B`
    if (value >= 1e6) return `${(value / 1e6).toFixed(2)}M`
    if (value >= 1e3) return `${(value / 1e3).toFixed(1)}K`
    return String(value)
  }

  /** token 量。缺省返回 `—`，不带单位：拼成「— tok」等于把「没有数据」
   *  说成一个零值，违反本仓的假零禁令。 */
  function tokens(value: number): string {
    const n = compactNumber(value)
    return n === '—' ? n : `${n} tok`
  }

  /** 缓存量 = cache_read + cache_write（命中 + 写入都是缓存层的量）。 */
  function cacheSum(item: { cache_read_tokens?: number; cache_write_tokens?: number }): number {
    return (item.cache_read_tokens ?? 0) + (item.cache_write_tokens ?? 0)
  }

  function successRate(item: { success?: number; requests: number }): string {
    if (!item.requests) return '—'
    return `${(((item.success ?? 0) / item.requests) * 100).toFixed(1)}%`
  }

  // ── 图内浮层卡片的统计摘要（2026-12-21 图内两侧轮）─────────────────
  // 「客户端请求」「供应商响应」两张卡与三张统计分类卡的总数 / 状态分段
  // 都改用统计区间口径（与工具栏总计、口径行同一份数据），不再从 SSE 实时
  // 缓冲现算 —— 后者只保留最近窗口，默认当天统计下会出现 44 对 1.8K 的
  // 口径分叉。明细列表仍是实时逐条（面板页脚会明确写「实时明细 N 条」）。
  const clientsLoading = computed(() => !clientsData.value && !clientsFailed.value)
  const providersLoading = computed(() => !providersData.value && !providersFailed.value)
  const modelsLoading = computed(() => !modelsData.value && !modelsFailed.value)

  function buildDockSummary(
    title: string,
    raw: { requests?: number; success?: number; failure?: number; rate_limited?: number } | null,
    state: { unavailable: boolean; failed: boolean; loading: boolean },
  ): DockSummary {
    const scope = intervalLabel.value
    if (state.unavailable) {
      const text = state.failed ? t('liveTopology.rail.unavailable') : t('liveTopology.rail.degraded')
      return {
        title,
        totalText: '—',
        total: null,
        status: 'unavailable',
        hint: text,
        metrics: [],
        detail: [title, scope, text].join(' · '),
        unavailable: true,
      }
    }
    if (state.loading || !raw) {
      return {
        title,
        totalText: '—',
        total: null,
        status: 'loading',
        hint: '',
        metrics: [],
        detail: [title, scope, '—'].join(' · '),
        unavailable: false,
      }
    }
    const total = Math.max(0, Number(raw.requests) || 0)
    const success = Math.max(0, Number(raw.success) || 0)
    const failure = Math.max(0, Number(raw.failure) || 0)
    const rateLimited = Math.max(0, Number(raw.rate_limited) || 0)
    const inProgress = Math.max(0, total - success - failure - rateLimited)
    const counts: Record<'success' | 'inProgress' | 'failure' | 'rateLimited', number> = {
      success,
      inProgress,
      failure,
      rateLimited,
    }
    const allMetrics: DockMetric[] = (['success', 'inProgress', 'failure', 'rateLimited'] as const).map((key) => ({
      key,
      n: counts[key],
      text: `${t(`liveTopology.filter.${key}`)} ${compactNumber(counts[key])}`,
    }))
    const status: DockStatus = failure > 0 ? 'failure'
      : rateLimited > 0 ? 'rateLimited'
        : inProgress > 0 ? 'inProgress'
          : 'success'
    const totalText = compactNumber(total)
    return {
      title,
      totalText,
      total,
      status,
      hint: allMetrics.find((m) => m.key === status)?.text ?? '',
      metrics: allMetrics.filter((m) => m.n > 0),
      detail: [title, scope, t('liveTopology.panel.total', { n: totalText }), ...allMetrics.map((m) => m.text)].join(' · '),
      unavailable: false,
    }
  }

  function summarizeGroup(
    title: string,
    raw: { requests?: number; success?: number; failure?: number; rate_limited?: number } | null,
    unavailable: boolean,
    failed: boolean,
    loading: boolean,
  ): DockSummary {
    return buildDockSummary(title, raw, { unavailable, failed, loading })
  }

  const clientDockSummary = computed<DockSummary>(() =>
    summarizeGroup(
      t('liveTopology.panel.clients'),
      clientTotals.value,
      clientsUnavailable.value,
      clientsFailed.value,
      clientsLoading.value,
    ),
  )

  const providerDockSummary = computed<DockSummary>(() =>
    summarizeGroup(
      t('liveTopology.panel.providers'),
      providerTotals.value,
      providersUnavailable.value,
      providersFailed.value,
      providersLoading.value,
    ),
  )

  const statsDockSummaries = computed<StatsDockSummaries>(() => {
    const prefix = t('liveTopology.stats.title')
    return {
      clients: summarizeGroup(
        `${prefix} · ${t('liveTopology.summary.clients')}`,
        clientTotals.value,
        clientsUnavailable.value,
        clientsFailed.value,
        clientsLoading.value,
      ),
      models: summarizeGroup(
        `${prefix} · ${t('liveTopology.summary.models')}`,
        modelTotals.value,
        modelsUnavailable.value,
        modelsFailed.value,
        modelsLoading.value,
      ),
      providers: summarizeGroup(
        `${prefix} · ${t('liveTopology.summary.providers')}`,
        providerTotals.value,
        providersUnavailable.value,
        providersFailed.value,
        providersLoading.value,
      ),
    }
  })

  return {
    interval,
    collapsed,
    toggleCollapsed,
    groupOpen,
    toggleGroup,
    clientsData,
    providersData,
    modelsData,
    clientsFailed,
    providersFailed,
    modelsFailed,
    activeClient,
    activeProvider,
    activeModel,
    dataWindow,
    isDayData,
    watermark,
    dayUtc,
    intervalText,
    intervalLabel,
    noteText,
    emptyText,
    totals,
    failureCount,
    successRateText,
    clientsUnavailable,
    providersUnavailable,
    modelsUnavailable,
    totalsDownText,
    clientItems,
    providerItems,
    modelItems,
    clientTotals,
    providerTotals,
    modelTotals,
    expandedModels,
    toggleModelProviders,
    modelProvidersExpanded,
    clientName,
    modelName,
    providerName,
    compactNumber,
    tokens,
    cacheSum,
    successRate,
    clientDockSummary,
    providerDockSummary,
    statsDockSummaries,
  }
}

export type LiveStats = ReturnType<typeof useLiveStats>
