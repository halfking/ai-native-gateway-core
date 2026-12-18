<script setup lang="ts">
import { ref, onMounted, computed, onBeforeUnmount, watch } from 'vue'
import { surfaceError } from '../i18n/errorSurface'
import { formatDateTime, formatTimeOnly } from '../utils/datetime'
import { localeRef } from '../i18n'
import { fmtDateCompact } from '../i18n/useFormat'
import { useRoute, useRouter, type LocationQueryRaw } from 'vue-router'
import { useI18n } from 'vue-i18n'
import {
  getRequestLogs,
  getBodyCacheStats,
  getKeys,
  type RequestLogRow,
  type BodyCacheStats,
  type ApiKey,
  type RequestLogsResponse,
  type RequestLogsAggregate,
} from '../api'
import { getCredentialMonitorSummary } from '../api/credential-monitor'
import { getProviders, getProviderCredentials } from '../api/providers'
import ModelPicker from '../components/ModelPicker.vue'
import ProviderPicker from '../components/ProviderPicker.vue'
import RequestLogDrawer from '../components/RequestLogDrawer.vue'
import SessionSummaryDrawer from '../components/SessionSummaryDrawer.vue'
import PaginationBar from '../components/ui/PaginationBar.vue'
// 2026-09-13 P2：表格容器收敛到 ui/DataTable 包裹模式（方案 §4.5.5 姿势 1）
import DataTable from '../components/ui/DataTable.vue'
// 2026-09-13 P4：折叠屏横跨（isSpanning）时 列表|详情 双栏（方案 §4.6）
import { useViewportSegments } from '../composables/useViewportSegments'
import StatCard from '../components/ui/StatCard.vue'
import { usePagination } from '../composables/usePagination'
import { isSuperAdmin, isDefaultTenant, getCurrentTenantId } from '../store'
import { openRequestDetailPage } from '../utils/openRequestDetailPage'
// ★ 2026-11-23 审计轮（P1-1）：「页码越界」与「服务端扫描故障」的判定口径
//   （与后端 admin/logs.go:1133 的三项判据逐项对齐；纯函数，判定逻辑见
//   utils/requestLogsScanOutcome.ts 的头注释）。
import {
  isBackendScanFailure,
  resolveLogsPageOverflow,
  scanFailureCount,
} from '../utils/requestLogsScanOutcome'
// ★ 2026-11-25：过期请求防护（请求序号）与加载态文案（按已等待秒数分档）。
import { createLatestRequestGuard } from '../utils/latestRequestGuard'
import { logsLoadingCopy } from '../utils/logsLoadingCopy'
// ★ 2026-11-25：页头时间范围选择器 ⇒ 实际查询窗口的换算（查询窗口 ≡ 显示窗口）。
import {
  endOfDay,
  headerPresetById,
  pickerRangeToQueryWindow,
  rollingHoursWindow,
} from '../utils/requestLogsWindow'


// 2026-09-13 P5：补齐模板使用的 el-* 组件注册（修复运行时 resolve 失败）
import KxDateRangePicker from '../components/ui/KxDateRangePicker.vue'
import { makeDateRangePresets, spanDaysPreset } from '../components/ui/kxDatePresets'
import type { KxDateRange } from '../components/ui/kx-date-types'
import { Lightning } from '@element-plus/icons-vue'
const { isSpanning } = useViewportSegments()

const rows = ref<RequestLogRow[]>([])
const keys = ref<ApiKey[]>([])
const loading = ref(false)
const error = ref<string | null>(null)
// 2026-08-17: 详情 body 缓存统计（/api/admin/logs/body-cache-stats），
// super admin 可观测条用；非 super admin 或端点失败时保持 null 不渲染。
const bodyCache = ref<BodyCacheStats | null>(null)
const apiKeyId = ref<number | ''>('')
const keyword = ref('')
const ownerUserFilter = ref('')
const modelFilter = ref('')
// 2026-08-09: 时间筛选升级为 preset + 自定义范围，替代旧的固定小时数下拉。
// 类型覆盖原 [1h/6h/24h/3d/7d] 与新增的 [今天/本周/本月/今年/自定义]。
type TimePreset =
  | 'h1' | 'h6' | 'h24' | 'd3' | 'd7'
  | 'today' | 'thisWeek' | 'thisMonth' | 'thisYear'
  | 'custom'
type DateRange = [string, string]
const timePreset = ref<TimePreset>('h24')
const customDateRange = ref<DateRange | null>(null)
const successFilter = ref<'' | 'success' | 'failure' | 'rate_limited' | 'in_progress'>('')
const errorKindFilter = ref('')
const usageSourceFilter = ref<'' | 'llm' | 'estimated'>('')
const gwSessionFilter = ref('')
const gwTaskFilter = ref('')
// 2026-11-23：用量趋势页六张排行卡片「点击 → 请求日志」的**深链筛选**。
//
// ★★ 为什么需要这一段：★ 排行卡片把维度值放进 URL（?client_model=…&end_user_id=…），
//   但本页此前**只读** success/error_kind/api_key_id/preset/hours/from/to/
//   owner_user/gw_session_id/gw_task_id ⇒ 排行维度值**被整段丢掉**
//   ⇒ 点卡片过来看到的是**未筛选的全量请求**
//   ⇒ 「点击进去可以看到该维度的请求」此前**一次都没成立过**
//   （后端当时也只有 model 一维真正实现了过滤 ⇒ 两头都缺）。
//
// ★ 用一个对象而不是若干 ref：增删维度只改一处，且「转发 / 计数 / chip / 清除」
//   四处共用同一份状态 ⇒ 不会出现「chip 显示了但请求没带」这种半吊子。
// ★ model 不在这里：它已有 ModelPicker 控件（可见、可清）⇒ 复用它。
//
// ★★ 2026-12-02 轮：新增 `client_name`（客户端**身份**）维度。
//   缺陷：「Top 5 客户端」卡片点过来带的是 `client_model` ⇒ 而那列存的是
//   **模型名** ⇒ ⇒ 点进来看到的是「按模型筛的请求」，与卡片语义**错位**。
//   ⇒ 现在 `client_name` = 客户端身份（zcode / go-client / pi / …），
//     `client_model` 保留（老链接 + 「按模型过滤请求」仍需要它）。
const deepLinkFilters = ref<Record<string, string>>({
  client_name: '',
  client_model: '',
  end_user_id: '',
  api_key_prefix: '',
  application_code: '',
  task_type: '',
})

const summaryDrawerOpen = ref(false)

// 2026-11-21 统计口径对齐轮：包含探测开关（与 board 的 include_probes 同语义、
// 同命名、同持久化偏好形状）。
//   默认关 = 业务口径（不含探测）== 内部对账 == board 缺省英雄区；
//   开启 = 业务 ∪ 探测臂（INNER JOIN 有 fact 的探测行）⊂ usage_facts 全量。
// 2026-11-26 L89：实测「含探测」少于 usage_facts 全量 6,282 条 / −3.3%，
//   根因探测臂 INNER JOIN 只纳入有 fact 的行；完整探测请求见供应商对账。
// 持久化偏好 `llmgw_logs_probe_scope`（board 用 `board-probe-scope`，键名跟随
// 各页既有约定，不共享一个值——两页口径可独立切换）。
const LOGS_PROBE_SCOPE_KEY = 'llmgw_logs_probe_scope'
const includeProbe = ref(false)
const trafficLane = ref<'business' | 'all' | 'probe_history' | ''>('')
try {
  includeProbe.value = localStorage.getItem(LOGS_PROBE_SCOPE_KEY) === 'included'
} catch {
  /* localStorage 不可用（隐私模式等）⇒ 保持默认业务口径 */
}
watch(includeProbe, v => {
  try {
    if (v) localStorage.setItem(LOGS_PROBE_SCOPE_KEY, 'included')
    else localStorage.removeItem(LOGS_PROBE_SCOPE_KEY)
  } catch {
    /* 同上 */
  }
  resetPageAndLoad()
})

// ── 2026-11-25 加载态：过期请求防护 ＋ 可见的等待读数 ─────────────────────
//
// ★ 请求序号（utils/latestRequestGuard.ts）：连续切换时间范围 / 筛选时，只有
//   **最后一次**发出的请求可以落地。此前没有任何过期判定 ⇒ 先发出的慢请求会在
//   之后返回，把列表 / 统计覆盖成旧范围的数据、或把它的超时错误写进 error；
//   先完成的那个还会提前关掉 loading ⇒ 界面上就是「切了时间范围后列表没数据 /
//   冒出旧报错」。
//
// ★ 中止旧请求：被新选择取代的请求直接 abort ⇒ 服务端随之取消查询（释放数据库
//   资源），而不是让它跑满 60 秒。被中止的请求按序号丢弃，不进错误面。
const latestLoad = createLatestRequestGuard()
let loadAbort: AbortController | null = null

// ★ 已等待秒数：给用户一个「确实还在动」的读数。文案按**实际等待时间**分档
//   （utils/logsLoadingCopy.ts）——不再按查询参数预判「可能需要 1-2 分钟」，
//   查询根修后那种预判会长期谎报时长。
const loadingElapsed = ref(0)
let loadingClock: ReturnType<typeof setInterval> | null = null
function startLoadingClock() {
  stopLoadingClock()
  loadingElapsed.value = 0
  loadingClock = setInterval(() => {
    loadingElapsed.value += 1
  }, 1000)
}
function stopLoadingClock() {
  if (loadingClock !== null) {
    clearInterval(loadingClock)
    loadingClock = null
  }
}

const page = ref(1)
const pageSize = ref(50)
const total = ref(0)
const aggregate = ref<RequestLogsAggregate | null>(null)
const autoRefresh = ref(false)
let autoRefreshTimer: ReturnType<typeof setInterval> | null = null

// 供应商/凭据下拉筛选：单一数据源 /api/credentials/monitor-summary，
// 该端点允许 tenant_admin 调用，前端从 credentials 数组派生 provider 列表。
// 切换 provider 时若当前 credentialFilter 不在派生选项里则清空，避免错位。
const providerFilter = ref<number | ''>('')
const credentialFilter = ref<number | ''>('')
const credentialOptions = ref<{ id: number; providerId: number; label: string }[]>([])

function startAutoRefresh() {
  stopAutoRefresh()
  autoRefreshTimer = setInterval(() => {
    if (!loading.value) {
      backgroundRefresh()
    }
  }, 30000)
}

// 2026-11-25：自动刷新是「后台悄悄换数据」，不是用户发起的查询 ⇒ **不弹加载态**
// （否则开着自动刷新时，醒目的加载动画每 30 秒把整张表盖一次）。
// 它与用户主动加载共用 load() 的序号 / 中止 / 落地规则：期间用户一旦切了时间范围，
// 这次后台刷新的响应照样按过期丢弃。
let silentLoad = false
function backgroundRefresh() {
  silentLoad = true
  try {
    void load()
  } finally {
    // load() 在第一个 await 之前就同步读走了 silentLoad，这里可以立刻还原。
    silentLoad = false
  }
}

function stopAutoRefresh() {
  if (autoRefreshTimer !== null) {
    clearInterval(autoRefreshTimer)
    autoRefreshTimer = null
  }
}

watch(autoRefresh, (enabled) => {
  if (enabled) {
    startAutoRefresh()
  } else {
    stopAutoRefresh()
  }
})

onBeforeUnmount(() => {
  stopAutoRefresh()
  // 离开页面：在途的列表请求不再有人接收 ⇒ 中止它，别让查询白跑。
  loadAbort?.abort()
  stopLoadingClock()
})

const showCompressionGuide = ref(false)
// 2026-08-09: 按模型分组统计的收拢/展开状态，默认收拢以节省空间
const showByModelStats = ref(false)
// 2026-08-10: 统计概览 + 按模型统计合并为同一行卡片，两段各自独立展开/收拢。
const showOverviewStats = ref(false)
// 2026-08-10: 筛选条件区可折叠，默认收拢以最大化列表展示空间。
const showFilters = ref(false)

// Compute compression statistics for the info bar at the top.
const compressionStats = computed(() => {
  const present = rows.value.filter(r => r.compression_strategy || r.outbound_body)
  const delta = present.filter(r => r.compression_strategy === 'delta_append')
  const sliding = present.filter(r => r.compression_strategy && r.compression_strategy.startsWith('sliding_window'))
  const v7 = present.filter(r => r.compression_reason)
  const mechanical = present.filter(r => r.compression_strategy === 'mechanical_trim')
  return {
    totalCompressed: present.length,
    deltaCount: delta.length,
    slidingCount: sliding.length,
    v7Count: v7.length,
    mechanicalCount: mechanical.length,
  }
})

const activeRequestId = ref<string | null>(null)
const openDetailWithTrace = ref(false)

// 2026-07-02: 接入 vue-i18n，附件相关文案走 t() 键
// （键定义在 web/src/locales/*.ts，对齐参考文档 §6）。
const { t } = useI18n()
// 2026-11-25 加载态文案：按**已等待秒数**分档（utils/logsLoadingCopy.ts），词条在
// locales/<lang>/requests.ts 的 list.loading.*（8 个语种逐个定义）。
const loadingCopy = computed(() => logsLoadingCopy(loadingElapsed.value, t, includeProbe.value))
const loadingTitle = computed(() => loadingCopy.value.title)
const loadingHint = computed(() => loadingCopy.value.hint)

// Tenant info for display
const tenantLabel = computed(() => {
  const tenantId = getCurrentTenantId()
  const isAdmin = isSuperAdmin()
  const isDefault = isDefaultTenant()

  if (isAdmin && isDefault) {
    return t('requests.defaultTenantOptions.whole')
  } else if (isDefault) {
    return t('requests.defaultTenantOptions.defaultTenant')
  } else {
    return t('requests.defaultTenantOptions.tenantPrefix', { id: tenantId })
  }
})

// 2026-08-09: 非 default 租户最多查看最近 3 天；宽于 3 天的 preset 自动降级。
// default 租户可使用全部 preset，包括 d7/thisWeek/thisMonth/thisYear。
const PRESETS_NON_DEFAULT_DOWNSHIFT: Partial<Record<TimePreset, TimePreset>> = {
  thisWeek: 'd3',
  thisMonth: 'd3',
  thisYear: 'd3',
  d7: 'd3',
}

// Validate preset when tenant changes / user toggles preset.
// Non-default tenants can't widen past 3 days; if they hold a wider preset,
// silently drop to d3 instead of trampling their selection with an error.
function clampCustomDateRange() {
  if (timePreset.value !== 'custom' || !customDateRange.value || isDefaultTenant()) return
  const [startValue, endValue] = customDateRange.value
  const start = new Date(startValue)
  const end = new Date(endValue)
  if (Number.isNaN(start.getTime()) || Number.isNaN(end.getTime()) || end <= start) return
  const maxEnd = new Date(start.getTime() + 3 * 24 * 3600 * 1000)
  if (end > maxEnd) customDateRange.value = [start.toISOString(), maxEnd.toISOString()]
}

function normalizeTimePresetForTenant() {
  if (isDefaultTenant()) return
  const next = PRESETS_NON_DEFAULT_DOWNSHIFT[timePreset.value]
  if (next) timePreset.value = next
  clampCustomDateRange()
}

function onTimePresetChange() {
  normalizeTimePresetForTenant()
  if (timePreset.value !== 'custom') resetPageAndLoad()
}

// 2026-08-10: 时间范围预设项（滑动窗口 + 自然日历）。
// 非 default 租户最多查看 3 天，跨上限的选项（thisWeek/thisMonth/thisYear/d7）禁用。
// 2026-08-10: 「按模型统计」段是否因选择了单一模型过滤而隐藏。只有
// 该场景下才隐藏按钮；无模型过滤（含宽时间窗导致 by_model 为空）时
// 仍保持可见可展开。
const isSingleModelFiltered = computed(() => modelFilter.value !== '')

// 2026-08-10: 当前生效的筛选条件数（不含时间范围——h24 是始终存在的默认，
// 也不含分页），用于折叠时头部 badge 提示。
const activeFilterCount = computed(() => {
  let count = 0
  if (apiKeyId.value !== '') count++
  if (providerFilter.value !== '') count++
  if (credentialFilter.value !== '') count++
  if (successFilter.value !== '') count++
  if (errorKindFilter.value !== '') count++
  if (usageSourceFilter.value !== '') count++
  if (modelFilter.value !== '') count++
  // ★ 2026-11-23 审计轮（P2-4）：owner 也是**真在筛**的维度（转发给
  //   /api/logs 的 owner_user）⇒ 不计数就是「筛了但界面说没筛」。
  if (ownerUserFilter.value.trim() !== '') count++
  if (keyword.value.trim() !== '') count++
  if (gwSessionFilter.value.trim() !== '') count++
  if (gwTaskFilter.value.trim() !== '') count++
  // ★ 排行深链维度也要计数：它们**确实**在筛（转发给了 /api/logs）
  //   ⇒ 不计数就是「筛了但界面说没筛」。
  count += Object.values(deepLinkFilters.value).filter((v) => v !== '').length
  return count
})

// ★ 排行深链维度的标签（**字面** t() 调用 ⇒ i18n 的引用扫描器能看见，
//   否则新键会被「死键」门判成没人用）。
function deepLinkLabel(key: string): string {
  switch (key) {
    case 'client_name':
      return t('requests.list.filter.deepLink.clientName')
    case 'client_model':
      return t('requests.list.filter.deepLink.clientModel')
    case 'end_user_id':
      return t('requests.list.filter.deepLink.endUser')
    case 'api_key_prefix':
      return t('requests.list.filter.deepLink.apiKey')
    case 'application_code':
      return t('requests.list.filter.deepLink.application')
    case 'task_type':
      return t('requests.list.filter.deepLink.task')
    default:
      return key
  }
}

// 排行深链筛选的可见 chip（标签 + 值 + 清除）——
// ★ 必须**可见**：否则用户点完卡片看到一份被筛过的列表，却不知道为什么。
const deepLinkChips = computed(() => {
  const out: { key: string; label: string; value: string }[] = []
  for (const [key, value] of Object.entries(deepLinkFilters.value)) {
    if (!value) continue
    out.push({ key, label: deepLinkLabel(key), value })
  }
  return out
})

// ★ 深链维度在 **URL** 里（它来自「从用量趋势排行卡片跳过来」的入口上下文），
//   而 onMounted 会从 route.query 把它读回来 ⇒ ⇒ 清除时**必须同步改 URL**，
//   否则「chip 清掉了、一刷新筛选又回来」，而且复制出去的链接仍带着筛选。
//   ⇒ 本函数只摘掉排行维度那几项，其余 query（时间范围等）原样保留。
function stripDeepLinkFromQuery(keys: string[]) {
  // ★ route.query 的类型（LocationQuery）与 router.replace 收的
  //   LocationQueryRaw 不同构（前者允许多值数组）⇒ 显式转换，不用裸 cast。
  const next: LocationQueryRaw = {}
  for (const [k, v] of Object.entries(route.query)) {
    if (Array.isArray(v)) next[k] = v.map((item) => (item === null ? null : item))
    else next[k] = v
  }
  let changed = false
  for (const key of keys) {
    if (key in next) {
      delete next[key]
      changed = true
    }
  }
  if (!changed) return
  void router.replace({ path: route.path, query: next })
}

function clearDeepLinkFilter(key: string) {
  if (!(key in deepLinkFilters.value)) return
  deepLinkFilters.value[key] = ''
  stripDeepLinkFromQuery([key])
  resetPageAndLoad()
}

// 深链维度转发给 /api/logs 的查询参数（空值不传 ⇒ 后端不加谓词）。
function deepLinkQuery(): Record<string, string | undefined> {
  const out: Record<string, string | undefined> = {}
  for (const [key, value] of Object.entries(deepLinkFilters.value)) {
    if (value) out[key] = value
  }
  return out
}

// ★ 2026-11-23 审计轮（P2-4）：本页从 **URL** 读到的过滤键**全集**
//   （onMounted 逐项读的，见「★ 排行六维深链」那段与时间范围兼容那段）。
//   ★ 「清除全部筛选」必须把这些键**一起**从 URL 摘掉：本地 state 清了但
//   URL 还在 ⇒ 一刷新 onMounted 又把它们读回来 ⇒ 用户看到「清掉了、
//   刷新又回来了」（与深链维度那个缺陷同族）。
//   ★ 深链五维（client_model / end_user_id / api_key_prefix /
//     application_code / task_type）不在这个表里 —— 它们由 deepLinkFilters
//     单独持有（见 clearAllFilters）。
const URL_FILTER_KEYS = [
  'success',
  'error_kind',
  'api_key_id',
  'preset',
  'hours',
  'from',
  'to',
  'owner_user',
  'gw_session_id',
  'gw_task_id',
  'model',
] as const

// 一键清空全部条件：重置到默认 h24 并重载。
function clearAllFilters() {
  apiKeyId.value = ''
  providerFilter.value = ''
  credentialFilter.value = ''
  successFilter.value = ''
  errorKindFilter.value = ''
  usageSourceFilter.value = ''
  modelFilter.value = ''
  keyword.value = ''
  // ★ 2026-11-23（P2-4）：owner 也是过滤键（可由 URL 带入、可转发给 /api/logs）
  //   ⇒ 此前「清除全部筛选」漏掉了它 ⇒ 清完还能看到按 owner 筛过的列表。
  ownerUserFilter.value = ''
  gwSessionFilter.value = ''
  gwTaskFilter.value = ''
  // ★ 排行深链维度也要能一键清掉（否则用户只能手改 URL）。
  //   ★ 同时把 URL 里的这五项也摘掉——否则刷新页面会被 route.query 重新套上。
  const deepKeys = Object.keys(deepLinkFilters.value)
  for (const key of deepKeys) deepLinkFilters.value[key] = ''
  stripDeepLinkFromQuery(deepKeys)
  // ★ 2026-11-23（P2-4）：再把 URL 里**其余**过滤键（model / 时间范围
  //   preset,hours,from,to / owner_user / success / error_kind / api_key_id /
  //   gw_session_id / gw_task_id）一并摘掉 ⇒ 「清除全部筛选」名副其实。
  //   ★ 两次 replace 的键集是**包含关系**（第二次是超集）⇒ 即便第二次调用
  //   读到的 route.query 还是旧的（router.replace 异步生效），最终 URL 也对。
  stripDeepLinkFromQuery([...deepKeys, ...URL_FILTER_KEYS])
  resetTimeFilter()
}

// 2026-10-03：原来 `catch { keys.value = [] }`。失败后 Key 下拉只剩「全部 Key」，
// 用户按某个 Key 筛出零条日志，结论会是「这段时间没流量」，而真相是
// 「Key 清单没加载出来」—— 与供应商/凭据下拉同一个病。
//
// ⚠️ 这一处原来**外面还包了一层** try/catch 打 console.error，
// 但内层已经吞掉了 ⇒ 外层是**死代码**：它读起来像「loadKeys 可能抛出」的保护，
// 实际永远不会触发，诊断信息也因此被埋在永不执行的那一段里。
// 现在错误在函数内记账（状态 + console.error），外层死代码删掉。
//
// ⚠️ 不用 filterOptionsError 承载：loadCredentialOptions 开头会把它清零，
// 而它在 loadKeys **之后**执行 ⇒ 写进去必被抹掉。两个下拉各有各的失败。
const keysFilterError = ref('')

async function loadKeys() {
  keysFilterError.value = ''
  try {
    keys.value = await getKeys()
  } catch (e) {
    console.error('Failed to load keys:', e)
    keys.value = []
    keysFilterError.value = t('requests.list.filter.keysLoadFailed')
  }
}

// 供应商/凭据下拉数据源按角色分流：
//   - super_admin 调 /api/providers + /api/providers/{id}/credentials，
//     数据契约与 /providers 页面一致；
//   - tenant_admin 调 /api/credentials/monitor-summary，后端对该端点加
//     了 c.tenant_id 过滤，仅返回当前租户范围内的凭据；
// 任一来源失败都不阻塞日志列表渲染，下拉回退为空。
//
// 2026-10-03：回退不再是**静默**的。原来两处 `catch {}` 把下拉清空就完事，
// 页面上「没有可选供应商/凭据」与「真的一个都没有」完全同形 ——
// 用户按某个供应商筛完发现一条日志都没有，结论会是「这段时间没流量」，
// 而真相是「凭据没加载出来」。
// 现在两种失败都记进 filterOptionsError，并在筛选区显示（见模板）。
//
// 刻意区分两种失败：整体失败（范围完全未知）与部分供应商失败
// （范围已知但不完整）—— 对用户要说的是不同的话。
const filterOptionsError = ref('')

async function loadCredentialOptions() {
  filterOptionsError.value = ''
  if (isSuperAdmin()) {
    try {
      const providers = await getProviders()
      // 2026-11-20 供应商选择统一轮：providerOptions（供应商下拉数据）退役——
      // ProviderPicker 内聚加载；这里 providers 仍要拉：凭据下拉按 provider 分批扇出。
      // 并发拉每个 provider 的 credential 列表。provider 数量一般较小（数十），
      // 这里全量加载与 /providers 页面策略一致。失败时该 provider 的凭据下拉
      // 退化为空，但其它 provider 不受影响。
      //
      // 2026-10-16：**改为分批**（每批 4 个）。原来是 `Promise.all(providers.map(...))`
      // 一次性扇出全部 provider；本机 providers 有 47 行，首屏就是 47 个同源请求。
      // 浏览器对同源 HTTP/1.1 只有约 6 条并发连接，剩下的排队，主数据请求
      // `/api/logs` 被挤到队尾并最终 context canceled（下拉与列表并发时尤其明显）。
      // 分批后峰值占用 4 条，给列表请求留出连接，余量足够且总耗时几乎不变。
      const allCreds: { id: number; providerId: number; label: string }[] = []
      const failedProviders: string[] = []
      const CRED_BATCH = 4
      for (let i = 0; i < providers.length; i += CRED_BATCH) {
        await Promise.all(
          providers.slice(i, i + CRED_BATCH).map(async (p) => {
            try {
              const creds = await getProviderCredentials(p.id)
              for (const c of creds) {
                allCreds.push({ id: c.id, providerId: c.provider_id, label: c.label })
              }
            } catch {
              // 单个 provider 的凭据失败不影响其它 provider；保持当前已收集项。
              // 但必须**记账**：少掉的那些凭据如果不讲出来，按它们筛就是零结果。
              failedProviders.push(p.display_name || p.catalog_code)
            }
          }),
        )
      }
      credentialOptions.value = allCreds
      if (failedProviders.length > 0) {
        filterOptionsError.value = t('requests.list.filter.partialLoadFailed', {
          count: failedProviders.length,
          names: failedProviders.slice(0, 3).join('、'),
        })
      }
    } catch {
      credentialOptions.value = []
      filterOptionsError.value = t('requests.list.filter.loadFailed')
    }
    return
  }

  // tenant_admin 路径
  try {
    const resp = await getCredentialMonitorSummary()
    const creds = resp.credentials ?? []
    credentialOptions.value = creds.map((c) => ({
      id: c.id,
      providerId: c.provider_id,
      label: c.label,
    }))
  } catch {
    credentialOptions.value = []
    filterOptionsError.value = t('requests.list.filter.loadFailed')
  }
}

// 凭据下拉按当前 providerFilter 收敛；切 provider 时若 credentialFilter
// 已不在新选项里，自动清空，避免请求带一个与 provider 不匹配的 credential_id。
const filteredCredentialOptions = computed(() => {
  if (providerFilter.value === '') return credentialOptions.value
  return credentialOptions.value.filter((c) => c.providerId === providerFilter.value)
})

function onProviderFilterChange() {
  if (credentialFilter.value === '') return
  const stillVisible = filteredCredentialOptions.value.some((c) => c.id === credentialFilter.value)
  if (!stillVisible) credentialFilter.value = ''
}

// 2026-08-09: 用户自定义日期范围变更后自动重发请求。
// 注意 el-date-picker 的 value-format="YYYY-MM-DDTHH:mm:ssZ" 给的是 ISO 字符串，
// timeRange() 中再 .toISOString() 一次是幂等的（毫秒精度不会有偏移）。
function onCustomRangeChange() {
  normalizeTimePresetForTenant()
  resetPageAndLoad()
}

// 2026-09-30 统一日历轮：custom 分支换 KxDateRangePicker（datetime 精度）。
// ISO ↔ 'YYYY-MM-DD HH:mm'（本地时区）双向转换；chips 预设行保持原交互与租户钳制。
function isoToLocalMinute(iso: string): string {
  const d = new Date(iso)
  if (Number.isNaN(d.getTime())) return ''
  const pad = (n: number) => String(n).padStart(2, '0')
  return `${d.getFullYear()}-${pad(d.getMonth() + 1)}-${pad(d.getDate())} ${pad(d.getHours())}:${pad(d.getMinutes())}`
}

const customRangeValue = computed<KxDateRange | null>(() => {
  if (!customDateRange.value) return null
  const [s, e] = customDateRange.value
  return { start: isoToLocalMinute(s), end: isoToLocalMinute(e) }
})

// ── 2026-11-19 时间范围统一轮：右上角统一 KxDateRangePicker ──────────────
// owner 口径：时间选择放页面右上角、与普通筛选条件分开，并使用全站统一的
// 时间范围组件（今天/昨天/近24小时/近7天/近14天/近30天/本月/上月/自定义，
// 预设最晚到今天结束）。内部仍落到既有 TimePreset 状态机上，兼容深链
// ?preset=/?hours= 与非 default 租户 3 天钳制，不新增数据口径。
const kxPresets = computed(() => {
  if (isDefaultTenant()) {
    return makeDateRangePresets('datetime', ['today', 'yesterday', 'last24h', 'last7d', 'last14d', 'last30d', 'thisMonth', 'lastMonth'])
  }
  // 非 default 租户最多 3 天：近 3 天档用 spanDaysPreset（近 7/30 天不可选）。
  return [
    ...makeDateRangePresets('datetime', ['today', 'yesterday', 'last24h']),
    spanDaysPreset(3, 'common.dateRange.preset.last3d', 'datetime'),
  ]
})

// TimePreset（含滚动小时窗）→ KxDateRange 面板值。
// ★ 2026-11-25：显示的窗口必须与 timeRange() 真正去查的窗口**同口径**——此前
//   rollingWindowMinute(daysBack) 按天算却被传了小时数（h24 ⇒ 24 天），默认档
//   「近 24 小时」在选择器上显示成「自定义 ｜ 24 天前 – 现在」（211 实测）。
//   d3 / d7（深链 ?preset=d3|d7 / ?hours=72|168 的滚动语义）显示为同样的滚动窗。
// custom 未选完时给 24h 兜底窗。
const kxRangeValue = computed<KxDateRange>(() => {
  const now = new Date()
  const hours: Partial<Record<TimePreset, number>> = { h1: 1, h6: 6, h24: 24, d3: 72, d7: 168 }
  if (hours[timePreset.value]) return rollingHoursWindow(now, hours[timePreset.value]!)
  if (timePreset.value === 'custom') {
    return customRangeValue.value ?? rollingHoursWindow(now, 24)
  }
  // today/thisWeek/thisMonth/thisYear → 自然日历窗（本地时区，最晚到今天结束）
  const pad = (n: number) => String(n).padStart(2, '0')
  const dayKey = (d: Date) =>
    `${d.getFullYear()}-${pad(d.getMonth() + 1)}-${pad(d.getDate())}`
  const today = dayKey(now)
  const endOfToday = `${today} 23:59`
  switch (timePreset.value) {
    case 'today':
      return { start: `${today} 00:00`, end: endOfToday }
    case 'thisWeek': {
      const dow = now.getDay() || 7
      const monday = new Date(now)
      monday.setDate(now.getDate() - (dow - 1))
      return { start: `${dayKey(monday)} 00:00`, end: endOfToday }
    }
    case 'thisMonth':
      return { start: `${now.getFullYear()}-${pad(now.getMonth() + 1)}-01 00:00`, end: endOfToday }
    case 'thisYear':
      return { start: `${now.getFullYear()}-01-01 00:00`, end: endOfToday }
    default:
      return rollingHoursWindow(now, 24)
  }
})

// 右上角统一选择器的 apply：把 Kx 范围映射回 TimePreset + customDateRange。
// 能对齐标准预设的走预设分支（today/h24/thisMonth 有对应 TimePreset 且窗口同口径），
// 其余（昨天/近7天/近14天/近30天/上月/自定义分钟级）一律落 custom（分钟级 ISO）。
// ★ 2026-11-25：映射表与「选择器范围 ⇒ 查询窗口」的换算集中在 utils/requestLogsWindow.ts
//   （近 7 天不再走滚动 'd7'；日界 23:59 补齐到 23:59:59.999）——查询窗口 ≡ 显示窗口。
function onHeaderRangeApply(range: KxDateRange) {
  let matched = ''
  for (const preset of kxPresets.value) {
    const r = preset.resolve()
    if (r.start === range.start && r.end === range.end) {
      matched = preset.id
      break
    }
  }
  const next = headerPresetById[matched]
  if (next) {
    timePreset.value = next
    customDateRange.value = null
    onTimePresetChange()
    return
  }
  const { start: s, end: e } = pickerRangeToQueryWindow(range)
  if (Number.isNaN(s.getTime()) || Number.isNaN(e.getTime()) || e <= s) return
  timePreset.value = 'custom'
  customDateRange.value = [s.toISOString(), e.toISOString()]
  normalizeTimePresetForTenant()
  resetPageAndLoad()
}

// 当前值命中的标准预设 id（供调试/测试定位当前档位）。
const matchedHeaderPresetId = computed(() => {
  const value = kxRangeValue.value
  for (const preset of kxPresets.value) {
    const r = preset.resolve()
    if (r.start === value.start && r.end === value.end) return preset.id
  }
  return ''
})
void matchedHeaderPresetId

// 一键回到默认 24h
function resetTimeFilter() {
  timePreset.value = 'h24'
  customDateRange.value = null
  resetPageAndLoad()
}

// 脉络模式（按 gw_session_id / gw_task_id 追踪）应单独看一组请求，
// 不与供应商/凭据过滤叠加，避免出现"按供应商筛选后点击会话脉络，结果为 0 条"
// 这种矛盾组合。脉络进入与脉络清除都强制重置这两个过滤。
function clearProviderCredentialFilter() {
  providerFilter.value = ''
  credentialFilter.value = ''
}

// 2026-08-09: 从 preset + customRange 计算 from/to。
// - h1/h6/h24/d3/d7 → 滑窗
// - today/thisWeek/thisMonth/thisYear → 自然日历年边界（本地时区）
// - custom → 走 customDateRange，未选时回退到 24h 以保证请求不空
function timeRange() {
  const now = new Date()
  const end = new Date(now)
  let start: Date
  switch (timePreset.value) {
    case 'h1':
      start = new Date(end.getTime() - 1 * 3600 * 1000); break
    case 'h6':
      start = new Date(end.getTime() - 6 * 3600 * 1000); break
    case 'h24':
      start = new Date(end.getTime() - 24 * 3600 * 1000); break
    case 'd3':
      start = new Date(end.getTime() - 3 * 24 * 3600 * 1000); break
    case 'd7':
      start = new Date(end.getTime() - 7 * 24 * 3600 * 1000); break
    case 'today':
      start = new Date(); start.setHours(0, 0, 0, 0)
      end.setHours(23, 59, 59, 999); break
    case 'thisWeek': {
      // 本地时区的"周一到今天"。getDay(): 0=Sun..6=Sat；映射到 ISO 周一基准。
      start = new Date()
      const dow = start.getDay() || 7
      start.setDate(start.getDate() - (dow - 1))
      start.setHours(0, 0, 0, 0)
      break
    }
    case 'thisMonth':
      // 2026-11-25：到**今天结束**（与选择器显示的「~ 今天 23:59」同口径；此前止于此刻）。
      start = new Date(now.getFullYear(), now.getMonth(), 1)
      end.setTime(endOfDay(now).getTime()); break
    case 'thisYear':
      start = new Date(now.getFullYear(), 0, 1); break
    case 'custom': {
      if (customDateRange.value) {
        const [s, e] = customDateRange.value
        return {
          from: new Date(s).toISOString(),
          to: new Date(e).toISOString(),
        }
      }
      // 自定义但未选范围时的兜底，避免发出一个无 from/to 的请求
      start = new Date(end.getTime() - 24 * 3600 * 1000)
      break
    }
  }
  return { from: start.toISOString(), to: end.toISOString() }
}

function onModelFilterChange(name: string | string[]) {
  // 选择模型后立即重发请求。ModelPicker 是单选交互（用户点完即期望生效），
  // 不像 provider/credential 下拉那样依赖手动点击「查询」按钮。
  // 注：v-model 已经在 @update:model-value 之前把 modelFilter.value 更新好了，
  // 此处不要做 "next === modelFilter.value" 的短路判断 —— 那样会导致
  // 所有选择（包括新选模型）都被跳过。
  resetPageAndLoad()
}

const ERROR_KIND_LABELS: Record<string, string> = {
  model_not_found: t('requests.errorKind.model_not_found'),
  provider_error: t('requests.errorKind.provider_error'),
  auth_error: t('requests.errorKind.auth_error'),
  missing_key: t('requests.errorKind.missing_key'),
  invalid_key: t('requests.errorKind.invalid_key'),
  auth_unavailable: t('requests.errorKind.auth_unavailable'),
  body_read_error: t('requests.errorKind.body_read_error'),
  body_too_large: t('requests.errorKind.body_too_large'),
  json_parse_error: t('requests.errorKind.json_parse_error'),
  rate_limit: t('requests.errorKind.rate_limit'),
  rate_limit_exceeded: t('requests.errorKind.rate_limit_exceeded'),
  key_throttled: t('requests.errorKind.key_throttled'),
  budget_exhausted: t('requests.errorKind.budget_exhausted'),
  insufficient_credits: t('requests.errorKind.insufficient_credits'),
  timeout: t('requests.errorKind.timeout'),
  canceled: t('requests.errorKind.canceled'),
  upstream_error: t('requests.errorKind.upstream_error'),
  stream_error: t('requests.errorKind.stream_error'),
  no_candidate: t('requests.errorKind.no_candidate'),
  session_forbidden: t('requests.errorKind.session_forbidden'),
  executor_unavailable: t('requests.errorKind.executor_unavailable'),
  empty_response: t('requests.errorKind.unknown_failure'),
  empty_upstream_response: t('requests.errorKind.unknown_failure'),
}

// 2026-06-19 T-NEW-7: labels for actual gateway failure codes (the only
// values that should ever appear in failure_detail_code now that
// upstream_finish_reason has been split out). eof_without_done and
// client_cancel are kept as "successful with caveat" in the status
// column; only the "真" gateway errors get a Chinese label here.
const FAILURE_DETAIL_LABELS: Record<string, string> = {
  gw_rpm_exceeded: t('requests.gwErrorKind.gw_rpm_exceeded'),
  gw_concurrent_exceeded: t('requests.gwErrorKind.gw_concurrent_exceeded'),
  gw_tpm_exceeded: t('requests.gwErrorKind.gw_tpm_exceeded'),
  // ★ 2026-12-16 P0-1：限流后端不可用 ⇒ 闸 fail-closed 拒绝。
  //   它**不是**配额问题 ⇒ 必须有自己的标签，否则会被读成「命中 RPM 闸」。
  gw_limiter_unavailable: t('requests.gwErrorKind.gw_limiter_unavailable'),
  gw_key_throttled: t('requests.gwErrorKind.gw_key_throttled'),
  gw_budget_exhausted: t('requests.gwErrorKind.gw_budget_exhausted'),
  gw_no_candidate: t('requests.gwErrorKind.gw_no_candidate'),
  gw_session_forbidden: t('requests.gwErrorKind.gw_session_forbidden'),
  eof_without_done: t('requests.gwErrorKind.eof_without_done'),
  stream_timeout: t('requests.gwErrorKind.stream_timeout'),
  client_cancel: t('requests.gwErrorKind.client_cancel'),
  client_disconnected: t('requests.gwErrorKind.client_disconnected'),
  no_deltas: t('requests.gwErrorKind.no_deltas'),
  invalid_first_chunk: t('requests.gwErrorKind.invalid_first_chunk'),
  invalid_json: t('requests.gwErrorKind.invalid_json'),
  upstream_5xx: t('requests.gwErrorKind.upstream_5xx'),
  upstream_4xx: t('requests.gwErrorKind.upstream_4xx'),
  unexpected_status: t('requests.gwErrorKind.unexpected_status'),
  connection_reset: t('requests.gwErrorKind.connection_reset'),
  write_failed: t('requests.gwErrorKind.write_failed'),
  hangup: t('requests.gwErrorKind.hangup'),
  body_too_large: t('requests.gwErrorKind.body_too_large'),
  eof_mid_tool_call: t('requests.gwErrorKind.eof_mid_tool_call'),
  first_byte_timeout: t('requests.gwErrorKind.first_byte_timeout'),
}

function statusLabel(row: RequestLogRow): string {
  if (row.request_status === 'in_progress') return t('requests.resultInProgress')
  if (row.request_status === 'rate_limited') return t('requests.list.filter.resultRateLimited') || '限流'
  if (row.request_status === 'success' || row.success) return t('requests.resultSuccess')
  // 2026-06-19 T-NEW-7: failure_detail_code now contains ONLY real failure
  // codes. upstream_finish_reason is informational and should never be
  // read as a failure label.
  const detail = row.failure_detail_code || ''
  if (FAILURE_DETAIL_LABELS[detail]) return FAILURE_DETAIL_LABELS[detail]
  const kind = row.error_kind || ''
  if (ERROR_KIND_LABELS[kind]) return ERROR_KIND_LABELS[kind]
  if (detail.startsWith('gw_')) return `网关:${detail.slice(3)}`
  return kind || detail || t('requests.resultFailure')
}

function statusTitle(row: RequestLogRow): string {
  const parts: string[] = []
  if (row.failure_stage) parts.push(`stage=${row.failure_stage}`)
  if (row.error_kind) parts.push(`error_kind=${row.error_kind}`)
  if (row.failure_detail_code) parts.push(`detail=${row.failure_detail_code}`)
  // 2026-06-19 T-NEW-7: surface the upstream finish_reason separately so
  // operators can still see it on a successful row (and confirm it really
  // is a normal `stop` / `tool_calls` finish, not a disguised failure).
  if (row.upstream_finish_reason) {
    parts.push(`finish=${row.upstream_finish_reason}`)
  }
  return parts.join(' · ') || ''
}

function statusColor(row: RequestLogRow): string {
  if (row.request_status === 'in_progress') return 'var(--warning)'
  if (row.request_status === 'success' || row.success) return 'var(--success)'
  return 'var(--error)'
}

// jumpToParent filters the list down to the parent of the current
// compressed row. Lets operators click "← <prefix>" in the compression
// badge and immediately see the original (pre-compression) request.
//
// Round 47 compression v7 Q5: the parent breadcrumb click handler.
// We use gw_task_id (which is stable across the original + retry
// attempts) so the parent row appears in the filtered list alongside
// any sibling compressed rows for the same task. If the row has no
// task_id, we fall back to scrolling the badge title into view (no
// filter is applied — the meta popover already shows the full id).
function jumpToParent(row: RequestLogRow) {
  if (!row.parent_request_id) return
  if (row.gw_task_id) {
    gwTaskFilter.value = row.gw_task_id
  }
  // No requestIdFilter exists in this view; the badge's title attr
  // already exposes the full parent id for copy/paste.
}

// Round 47 compression v7 + v3 session-level (2026-06-19): badge + label
// for the compression_reason / compression_strategy pair. Returns null
// when the request was not compressed at all (neither v7 nor v3 fired).
function compressionLabel(row: RequestLogRow): { reason: string; strategy: string; tip: string } | null {
  // v3 strategies have no compression_reason (they're proactive, not 4xx-triggered).
  // v7 strategies always have compression_reason. Either way, a non-null
  // compression_strategy means something fired.
  if (!row.compression_reason && !row.compression_strategy) return null
  const reasonMap: Record<string, string> = {
    'mode_1_auto_threshold': t('requests.mode_1_auto_threshold'),
    'mode_2_on_4xx': t('requests.mode_2_on_4xx'),
    'sliding_window_token': t('requests.sliding_window_token'),
    'sliding_window_count': t('requests.sliding_window_count'),
    'sliding_window_idle': t('requests.sliding_window_idle'),
    'sliding_window_mechanical_trim': t('requests.sliding_window_mechanical_trim'),
  }
  const strategyMap: Record<string, string> = {
    'mechanical_trim': t('requests.mechanical_trim'),
    'memora_l1_inject': t('requests.memora_l1_inject'),
    'llm_summary': t('requests.llm_summary'),
    'noop': t('requests.noop'),
    // v3 (2026-06-19) session-level strategies
    'delta_append': t('requests.delta_append'),
    'sliding_window_token': t('requests.sliding_window_token'),
    'sliding_window_count': t('requests.sliding_window_count'),
    'sliding_window_idle': t('requests.sliding_window_idle'),
  }
  // For v3 sliding-window triggered entries, the "reason" label is the
  // window trigger (stored in compression_strategy) and the v7 reason
  // column is empty. Display the trigger as the reason in that case.
  let reason = reasonMap[row.compression_reason || ''] || row.compression_reason || ''
  let strategy = strategyMap[row.compression_strategy || ''] || (row.compression_strategy || '?')
  // Special case: v3 delta_append has compression_reason empty + strategy = 'delta_append'.
  // Treat as t('requests.delta_append') strategy with reason t('requests.same_session_delta').
  if (row.compression_strategy === 'delta_append' && !row.compression_reason) {
    reason = t('requests.same_session_delta')
  }
  // Build a tooltip with byte/token deltas from compression_meta when present.
  let tip = `原因: ${reason}\n策略: ${strategy}`
  const meta = row.compression_meta as Record<string, any> | null
  if (meta) {
    if (meta.tokens_before && meta.tokens_after) {
      const ratio = Math.round((meta.tokens_after / meta.tokens_before) * 100)
      tip += `\nTokens: ${meta.tokens_before} → ${meta.tokens_after} (${ratio}%)`
    }
    if (meta.bytes_before && meta.bytes_after) {
      const kbBefore = Math.round(meta.bytes_before / 1024)
      const kbAfter = Math.round(meta.bytes_after / 1024)
      tip += `\nBytes: ${kbBefore}KB → ${kbAfter}KB`
    }
    if (meta.latency_ms) {
      tip += `\n延迟: ${meta.latency_ms}ms`
    }
    // v3 fields: window_triggered + summary_marker
    if (meta.window_triggered) {
      tip += `\n触发: ${meta.window_triggered}`
    }
    if (meta.summary_marker) {
      tip += `\n摘要标记: ${String(meta.summary_marker).slice(0, 24)}…`
    }
  }
  // v3 outbound counts (always when outbound body was set, regardless of meta)
  if (typeof row.outbound_msg_count === 'number') {
    tip += `\n转发消息数: ${row.outbound_msg_count}`
    if (typeof row.outbound_token_est === 'number') {
      tip += ` (≈${row.outbound_token_est} tokens)`
    }
  }
  if (row.parent_request_id) {
    tip += `\n父请求: ${row.parent_request_id}`
  }
  return { reason, strategy, tip }
}

const traceMode = computed(() =>
  Boolean(gwTaskFilter.value.trim() || gwSessionFilter.value.trim()),
)

// listColCount — 列表表头/空态占位的列数。基础 10 列（时间/脉络/会话标题/调用方/
// 路由/Token/延迟/压缩/状态/附件），trace 模式多一个序号列，非默认租户多一个
// 积分列，super_admin 额外多一个「流程详情」列。
// 2026-08-06: 加了「会话标题」列 (col-title) — session_titles.title 注入。
const listColCount = computed(() =>
  10 + (traceMode.value ? 1 : 0) + (isDefaultTenant() ? 0 : 1) + (isSuperAdmin() ? 1 : 0),
)

const taskSummary = computed(() => {
  if (!traceMode.value || !rows.value.length) return null
  let ok = 0
  let fail = 0
  let pending = 0
  let rateLimited = 0
  for (const r of rows.value) {
    if (r.request_status === 'in_progress') pending++
    else if (r.request_status === 'rate_limited') rateLimited++
    else if (r.request_status === 'success' || r.success) ok++
    else fail++
  }
  return { total: rows.value.length, ok, fail, pending, rateLimited }
})

/** 点击脉络：优先按会话聚合（同一会话含多步请求）；无会话时按任务 ID */
function filterByTrace(row: RequestLogRow) {
  if (row.gw_session_id) {
    gwSessionFilter.value = row.gw_session_id
    gwTaskFilter.value = ''
  } else if (row.gw_task_id) {
    gwTaskFilter.value = row.gw_task_id
    gwSessionFilter.value = ''
  } else {
    return
  }
  widenRangeForTrace()
  clearProviderCredentialFilter()
  resetPageAndLoad()
}

function filterByTask(taskId: string | null | undefined) {
  if (!taskId) return
  gwTaskFilter.value = taskId
  gwSessionFilter.value = ''
  widenRangeForTrace()
  clearProviderCredentialFilter()
  resetPageAndLoad()
}

function filterBySession(sessionId: string | null | undefined) {
  if (!sessionId) return
  gwSessionFilter.value = sessionId
  gwTaskFilter.value = ''
  widenRangeForTrace()
  clearProviderCredentialFilter()
  resetPageAndLoad()
}

// 2026-08-09: 脉络视图拉宽时间窗与页大小到「本月」/200 条。
// 用户已选 custom 时保留精确范围；非 default 租户仍由 normalizeTimePresetForTenant()
// 强制遵守最近 3 天上限。
function widenRangeForTrace() {
  if (timePreset.value !== 'custom' && !['thisMonth', 'thisYear'].includes(timePreset.value)) {
    timePreset.value = 'thisMonth'
  }
  normalizeTimePresetForTenant()
  if (pageSize.value < 200) pageSize.value = 200
}

function clearTraceFilter() {
  gwTaskFilter.value = ''
  gwSessionFilter.value = ''
  resetPageAndLoad()
}

const canSummarizeSession = computed(() => gwSessionFilter.value.trim().length > 0)

const summaryDrawerTitle = computed(() => {
  const sid = gwSessionFilter.value.trim()
  if (!sid) return null
  const row = rows.value.find(r => r.gw_session_id === sid && r.session_title)
  return row?.session_title ?? null
})

function openSessionSummaryDrawer() {
  if (!canSummarizeSession.value) return
  summaryDrawerOpen.value = true
}

function onDrawerFilterSession(sessionId: string) {
  filterBySession(sessionId)
}

function onDrawerOpenRequest(requestId: string) {
  showDetail(requestId)
}

function routeProviderLine(r: RequestLogRow): string {
  const parts: string[] = []
  if (r.provider_name) parts.push(r.provider_name)
  else if (r.provider_code) parts.push(r.provider_code)
  if (r.credential_label) parts.push(r.credential_label)
  if (parts.length) return parts.join(' · ')
  if (r.error_kind === 'missing_key' || r.error_kind === 'invalid_key') return t('requests.none')
  return t('requests.none')
}

function routeModelLine(r: RequestLogRow): string {
  const requestModel = r.canonical_name || r.client_model || t('requests.none')
  const providerModel = (r.provider_model || r.outbound_model || '').trim()
  if (!providerModel || providerModel.toLowerCase() === requestModel.toLowerCase()) {
    return requestModel
  }
  return `${requestModel} → ${providerModel}`
}

function routeModelTitle(r: RequestLogRow): string {
  const requestModel = r.canonical_name || r.client_model || t('requests.none')
  const providerModel = (r.provider_model || r.outbound_model || '').trim()
  if (!providerModel || providerModel.toLowerCase() === requestModel.toLowerCase()) {
    return `请求模型: ${requestModel}`
  }
  return `请求模型: ${requestModel} → 供应商模型: ${providerModel}`
}

function ellipsize(value: string | null | undefined, max = 28): string {
  const s = (value ?? '').trim()
  if (!s) return t('requests.none')
  if (s.length <= max) return s
  return s.slice(0, Math.max(1, max - 1)) + '…'
}

function callerUserLine(r: RequestLogRow): string {
  if (r.api_key_owner_user) return r.api_key_owner_user
  if (r.end_user_id) return r.end_user_id
  if (r.application_code) return r.application_code
  return t('requests.none')
}

function callerUserTitle(r: RequestLogRow): string {
  const parts: string[] = []
  if (r.api_key_owner_user) parts.push(`用户: ${r.api_key_owner_user}`)
  if (r.end_user_id) parts.push(`终端用户: ${r.end_user_id}`)
  if (r.application_code) parts.push(`应用: ${r.application_code}`)
  return parts.join(' · ') || t('requests.none')
}

function callerKeyLine(r: RequestLogRow): string {
  const key = r.api_key_prefix ?? (r.api_key_id != null ? `key#${r.api_key_id}` : t('requests.noKey'))
  if (r.application_code && r.api_key_owner_user) return `${key} · ${r.application_code}`
  if (r.application_code) return `${key} · ${r.application_code}`
  return key
}

function callerKeyTitle(r: RequestLogRow): string {
  const parts: string[] = []
  if (r.api_key_prefix) parts.push(`Key: ${r.api_key_prefix}`)
  else if (r.api_key_id != null) parts.push(`Key ID: ${r.api_key_id}`)
  else parts.push(t('requests.noKeyDetail'))
  if (r.application_code) parts.push(`应用: ${r.application_code}`)
  return parts.join(' · ')
}

function traceSessionTitle(id: string) {
  return t('requests.detail_extra.sessionIdTitleWithId', { id })
}

function traceTaskTitle(id: string) {
  return t('requests.detail_extra.taskIdTitleWithId', { id })
}

// 详情 body 缓存统计随列表刷新一起拉取。纯诊断信息：失败静默置 null
// （不渲染该条），不阻塞、不污染列表加载状态。
async function loadBodyCache() {
  if (!isSuperAdmin()) return
  try {
    bodyCache.value = await getBodyCacheStats()
  } catch {
    bodyCache.value = null
  }
}

// 命中率：无流量（hits+misses=0）时显示 "—"，避免冷启动误读为 0%。
const bodyCacheHitRate = computed(() => {
  if (!bodyCache.value) return '—'
  const { hits, misses, hit_rate: rate } = bodyCache.value
  return hits + misses > 0 ? `${(rate * 100).toFixed(1)}%` : '—'
})

// tooltip 与容量分母都取后端回显的 cap，不在前端硬编码 LRU 上限。
const bodyCacheTitle = computed(
  () =>
    `/api/logs/{id} 详情 body 抓取的进程内缓存（LRU ${bodyCache.value?.cap ?? '—'} × TTL 5min）。未命中走热分区（亚毫秒）或列存冷路径（秒级）；条目指当前缓存内 request 数。`,
)

// 请求日志列表的查询参数（页码/页大小也在这里 ⇒ 越界重取时复用同一份口径）。
//
// ★ 深链五维（...deepLinkQuery()）**留在调用点**展开：既有深链契约门
//   （views/RequestLogsView.deepLinkFilters.contract.spec.ts）钉的就是
//   「getRequestLogs({ … …deepLinkQuery() … })」这个形状 ⇒ 收进本函数会让那道门
//   失配（门红 = 契约形状被改动的信号，不是可以顺手改掉的噪音）。
function logsQueryParams(range: { from: string; to: string }) {
  return {
    api_key_id: apiKeyId.value === '' ? undefined : Number(apiKeyId.value),
    provider_id: providerFilter.value === '' ? undefined : Number(providerFilter.value),
    credential_id: credentialFilter.value === '' ? undefined : Number(credentialFilter.value),
    from: range.from,
    to: range.to,
    q: keyword.value.trim() || undefined,
    owner_user: ownerUserFilter.value.trim() || undefined,
    request_status: successFilter.value === '' ? undefined : successFilter.value,
    error_kind: errorKindFilter.value.trim() || undefined,
    model: modelFilter.value || undefined,
    usage_source: usageSourceFilter.value === '' ? undefined : usageSourceFilter.value,
    gw_session_id: gwSessionFilter.value.trim() || undefined,
    gw_task_id: gwTaskFilter.value.trim() || undefined,
    include_probe: includeProbe.value || undefined,
    chrono: traceMode.value || undefined,
    page: page.value,
    page_size: pageSize.value,
  }
}

async function load() {
  // ★ 2026-11-25：领号 ＋ 中止上一个请求。此后凡是「对不上号」的响应 / 错误 /
  //   收尾一律丢弃——它们属于发出它们那一刻的界面，而界面已经变了。
  const seq = latestLoad.next()
  loadAbort?.abort()
  const abort = new AbortController()
  loadAbort = abort
  // 后台刷新（自动刷新定时器）不弹加载态；用户主动加载才弹。
  const silent = silentLoad
  loading.value = !silent
  error.value = null
  if (!silent) startLoadingClock()
  void loadBodyCache()
  try {
    const range = timeRange()
    let resp: RequestLogsResponse = await getRequestLogs({
      ...logsQueryParams(range),
      // ★ 排行深链维度（用量趋势页六张排行卡片点击跳转而来）——**必须转发**，
      //   否则点卡片过来看到的是未筛选的全量（这正是本轮修的缺陷）。
      ...deepLinkQuery(),
    }, { signal: abort.signal })
    // 过期响应（期间用户又切了时间范围 / 筛选）⇒ 丢弃，不覆盖新的界面。
    if (!latestLoad.isCurrent(seq)) return
    // ★ 2026-11-23 审计轮（P1-1）：判据与后端 admin/logs.go:1133 **逐项对齐**。
    //   后端的扫描故障判据是三项：items 空 **且** count>0 **且** scanErrCount>0；
    //   而第三项只在服务端可见（真发生时后端直接回 500，不会回 200）
    //   ⇒ 200 响应上「count>0 且本页没有行」只能是**页码越界**
    //   （后端不钳制页码：admin/logs.go:1058 offset=(page-1)*pageSize 原样进 SQL
    //   ⇒ OFFSET 越过末页 ⇒ 0 行，但 count 仍是命中总数）。
    //   ★ 旧判据（items 空 && count>0 ⇒ 「服务端数据格式问题」）把它误报成故障
    //   ⇒ 用户看到红色告警，真相只是「你在第 7 页，而这个筛选只有 3 页」。
    //   ⇒ 这里跳回最后一个有数据的页并重取；**真**扫描故障由 catch 分支按
    //   服务端的 500 判定（isBackendScanFailure），不放过去。
    const overflowPage = resolveLogsPageOverflow({
      itemsLength: resp.items.length,
      count: resp.count,
      page: page.value,
      pageSize: pageSize.value,
    })
    if (overflowPage != null) {
      page.value = overflowPage
      resp = await getRequestLogs({
        ...logsQueryParams(range),
        // ★ 同上：深链维度必须在请求里转发（与首次请求同一口径）。
        ...deepLinkQuery(),
      }, { signal: abort.signal })
    }
    if (!latestLoad.isCurrent(seq)) return
    rows.value = resp.items
    total.value = resp.count
    aggregate.value = resp.aggregate ?? null
    // 服务端显式回传当前探测口径（2026-11-21 对齐轮）：徽标披露认响应值，
    // 不认本地开关状态（两者只在正常链路一致；降级/参数被吞时以响应为准）。
    trafficLane.value = resp.traffic_lane ?? ''
    // ★ 2026-11-23 审计轮（P1-1）：**这里不再**用「items 空 && count>0」判扫描故障。
    //   后端该项判据还差第三项 scanErrCount>0（admin/logs.go:1133），而该项只在
    //   服务端可见 ⇒ 200 响应上这个组合**只说明页码越界**（已在上面处理）。
    //   ⇒ 真扫描故障由 catch 分支按服务端的 500 判定，不再在这里猜。
  } catch (e: unknown) {
    // 过期请求的失败（被新请求中止 / 离开页面时中止）⇒ 丢弃：它不是当前这次查询的错。
    if (!latestLoad.isCurrent(seq) || abort.signal.aborted) return
    // ★ 服务端**明确**回 500「data scanning failed」⇒ 真正的行扫描故障
    //   （admin/logs.go:1133-1140）⇒ 用这一族专有文案，并带上服务端回传的
    //   命中记录数（从消息里取；取不到就退回通用错误文案，**不编数字**）。
    const scanCount = scanFailureCount(e)
    if (isBackendScanFailure(e) && scanCount != null) {
      error.value = t('requests.list.error.scanningFailed', {
        count: scanCount,
      })
    } else {
      error.value = surfaceError(e)
    }
  } finally {
    // 只有最新那次请求可以收尾：先完成的旧请求不许提前关掉 loading。
    if (latestLoad.isCurrent(seq)) {
      loading.value = false
      stopLoadingClock()
    }
  }
}

// 2026-09-12: 分页状态收敛到 usePagination + PaginationBar（方案 §4.5.6），
// 替换原 changePage/resetPageAndLoad 手写实现；resetPageAndLoad 保留原名，
// 作为全文件 12 处筛选/查询入口的统一别名（语义不变：回第 1 页 + 重拉）。
const pager = usePagination({ page, pageSize, total, onChange: load })
const resetPageAndLoad = pager.reset

function onPageSizeChange(size: number) {
  pageSize.value = size
  resetPageAndLoad()
}

function fmtTs(ts: string) {
  return formatDateTime(ts, { locale: localeRef.value, options: { hour12: false } })
}

function fmtTime(ts: string) {
  return formatTimeOnly(ts, { locale: 'zh-CN', options: { hour12: false, hour: '2-digit', minute: '2-digit', second: '2-digit' } })
}

function token(v: number | null | undefined, usageSource?: 'llm' | 'estimated' | null) {
  if (v == null) return t('requests.none')
  const formatted = v.toLocaleString()
  // Mark estimated values with a tilde prefix + tooltip to distinguish from
  // upstream-reported counts. Estimated values come from local text heuristics
  // when the provider (e.g. minimax) does not return a usage block.
  if (usageSource === 'estimated') {
    return `~${formatted}`
  }
  return formatted
}

function tokenTitle(usageSource?: 'llm' | 'estimated' | null): string {
  if (usageSource === 'estimated') return t('requests.estimatedNote')
  if (usageSource === 'llm') return t('requests.llmReported')
  return ''
}

function costDisplay(v: number | string | null | undefined, currency: string | null | undefined) {
  if (v == null) return currency ? `待定价(${currency})` : t('requests.pendingPricingNoCurrency')
  const amount = Number(v).toFixed(6)
  return currency ? `${amount} ${currency}` : amount
}

function creditsDisplay(v: number | null | undefined): string {
  if (v == null || v <= 0) return t('requests.none')
  return v.toLocaleString()
}

// 统计卡数字格式化：null/0 都显示 —，与其它 token 列保持一致的可读风格。
function formatStatNumber(v: number | null | undefined): string {
  if (v == null) return '—'
  return v.toLocaleString()
}

function formatStatCost(v: number | null | undefined): string {
  if (v == null) return '—'
  return Number(v).toFixed(4)
}

function shortHash(v: string | null | undefined) {
  return v ? `${v.slice(0, 12)}…` : t('requests.none')
}

const route = useRoute()
const router = useRouter()

function showDetail(requestId: string) {
  openRequestDetailPage(requestId, undefined, router)
}

function closeDetail() {
  activeRequestId.value = null
  openDetailWithTrace.value = false
}

function syncSessionTitle({
  taskId,
  sessionId,
  title,
}: {
  taskId: string
  sessionId: string | null
  title: string | null
}) {
  for (const row of rows.value) {
    if (row.gw_task_id === taskId && row.gw_session_id === sessionId) {
      row.session_title = title
    }
  }
}

function summaryEnvelopeMessage(summary: any): any[] | null {
  if (!summary || typeof summary !== 'object') return null
  const bytes = typeof summary.bytes === 'number' ? summary.bytes : Number(summary.bytes || 0)
  const truncated = summary.head_truncated === true
  return [{
    role: 'gateway',
    content: truncated
      ? `[已摘要化: 原始 ${bytes} bytes, head 已截断]`
      : `[已摘要化: 原始 ${bytes} bytes]`,
  }]
}

function extractMessagesFromBody(body: any): any[] {
  if (body == null) return []
  if (Array.isArray(body)) return body
  if (typeof body === 'string') {
    try { body = JSON.parse(body) } catch { return [] }
  }
  const summaryMessage = summaryEnvelopeMessage(body?._gw_body_summary)
  if (summaryMessage) return summaryMessage
  if (body.messages && Array.isArray(body.messages)) return body.messages
  if (body.choices && Array.isArray(body.choices)) {
    const msgs: any[] = []
    for (const c of body.choices) {
      if (c.message) msgs.push(c.message)
    }
    return msgs
  }
  return [body]
}

// v3 savings helpers (2026-06-20). Compute human-readable byte/token
// savings between request_body and outbound_body.
function bodyBytes(obj: any): number {
  if (!obj) return 0
  if (typeof obj === 'string') return new Blob([obj]).size
  return new Blob([JSON.stringify(obj)]).size
}

function calcSavingDetail(row: any): { savingStr: string; tokenSavingStr: string; msgReductionStr: string; hasSaving: boolean } {
  const hasOutbound = !!row.outbound_body
  if (!hasOutbound) return { savingStr: '', tokenSavingStr: '', msgReductionStr: '', hasSaving: false }
  const reqBytes = bodyBytes(row.request_body)
  const outBytes = bodyBytes(row.outbound_body)
  const savingBytes = reqBytes - outBytes
  const savingPct = reqBytes > 0 ? Math.round((savingBytes / reqBytes) * 100) : 0

  // Token saving: estimate from request vs outbound
  const reqTok = row.outbound_token_est ? Math.round(row.outbound_token_est * (reqBytes / (outBytes || 1))) : 0
  const outTok = row.outbound_token_est || 0
  const tokDiff = reqTok - outTok
  const tokPct = reqTok > 0 ? Math.round((tokDiff / reqTok) * 100) : 0

  // Message reduction: count messages from request vs outbound
  const reqMsgs = extractMessagesFromBody(row.request_body).length
  const outMsgs = row.outbound_msg_count ?? extractMessagesFromBody(row.outbound_body).length
  const msgDiff = reqMsgs - outMsgs
  const msgPct = reqMsgs > 0 ? Math.round((msgDiff / reqMsgs) * 100) : 0

  const fmtBytes = (b: number) => b > 1024 ? `${(b / 1024).toFixed(1)}KB` : `${b}B`
  const savingStr = reqBytes > outBytes ? `-${fmtBytes(savingBytes)} (${savingPct}%)` : '≈0'
  const tokenSavingStr = tokDiff > 0 ? `-${tokDiff} (${tokPct}%)` : '≈0'
  const msgReductionStr = msgDiff > 0 ? `-${msgDiff} (${msgPct}%)` : `${msgDiff >= 0 ? '0' : '+' + Math.abs(msgDiff)}`

  return { savingStr, tokenSavingStr, msgReductionStr, hasSaving: true }
}

// super_admin 在每条日志行可直接打开共享请求详情，并展开流程面板。
function gotoTrace(requestId: string) {
  openRequestDetailPage(requestId, { tab: 'flow' }, router)
}

onMounted(async () => {
  const q = route.query
  if (q.success === 'success' || q.success === 'failure' || q.success === 'rate_limited' || q.success === 'in_progress') {
    successFilter.value = q.success
  }
  if (typeof q.error_kind === 'string' && q.error_kind.trim()) {
    errorKindFilter.value = q.error_kind.trim()
  }
  // 2026-11-17: 密钥详情页「查看全部」深链 ⇒ 按密钥预筛。
  // ★ 此前 viewAllLogs 推的是 ?api_key_id=，但本页只读 success/error_kind/preset/
  //   hours/from/to/owner_user/gw_session_id/gw_task_id ⇒ **预筛从未生效** ⇒
  //   落点是「全部密钥」的未筛选列表（且提交说明称已预筛 ⇒ 自述与实现不符）。
  if (typeof q.api_key_id === 'string' && /^\d+$/.test(q.api_key_id.trim())) {
    apiKeyId.value = Number(q.api_key_id.trim())
  }
  // 2026-08-09: 时间范围 query 兼容。
  // 优先级: 新版 ?preset=... > 旧版 ?hours=N (向后兼容, 仅识别 1/6/24/72/168) > 自定义 from/to。
  const hourToPreset: Record<number, TimePreset> = {
    1: 'h1', 6: 'h6', 24: 'h24', 72: 'd3', 168: 'd7',
  }
  if (typeof q.preset === 'string' && (['h1','h6','h24','d3','d7','today','thisWeek','thisMonth','thisYear','custom'] as TimePreset[]).includes(q.preset as TimePreset)) {
    timePreset.value = q.preset as TimePreset
  } else if (typeof q.hours === 'string' && /^\d+$/.test(q.hours)) {
    const mapped = hourToPreset[Number(q.hours)]
    if (mapped) timePreset.value = mapped
  }
  if (timePreset.value === 'custom' && typeof q.from === 'string' && typeof q.to === 'string') {
    const s = new Date(q.from)
    const e = new Date(q.to)
    if (!isNaN(s.getTime()) && !isNaN(e.getTime())) {
      customDateRange.value = [s.toISOString(), e.toISOString()]
    }
  }
  normalizeTimePresetForTenant()
  // 2026-08-06: 允许从其他视图（如 Dashboard 的"会话总结"按钮）通过 query 预填
  // 会话/任务筛选。任一参数存在即拉宽时间窗与页大小，避免汇总结果落在默认
  // 24h/50 条外。
  const fromQuery = (key: string) =>
    typeof q[key] === 'string' && (q[key] as string).trim() ? (q[key] as string).trim() : ''
  const ownerFromQuery = fromQuery('owner_user')
  if (ownerFromQuery) ownerUserFilter.value = ownerFromQuery
  // ★ 2026-11-23：排行六维深链（用量趋势页六张排行卡片点击跳转）。
  //   ★ 此前本页**只读** success/error_kind/api_key_id/preset/hours/from/to/
  //     owner_user/gw_session_id/gw_task_id ⇒ 这六个维度值**被整段丢掉**
  //     ⇒ 点排行卡片过来看到的是**未筛选的全量请求**。
  //   ★ model 走已有的 ModelPicker 控件（可见、可清）⇒ 复用它；
  //     其余五维走 deepLinkFilters（chip 可见、可清）。
  const modelFromQuery = fromQuery('model')
  if (modelFromQuery) modelFilter.value = modelFromQuery
  for (const key of Object.keys(deepLinkFilters.value)) {
    const v = fromQuery(key)
    if (v) deepLinkFilters.value[key] = v
  }
  const sessionId = fromQuery('gw_session_id')
  const taskId = fromQuery('gw_task_id')
  if (sessionId || taskId) {
    if (sessionId) {
      gwSessionFilter.value = sessionId
      gwTaskFilter.value = ''
    } else {
      gwTaskFilter.value = taskId
      gwSessionFilter.value = ''
    }
    if (!['thisMonth', 'thisYear'].includes(timePreset.value)) {
      timePreset.value = 'thisMonth'
    }
    normalizeTimePresetForTenant()
    if (pageSize.value < 200) pageSize.value = 200
  }
  // Key 与供应商/凭据两个下拉的失败都在各自函数内部记账并展示（见模板），
  // 调用方不包 try/catch —— 包了也是死代码（内层已吞）。
  // 2026-12-17 性能：Key 下拉不再阻塞主列表；两者与 /api/logs 并行发出，
  // 查询缓存保证同一次会话内重复进入时零请求或短 TTL 命中。
  void loadKeys()

  // 2026-10-16 修复：供应商/凭据下拉**不再阻塞**主列表加载。
  //
  // 原来这里是 `await loadCredentialOptions()`，而它内部对**每个** provider 并发
  // `await getProviderCredentials(p.id)`（Promise.all）。本地 provider 表有 47 行，
  // 于是首屏一次性扇出 47 个同源请求；浏览器对同源 HTTP/1.1 只有约 6 条并发连接，
  // 排在其后的**主数据请求 `/api/logs`** 被挤到队尾并最终被取消 ——
  // 服务端日志留下 `admin listLogs count query failed: context canceled`
  // （logs.go:646），前端则表现为：页面完整渲染、已登录、无任何报错，
  // 但恒显「共 0 条 / 无记录」。
  //
  // 这也让实现违反了本函数上方自己的设计约定「任一来源失败都不阻塞日志列表
  // 渲染，下拉回退为空」。改成 void 后：主列表立刻发出，下拉在后台补齐，
  // 其失败仍由内部兜底并在筛选区显示，语义不变。
  void loadCredentialOptions()

  try {
    await load()
  } catch (e) {
    console.error('Failed to load request logs:', e)
    error.value = surfaceError(e)
    loading.value = false
  }

  if (sessionId && (q.open_summary === '1' || q.open_summary === 'true')) {
    summaryDrawerOpen.value = true
  }
})
</script>

<template>
  <div :class="{ 'app-shell--spanning': isSpanning }">
    <div :class="isSpanning ? 'span-left' : 'rl-contents'">
    <div class="page-header" style="display:flex;justify-content:space-between;align-items:center;margin-bottom:16px">
      <h2 style="margin:0">请求日志</h2>
      <div style="display:flex;gap:8px;align-items:center">
        <!-- 2026-11-19 时间范围统一轮：时间选择放页面右上角，与普通筛选条件
             分开；统一使用全站 KxDateRangePicker。 -->
        <!-- ★ 2026-11-26 修「手选日期被弹回」（211 报障：选 2026-11-24 无效、
             点刷新还原）：本页整条时间状态链（预设 kxPresets、回显 kxRangeValue、
             应用 onHeaderRangeApply→parseLocalMinute）都是**分钟级**
             'YYYY-MM-DD HH:mm'，组件却没传 precision ⇒ 按 date 精度渲染 ⇒
             手选产出纯日期串 'YYYY-MM-DD' ⇒ parseLocalMinute 按 UTC 解析
             （10 字符串补 T00:00:00Z）⇒ UTC+8 下起=止=08:00 ⇒ e<=s 判无效 ⇒
             选择被静默丢弃、面板弹回旧值。precision="datetime" 与 TurnsListView
             页头（同轮改造）同款；契约钉在 RequestLogsView.window.contract.spec.ts。 -->
        <KxDateRangePicker
          :model-value="kxRangeValue"
          :presets="kxPresets"
          precision="datetime"
          :max-span-days="isDefaultTenant() ? 0 : 3"
          data-testid="request-logs-header-range"
          @apply="onHeaderRangeApply"
        />
        <span class="tenant-badge" :class="{ 'tenant-badge--admin': isSuperAdmin(), 'tenant-badge--default': isDefaultTenant() }">
          {{ tenantLabel }}
        </span>
        <label style="display:flex;align-items:center;gap:4px;font-size:12px;cursor:pointer;user-select:none">
          <input type="checkbox" v-model="autoRefresh" style="cursor:pointer" />
          <span>自动刷新</span>
        </label>
        <button class="btn btn-primary btn-sm" :disabled="loading" @click="load">刷新</button>
      </div>
    </div>

    <!-- 2026-08-17: 详情 body 缓存可观测条（super admin 专属，随列表刷新更新）。
         低命中率说明重复点击少（miss 走热分区亚毫秒，代价低）；evictions > 0
         说明容量吃紧，需要评估调大 LRU 上限。容量分母取后端 cap 字段（audit:
         不硬编码 1024）；无流量时命中率显示 "—" 而非误导性的 0.0%。 -->
    <div v-if="isSuperAdmin() && bodyCache" class="body-cache-strip" :title="bodyCacheTitle">
      <span class="body-cache-strip__label"><Lightning /> 详情缓存</span>
      <span>命中率 <strong>{{ bodyCacheHitRate }}</strong></span>
      <span>命中 {{ bodyCache.hits }}</span>
      <span>未命中 {{ bodyCache.misses }}</span>
      <span>条目 {{ bodyCache.size }}<template v-if="bodyCache.cap">/{{ bodyCache.cap }}</template></span>
      <span>逐出 {{ bodyCache.evictions }}</span>
    </div>

    <div v-if="!isDefaultTenant()" class="tenant-notice" style="margin-bottom:12px;padding:8px 12px;background:rgba(59,130,246,0.1);border:1px solid rgba(59,130,246,0.3);border-radius:6px;font-size:12px;color:var(--accent)">
      非 default 租户只能查看最近 3 天的请求日志
    </div>

    <!-- 2026-08-10: 统计概览 + 按模型统计合并为同一行卡片。
         头部两段各自独立展开/收拢，默认收拢只占一行，最大化列表展示空间。
         数据由 /api/logs 的 aggregate 字段返回，与分页无关。 -->
    <div
      v-if="aggregate"
      class="stats-card"
      style="margin-bottom:12px;border:1px solid var(--border);border-radius:8px;overflow:hidden;font-size:12px"
    >
      <div style="display:flex;align-items:stretch">
        <!-- 段1：统计概览 -->
        <div
          class="stats-segment"
          :class="{ 'stats-segment--active': showOverviewStats }"
          :style="{ flex: '1', borderRight: !isSingleModelFiltered ? '1px solid var(--border)' : 'none' }"
          role="button"
          :aria-expanded="showOverviewStats"
          @click="showOverviewStats = !showOverviewStats"
        >
          <span style="font-weight:600;display:flex;align-items:center;gap:4px;white-space:nowrap">
            <span>📊 统计概览</span>
            <span class="badge badge-blue" style="font-size:11px;padding:2px 4px;white-space:nowrap">
              {{ formatStatNumber(aggregate.total_requests) }} 请求
            </span>
            <span
              v-if="trafficLane === 'all'"
              data-testid="logs-stats-probe-badge"
              class="badge badge-blue"
              style="font-size:11px;padding:2px 4px;white-space:nowrap"
            >{{ t('requests.list.probeScope.badge') }}</span>
          </span>
          <span style="color:var(--text-secondary);font-size:11px;white-space:nowrap">{{ showOverviewStats ? '收拢 ▲' : '展开 ▼' }}</span>
        </div>
        <!-- 段2：按模型统计 -->
        <div
          v-if="!isSingleModelFiltered"
          class="stats-segment"
          :class="{ 'stats-segment--active': showByModelStats }"
          style="flex:1"
          role="button"
          :aria-expanded="showByModelStats"
          @click="showByModelStats = !showByModelStats"
        >
          <span style="font-weight:600;display:flex;align-items:center;gap:4px;white-space:nowrap">
            <span>📈 按模型统计</span>
            <span v-if="aggregate.by_model && aggregate.by_model.length" class="badge badge-blue" style="font-size:11px;padding:2px 4px;white-space:nowrap">
              {{ aggregate.by_model.length }} 个模型
            </span>
          </span>
          <span style="color:var(--text-secondary);font-size:11px;white-space:nowrap">{{ showByModelStats ? '收拢 ▲' : '展开 ▼' }}</span>
        </div>
      </div>

      <!-- 概览详情：三联指标 + token 拆分/成本 -->
      <div v-if="showOverviewStats" style="padding:12px;border-top:1px solid var(--border)">
        <div
          style="display:grid;gap:8px"
          :style="{ gridTemplateColumns: isDefaultTenant() ? 'repeat(3, 1fr)' : 'repeat(2, 1fr)' }"
        >
          <div class="stat-overview-card" data-stat="total-requests">
            <div class="stat-overview-label">{{ t('requests.list.stats.totalRequests') }}</div>
            <div class="stat-overview-value">{{ aggregate.total_requests.toLocaleString() }}</div>
            <div class="stat-overview-sub">{{ t('requests.list.stats.scopeAll') }}</div>
          </div>
          <div class="stat-overview-card" data-stat="total-tokens">
            <div class="stat-overview-label">{{ t('requests.list.stats.totalTokens') }}</div>
            <div class="stat-overview-value">{{ formatStatNumber(aggregate.total_tokens) }}</div>
            <div class="stat-overview-sub">{{ t('requests.list.stats.scopeAll') }}</div>
          </div>
          <div
            v-if="!isDefaultTenant()"
            class="stat-overview-card"
            data-stat="total-credits"
            :title="t('requests.list.stats.totalCreditsTitle')"
          >
            <div class="stat-overview-label">{{ t('requests.list.stats.totalCredits') }}</div>
            <div class="stat-overview-value">{{ formatStatNumber(aggregate.credits_charged) }}</div>
            <div class="stat-overview-sub">{{ t('requests.list.stats.scopeAll') }}</div>
          </div>
        </div>
        <div class="stats-grid stats-grid--compact" style="margin-top:8px;display:grid;grid-template-columns:repeat(auto-fit,minmax(120px,1fr));gap:8px">
          <StatCard compact :label="t('requests.list.filter.inputTokenLabel')" :value="formatStatNumber(aggregate.prompt_tokens)" />
          <StatCard compact :label="t('requests.list.filter.outputTokenLabel')" :value="formatStatNumber(aggregate.completion_tokens)" />
          <StatCard compact :label="t('requests.list.filter.cacheReadLabel')" :value="formatStatNumber(aggregate.cache_read_tokens)" />
          <StatCard compact :label="t('requests.list.filter.cacheWriteLabel')" :value="formatStatNumber(aggregate.cache_write_tokens)" />
          <StatCard compact :label="t('requests.list.filter.costLabel')" :value="formatStatCost(aggregate.cost_usd)" />
        </div>
      </div>

      <!-- 按模型详情 -->
      <div v-if="showByModelStats && !isSingleModelFiltered" style="padding:12px;border-top:1px solid var(--border)">
        <div v-if="!aggregate.by_model || !aggregate.by_model.length" style="color:var(--text-secondary);font-size:12px;text-align:center;padding:8px">
          当前条件无按模型统计数据
        </div>
        <div v-else style="display:grid;grid-template-columns:repeat(auto-fit,minmax(200px,1fr));gap:8px">
          <div
            v-for="m in aggregate.by_model"
            :key="m.model"
            class="model-stat-card"
            style="border:1px solid var(--border);border-radius:6px;padding:8px;background:var(--surface-primary)"
          >
            <div style="font-weight:600;margin-bottom:4px;color:var(--accent);font-size:13px" :title="m.model">
              {{ m.model.length > 24 ? m.model.slice(0, 24) + '…' : m.model }}
            </div>
            <div style="display:grid;grid-template-columns:repeat(2,1fr);gap:4px;font-size:11px">
              <div>
                <div style="color:var(--text-secondary)">请求次数</div>
                <div style="font-weight:600;margin-top:2px">{{ m.requests.toLocaleString() }}</div>
              </div>
              <div>
                <div style="color:var(--text-secondary)">总Token</div>
                <div style="font-weight:600;margin-top:2px">{{ formatStatNumber(m.total_tokens) }}</div>
              </div>
              <div>
                <div style="color:var(--text-secondary)">输入Token</div>
                <div style="font-weight:600;margin-top:2px">{{ formatStatNumber(m.prompt_tokens) }}</div>
              </div>
              <div>
                <div style="color:var(--text-secondary)">输出Token</div>
                <div style="font-weight:600;margin-top:2px">{{ formatStatNumber(m.completion_tokens) }}</div>
              </div>
            </div>
            <div v-if="m.cost_usd > 0" style="margin-top:4px;padding-top:4px;border-top:1px solid var(--border);font-size:11px">
              <div style="color:var(--text-secondary)">成本 (USD)</div>
              <div style="font-weight:600;margin-top:2px">${{ m.cost_usd.toFixed(4) }}</div>
            </div>
          </div>
        </div>
      </div>
    </div>

    <!-- v3 压缩说明卡片 (2026-06-20) -->
    <div class="compression-guide-card" style="margin-bottom:12px;border:1px solid var(--border);border-radius:8px;overflow:hidden;font-size:12px">
      <div
        style="display:flex;justify-content:space-between;align-items:center;padding:8px 12px;cursor:pointer;background:var(--surface-secondary)"
        @click="showCompressionGuide = !showCompressionGuide"
      >
        <span style="font-weight:600;display:flex;align-items:center;gap:4px">
          <span>🤖 压缩与会话缓存说明</span>
          <span v-if="compressionStats.totalCompressed > 0" class="badge" style="font-size:11px;padding:2px 4px">
            本页 {{ compressionStats.totalCompressed }} 条已压缩
            <template v-if="compressionStats.deltaCount"> · 增量拼接 {{ compressionStats.deltaCount }}</template>
            <template v-if="compressionStats.slidingCount"> · 滑动窗口 {{ compressionStats.slidingCount }}</template>
          </span>
        </span>
        <span style="color:var(--text-secondary);font-size:11px">{{ showCompressionGuide ? t('requests.collapse') : t('requests.expand') }}</span>
      </div>
      <div v-if="showCompressionGuide" style="padding:8px 12px 12px;border-top:1px solid var(--border);line-height:1.7">
        <p style="margin:0 0 4px"><strong>会话缓存机制</strong>：网关按 <code>X-Gw-Session-Id</code> 维度缓存会话历史。
        同一会话的多轮请求不再重复发送完整历史，只发送新增部分。缓存分三级：
        L1 进程内存 / L2 Redis / L3 数据库兜底。</p>
        <p style="margin:0 0 4px"><strong>压缩策略说明</strong>：</p>
        <table class="guide-table" style="width:100%;border-collapse:collapse;font-size:11px">
          <thead>
          <tr>
            <th style="text-align:left;padding:3px 4px;border:1px solid var(--border);background:var(--surface-primary);white-space:nowrap">策略</th>
            <th style="text-align:left;padding:3px 4px;border:1px solid var(--border);background:var(--surface-primary)">触发条件</th>
            <th style="text-align:left;padding:3px 4px;border:1px solid var(--border);background:var(--surface-primary)">效果</th>
          </tr>
          </thead>
          <tbody>
          <tr>
            <td style="padding:3px 4px;border:1px solid var(--border);white-space:nowrap;color:var(--success)">增量拼接 (delta_append)</td>
            <td style="padding:3px 4px;border:1px solid var(--border)">同会话有新增消息</td>
            <td style="padding:3px 4px;border:1px solid var(--border)">只转发新增的消息（已压缩历史保留在缓存中）</td>
          </tr>
          <tr>
            <td style="padding:3px 4px;border:1px solid var(--border);white-space:nowrap;color:var(--warning)">滑动窗口 (sliding_window)</td>
            <td style="padding:3px 4px;border:1px solid var(--border)">消息数 ≥ 50 / Token超阈值 / 空闲 ≥ 5 分钟</td>
            <td style="padding:3px 4px;border:1px solid var(--border)">触发 LLM 无损摘要（保留关键事实、路径、ID、错误等）→ 摘要失败时降级为机械裁剪</td>
          </tr>
          <tr>
            <td style="padding:3px 4px;border:1px solid var(--border);white-space:nowrap;color:var(--warning-dark)">机械裁剪 (mechanical_trim)</td>
            <td style="padding:3px 4px;border:1px solid var(--border)">上游 4xx context_length / 滑动窗口摘要失败</td>
            <td style="padding:3px 4px;border:1px solid var(--border)">从最早消息开始逐对裁剪，保留 system + 首条 user + 最近 N 对</td>
          </tr>
          <tr>
            <td style="padding:3px 4px;border:1px solid var(--border);white-space:nowrap;color:var(--purple)">Memora 注入</td>
            <td style="padding:3px 4px;border:1px solid var(--border)">上下文超限时检索 Memora L1 事实</td>
            <td style="padding:3px 4px;border:1px solid var(--border)">将历史事实作为"动态上下文"注入请求</td>
          </tr>
          </tbody>
        </table>
    </div>

    <!-- 2026-08-10: 筛选条件区可折叠卡片。
         头部栏常驻（折叠开关 + 生效条件数 + 总数 + 查询 + 清空），
         展开后：时间范围独立成行（预设 chips + custom 日期选择器），
         其余条件按自然宽度 flex-wrap 流式排布，放满自动折行。 -->
    <div class="filter-section" style="margin-bottom:16px;border:1px solid var(--border);border-radius:8px;overflow:hidden;background:var(--surface-primary)">
      <div
        class="filter-bar"
        style="display:flex;align-items:center;gap:8px;padding:8px 12px;cursor:pointer;background:var(--surface-secondary)"
        @click="showFilters = !showFilters"
      >
        <span style="font-weight:600;display:flex;align-items:center;gap:4px;white-space:nowrap">
          <span>⚙️ 筛选条件</span>
          <span v-if="activeFilterCount > 0" class="badge badge-blue" style="font-size:11px;padding:2px 4px;white-space:nowrap">{{ activeFilterCount }} 项生效</span>
        </span>
        <span style="flex:1"></span>
        <!-- 2026-11-21 统计口径对齐轮：包含探测开关。默认业务口径（不含探测，
             == 内部对账）；开启后行集 = 业务 ∪ 探测臂（INNER JOIN 有 fact 的探测行，
             ⊂ 供应商对账全量；实测少 6,282 条 / −3.3%）。徽标在折叠态也可见 ⇒
             口径披露不依赖展开筛选区。 -->
        <label
          class="logs-probe-scope"
          data-testid="logs-probe-scope"
          style="display:inline-flex;align-items:center;gap:6px;cursor:pointer;font-size:12px;white-space:nowrap;user-select:none"
          :title="t('requests.list.probeScope.hint')"
        >
          <input
            v-model="includeProbe"
            type="checkbox"
            data-testid="logs-probe-scope-input"
            style="accent-color:var(--primary);margin:0"
          >
          <span style="color:var(--text-secondary)">{{ t('requests.list.probeScope.label') }}</span>
          <span
            v-if="includeProbe"
            data-testid="logs-probe-scope-badge"
            class="badge badge-blue"
            style="font-size:11px;padding:2px 4px;white-space:nowrap"
          >{{ t('requests.list.probeScope.badge') }}</span>
        </label>
        <span data-testid="logs-total" style="color:var(--text-secondary);font-size:12px;white-space:nowrap">共 {{ total }} 条</span>
        <button
          class="btn btn-primary btn-sm"
          data-testid="logs-query-button"
          style="cursor:pointer;white-space:nowrap"
          @click.stop="resetPageAndLoad"
        >🔍 查询</button>
        <button class="btn btn-sm" style="cursor:pointer;white-space:nowrap" title="清空全部条件" @click.stop="clearAllFilters">⟲ 清空条件</button>
        <span style="color:var(--text-secondary);font-size:11px;white-space:nowrap">{{ showFilters ? '收拢 ▲' : '展开 ▼' }}</span>
      </div>

      <div v-show="showFilters" style="padding:12px;border-top:1px solid var(--border)">
        <!-- 2026-11-19 时间范围统一轮：时间选择已移至页面右上角
             （request-logs-header-range），筛选区不再放时间控件。 -->

        <!-- 条件流式行：各控件按自然宽度排布，放满自动折行 -->
        <div style="display:flex;gap:8px;flex-wrap:wrap;align-items:center">
          <!--
            2026-10-03：下拉为空有两种完全不同的含义 ——
            「真的没有供应商/凭据」与「没加载出来」。修复前两者在页面上同形，
            用户按某个供应商筛出零条日志，结论会是「这段时间没流量」。
            alert-warning 而不是 danger：不是故障，是**这个列表的范围未知**。
          -->
          <span
            v-if="filterOptionsError"
            class="filter-error"
            style="color:var(--warning);font-size:12px;flex-basis:100%"
            role="status"
          >{{ filterOptionsError }}</span>
          <!-- Key 下拉是**另一个**数据源，失败要单独讲：共用一个状态的话，
               loadCredentialOptions 开头的清零会把这里刚写的抹掉。 -->
          <span
            v-if="keysFilterError"
            class="filter-error"
            style="color:var(--warning);font-size:12px;flex-basis:100%"
            role="status"
          >{{ keysFilterError }}</span>
          <select v-model="apiKeyId" class="filter-select" style="width:180px" title="按API密钥筛选">
            <option value="">{{ t('requests.list.filter.keyAll') }}</option>
            <option v-for="k in keys" :key="k.id" :value="k.id">{{ k.key_prefix }} ({{ k.application_code }})</option>
          </select>
          <!-- 2026-11-20 供应商选择统一轮：原生 select 换全局 ProviderPicker（id 模式）。
               切供应商后凭据下拉联动收敛（onProviderFilterChange 语义保留）。 -->
          <ProviderPicker
            v-model="providerFilter"
            value-mode="id"
            :title="t('requests.list.filter.providerAll')"
            @update:model-value="onProviderFilterChange"
          />
          <select v-model="credentialFilter" class="filter-select" style="width:130px" title="按凭据筛选">
            <option value="">{{ t('requests.list.filter.credentialAll') }}</option>
            <option v-for="c in filteredCredentialOptions" :key="c.id" :value="c.id">{{ c.label }}</option>
          </select>
          <select v-model="successFilter" class="filter-select" style="width:100px" title="按状态筛选">
            <option value="">{{ t('requests.list.filter.resultAll') }}</option>
            <option value="in_progress">请求中</option>
            <option value="success">成功</option>
            <option value="failure">失败</option>
            <option value="rate_limited">限流</option>
          </select>
          <select v-model="errorKindFilter" class="filter-select" style="width:120px" title="按错误类型筛选">
            <option value="">{{ t('requests.list.filter.errorAll') }}</option>
            <option value="model_not_found">模型未找到</option>
            <option value="provider_error">供应商错误</option>
            <option value="timeout">超时</option>
            <option value="rate_limit">供应商限流</option>
            <option value="rate_limit_exceeded">网关RPM限流</option>
            <option value="key_throttled">密钥节流</option>
          </select>
          <select v-model="usageSourceFilter" class="filter-select" style="width:110px" :title="t('requests.list.filter.tokenSourceTitle')">
            <option value="">{{ t('requests.list.filter.tokenSourceAll') }}</option>
            <option value="llm">{{ t('requests.list.filter.tokenSourceLlm') }}</option>
            <option value="estimated">{{ t('requests.list.filter.tokenSourceEstimated') }}</option>
          </select>
          <div style="width:240px">
            <ModelPicker
              v-model="modelFilter"
              placeholder="选择模型…"
              title="筛选请求日志模型"
              @update:model-value="onModelFilterChange"
            />
          </div>
          <input
            v-model="keyword"
            type="text"
            class="filter-input"
            style="width:220px"
            placeholder="搜索模型/会话ID/密钥前缀…"
            title="按请求元数据匹配：客户端/出站模型、客户端配置、请求模式、会话/任务 ID、密钥前缀、密钥属主、应用编码。★ 不检索请求/响应正文 —— 后端 ?q= 走的是 search_text，而 search_text 只由这些元数据拼成（见 domains/hooks/observability/telemetry/client.go 的 searchText）"
            @keyup.enter="resetPageAndLoad"
          />
          <input
            v-model="gwSessionFilter"
            type="text"
            class="filter-input"
            style="width:190px"
            placeholder="X-Gw-Session-Id…"
            title="会话 ID"
            @keyup.enter="resetPageAndLoad"
          />
          <input
            v-model="gwTaskFilter"
            type="text"
            class="filter-input"
            style="width:190px"
            placeholder="X-Gw-Task-Id…"
            title="任务 ID"
            @keyup.enter="resetPageAndLoad"
          />
        </div>
        <!-- 排行深链筛选（用量趋势页六张排行卡片点击跳转而来）。
             ★ 必须**可见**：否则用户点完卡片看到一份被筛过的列表，却不知道为什么。
             ★ model 维度复用上方 ModelPicker 控件（那里已经显示它的值）。 -->
        <div
          v-if="deepLinkChips.length"
          data-testid="logs-deep-link-filters"
          style="display:flex;align-items:center;gap:6px;flex-wrap:wrap;padding:8px 12px;border-top:1px solid var(--border)"
        >
          <span
            v-for="chip in deepLinkChips"
            :key="chip.key"
            class="badge badge-blue"
            style="font-size:11px;padding:2px 6px;display:inline-flex;align-items:center;gap:4px"
          >
            <span>{{ chip.label }}: {{ chip.value }}</span>
            <button
              type="button"
              class="btn btn-ghost btn-sm"
              style="padding:0 2px;line-height:1;border:none;background:transparent;cursor:pointer"
              :aria-label="chip.label + ': ' + chip.value"
              @click="clearDeepLinkFilter(chip.key)"
            >×</button>
          </span>
        </div>
      </div>
    </div>

    <p v-if="error" style="color:var(--danger);margin-bottom:12px">{{ error }}</p>

    <div
      v-if="traceMode && taskSummary"
      class="card trace-summary"
      style="margin-bottom:12px;padding:8px 12px;font-size:12px;display:flex;gap:16px;align-items:center;flex-wrap:wrap"
    >
      <span style="font-weight:600">任务脉络</span>
      <span>共 {{ total }} 步（本页 {{ taskSummary.total }}）</span>
      <span style="color:var(--success)">成功 {{ taskSummary.ok }}</span>
      <span style="color:var(--danger)">失败 {{ taskSummary.fail }}</span>
      <span v-if="taskSummary.pending" style="color:var(--warning)">进行中 {{ taskSummary.pending }}</span>
      <span v-if="gwTaskFilter" style="color:var(--muted)">任务: {{ gwTaskFilter }}</span>
      <span v-if="gwSessionFilter" style="color:var(--muted)">会话: {{ shortHash(gwSessionFilter) }}</span>
      <button class="btn btn-ghost btn-sm" style="margin-left:auto" @click="clearTraceFilter">清除脉络筛选</button>
    </div>

    <div v-if="canSummarizeSession" class="card session-summary-entry" style="margin-bottom:12px;padding:12px">
      <div style="display:flex;gap:8px;align-items:center;flex-wrap:wrap">
        <strong>会话总结</strong>
        <span style="color:var(--muted);font-size:12px">{{ t('requests.list.trace.sessionSummaryHint') }}</span>
        <span style="color:var(--muted);font-size:12px">会话: {{ shortHash(gwSessionFilter) }}</span>
        <button class="btn btn-primary btn-sm" style="margin-left:auto" @click="openSessionSummaryDrawer">
          打开会话总结
        </button>
      </div>
    </div>

    <PaginationBar
      v-if="!loading && total > 0"
      :page="page"
      :page-size="pageSize"
      :total="total"
      :page-sizes="[50, 100, 200, 500]"
      @prev="pager.prev"
      @next="pager.next"
      @change-size="onPageSizeChange"
    />

    <div class="card logs-table-card">
      <!-- 2026-11-25 加载态（醒目、可见、有读数）——同一个指示器，两副面孔：
             · 卡片顶部一条不确定进度条：只要在查就一直在走（任何情况下都看得见）；
             · 没有可显示的行（首屏 / 切换时间范围后重查）：表格体里一整块加载态
               —— 转动的双环 ＋ 文案 ＋「已等待 N 秒」＋ 骨架条，高度足够，居中。
               此前这里是一行 visibility:hidden 的「加载中…」⇒ 卡片只有一个表头高，
               覆盖层被裁掉 ⇒ 用户看到的是一张空表，误以为「没有数据」；
             · 已有行（刷新 / 改筛选 / 翻页）：不遮住现有内容，只走进度条、表格淡化。 -->
      <div v-if="loading" class="logs-loading-bar" data-testid="logs-loading-bar" aria-hidden="true"></div>

      <DataTable min-width="960px">
      <table
        class="data-table request-log-table"
        :class="{ 'is-refreshing': loading && rows.length > 0 }"
        style="width:100%;font-size:12px"
      >
        <thead>
          <tr>
            <th v-if="traceMode" class="col-seq">#</th>
            <th class="col-time">时间</th>
            <th class="col-trace">脉络</th>
            <th class="col-title">会话标题</th>
            <th class="col-caller">调用方</th>
            <th class="col-route">路由</th>
            <th class="col-tokens">Token</th>
            <th v-if="!isDefaultTenant()" class="col-credits">积分</th>
            <th class="col-lat">延迟</th>
            <th class="col-compress">压缩</th>
            <th class="col-status">状态</th>
            <th class="col-attach">附件</th>
            <th v-if="isSuperAdmin()" class="col-trace-action">流程</th>
          </tr>
        </thead>
        <tbody>
          <tr v-if="loading && !rows.length">
            <td :colspan="listColCount" class="logs-loading-cell">
              <div class="logs-loading" role="status" aria-live="polite" data-testid="logs-loading">
                <div class="logs-loading__orb" aria-hidden="true">
                  <span class="logs-loading__ring"></span>
                  <span class="logs-loading__arc"></span>
                  <span class="logs-loading__dot"></span>
                </div>
                <p class="logs-loading__title">{{ loadingTitle }}</p>
                <p class="logs-loading__elapsed" data-testid="logs-loading-elapsed">
                  {{ t('requests.list.loading.elapsed', { n: loadingElapsed }) }}
                </p>
                <p v-if="loadingHint" class="logs-loading__hint" data-testid="logs-loading-hint">
                  {{ loadingHint }}
                </p>
                <div class="logs-loading__skeleton" aria-hidden="true">
                  <span></span><span></span><span></span>
                </div>
              </div>
            </td>
          </tr>
          <!-- 查询失败 ≠ 没有数据：失败时表格体不许写「无记录」（原因在上方红色提示里）。 -->
          <tr v-else-if="error && !rows.length">
            <td :colspan="listColCount" class="logs-empty-cell logs-empty-cell--error">
              {{ t('requests.list.queryFailedRow') }}
            </td>
          </tr>
          <tr v-else-if="!rows.length">
            <td :colspan="listColCount" class="logs-empty-cell" data-testid="logs-empty">无记录</td>
          </tr>
          <tr
            v-for="r in rows"
            :key="r.request_id + r.ts"
            class="request-log-row"
            :class="{ 'row-failure': r.request_status === 'failure' || (!r.success && r.request_status !== 'in_progress' && r.request_status !== 'rate_limited'), 'row-rate-limited': r.request_status === 'rate_limited' }"
            @click="showDetail(r.request_id)"
          >
            <td v-if="traceMode" class="col-seq">
              <span class="cell-line1">{{ r.trace_seq ?? t('requests.none') }}</span>
            </td>
            <td class="col-time" :title="`${r.request_id} · ${fmtTs(r.ts)}`">
              <div class="cell-line1">{{ fmtDateCompact(r.ts) }}</div>
              <div class="cell-line2">{{ fmtTime(r.ts) }}</div>
            </td>
            <td class="col-trace" @click.stop="filterByTrace(r)">
              <div
                v-if="r.gw_session_id"
                class="trace-link trace-full"
                :title="traceSessionTitle(r.gw_session_id)"
              >会话 {{ ellipsize(r.gw_session_id, 36) }}</div>
              <div
                v-if="r.gw_task_id"
                class="trace-sub trace-full"
                :title="traceTaskTitle(r.gw_task_id)"
                @click.stop="filterByTask(r.gw_task_id)"
              >任务 {{ ellipsize(r.gw_task_id, 36) }}</div>
              <span v-if="!r.gw_task_id && !r.gw_session_id" class="cell-line2" style="color:var(--muted)">—</span>
            </td>
            <td class="col-title" :title="r.session_title || $t('requests.table.sessionTitleFallback')">
              <div v-if="r.session_title" class="cell-line1 cell-clip title-text">{{ r.session_title }}</div>
              <div v-else class="cell-line1 muted">—</div>
            </td>
            <td class="col-caller">
              <div class="cell-line1 cell-clip" :title="callerUserTitle(r)">{{ ellipsize(callerUserLine(r), 18) }}</div>
              <div class="cell-line2 cell-clip" :title="callerKeyTitle(r)">{{ ellipsize(callerKeyLine(r), 22) }}</div>
            </td>
            <td class="col-route">
              <div class="cell-line1 cell-clip" :title="routeProviderLine(r)">{{ ellipsize(routeProviderLine(r), 24) }}</div>
              <div class="cell-line2 cell-clip" :title="routeModelTitle(r)">{{ ellipsize(routeModelLine(r), 32) }}</div>
            </td>
            <td class="col-tokens" :title="tokenTitle(r.usage_source)">
              <div class="cell-line1">
                读 {{ token(r.prompt_tokens, r.usage_source) }} / 写 {{ token(r.completion_tokens, r.usage_source) }}
              </div>
              <div class="cell-line2">
                缓读 {{ token(r.cache_read_tokens, r.usage_source) }} / 缓写 {{ token(r.cache_write_tokens, r.usage_source) }}
              </div>
            </td>
            <td v-if="!isDefaultTenant()" class="col-credits" title="本次请求扣除的积分">
              <div class="cell-line1">{{ creditsDisplay(r.credits_charged) }}</div>
            </td>
            <td class="col-lat">
              <div class="cell-line1">{{ r.latency_ms != null ? r.latency_ms + 'ms' : t('requests.none') }}</div>
              <div v-if="r.request_mode" class="cell-line2">{{ r.request_mode }}</div>
            </td>
            <td class="col-compress">
              <template v-if="compressionLabel(r)">
                <span
                  class="compression-badge"
                  :class="['strategy-' + (r.compression_strategy || 'noop')]"
                  :title="compressionLabel(r)!.tip"
                >
                  <span class="badge-reason">{{ compressionLabel(r)!.reason }}</span>
                  <span class="badge-sep">·</span>
                  <span class="badge-strategy">{{ compressionLabel(r)!.strategy }}</span>
                </span>
                <div v-if="calcSavingDetail(r).hasSaving" class="cell-line2 saving-text">
                  {{ calcSavingDetail(r).savingStr }}
                  <span v-if="calcSavingDetail(r).tokenSavingStr" class="saving-token"> · {{ calcSavingDetail(r).tokenSavingStr }}</span>
                </div>
                <div
                  v-if="r.parent_request_id"
                  class="cell-line2 parent-id parent-id-clickable"
                  :title="'跳转到父请求 ' + r.parent_request_id"
                  @click="jumpToParent(r)"
                >
                  ← {{ r.parent_request_id.slice(0, 8) }}
                </div>
              </template>
              <template v-else>
                <span class="cell-line1 muted">—</span>
              </template>
            </td>
            <td class="col-status" :style="{ color: statusColor(r) }" :title="statusTitle(r)">
              <div class="cell-line1">{{ statusLabel(r) }}</div>
              <div v-if="r.error_kind && r.request_status === 'failure'" class="cell-line2">{{ r.error_kind }}</div>
            </td>
            <td class="col-attach" :title="r.attachment_count ? `${r.attachment_count} ${t('requests.list.table.attachmentsTitle')}` : t('requests.list.table.noAttachments')">
              <span
                v-if="r.attachment_count && r.attachment_count > 0"
                class="attach-badge"
              >📎 {{ r.attachment_count }}</span>
              <span v-else class="cell-line1 muted">—</span>
            </td>
            <td v-if="isSuperAdmin()" class="col-trace-action">
              <button
                class="btn btn-sm btn-ghost trace-action-btn"
                :title="`查看 ${r.request_id} 的请求链路`"
                @click.stop="gotoTrace(r.request_id)"
              >🔍 流程详情</button>
            </td>
          </tr>
        </tbody>
      </table>
      </DataTable>
    </div>

    <PaginationBar
      v-if="!loading && total > 0"
      :page="page"
      :page-size="pageSize"
      :total="total"
      :page-sizes="[50, 100, 200, 500]"
      @prev="pager.prev"
      @next="pager.next"
      @change-size="onPageSizeChange"
    />

    </div>
    <div :class="isSpanning ? 'span-right request-logs-detail-pane' : 'rl-contents'">
    <RequestLogDrawer
      :request-id="activeRequestId"
      mode="request-logs"
      :initial-trace-open="openDetailWithTrace"
      @close="closeDetail"
      @session-title-changed="syncSessionTitle"
      @filter-session="onDrawerFilterSession"
      @open-request="onDrawerOpenRequest"
    />
    </div>

    <SessionSummaryDrawer
      :open="summaryDrawerOpen"
      :session-id="gwSessionFilter.trim() || null"
      :session-title="summaryDrawerTitle"
      @close="summaryDrawerOpen = false"
      @filter-session="onDrawerFilterSession"
      @open-request="onDrawerOpenRequest"
    />
  </div>
  </div>
</template>

<style scoped>
/* 2026-10-30 r1050 轮：「会话缓存机制」说明表的排版锁定。
   ★ 背景：★ 本轮给该表补上了 <thead>/<tbody>（修 `<tr>` 直挂 `<table>` 的 HTML 语义缺陷）
   ★ ⇒ ★★ 全局 style.css 的 `thead th` / `tbody td` **元素选择器**从此对该表生效
   ★ ⇒ ★ 其中 `tbody td { font-size: 13px }` 会把该表从 11px 密排撑成 13px 松排
   ★ ⇒ ★★ 而该表本就是「说明性小字表」（表级 font-size:11px）⇒ 13px 不是改善，是**排版劣化**。
   ★ ⇒ 修法：★ 用 scoped 规则把字号钉回 11px（★ 与仓内同族 `.dense-table` 做法一致），
   ★ 而不是给 12 个单元格各加一份行内 style（★ 那会把意图埋进噪声里）。
   ★★ 顺带把「补了语义标签 ⇒ 全局表格样式开始生效」这件事记在文件里：
   ★★ **补语义标签不是纯语法修复，它会让此前被绕过的样式规则开始管这张表。** */
.guide-table th,
.guide-table td {
  font-size: 11px;
}

/* 2026-08-17: 详情 body 缓存可观测条（super admin）。轻量单行 chip，不抢
   列表空间；数值用 tabular-nums 防刷新时跳动。 */
.body-cache-strip {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 4px 12px;
  margin-bottom: 12px;
  padding: 4px 12px;
  background: color-mix(in srgb, var(--accent) 4%, transparent);
  border: 1px solid var(--border);
  border-radius: 6px;
  font-size: 11px;
  color: var(--muted);
  font-variant-numeric: tabular-nums;
}
.body-cache-strip__label {
  font-weight: 600;
  white-space: nowrap;
}
.body-cache-strip strong {
  color: var(--text-primary, inherit);
}
.request-log-row {
  cursor: pointer;
}
.request-log-row:hover td {
  background: color-mix(in srgb, var(--accent) 8%, transparent);
}
.request-log-row.row-failure td {
  background: color-mix(in srgb, var(--danger) 4%, transparent);
}
.request-log-table th,
.request-log-table td {
  padding: 4px 8px;
  vertical-align: top;
}
.col-seq {
  width: 2.2rem;
  color: var(--muted);
  font-variant-numeric: tabular-nums;
  white-space: nowrap;
}
.col-time {
  width: 4.8rem;
  white-space: nowrap;
}
.col-trace {
  min-width: 9rem;
  max-width: 14rem;
  cursor: pointer;
}
/* 2026-08-06: 会话标题列（session_titles.title joined）。 */
/* 设计思路：紧凑显示，hover 显示完整 title；为空时显示 "—" */
/* 不放按钮入口 — 编辑入口在请求详情抽屉里（点行打开），避免列表噪声。 */
.col-title {
  min-width: 9rem;
  max-width: 16rem;
}
.title-text {
  color: var(--kx-text-primary);
  font-weight: 500;
}

.col-caller {
  min-width: 7rem;
  max-width: 11rem;
}
.col-route {
  min-width: 9rem;
  max-width: 16rem;
}
.col-tokens {
  min-width: 8.5rem;
  white-space: nowrap;
  font-variant-numeric: tabular-nums;
}
.col-credits {
  min-width: 4.5rem;
  white-space: nowrap;
  font-variant-numeric: tabular-nums;
}
.col-lat {
  width: 4.5rem;
  white-space: nowrap;
}
.col-status {
  min-width: 4.5rem;
  max-width: 7rem;
}
.cell-line1 {
  font-size: 12px;
  line-height: 1.35;
}
.cell-line2 {
  color: var(--muted);
  font-size: 11px;
  line-height: 1.35;
  margin-top: 2px;
}
.cell-clip {
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
  max-width: 100%;
}
.trace-link {
  color: var(--accent);
  cursor: pointer;
  font-size: 11px;
}
.trace-link:hover {
  text-decoration: underline;
}
.trace-sub {
  color: var(--muted);
  margin-top: 2px;
  font-size: 11px;
  cursor: pointer;
}
.trace-sub:hover {
  color: var(--accent);
  text-decoration: underline;
}
.trace-full {
  white-space: normal;
  word-break: break-all;
  overflow-wrap: anywhere;
}
.trace-summary {
  border: 1px solid var(--accent);
}
.col-trace-action {
  white-space: nowrap;
  text-align: center;
}
.trace-action-btn {
  font-size: 11px;
  padding: 2px 8px;
  border-radius: 4px;
  border: 1px solid var(--border);
  background: color-mix(in srgb, var(--accent) 8%, transparent);
  color: var(--accent);
  cursor: pointer;
}
.trace-action-btn:hover {
  background: color-mix(in srgb, var(--accent) 18%, transparent);
  border-color: var(--accent);
}

.tenant-badge {
  display: inline-flex;
  align-items: center;
  padding: 4px 8px;
  border-radius: 12px;
  font-size: 12px;
  font-weight: 500;
  background: var(--surface-secondary);
  color: var(--text-secondary);
}
.tenant-badge--admin {
  background: var(--info-bg);
  color: var(--accent);
}
.tenant-badge--default {
  background: var(--success-bg);
  color: var(--success);
}

/* Round 47 compression v7: parent-child chain badge. */
.compression-badge {
  display: inline-flex;
  align-items: center;
  gap: 4px;
  padding: 3px 8px;
  border-radius: 10px;
  font-size: 11px;
  font-weight: 500;
  white-space: nowrap;
  background: var(--surface-secondary);
  color: var(--text-primary);
}
.compression-badge .badge-sep {
  color: var(--text-secondary);
}
.compression-badge.strategy-mechanical_trim {
  background: var(--warning-bg);
  color: var(--warning-dark);
}
.compression-badge.strategy-memora_l1_inject {
  background: color-mix(in srgb, var(--accent) 10%, transparent);
  color: var(--purple);
}
.compression-badge.strategy-llm_summary {
  background: var(--info-bg);
  color: var(--accent);
}
.compression-badge.strategy-noop {
  background: rgba(107, 114, 128, 0.1);
  color: var(--muted);
}
/* v3 (2026-06-19) session-level compression strategies.
   Different color palette from v7 to make them visually distinguishable
   in the logs table. */
.compression-badge.strategy-delta_append {
  background: rgba(20, 184, 166, 0.12);
  color: var(--probe-cyan);
  border: 1px solid rgba(20, 184, 166, 0.3);
}
.compression-badge.strategy-sliding_window_token,
.compression-badge.strategy-sliding_window_count,
.compression-badge.strategy-sliding_window_idle {
  background: color-mix(in srgb, var(--magenta) 12%, transparent);
  color: var(--magenta);
  border: 1px solid color-mix(in srgb, var(--magenta) 30%, transparent);
}
.col-compress {
  max-width: 180px;
  min-width: 120px;
}
/* 2026-07-01 (migration 325): 附件列 + 列表角标 */
.col-attach {
  min-width: 3rem;
  text-align: center;
}
.attach-badge {
  display: inline-block;
  padding: 1px 4px;
  border-radius: 8px;
  font-size: 11px;
  font-weight: 600;
  background: color-mix(in srgb, var(--magenta) 12%, transparent);
  color: var(--purple);
}
.parent-id {
  color: var(--text-secondary);
  font-size: 11px;
  margin-top: 2px;
  font-family: var(--mono-font, ui-monospace, monospace);
}
.parent-id-clickable {
  cursor: pointer;
  color: var(--accent);
}
.parent-id-clickable:hover {
  text-decoration: underline;
}
.cell-line1.muted {
  color: var(--text-secondary);
}
/* 2026-09-12: .pagination-bar/.page-size-* 样式随分页栏收敛到
 * components/ui/PaginationBar.vue（标准 768px 断点），此处副本删除。 */

/* v3 compression savings text in the table compression column */
.cell-line2.saving-text {
  font-size: 11px;
  color: var(--success);
  margin-top: 2px;
  font-variant-numeric: tabular-nums;
  white-space: nowrap;
}
.cell-line2.saving-text .saving-token {
  color: var(--warning);
}

/* Compression guide card in-page styling */
.compression-guide-card code {
  font-size: 11px;
  padding: 1px 4px;
  border-radius: 3px;
  background: var(--surface-primary, var(--bg-card));
}

/* 2026-08-09: 新筛选区样式 */
.filter-section .filter-select {
  height: 32px;
  padding: 4px 8px;
  background: var(--bg);
  border: 1px solid var(--border);
  border-radius: 6px;
  color: var(--text);
  font-size: 13px;
  cursor: pointer;
}
.filter-section .filter-select:focus {
  outline: none;
  border-color: var(--accent);
  box-shadow: 0 0 0 2px var(--info-bg);
}
.filter-section .filter-input {
  width: 100%;
  height: 32px;
  padding: 4px 8px;
  background: var(--bg);
  border: 1px solid var(--border);
  border-radius: 6px;
  color: var(--text);
  font-size: 13px;
}
.filter-section .filter-input:focus {
  outline: none;
  border-color: var(--accent);
  box-shadow: 0 0 0 2px var(--info-bg);
}
.filter-section .filter-input::placeholder {
  color: var(--text-secondary);
  opacity: 0.6;
}

/* 2026-08-10: 统计卡片（概览 + 按模型）合并单行两段式头部 */
.stats-card .stats-segment {
  display: flex;
  justify-content: space-between;
  align-items: center;
  gap: 8px;
  padding: 8px 12px;
  cursor: pointer;
  background: var(--surface-primary);
  transition: background 0.12s var(--kx-motion-ease-out);
}
.stats-card .stats-segment:hover { background: var(--surface-secondary); }
.stats-card .stats-segment--active {
  background: color-mix(in srgb, var(--accent) 6%, var(--surface-primary));
}

/* 2026-08-10: 时间范围预设 chips */

/* 2026-08-10: 折叠筛选头部栏按钮去除按住拖拽文本选择 */
.filter-section .filter-bar .btn { user-select: none; }

/* ── 2026-11-25 加载态 ──────────────────────────────────────────────────────
 *
 * 目标：让「正在查」这件事**看得见、说得清**——在做什么、等了多久、等久了怎么办。
 * 此前这里是一行 visibility:hidden 的「加载中…」加一个被裁掉的覆盖层，
 * 用户看到的是一张空表 ⇒ 误以为「没有数据」。
 *
 * 配色全部走主题变量（--accent / --text-primary / --overlay-*），深浅色主题都成立；
 * 不写死白底黑字（上一版的 rgba(255,255,255,.95) 白底在深色主题下很突兀）。
 */

/* 顶部不确定进度条：只要在查就走。卡片圆角 14px ⇒ 进度条贴顶并跟随圆角。 */
.logs-table-card {
  position: relative;
}
.logs-loading-bar {
  position: absolute;
  top: 0;
  left: 0;
  right: 0;
  height: 3px;
  overflow: hidden;
  border-radius: var(--radius-card) var(--radius-card) 0 0;
  background: color-mix(in srgb, var(--accent) 14%, transparent);
  z-index: 2;
}
.logs-loading-bar::after {
  content: '';
  position: absolute;
  top: 0;
  left: -45%;
  width: 45%;
  height: 100%;
  background: linear-gradient(90deg, transparent, var(--accent) 85%, transparent);
  animation: logs-loading-slide 1.1s cubic-bezier(0.4, 0, 0.2, 1) infinite;
}
@keyframes logs-loading-slide {
  to {
    left: 100%;
  }
}

/* 首屏 / 切换范围后重查：表格体里一整块加载态（足够高，一眼可见）。 */
.logs-loading-cell {
  padding: 0 !important;
}
.logs-loading {
  display: flex;
  flex-direction: column;
  align-items: center;
  justify-content: center;
  gap: 10px;
  min-height: 340px;
  padding: 40px 16px;
}
/* 双环转轮：内环快速自旋 + 外弧反向慢转 + 中心脉冲点。 */
.logs-loading__orb {
  position: relative;
  width: 72px;
  height: 72px;
  margin-bottom: 6px;
}
.logs-loading__ring,
.logs-loading__arc,
.logs-loading__dot {
  position: absolute;
  display: block;
  border-radius: 50%;
}
.logs-loading__ring {
  inset: 0;
  border: 6px solid color-mix(in srgb, var(--accent) 16%, transparent);
  border-top-color: var(--accent);
  animation: logs-loading-spin 0.9s linear infinite;
}
.logs-loading__arc {
  inset: -10px;
  border: 3px solid transparent;
  border-bottom-color: color-mix(in srgb, var(--accent) 60%, transparent);
  animation: logs-loading-spin 2.6s linear infinite reverse;
}
.logs-loading__dot {
  left: 50%;
  top: 50%;
  width: 14px;
  height: 14px;
  margin: -7px 0 0 -7px;
  background: var(--accent);
  animation: logs-loading-pulse 0.9s ease-in-out infinite;
}
@keyframes logs-loading-spin {
  to {
    transform: rotate(360deg);
  }
}
@keyframes logs-loading-pulse {
  0%,
  100% {
    transform: scale(0.55);
    opacity: 0.55;
  }
  50% {
    transform: scale(1);
    opacity: 1;
  }
}

.logs-loading__title {
  margin: 0;
  font-size: 15px;
  font-weight: 600;
  color: var(--text-primary);
  text-align: center;
}
.logs-loading__elapsed {
  margin: 0;
  font-size: 13px;
  font-weight: 600;
  font-variant-numeric: tabular-nums;
  color: var(--accent);
}
.logs-loading__hint {
  margin: 0;
  max-width: 520px;
  font-size: 12px;
  line-height: 1.6;
  color: var(--text-secondary);
  text-align: center;
}

/* 骨架条：示意「表格正在填进来」，比一个转圈更能说明这是加载而不是空表。 */
.logs-loading__skeleton {
  display: flex;
  flex-direction: column;
  align-items: stretch;
  gap: 10px;
  width: min(560px, 82%);
  margin-top: 10px;
}
.logs-loading__skeleton span {
  display: block;
  height: 10px;
  border-radius: 6px;
  background-color: color-mix(in srgb, var(--text-primary) 7%, transparent);
  background-image: linear-gradient(
    90deg,
    transparent,
    color-mix(in srgb, var(--text-primary) 11%, transparent),
    transparent
  );
  background-size: 200% 100%;
  background-repeat: no-repeat;
  animation: logs-loading-shimmer 1.4s linear infinite;
}
.logs-loading__skeleton span:nth-child(1) {
  width: 100%;
}
.logs-loading__skeleton span:nth-child(2) {
  width: 84%;
  animation-delay: 0.18s;
}
.logs-loading__skeleton span:nth-child(3) {
  width: 62%;
  animation-delay: 0.36s;
}
@keyframes logs-loading-shimmer {
  from {
    background-position: 200% 0;
  }
  to {
    background-position: -200% 0;
  }
}

/* 刷新 / 改筛选 / 翻页（已有行）：不遮住现有内容，只淡化并暂时不可点。 */
.request-log-table.is-refreshing tbody {
  opacity: 0.55;
  transition: opacity 0.15s ease-out;
  pointer-events: none;
}

/* 空态与失败态分开说：「查询失败」不许写成「无记录」。 */
.logs-empty-cell {
  padding: 32px 16px;
  text-align: center;
  color: var(--text-secondary);
}
.logs-empty-cell--error {
  color: var(--danger);
}

/* 系统开了「减弱动态效果」：动画停，但指示器保持可见（进度条改成常亮）。 */
@media (prefers-reduced-motion: reduce) {
  .logs-loading-bar::after {
    left: 0;
    width: 100%;
    opacity: 0.6;
    animation: none;
  }
  .logs-loading__ring,
  .logs-loading__arc,
  .logs-loading__dot,
  .logs-loading__skeleton span {
    animation: none;
  }
}
</style>
