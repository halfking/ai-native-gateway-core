<script setup lang="ts">
// UsageTrendExplorer.vue — 全屏用量趋势分析（2026-10-02 看板轮）。
// 看板「用量趋势」卡的「更多」入口（BoardFilterBar 时间范围右侧按钮）落到本页；
// 菜单「模型与路由」组亦挂入口。过滤维度：时间范围 / 供应商 / 租户（超管）/
// API Key / 模型（标准 ModelPicker 多选，与 stream 页同款 compact 展示）/ 指标
// （请求数、Token、积分、成本）。全部过滤条件同步 URL query（深链/分享），
// 「清除全部」一键复位；自动刷新（30s/1m/5m）定时重拉序列，同样入深链。
// 图表按模型分线（top 10 + 长尾折叠，模型多选已定时服务端不折叠），下表为
// 模型汇总。路由 meta.fillViewport 让本页铺满主区。
import { computed, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { surfaceError } from '../../i18n/errorSurface'
import { useRoute, useRouter } from 'vue-router'
import { useI18n } from 'vue-i18n'
import {
  ElButton,
  ElIcon,
  ElOption,
  ElRadioButton,
  ElRadioGroup,
  ElSelect,
  ElTable,
  ElTableColumn,
} from 'element-plus'
import { Loading } from '@element-plus/icons-vue'
import ModelTrendChart from '../../components/analytics/ModelTrendChart.vue'
import ModelPicker from '../../components/ModelPicker.vue'
import KxDateRangePicker from '../../components/ui/KxDateRangePicker.vue'
import { makeDateRangePresets, systemTzDateStr, systemTzNoonMs } from '../../components/ui/kxDatePresets'
import type { KxDateRange } from '../../components/ui/kx-date-types'
import {
  getUsageTrendSeries,
  type UsageSummary,
  type UsageTrendMetric,
  type UsageTrendModelSeries,
  getTopRankings,
  type TopRankingsResponse,
} from '../../api/usage'
import { getProviders, type Provider } from '../../api/providers'
import ProviderPicker from '../../components/ProviderPicker.vue'
import {
  DIMENSION_SPECS,
  firstQueryString,
  hiddenRankingArms,
  isProviderIdParam,
  readDeepLinkValue,
  readPinnedDimensions,
  resolveProviderId,
  type PinnedDimension,
} from '../../utils/usageTrendDeepLink'
import { getTenants, type TenantSummary } from '../../api/tenants'
import { getKeys, type ApiKey } from '../../api/keys'
import { isSuperAdmin } from '../../store'
import {
  USAGE_TREND_METRICS,
  USAGE_TREND_OTHERS,
  compactTickValue,
  usageTrendMetricLabelKey,
  usageTrendSeriesTotal,
  usageTrendTotals,
} from '../../utils/usageTrend'

const PAGE_TOP_MODELS = 10

const { t } = useI18n()
const route = useRoute()
const router = useRouter()

// ── 过滤状态（初始值从 URL 深链恢复） ──

const range = ref<KxDateRange | null>(readRangeFromQuery())
const providerId = ref<number | null>(readNumFromQuery('provider'))
const tenantId = ref<string | null>(typeof route.query.tenant === 'string' && route.query.tenant ? route.query.tenant : null)
const apiKeyId = ref<number | null>(readNumFromQuery('apikey'))
const models = ref<string[]>(readModelsFromQuery())
const metric = ref<UsageTrendMetric>(readMetricFromQuery())

// ── 六维排行条件（chip 形态：页面上**没有**选择器 ⇒ 只由深链驱动 + ✕ 解除）──
//
// ★ 2026-11-23 实测取证：`?end_user_id=anonymous` 落地用量趋势页时，
//   条件区全是「全部」、排行与图表都是全站 ⇒ URL 承诺的条件被**完全忽略**
//   ⇒ ★ 现在这六维与请求日志页**同名同义**（客户端 / 客户端请求的模型 /
//   终端用户 / API Key 前缀 / 项目 / 任务），深链带过来 ⇒ 条件区显示它、
//   数据真的按它过滤。
//
// ★★ 2026-12-02 轮：`client`（客户端**身份**）与 `clientModel`（客户端请求的
//   **模型名**）拆成**两个维度**。
//   缺陷：「Top 5 客户端」卡片此前按 `client_model` 分组 ⇒ 而那列存的是
//   **模型名** ⇒ ⇒ 卡片显示的其实是「Top 5 模型」（实测 211 现役：
//   top_clients 与 top_models 几乎逐条一样）⇒ ⇒ 卡片与数据语义不符。
//   ⇒ 现在：client = agent_name 口径（zcode / go-client / pi / …）。
const clientName = ref(readDeepLinkValue(route.query, 'client'))
const clientModel = ref(readDeepLinkValue(route.query, 'clientModel'))
const endUserId = ref(readDeepLinkValue(route.query, 'user'))
const applicationCode = ref(readDeepLinkValue(route.query, 'project'))
const taskType = ref(readDeepLinkValue(route.query, 'task'))
const apiKeyPrefix = ref(readDeepLinkValue(route.query, 'apikeyPrefix'))
// ★ org 深链（三级配额制轮 2026-11-28）：request_metrics.org_id（owner→users→org 归因）。
const orgId = ref(readDeepLinkValue(route.query, 'org'))

/** ★ 六维过滤值（发给后端；★ 参数名与请求日志页逐字相同）。 */
const rankingDims = computed(() => ({
  client_name: clientName.value || undefined,
  client_model: clientModel.value || undefined,
  end_user_id: endUserId.value || undefined,
  api_key_prefix: apiKeyPrefix.value || undefined,
  application_code: applicationCode.value || undefined,
  task_type: taskType.value || undefined,
  // ★ org（三级配额制轮）：trend-series 的 org_id 直推投影列。
  org_id: orgId.value || undefined,
}))

/** ★ 当前有值的 chip 维度（条件区据此渲染只读徽标）。 */
const chipValues = computed<Partial<Record<PinnedDimension, string>>>(() => {
  const out: Partial<Record<PinnedDimension, string>> = {}
  if (clientName.value) out.client = clientName.value
  if (clientModel.value) out.clientModel = clientModel.value
  if (endUserId.value) out.user = endUserId.value
  if (applicationCode.value) out.project = applicationCode.value
  if (taskType.value) out.task = taskType.value
  if (apiKeyPrefix.value) out.apikeyPrefix = apiKeyPrefix.value
  if (orgId.value) out.org = orgId.value
  return out
})

const chipDims = computed<PinnedDimension[]>(() => Object.keys(chipValues.value) as PinnedDimension[])

/** ★ 解除某个 chip 维度（清值 ⇒ watch 触发 ⇒ syncQuery 把该参数从 URL 摘掉）。 */
function releaseDimension(dim: PinnedDimension) {
  switch (dim) {
    case 'client': clientName.value = ''; break
    case 'clientModel': clientModel.value = ''; break
    case 'user': endUserId.value = ''; break
    case 'project': applicationCode.value = ''; break
    case 'task': taskType.value = ''; break
    case 'apikeyPrefix': apiKeyPrefix.value = ''; break
    case 'org': orgId.value = ''; break
  }
}

// ── 深链「钉住维度」（2026-11-23 深链钉住轮）──────────────────────────────
//
// ★ 语义：URL 里带了某个维度的参数 ⇒ 这个维度是**入口上下文**（用户是从
//   会话分析「Top5 供应商 / 模型」那一行点过来的）⇒
//     ① 该维度自动生效（整个页面的数据都是它的）；
//     ② 该维度的选择器**收起来**，只留一枚只读徽标 + 一个解除按钮。
//   ⇒ 不收起来的话：数据已经是那个供应商的，下拉框却显示"全部"⇒ 用户会以为
//     筛选没生效（或以为页面数据有别的供应商）——这是"界面显示的 ≠ 数据反映的"。
//
// ★ 钉住状态直接由 URL 推导（参数存在即钉住）⇒ 解除 = 清掉那个参数 ⇒
//   选择器自动重新出现 ⇒ 不需要额外的"已钉住"标记位，也不会与 URL 不同步。
const pinned = computed(() => readPinnedDimensions(route.query))

/**
 * ★ 被钉住 ⇒ 要**收起**的排行卡片。
 *
 * ★ 为什么（2026-11-23 实测取证）：那张卡片排的**就是这个维度** ⇒ 维度被钉住
 *   后它必然只剩一行（实测 `?model=claude-opus-5-5` ⇒「Top 5 模型」只有 1 行
 *   13.5K）⇒ 顶着「Top 5」标题摆 1 行 = **多余的数据** ⇒ 收起来。
 * ★ 其余卡片保留：它们是当前条件的**下钻拆解**（有价值的细分）。
 */
const hiddenArms = computed(() => new Set(hiddenRankingArms(pinned.value)))

// 供应商深链参数：数字 id 直接用；**code**（会话分析 Top5 供应商行传的就是
// providers.code）需要先解析成 id 才能过滤。
const providerParamRaw = firstQueryString(route.query, 'provider')
const providerCodeParam = ref(isProviderIdParam(providerParamRaw) ? '' : providerParamRaw)

/** 供应商列表（供 code→id 解析与徽标展示名用）。 */
const providers = ref<Provider[]>([])

/** 深链给的是 code 但解析不到 ⇒ 要显式说"未生效"，不能静默退化成全量。 */
const providerUnresolved = computed(() =>
  !!providerCodeParam.value && providerId.value == null,
)

function readModelsFromQuery(): string[] {
  // 深链 model 既支持单值（model=a）也支持多值（model=a&model=b，与请求层
  // usageTrendQs 的序列化对称）；数组元素再做一遍字符串防护。
  const raw = route.query.model
  const list = Array.isArray(raw) ? raw : (typeof raw === 'string' && raw ? [raw] : [])
  return list.filter((m): m is string => typeof m === 'string' && !!m)
}

function readRangeFromQuery(): KxDateRange | null {
  const start = typeof route.query.start === 'string' ? route.query.start : ''
  const end = typeof route.query.end === 'string' ? route.query.end : ''
  if (/^\d{4}-\d{2}-\d{2}$/.test(start) && /^\d{4}-\d{2}-\d{2}$/.test(end) && start <= end) {
    return { start, end }
  }
  return null
}

function readNumFromQuery(key: string): number | null {
  const raw = route.query[key]
  const n = typeof raw === 'string' ? Number(raw) : NaN
  return Number.isInteger(n) && n > 0 ? n : null
}

function readMetricFromQuery(): UsageTrendMetric {
  const raw = route.query.metric
  return typeof raw === 'string' && (USAGE_TREND_METRICS as string[]).includes(raw)
    ? (raw as UsageTrendMetric)
    : 'requests'
}

// 2026-11-27 非管理员菜单轮：菜单对普通 user 放开（owner 指令），核心数据链
//   /api/admin/usage/v2/* 走 requestStatsV2Scope 三档收窄（user=本人）。
//   但 provider/key 下拉的后端（/api/providers、/api/keys）是 admin 档 ⇒
//   user 打开会 403：跳过加载并隐藏这两个筛选项（tenant 筛选已按 super 分流）。
const showAdminFilters = isSuperAdmin()
const showTenantFilter = isSuperAdmin()
const presets = computed(() => makeDateRangePresets('date'))

const effectiveRange = computed<KxDateRange>(() => range.value ?? defaultRange())

function defaultRange(): KxDateRange {
  // 时区对齐轮（2026-11-20）L-TZ1：改系统时区日历，与后端 ParseSystemDate 口径一致
  const today = systemTzDateStr()
  const start = systemTzDateStr(Date.now() - 6 * 86_400_000)
  return { start, end: today }
}

// ── 过滤器选项 ──

const tenants = ref<TenantSummary[]>([])
const keys = ref<ApiKey[]>([])

const keyLabel = (k: ApiKey) => {
  const name = k.key_alias || k.owner_user || k.application_code || `#${k.id}`
  return `${name} · ${k.key_prefix}…`
}

// 2026-10-03：原来两处 `catch { /* 不阻塞主图 */ }`。
// 「不阻塞主图」是对的，但代价是**下拉变空**：页面上「没有供应商可选」
// 与「供应商没加载出来」完全同形。用户选了供应商 A 却查不到数据，
// 结论会是「这段时间 A 没有用量」，而真相是下拉里压根没有 A。
// 「不阻塞」只该描述数据面板，不该顺带把筛选器变成一句假话。
const filterOptionsError = ref('')

// 过滤器选项加载的 promise：首帧取数前要先等它（供应商 code→id 解析在里面）。
let filterOptionsPromise: Promise<void> | null = null

async function loadFilterOptions() {
  // 2026-11-27 非管理员菜单轮：user 档无 provider/key 下拉（后端 admin 档会 403），
  // 直接返回——数据链 trend-series 照常走（三档收窄 user=本人）。
  if (!showAdminFilters) return
  const problems: string[] = []
  try {
    // 2026-11-20 供应商选择统一轮：providers 列表改由 ProviderPicker 内聚加载；
    // 这里保留 getProviders 探测（失败 ⇒ 筛选条降级提示），keys 仍归本页。
    // ★ 2026-11-23 深链钉住轮：providers 列表**本页也要留一份**——深链给的是
    //   providers.code，要把它解析成 provider_id 才能过滤（页面内部按 id 过滤）。
    const [p, k] = await Promise.all([getProviders(), getKeys()])
    providers.value = p ?? []
    keys.value = k ?? []
  } catch {
    providers.value = []
    keys.value = []
    problems.push(t('usageTrend.filterProviderKeyFailed'))
  }
  if (showTenantFilter) {
    try {
      tenants.value = (await getTenants()) ?? []
    } catch {
      tenants.value = []
      problems.push(t('usageTrend.filterTenantFailed'))
    }
  }
  filterOptionsError.value = problems.join('；')

  // ★ 深链带的是供应商 code ⇒ 解析成 id（解析不到就留着未解析态，由徽标显式披露）。
  if (providerCodeParam.value && providerId.value == null) {
    const id = resolveProviderId(providers.value, providerCodeParam.value)
    if (id != null) providerId.value = id
  }
}

/**
 * 解除钉住：清掉该维度的值 ⇒ URL 参数随之消失 ⇒ 选择器重新出现。
 * （钉住态由 URL 推导 ⇒ 这里只要清值，不需要额外标记位。）
 */
function releaseProvider() {
  providerCodeParam.value = ''
  providerId.value = null
}

function releaseTenant() {
  tenantId.value = null
}

function releaseApiKey() {
  apiKeyId.value = null
}

function releaseModel() {
  models.value = []
}

// ── 数据加载 ──

const series = ref<UsageTrendModelSeries[]>([])
const bucketMinutes = ref(60)
const loading = ref(false)
const error = ref<string | null>(null)
const source = ref('')

// Top5 排行数据
const rankings = ref<TopRankingsResponse | null>(null)
const rankingsLoading = ref(false)
const rankingsError = ref<string | null>(null)

// ── 9 项统计卡（三级配额制轮 2026-11-27）────────────────────────────────
// 与折线图同一时间窗、**同一份过滤条件**：汇总由 trend-series 请求（with_summary=1）
// 在后端用同一个查询结构带回 ⇒ 页面选了供应商/租户/Key/模型/深链维度，卡片与表格、
// 图表一起收敛。
// ★ 事故（2026-11-29）：此前卡片走独立的 /api/usage/v2/summary，只带时间窗 ⇒ 选了
//   供应商后表格已过滤、9 张卡仍是全站，用户读成「数据没有过滤」。
// summary 读失败时后端省略该字段 ⇒ 卡片留空，不阻塞主图（沿用「降级不炸页」纪律）。
const summary = ref<UsageSummary | null>(null)

function fmtInt(n?: number | null) {
  if (n == null || !Number.isFinite(n)) return '—'
  return Math.round(n).toLocaleString()
}

const summaryCards = computed(() => {
  const s = summary.value
  if (!s) return []
  const cacheRate = s.total_prompt_tokens > 0
    ? (s.total_cached_tokens ?? 0) / s.total_prompt_tokens
    : null
  return [
    { key: 'models', label: t('usageTrend.statModels'), value: fmtInt(s.unique_models) },
    { key: 'requests', label: t('usageTrend.statRequests'), value: fmtInt(s.total_requests) },
    { key: 'tokens', label: t('usageTrend.statTokens'), value: fmtInt(s.total_prompt_tokens + s.total_completion_tokens) },
    { key: 'input', label: t('usageTrend.statInput'), value: fmtInt(s.total_prompt_tokens) },
    { key: 'output', label: t('usageTrend.statOutput'), value: fmtInt(s.total_completion_tokens) },
    { key: 'cached', label: t('usageTrend.statCached'), value: fmtInt(s.total_cached_tokens) },
    { key: 'cacheRate', label: t('usageTrend.statCacheRate'), value: cacheRate == null ? '—' : (cacheRate * 100).toFixed(1) + '%' },
    { key: 'successRate', label: t('usageTrend.statSuccessRate'), value: s.success_rate == null ? '—' : (s.success_rate * 100).toFixed(1) + '%' },
    { key: 'credits', label: t('usageTrend.statCredits'), value: fmtInt(s.total_credits_charged) },
  ]
})

const timeQuery = computed(() => ({ start: effectiveRange.value.start, end: effectiveRange.value.end }))

let seriesToken = 0

async function loadSeries() {
  const token = ++seriesToken
  loading.value = true
  error.value = null
  try {
    // ★ 深链钉住轮：深链给的是供应商 **code** ⇒ 要等 code→id 解析完成再取数，
    //   否则首帧会是"未过滤的全量数据"（闪一下再跳变，比直接等更让人误解）。
    if (providerCodeParam.value && providerId.value == null && filterOptionsPromise) {
      await filterOptionsPromise
      if (token !== seriesToken) return
    }
    const resp = await getUsageTrendSeries({
      time: timeQuery.value,
      tenant_id: tenantId.value || undefined,
      provider_id: providerId.value || undefined,
      api_key_id: apiKeyId.value || undefined,
      model: models.value.length ? models.value : undefined,
      top: PAGE_TOP_MODELS,
      with_summary: true,
      // ★ 五维排行条件（深链钉住轮）：图表也必须按它们过滤
      //   ⇒ 否则「条件区显示已钉住」与「图表是全站」打架。
      dims: rankingDims.value,
    })
    if (token !== seriesToken) return
    series.value = resp.series ?? []
    // 与 series 同一响应、同一过滤条件；缺省（汇总读失败/回填中）⇒ 清空旧卡，
    // 绝不保留上一组过滤条件下的数字。
    summary.value = resp.summary ?? null
    bucketMinutes.value = resp.bucket_minutes || 60
    source.value = resp.source ?? ''
  } catch (err) {
    if (token !== seriesToken) return
    // 请求失败时**保留**已有数据（不清空 series）—— 2026-11-23 保留的行为。
    //
    // ⚠️ 更正（2026-11-23）：上一版把这个 catch 判成「折线图加载完被清空」的根因，
    // 那是**误诊**。线上 bundle 对拍证明 catch 分支里没有清空动作，
    // 且 jsdom 探针证明图表组件自身稳定（initChart 仅 2 次、无销毁竞态）。
    // 真正的成因是**布局塌陷**（排行榜区 flex 不让步 ⇒ 图表区被压到 0 高 ⇒
    // canvas 渲染高度 0），已修在本文件 style 段的 .ute__chart / .ute__rankings。
    // 本条防御仍然保留：失败时保留旧数据本身是对的（不该把有图变空图），
    // 只是它与本次现象无关 —— 别再顺着它找根因。
    // series.value = []
    //
    // ★ 12h 审计轮 B-11：但**数字卡片**必须清掉。图表保留旧数据是有意的
    //   （2026-11-23 的决定），而卡片是**数字**——失败后仍显示上一组过滤
    //   条件的数字，就是「界面在说谎」（用户实测过的正是这类口径打架）。
    //   与成功路径的「绝不保留上一组过滤条件下的数字」保持一致 ⇒ 清空。
    //   错误横幅由 error.value 承担（下方设置）⇒ 用户知道「没数据」而不是
    //   「数据是这些」。
    summary.value = null
    error.value = surfaceError(err)
  } finally {
    if (token === seriesToken) loading.value = false
  }
}

let rankingsToken = 0

async function loadRankings() {
  // 过期响应保护（与 loadSeries 同款）：连续切换供应商时，慢的旧响应不得盖掉新结果。
  const token = ++rankingsToken
  rankingsLoading.value = true
  rankingsError.value = null
  try {
    // ★ 深链钉住轮：供应商 code→id 未解析完时先等它 ⇒ 排行榜与图表同一口径
    //   （否则上半屏已过滤、下半屏还是全站，闪一下也是口径打架）。
    if (providerCodeParam.value && providerId.value == null && filterOptionsPromise) {
      await filterOptionsPromise
      if (token !== rankingsToken) return
    }
    // ★ 深链钉住轮：排行榜跟着被钉住的维度走（供应商 / 模型 / API Key）
    //   ⇒ 同一屏里不会再出现「上半段是那个供应商、下半段还是全站」。
    const resp = await getTopRankings(timeQuery.value, 10, {
      // 租户与趋势序列同口径（此前排行漏传 ⇒ 选了租户后排行仍是全租户）。
      tenant_id: tenantId.value,
      // ★ 12h 审计轮 B-8：组织维度同样要传（后端排行路由早已支持 org_id，
      //   此前前端漏传 ⇒ 带 ?org= 深链时「图表+9 卡按 org 过滤、6 张排行卡
      //   是全租户」⇒ 同一屏两副口径）。
      org_id: orgId.value || undefined,
      provider_id: providerId.value,
      api_key_id: apiKeyId.value,
      model: models.value,
      // ★ 五维排行条件：排行卡片本身也要按它们收敛（否则图表已过滤、排行还是全站）。
      dims: rankingDims.value,
    })
    if (token !== rankingsToken) return
    // 降级载荷兜底（2026-11-22 第 62 增量审计轮 D-P1）：canonical 视图缺失时
    // 后端返回 TopRankingsResponse{ degraded: true }——只带标记、不带六臂数组
    // ⇒ 模板 `rankings.top_models.length` 直取 undefined 会打崩整页渲染
    // （5 条 unhandled rejection 的根因）。六臂一律空数组兜底，降级用横幅表达。
    rankings.value = {
      top_models: resp.top_models ?? [],
      top_clients: resp.top_clients ?? [],
      top_users: resp.top_users ?? [],
      top_api_keys: resp.top_api_keys ?? [],
      top_projects: resp.top_projects ?? [],
      top_tasks: resp.top_tasks ?? [],
      degraded: resp.degraded,
      degraded_reason: resp.degraded_reason,
    }
  } catch (err) {
    if (token !== rankingsToken) return
    rankingsError.value = surfaceError(err)
  } finally {
    if (token === rankingsToken) rankingsLoading.value = false
  }
}

watch(
  [effectiveRange, providerId, tenantId, apiKeyId, models, clientName, clientModel, endUserId, applicationCode, taskType, apiKeyPrefix, orgId],
  () => {
    void loadSeries()
    void loadRankings()
    syncQuery()
  },
)

function syncQuery() {
  const next: Record<string, string | string[]> = {
    start: effectiveRange.value.start,
    end: effectiveRange.value.end,
    metric: metric.value,
  }
  // truthy 防护：el-select 清空在不同 EP 版本产出 undefined/''/null，统一按
  // 「有值才写入」处理，避免空参数（provider=）残留在深链里。
  // ★ 深链钉住轮：深链给的是供应商 **code** 时保留 code（别改写成 id）——
  //   深链要能被人读懂、能分享；id 只在用户自己改选时才写。
  if (providerCodeParam.value) next.provider = providerCodeParam.value
  else if (providerId.value) next.provider = String(providerId.value)
  if (showTenantFilter && tenantId.value) next.tenant = tenantId.value
  if (apiKeyId.value) next.apikey = String(apiKeyId.value)
  // 单选传 string、多选传数组（序列化为重复 model 参数）；与后端多选解析对称。
  if (models.value.length === 1) next.model = models.value[0]
  else if (models.value.length > 1) next.model = models.value
  // ★ 六维排行条件：必须**写回** URL —— 否则深链带来的条件会被这一次全量
  //   重建 query 悄悄抹掉（用户刷新一下，条件就没了）。
  if (clientName.value) next.client_name = clientName.value
  if (clientModel.value) next.client_model = clientModel.value
  if (endUserId.value) next.end_user_id = endUserId.value
  if (apiKeyPrefix.value) next.api_key_prefix = apiKeyPrefix.value
  if (orgId.value) next.org_id = orgId.value
  if (applicationCode.value) next.application_code = applicationCode.value
  if (taskType.value) next.task_type = taskType.value
  if (autoRefreshSec.value > 0) next.auto = String(autoRefreshSec.value)
  // 全量重建 query：清空的过滤器必须从深链里消失，不能沿用旧值。
  router.replace({ query: next }).catch(() => undefined)
}

// ── 模型多选回填 / 清除全部条件 ──

// 与 stream 页 onModelFilterPicked 同款防护：非数组（single 形态）按单值包裹，
// 空串剔除；空数组 = 清空模型过滤。
function onModelsPicked(value: string | string[]) {
  models.value = Array.isArray(value) ? value.filter((v) => !!v) : [value].filter((v) => !!v)
}

// 「有条件」= 任一过滤偏离初始态。判式与 syncQuery 的写入条件（truthy）对称：
// el-select 清空在部分 EP 版本产出 ''，null 判断会把「已清空」误判为「有条件」。
const hasActiveFilters = computed(() =>
  range.value != null
  || !!providerId.value
  || (showTenantFilter && !!tenantId.value)
  || !!apiKeyId.value
  || models.value.length > 0
  || !!clientName.value
  || !!clientModel.value
  || !!endUserId.value
  || !!orgId.value
  || !!applicationCode.value
  || !!taskType.value
  || !!apiKeyPrefix.value
  || metric.value !== 'requests',
)

function clearAllFilters() {
  range.value = null
  providerId.value = null
  tenantId.value = null
  apiKeyId.value = null
  models.value = []
  metric.value = 'requests'
  // ★ 六维排行条件也要一起清（否则「清除全部」之后条件还在，URL 里也还在）。
  clientName.value = ''
  clientModel.value = ''
  endUserId.value = ''
  orgId.value = ''
  applicationCode.value = ''
  taskType.value = ''
  apiKeyPrefix.value = ''
}

// ── 自动刷新 ──

const AUTO_REFRESH_CHOICES = [0, 30, 60, 300] as const

function readAutoRefreshFromQuery(): number {
  const raw = typeof route.query.auto === 'string' ? Number(route.query.auto) : NaN
  return (AUTO_REFRESH_CHOICES as readonly number[]).includes(raw) ? raw : 0
}

const autoRefreshSec = ref<number>(readAutoRefreshFromQuery())

let refreshTimer: ReturnType<typeof setInterval> | null = null

function applyRefreshTimer() {
  if (refreshTimer != null) {
    clearInterval(refreshTimer)
    refreshTimer = null
  }
  if (autoRefreshSec.value > 0) {
    // 只重拉数据，不改时间范围（窗口固定，窗口内新桶自然出现）。
    refreshTimer = setInterval(() => { void loadSeries() }, autoRefreshSec.value * 1000)
  }
}

watch(autoRefreshSec, () => {
  applyRefreshTimer()
  syncQuery()
})

// ── 汇总表 ──

// el-table 插槽的 row 是松类型（DefaultRow），这里用最小字段形状接收。
type UsageTrendTotalsRow = {
  total_requests?: number
  total_tokens?: number
  total_credits?: number
  total_cost_usd?: number
}

function rowMetricTotal(row: UsageTrendTotalsRow): number {
  switch (metric.value) {
    case 'requests': return row.total_requests ?? 0
    case 'tokens': return row.total_tokens ?? 0
    case 'credits': return row.total_credits ?? 0
    case 'cost': return row.total_cost_usd ?? 0
  }
}

const metricTotal = computed(() => series.value.reduce((sum, s) => sum + usageTrendSeriesTotal(s, metric.value), 0))

// ── 合计行（2026-11-26 总额展示轮）──
//
// ★ 诉求：页面上要能看到总额（当前时间窗 + 过滤条件下的全量）。
// ★ 数据来源：后端 foldUsageTrendRows 把 top-N 之外的模型折进 '__others__'
//   （垫底序列保留全部指标），模型多选时不折叠 ⇒ series 行集合对当前过滤
//   条件闭合 ⇒ usageTrendTotals 逐行求和 = 真总额（与占比列分母同源）。
// ★ 展示：el-table 原生 show-summary + summary-method 合计行；
//   非数值列（模型名）与占比列（分母即自身，恒 100%）不显示数字。
// ★ 签名口径：本仓 element-plus 2.8 的 SummaryMethod 是
//   `(data: { columns, data }) => (string | VNode)[]` —— 按**列序**返回数组，
//   不是逐列回调；列身份用 property 匹配（数值列已在模板声明 prop）。
const usageTotals = computed(() => usageTrendTotals(series.value))

function sumsToTotalCell(param: { columns: Array<{ property?: string }> }): string[] {
  const byProp: Record<string, string> = {
    model: t('usageTrend.totalRow'),
    total_requests: compactTickValue(usageTotals.value.requests),
    total_tokens: compactTickValue(usageTotals.value.tokens),
    total_credits: compactTickValue(usageTotals.value.credits),
    total_cost_usd: `$${usageTotals.value.cost_usd.toFixed(4)}`,
  }
  return param.columns.map((c) => (c.property != null ? byProp[c.property] ?? '' : ''))
}

function sharePct(row: UsageTrendTotalsRow): string {
  if (metricTotal.value <= 0) return '—'
  return `${((rowMetricTotal(row) / metricTotal.value) * 100).toFixed(1)}%`
}

function rowClass({ row }: { row: Record<string, unknown> }): string {
  return row.model === USAGE_TREND_OTHERS ? 'ute__others-row' : ''
}

// 指标是纯前端选列，不触发重查，但要同步深链。
watch(metric, () => syncQuery())

// detail 档（按 API Key 过滤）超时引导：handler 的 45s 截止在 writeInternalErr
// 被折叠成固定 op 文案（真实 err 只进服务端日志），前端以
// 「按 Key 过滤 + 错误含 query failed」作为可判信号，提示用户缩短时间范围。
const detailQueryFailed = computed(() => {
  if (!apiKeyId.value || !error.value) return false
  return /query failed/i.test(error.value)
})

const sourceLabel = computed(() => {
  switch (source.value) {
    case 'request_stats_dim_minute':
    case 'request_stats_minute':
      return t('dashboard.board.sourcePg')
    case 'request_logs_with_current_month': return t('usageTrend.sourceDetail')
    default: return source.value || '—'
  }
})

// 2026-11-22 审计轮修正（P1-6）：此前推的路径是 '/admin/request-logs'，
// 而真路由是 '/request-logs'（web/src/router.ts）⇒ router.ts 的
// '/:pathMatch(.*)*' 兜底把它重定向到 '/' ⇒ 6 个「查看全部」按钮全部跳首页。
// 时间参数同理：RequestLogsView 只读 preset / hours / from+to，
// 此前推的 start/end **不被任何代码读取** ⇒ 时间范围丢失。
// ⇒ 改推真路由 + preset=custom + from/to（系统时区日界，ISO 瞬间）。
function requestLogsRangeQuery(): Record<string, string> {
  const { start, end } = effectiveRange.value
  const DAY_MS = 86_400_000
  // systemTzNoonMs 给的是该日正午的挂钟瞬间；减半天即当日 00:00 的瞬间。
  const startMs = systemTzNoonMs(start) - 12 * 3600_000
  const endMs = systemTzNoonMs(end) - 12 * 3600_000 + DAY_MS - 1
  return {
    preset: 'custom',
    from: new Date(startMs).toISOString(),
    to: new Date(endMs).toISOString(),
  }
}

// 导航到请求日志页面，带上对应的筛选条件
function navigateToRequests(dimension: string, value: string) {
  const query: Record<string, string> = requestLogsRangeQuery()

  // 根据维度类型设置对应的筛选参数
  switch (dimension) {
    case 'model':
      query.model = value
      break
    case 'client':
      // ★ 2026-12-02 轮：客户端维度带的是**客户端身份**（zcode / go-client / …）
      //   ⇒ 过滤参数必须是 `client_name`（与卡片分组键同一个口径）
      //   ⇒ 此前带的是 `client_model`（**模型名**）⇒ 点进去看到的是按模型筛的请求
      //   ⇒ 与卡片语义**错位**。
      query.client_name = value
      break
    case 'user':
      query.end_user_id = value
      break
    case 'apikey':
      // API Key 名称格式是 "prefix...alias/owner"，需要提取前缀
      const prefix = value.split('...')[0]
      query.api_key_prefix = prefix
      break
    case 'project':
      query.application_code = value
      break
    case 'task':
      query.task_type = value
      break
  }

  router.push({ path: '/request-logs', query })
}

// 导航到请求日志页面，不带具体值过滤（查看全部该维度的请求）
function navigateToRequestsAll(dimension: string) {
  // 只带时间范围，不带具体维度值，让用户在请求日志页面查看完整列表
  router.push({ path: '/request-logs', query: requestLogsRangeQuery() })
}

onMounted(() => {
  filterOptionsPromise = loadFilterOptions()
  void loadSeries()
  void loadRankings()
  applyRefreshTimer()
})

onBeforeUnmount(() => {
  if (refreshTimer != null) clearInterval(refreshTimer)
})
</script>

<template>
  <div class="ute">
    <div class="ute__head">
      <div>
        <h2 class="ute__title">{{ t('usageTrend.pageTitle') }}</h2>
        <p class="ute__sub">{{ t('usageTrend.pageSub') }}</p>
      </div>
      <span class="ute__src" :title="t('dashboard.board.sourceTitle')">
        {{ t('dashboard.board.sourceLabel') }}：<b>{{ sourceLabel }}</b>
      </span>
    </div>

    <div class="ute__filters">
      <div class="ute__filter">
        <label class="ute__label">{{ t('dashboard.board.filterRange') }}</label>
        <KxDateRangePicker
          :model-value="effectiveRange"
          :presets="presets"
          :max-span-days="92"
          :disabled="loading"
          @apply="range = $event"
        />
      </div>
      <!-- 2026-10-03：筛选选项没加载出来时说清楚，别让空下拉冒充「没有供应商」 -->
      <div v-if="filterOptionsError" class="ute__filter-error" role="status">{{ filterOptionsError }}</div>
      <!-- ★ 2026-11-23 深链轮：深链带来的条件 ⇒ **选择器自动选中该项**（不再整块收起）
           ⇒ 「条件区显示的条件」与「数据反映的条件」始终一致（口径不打架）；
           ✕ = 解除这条深链条件（清值 ⇒ 参数从 URL 消失 ⇒ 对应排行卡片重新出现）。
           ★ owner 诉求原文：「在页面的条件选择中自动选择相关的条件的下拉或选项」。 -->
      <div v-if="showAdminFilters" class="ute__filter">
        <label class="ute__label">{{ t('usageTrend.filterProvider') }}</label>
        <!-- 2026-11-20 供应商选择统一轮：el-select 换全局 ProviderPicker（id 模式）。
             truthy 空值防护（clearable el-select 在不同 EP 版本产出 undefined/''/null）
             由 ProviderPicker 的 null 契约统一承载。 -->
        <ProviderPicker
          v-model="providerId"
          value-mode="id"
          :title="t('usageTrend.filterProvider')"
          class="ute__select"
        />
        <button
          v-if="pinned.provider"
          type="button"
          class="ute__pin-clear"
          :title="t('usageTrend.pinnedRelease')"
          data-testid="ute-pinned-provider"
          @click="releaseProvider"
        >✕</button>
        <span v-if="providerUnresolved" class="ute__pin-warn">
          {{ t('usageTrend.pinnedUnresolved') }}（{{ providerCodeParam }}）
        </span>
      </div>
      <div v-if="showTenantFilter" class="ute__filter">
        <label class="ute__label">{{ t('usageTrend.filterTenant') }}</label>
        <el-select
          v-model="tenantId"
          clearable
          filterable
          :placeholder="t('usageTrend.filterAll')"
          class="ute__select"
        >
          <el-option v-for="tn in tenants" :key="tn.tenant_id" :value="tn.tenant_id" :label="tn.tenant_id" />
        </el-select>
        <button
          v-if="pinned.tenant"
          type="button"
          class="ute__pin-clear"
          :title="t('usageTrend.pinnedRelease')"
          data-testid="ute-pinned-tenant"
          @click="releaseTenant"
        >✕</button>
      </div>
      <div v-if="showAdminFilters" class="ute__filter">
        <label class="ute__label">{{ t('usageTrend.filterApiKey') }}</label>
        <el-select
          v-model="apiKeyId"
          clearable
          filterable
          :placeholder="t('usageTrend.filterAll')"
          class="ute__select ute__select--wide"
        >
          <el-option v-for="k in keys" :key="k.id" :value="k.id" :label="keyLabel(k)" />
        </el-select>
        <button
          v-if="pinned.apikey"
          type="button"
          class="ute__pin-clear"
          :title="t('usageTrend.pinnedRelease')"
          data-testid="ute-pinned-apikey"
          @click="releaseApiKey"
        >✕</button>
      </div>
      <div class="ute__filter ute__filter--model" :class="{ 'ute__filter--model-active': models.length > 0 }">
        <label class="ute__label">{{ t('usageTrend.filterModel') }}</label>
        <!-- 与 dashboard stream 页筛选行同款：ModelPicker multi compact，
             已选态触发器亮 accent，「已选 N 个模型」+ 计数徽标。 -->
        <ModelPicker
          mode="multi"
          compact
          :model-value="models"
          :placeholder="t('usageTrend.filterAll')"
          :title="t('usageTrend.filterModel')"
          @update:model-value="onModelsPicked"
        />
        <button
          v-if="pinned.model"
          type="button"
          class="ute__pin-clear"
          :title="t('usageTrend.pinnedRelease')"
          data-testid="ute-pinned-model"
          @click="releaseModel"
        >✕</button>
      </div>
      <!-- ★ 五维排行条件（chip 形态）：页面上**没有**这些维度的选择器
           （客户端 / 终端用户 / API Key 前缀 / 项目 / 任务）⇒ 条件区用只读徽标
           呈现（值 + ✕ 解除）⇒ ★ 条件可见、可清、且数据真的按它过滤。 -->
      <div v-for="dim in chipDims" :key="dim" class="ute__filter ute__filter--pinned">
        <label class="ute__label">{{ t(DIMENSION_SPECS[dim].labelKey) }}</label>
        <span class="ute__pin" :data-testid="`ute-pinned-${dim}`">
          <b>{{ chipValues[dim] }}</b>
          <button
            type="button"
            class="ute__pin-clear"
            :title="t('usageTrend.pinnedRelease')"
            @click="releaseDimension(dim)"
          >✕</button>
        </span>
      </div>
      <div class="ute__filter">
        <label class="ute__label">{{ t('usageTrend.filterMetric') }}</label>
        <el-radio-group v-model="metric" size="small">
          <el-radio-button v-for="m in USAGE_TREND_METRICS" :key="m" :value="m">
            {{ t(usageTrendMetricLabelKey(m)) }}
          </el-radio-button>
        </el-radio-group>
      </div>
      <div class="ute__filter">
        <label class="ute__label">{{ t('usageTrend.autoRefresh') }}</label>
        <el-select v-model="autoRefreshSec" class="ute__select ute__select--auto">
          <el-option :value="0" :label="t('usageTrend.autoRefreshOff')" />
          <el-option :value="30" :label="t('usageTrend.autoRefresh30s')" />
          <el-option :value="60" :label="t('usageTrend.autoRefresh1m')" />
          <el-option :value="300" :label="t('usageTrend.autoRefresh5m')" />
        </el-select>
      </div>
      <div class="ute__filter ute__filter--reset">
        <el-button :disabled="!hasActiveFilters" @click="clearAllFilters">
          {{ t('usageTrend.clearAll') }}
        </el-button>
      </div>
    </div>

    <!-- ★ 三级配额制轮（2026-11-27）：9 项统计卡（模型数/总请求/总token/输入/输出/
         缓存/缓存率/成功率/积分）—— 数据源 = /api/usage/v2/summary（request_metrics
         投影聚合，字段已在 aggregates 全量在位）；随 loadSeries 同一窗口刷新。 -->
    <div v-if="summaryCards.length" class="ute__stat-cards" data-testid="ute-stat-cards">
      <div v-for="c in summaryCards" :key="c.key" class="ute__stat-card">
        <div class="ute__stat-card__label">{{ c.label }}</div>
        <div class="ute__stat-card__value">{{ c.value }}</div>
      </div>
    </div>

    <div class="ute__chart">
      <ModelTrendChart
        :series="series"
        :metric="metric"
        :bucket-minutes="bucketMinutes"
        :loading="loading"
        fill
      />
      <div v-if="error" class="ute__err">
        {{ t('usageTrend.loadFailed') }}：{{ error }}
        <div v-if="detailQueryFailed" class="ute__err-hint">{{ t('usageTrend.detailTimeoutHint') }}</div>
      </div>
    </div>

    <div class="ute__table">
      <el-table :data="series" size="small" :row-class-name="rowClass" show-summary :summary-method="sumsToTotalCell">
        <el-table-column :label="t('usageTrend.filterModel')" min-width="220" prop="model">
          <template #default="{ row }">
            <span :class="{ 'ute__others': row.model === USAGE_TREND_OTHERS }">
              {{ row.model === USAGE_TREND_OTHERS ? t('dashboard.board.trendOthers') : row.model }}
            </span>
          </template>
        </el-table-column>
        <el-table-column :label="t('dashboard.board.trendRequests')" align="right" width="110" prop="total_requests">
          <template #default="{ row }">{{ compactTickValue(row.total_requests) }}</template>
        </el-table-column>
        <el-table-column :label="t('dashboard.board.trendTokens')" align="right" width="120" prop="total_tokens">
          <template #default="{ row }">{{ compactTickValue(row.total_tokens) }}</template>
        </el-table-column>
        <el-table-column :label="t('dashboard.board.trendCredits')" align="right" width="110" prop="total_credits">
          <template #default="{ row }">{{ compactTickValue(row.total_credits) }}</template>
        </el-table-column>
        <el-table-column :label="t('dashboard.board.trendCost')" align="right" width="130" prop="total_cost_usd">
          <template #default="{ row }">${{ row.total_cost_usd.toFixed(4) }}</template>
        </el-table-column>
        <el-table-column :label="t('usageTrend.shareByMetric')" align="right" width="110">
          <template #default="{ row }">{{ sharePct(row) }}</template>
        </el-table-column>
      </el-table>
    </div>

    <!-- Top 用量排行 -->
    <div class="ute__rankings">
      <h3 class="ute__rankings-title">用量排行榜</h3>
      <div v-if="rankingsLoading" class="ute__rankings-loading-global">
        <el-icon class="is-loading"><Loading /></el-icon>
        <span>加载排行数据中...</span>
      </div>
      <div v-else-if="rankingsError" class="ute__err">加载排行失败：{{ rankingsError }}</div>
      <div v-else-if="rankings?.degraded" class="ute__degraded">部分维度数据暂不可用（数据源降级{{ rankings.degraded_reason ? '：' + rankings.degraded_reason : '' }}）</div>
      <div v-if="rankings && !rankingsLoading" class="ute__rankings-grid">
        <!-- Top 模型 -->
        <!-- ★ 深链钉住「模型」⇒ 这张卡必然只剩一行（实测 13.5K）⇒ 收起（多余数据）。 -->
        <div v-if="!hiddenArms.has('models')" class="ute__ranking-card">
          <h4 class="ute__ranking-header">Top 5 模型</h4>
          <div v-if="rankingsLoading" class="ute__ranking-loading">加载中...</div>
          <div v-else-if="rankings.top_models.length === 0" class="ute__ranking-empty">暂无数据</div>
          <div v-else class="ute__ranking-list">
            <div v-for="(item, idx) in rankings.top_models" :key="idx" class="ute__ranking-item ute__ranking-item--clickable" @click="navigateToRequests('model', item.name)">
              <div class="ute__ranking-rank">{{ idx + 1 }}</div>
              <div class="ute__ranking-info">
                <div class="ute__ranking-name">{{ item.name }}</div>
                <div class="ute__ranking-stats">
                  请求: {{ compactTickValue(item.request_count) }} · 
                  Token: {{ compactTickValue(item.total_tokens) }} · 
                  成本: ${{ item.total_cost_usd.toFixed(4) }}
                </div>
              </div>
              <div class="ute__ranking-arrow">→</div>
            </div>
          </div>
          <div v-if="!rankingsLoading && rankings.top_models.length > 0" class="ute__ranking-more">
            <el-button size="small" text @click="navigateToRequestsAll('model')">查看全部模型</el-button>
          </div>
        </div>

        <!-- Top 客户端 -->
        <div v-if="showAdminFilters && !hiddenArms.has('clients')" class="ute__ranking-card">
          <h4 class="ute__ranking-header">Top 5 客户端</h4>
          <div v-if="rankingsLoading" class="ute__ranking-loading">加载中...</div>
          <div v-else-if="rankings.top_clients.length === 0" class="ute__ranking-empty">暂无数据</div>
          <div v-else class="ute__ranking-list">
            <div v-for="(item, idx) in rankings.top_clients" :key="idx" class="ute__ranking-item ute__ranking-item--clickable" @click="navigateToRequests('client', item.name)">
              <div class="ute__ranking-rank">{{ idx + 1 }}</div>
              <div class="ute__ranking-info">
                <div class="ute__ranking-name">{{ item.name }}</div>
                <div class="ute__ranking-stats">
                  请求: {{ compactTickValue(item.request_count) }} · 
                  Token: {{ compactTickValue(item.total_tokens) }} · 
                  成本: ${{ item.total_cost_usd.toFixed(4) }}
                </div>
              </div>
              <div class="ute__ranking-arrow">→</div>
            </div>
          </div>
          <div v-if="!rankingsLoading && rankings.top_clients.length > 0" class="ute__ranking-more">
            <el-button size="small" text @click="navigateToRequestsAll('client')">查看全部客户端</el-button>
          </div>
        </div>

        <!-- Top 用户 -->
        <div v-if="showAdminFilters && !hiddenArms.has('users')" class="ute__ranking-card">
          <h4 class="ute__ranking-header">Top 10 用户</h4>
          <div v-if="rankingsLoading" class="ute__ranking-loading">加载中...</div>
          <div v-else-if="rankings.top_users.length === 0" class="ute__ranking-empty">暂无数据</div>
          <div v-else class="ute__ranking-list">
            <div v-for="(item, idx) in rankings.top_users" :key="idx" class="ute__ranking-item ute__ranking-item--clickable" @click="navigateToRequests('user', item.name)">
              <div class="ute__ranking-rank">{{ idx + 1 }}</div>
              <div class="ute__ranking-info">
                <div class="ute__ranking-name">{{ item.name }}</div>
                <div class="ute__ranking-stats">
                  请求: {{ compactTickValue(item.request_count) }} · 
                  Token: {{ compactTickValue(item.total_tokens) }} · 
                  成本: ${{ item.total_cost_usd.toFixed(4) }}
                </div>
              </div>
            </div>
          <div v-if="!rankingsLoading && rankings.top_users.length > 0" class="ute__ranking-more">
            <el-button size="small" text @click="navigateToRequestsAll('user')">查看全部用户</el-button>
          </div>
          </div>
        </div>

        <!-- Top API Keys -->
        <div v-if="showAdminFilters && !hiddenArms.has('apiKeys')" class="ute__ranking-card">
          <h4 class="ute__ranking-header">Top 5 API Keys</h4>
          <div v-if="rankingsLoading" class="ute__ranking-loading">加载中...</div>
          <div v-else-if="rankings.top_api_keys.length === 0" class="ute__ranking-empty">暂无数据</div>
          <div v-else class="ute__ranking-list">
            <div v-for="(item, idx) in rankings.top_api_keys" :key="idx" class="ute__ranking-item ute__ranking-item--clickable" @click="navigateToRequests('apikey', item.name)">
              <div class="ute__ranking-rank">{{ idx + 1 }}</div>
              <div class="ute__ranking-info">
                <div class="ute__ranking-name">{{ item.name }}</div>
                <div class="ute__ranking-stats">
                  请求: {{ compactTickValue(item.request_count) }} · 
                  Token: {{ compactTickValue(item.total_tokens) }} · 
                  成本: ${{ item.total_cost_usd.toFixed(4) }}
                </div>
              </div>
            </div>
          <div v-if="!rankingsLoading && rankings.top_api_keys.length > 0" class="ute__ranking-more">
            <el-button size="small" text @click="navigateToRequestsAll('apikey')">查看全部API Keys</el-button>
          </div>
          </div>
        </div>

        <!-- Top 项目 -->
        <div v-if="!hiddenArms.has('projects')" class="ute__ranking-card">
          <h4 class="ute__ranking-header">Top 5 项目</h4>
          <div v-if="rankingsLoading" class="ute__ranking-loading">加载中...</div>
          <div v-else-if="rankings.top_projects.length === 0" class="ute__ranking-empty">暂无数据</div>
          <div v-else class="ute__ranking-list">
            <div v-for="(item, idx) in rankings.top_projects" :key="idx" class="ute__ranking-item ute__ranking-item--clickable" @click="navigateToRequests('project', item.name)">
              <div class="ute__ranking-rank">{{ idx + 1 }}</div>
              <div class="ute__ranking-info">
                <div class="ute__ranking-name">{{ item.name }}</div>
                <div class="ute__ranking-stats">
                  请求: {{ compactTickValue(item.request_count) }} · 
                  Token: {{ compactTickValue(item.total_tokens) }} · 
                  成本: ${{ item.total_cost_usd.toFixed(4) }}
                </div>
              </div>
            </div>
          <div v-if="!rankingsLoading && rankings.top_projects.length > 0" class="ute__ranking-more">
            <el-button size="small" text @click="navigateToRequestsAll('project')">查看全部项目</el-button>
          </div>
          </div>
        </div>

        <!-- Top 任务 -->
        <div v-if="!hiddenArms.has('tasks')" class="ute__ranking-card">
          <h4 class="ute__ranking-header">Top 5 任务</h4>
          <div v-if="rankingsLoading" class="ute__ranking-loading">加载中...</div>
          <div v-else-if="rankings.top_tasks.length === 0" class="ute__ranking-empty">暂无数据</div>
          <div v-else class="ute__ranking-list">
            <div v-for="(item, idx) in rankings.top_tasks" :key="idx" class="ute__ranking-item ute__ranking-item--clickable" @click="navigateToRequests('task', item.name)">
              <div class="ute__ranking-rank">{{ idx + 1 }}</div>
              <div class="ute__ranking-info">
                <div class="ute__ranking-name">{{ item.name }}</div>
                <div class="ute__ranking-stats">
                  请求: {{ compactTickValue(item.request_count) }} · 
                  Token: {{ compactTickValue(item.total_tokens) }} · 
                  成本: ${{ item.total_cost_usd.toFixed(4) }}
                </div>
              </div>
            </div>
          <div v-if="!rankingsLoading && rankings.top_tasks.length > 0" class="ute__ranking-more">
            <el-button size="small" text @click="navigateToRequestsAll('task')">查看全部任务</el-button>
          </div>
          </div>
        </div>
      </div>
    </div>
  </div>
</template>

<script lang="ts">
export default { name: 'UsageTrendExplorer' }
</script>

.ute__filter-error {
  flex-basis: 100%;
  color: var(--warning);
  font-size: 12px;
}

<style scoped>
.ute {
  display: flex;
  flex-direction: column;
  gap: 12px;
  /* 2026-11-23（owner：页面不需要内部滚动，所有列表展开）：
     页面不再持有滚动容器 —— 高度由内容决定，滚动交给外层 .main-body--fill。
     ★ flex:0 0 auto 是关键：默认的 flex-shrink:1 会在内容超高时把本页压回
       一屏高、内容溢出到容器外（并与下一段内容重叠）；改成 0 0 auto 后
       「内容多高页面就多高」，外层自然出现滚动条。
     ★ min-height:100% 保住「全屏铺满」：内容不满一屏时仍占满主区。 */
  flex: 0 0 auto;
  min-height: 100%;
  height: auto;
  max-width: none;
  margin: 0;
  padding: 12px 16px 16px;
  box-sizing: border-box;
  overflow: visible;
}
.ute__head {
  display: flex;
  align-items: flex-start;
  justify-content: space-between;
  gap: 12px;
  flex-wrap: wrap;
  flex-shrink: 0;
}
.ute__title {
  font-size: 16px;
  font-weight: 700;
  margin: 0 0 4px;
}
.ute__sub {
  font-size: 12px;
  color: var(--text-muted);
  margin: 0;
}
.ute__src {
  display: inline-flex;
  align-items: center;
  gap: 4px;
  font-size: 11px;
  color: var(--text-muted);
  border: 1px dashed var(--border);
  border-radius: 8px;
  padding: 3px 8px;
}
.ute__src b {
  color: var(--text);
}
.ute__filters {
  display: flex;
  align-items: flex-end;
  gap: 12px;
  flex-wrap: wrap;
  flex-shrink: 0;
  padding: 12px 12px;
  background: var(--card);
  border: 1px solid var(--border);
  border-radius: 12px;
}
.ute__filter {
  display: flex;
  flex-direction: column;
  gap: 4px;
}
.ute__label {
  font-size: 11px;
  font-weight: 600;
  color: var(--text-muted);
}
.ute__select {
  width: 190px;
}
.ute__select--wide {
  width: 260px;
}
.ute__filter--model {
  width: 260px;
  min-width: 200px;
}
.ute__filter--model :deep(.model-picker),
.ute__filter--model :deep(.mp-trigger) {
  width: 100%;
}
/* 已选模型时触发器亮 accent（与 stream 页 filter-model-picker--active 同式） */
.ute__filter--model-active :deep(.mp-trigger) {
  border-color: var(--accent);
  background: color-mix(in srgb, var(--accent) 12%, transparent);
}
.ute__select--auto {
  width: 118px;
}
.ute__filter--reset :deep(.el-button) {
  min-height: 32px;
}

/* 2026-11-23 深链钉住轮：被深链钉住的维度 ⇒ 选择器收起，只留只读徽标 + 解除按钮。
   徽标要一眼看出「这是被钉住的值」（而不是一个可编辑的下拉框）。 */
.ute__filter--pinned {
  min-width: 160px;
}
.ute__pin {
  display: inline-flex;
  align-items: center;
  gap: 6px;
  min-height: 32px;
  padding: 0 8px 0 10px;
  border: 1px solid var(--accent);
  border-radius: 6px;
  background: color-mix(in srgb, var(--accent) 12%, transparent);
  font-size: 13px;
  color: var(--text-primary);
  max-width: 260px;
}
.ute__pin b {
  font-weight: 600;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
.ute__pin-warn {
  font-size: 11px;
  color: var(--warning, var(--text-secondary));
}
.ute__pin-clear {
  border: 0;
  background: none;
  color: var(--text-muted);
  cursor: pointer;
  padding: 0 2px;
  font: inherit;
  line-height: 1;
}
.ute__pin-clear:hover {
  color: var(--text-primary);
}
.ute__stat-cards {
  display: grid;
  grid-template-columns: repeat(9, minmax(0, 1fr));
  gap: 8px;
  margin: 0 0 12px;
}
.ute__stat-card {
  border: 1px solid var(--border, #e4e7ed);
  border-radius: 8px;
  padding: 10px 12px;
  min-width: 0;
}
.ute__stat-card__label {
  font-size: 12px;
  color: var(--muted, #909399);
  white-space: nowrap;
  overflow: hidden;
  text-overflow: ellipsis;
}
.ute__stat-card__value {
  font-size: 18px;
  font-weight: 600;
  margin-top: 4px;
  font-variant-numeric: tabular-nums;
}
.ute__chart,
.ute__table {
  background: var(--card);
  border: 1px solid var(--border);
  border-radius: 12px;
  padding: 12px 16px;
}
.ute__chart {
  /* ★ 图表区硬下限（2026-11-23「折线图加载完被清空」根修）。
     根因链（本机 211 实测：容器 610px / 排行区 1304px / 图表区 26px / canvas 0px）：
       ① 排行榜区 flex:0 0 auto + 6 张 Top5 卡片 ⇒ 自然高 1304px，**不让步**；
       ② 表格 flex:0 1 34% 有 min-height:160px 下限；
       ③ 图表区 flex:1 1 auto 且 min-height:0 ⇒ 整个定高 flex 列里，
          **它是唯一可无限收缩的项** ⇒ 兄弟区块一长高，它就被压到 0；
       ④ canvas 的 CSS 是 height:100% !important（Chart.js 内联 height 被它压过）
          ⇒ 父容器 0 高 ⇒ 画布渲染高度 0 ⇒ 肉眼看到「折线图被清空」。
     现象是「先有、后无」：排行榜加载中(≈150px)时图表拿得到几百 px，
     排行榜加载完(1304px)才塌 —— 与数据本身无关，是**布局塌陷**。
     ↓↓ 2026-11-23 二次调整（owner：全部展开、不内部滚动）：
     flex 基准改为固定 280px（0 0 280px）—— 页面高度由内容决定后，
     flex-basis:auto 会回退到 canvas 的固有高度并在 Chart.js 写回
     canvas.height 属性后自我放大（实测会在 280↔508 之间抖），
     固定基准让高度唯一确定，图表高度不再随渲染过程变化。 */
  flex: 0 0 280px;
  min-height: 280px;
  display: flex;
  flex-direction: column;
  overflow: hidden;
}
.ute__table {
  /* 2026-11-23：完整展开（owner 要求「所有列表展开，不在列表内滚动」）。
     原 flex:0 1 34% + max-height:38% + overflow:auto 是「表格内部滚动」，
     现在表格整段铺开，滚动由页面级承担。 */
  flex: 0 0 auto;
  min-height: 0;
  overflow: visible;
}
.ute__err {
  font-size: 12px;
  color: var(--danger);
  padding-top: 4px;
}
/* 降级 ≠ 失败（61 轮通用式⑥：两个动作同时给用户等于两个都没意义）——
   降级横幅用弱化中性色，不与错误横幅混用同一视觉语义。 */
.ute__degraded {
  font-size: 12px;
  color: var(--text-muted);
  font-style: italic;
  padding-top: 4px;
}
.ute__err-hint {
  font-size: 11px;
  color: var(--text-muted);
  padding-top: 2px;
}
.ute__others {
  color: var(--text-muted);
  font-style: italic;
}
:deep(.ute__others-row) {
  color: var(--text-muted);
}
@media (max-width: 768px) {
  /* 三级配额制轮（2026-11-27）：9 项统计卡窄屏 3 列（并入本文件唯一断点，守门钉单断点） */
  .ute__stat-cards { grid-template-columns: repeat(3, minmax(0, 1fr)); }
  .ute {
    padding: 12px;
  }
  .ute__select,
  .ute__select--wide,
  .ute__filter--model {
    width: 100%;
  }
  .ute__filter {
    width: 100%;
  }
  .ute__chart {
    min-height: 280px;
    flex: 0 0 280px;
  }
  /* 「一文件一断点」门（gates.spec）：768 规则并入上方唯一断点块
     —— 原 :966 处的第二条 @media 768（Top5 网格单列）已按门合并至此。 */
  .ute__rankings-grid {
    grid-template-columns: 1fr;
  }
}

/* Top5 排行样式 */
.ute__rankings {
  /* 2026-11-23（owner：所有列表完整展开、不在列表内滚动）：取消上限与内部滚动。
     上一轮为修「图表被压成 0 高」而加的 max-height + overflow:auto 是**反向
     需求**——它把 6 张 Top5 卡片关进一个 180px 的小窗口。真正的修法不是把
     图表撑大、而是**把排行榜放开**：页面整体滚动，卡片整段铺开，
     图表区用固定基准（flex:0 0 280px）保证高度唯一确定，两者互不挤压。 */
  flex: 0 0 auto;
  min-height: 0;
  overflow: visible;
  padding: 16px;
  background: var(--card);
  border: 1px solid var(--border);
  border-radius: 12px;
}
.ute__rankings-title {
  font-size: 15px;
  font-weight: 600;
  margin: 0 0 16px;
  color: var(--text);
}
.ute__rankings-loading-global {
  display: flex;
  align-items: center;
  justify-content: center;
  gap: 8px;
  padding: 40px 20px;
  color: var(--text-muted);
  font-size: 14px;
}
.ute__rankings-loading-global .el-icon {
  font-size: 18px;
}
.ute__rankings-grid {
  display: grid;
  grid-template-columns: repeat(auto-fit, minmax(320px, 1fr));
  gap: 16px;
}
.ute__ranking-card {
  background: var(--bg);
  border: 1px solid var(--border);
  border-radius: 8px;
  padding: 12px;
}
.ute__ranking-header {
  font-size: 13px;
  font-weight: 600;
  margin: 0 0 12px;
  color: var(--text);
  padding-bottom: 8px;
  border-bottom: 1px solid var(--border);
}
.ute__ranking-loading,
.ute__ranking-empty {
  text-align: center;
  padding: 20px;
  color: var(--text-muted);
  font-size: 12px;
}
.ute__ranking-list {
  display: flex;
  flex-direction: column;
  gap: 8px;
}
.ute__ranking-item {
  display: flex;
  align-items: flex-start;
  gap: 10px;
  padding: 8px;
  border-radius: 6px;
  background: var(--card);
  transition: background 0.2s;
}
.ute__ranking-item--clickable {
  cursor: pointer;
}
.ute__ranking-item--clickable:hover {
  background: var(--bg-hover);
  box-shadow: 0 2px 8px rgba(0, 0, 0, 0.1);
}
.ute__ranking-item:hover {
  background: var(--bg-hover);
}
.ute__ranking-rank {
  flex-shrink: 0;
  width: 24px;
  height: 24px;
  display: flex;
  align-items: center;
  justify-content: center;
  background: var(--accent);
  color: var(--on-primary);
  border-radius: 50%;
  font-size: 12px;
  font-weight: 600;
}
.ute__ranking-info {
  flex: 1;
  min-width: 0;
}
.ute__ranking-name {
  font-size: 13px;
  font-weight: 500;
  color: var(--text);
  margin-bottom: 4px;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
.ute__ranking-stats {
  font-size: 11px;
  color: var(--text-muted);
}
.ute__ranking-more {
  margin-top: 8px;
  padding-top: 8px;
  border-top: 1px solid var(--border);
  text-align: center;
}
.ute__ranking-arrow {
  flex-shrink: 0;
  margin-left: auto;
  color: var(--text-muted);
  font-size: 16px;
  opacity: 0;
  transition: opacity 0.2s, transform 0.2s;
}
.ute__ranking-item--clickable:hover .ute__ranking-arrow {
  opacity: 1;
  transform: translateX(4px);
}
</style>
