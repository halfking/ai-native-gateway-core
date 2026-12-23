<script setup lang="ts">
import { ref, computed, onMounted, onBeforeUnmount, nextTick, watch } from 'vue'
import { ElButton, ElDialog, ElForm, ElFormItem, ElInput, ElSelect, ElOption } from 'element-plus'
import { surfaceError } from '../i18n/errorSurface'
import { useI18n } from 'vue-i18n'
import { formatDateTime } from '../utils/datetime'
import { sortByName } from '../utils/sortByName'
import { localeRef } from '../i18n'
import { useRoute, useRouter, RouterLink } from 'vue-router'
import {
  getTenant, getTenantUsers, getTenantKeys, getTenantStats, updateUser, createUser,
  getAdminMaasWallet, getAdminMaasLedger, adjustAdminMaasCredits, grantAdminMaasCredits,
  getAdminMaasTenantOrders, confirmAdminMaasOrder,
  getAdminMaasConsumptionDetail,
  getTenantWallet, updateTenantWallet,
  getOrgs, createOrg, deleteOrg,
  TENANT_STATUS_COLORS,
} from '../api'
import { getThreeTierQuotaSummary, getRemainingQuota, isOverLimitAnyTier } from '../api/windowQuota'
import type { ThreeTierQuotaSummary, OrgQuotaInfo, UserQuotaInfo } from '../api/windowQuota'
import { getUsageStats, type UsageStats } from '../api/usageStats'
import UsageStatsCard from '../components/UsageStatsCard.vue'
import type { Org, Tenant, TenantUser, TenantKey, TenantStats, TenantDailyStat, MaasWallet, MaasLedgerEntry, MaasBillingOrder, MaasConsumptionDetail } from '../api'
import TenantEditDialog from './TenantEditDialog.vue'
import FeeCostCell from '../components/FeeCostCell.vue'
import TenantModelPolicyPanel from '../components/TenantModelPolicyPanel.vue'
import StatCard from '../components/ui/StatCard.vue'
import BarCell from '../components/ui/BarCell.vue'
import SparkBars from '../components/ui/SparkBars.vue'
import KxDateRangePicker from '../components/ui/KxDateRangePicker.vue'
import type { KxDateRange } from '../components/ui/kx-date-types'
import { useSpanDaysRange } from '../composables/useSpanDaysRange'
import { chartColors, createComboChartConfig, useChart } from '../composables/useChart'
import { useRaceGuard } from '../composables/useRaceGuard'
import { isPlatformOpsView, isSuperAdmin, isTenantAdmin } from '../store'
import QuotaUsagePanel from '../components/QuotaUsagePanel.vue'
import { confirmDialog } from '../composables/useConfirmDialog'
import { useEnumLabel } from '../composables/useEnumLabel'
import { useTenantStatusLabel } from '../composables/useTenantStatusLabel'
import { Clock, Cpu, CreditCard, Document, Message, Money, TrendCharts, Wallet } from '@element-plus/icons-vue'

const { t } = useI18n()
const enumLabel = useEnumLabel()
const { tenantStatusLabel } = useTenantStatusLabel()

const route = useRoute()
const router = useRouter()
const tenantCode = computed(() => String(route.params.tenantId))

const tenant = ref<Tenant | null>(null)
const users = ref<TenantUser[]>([])
const keys = ref<TenantKey[]>([])
const stats = ref<TenantStats | null>(null)
const usageStats = ref<UsageStats>()
const usageStatsLoading = ref(false)
const loading = ref(false)
const error = ref('')
const activeTab = ref<'overview' | 'users' | 'keys' | 'stats' | 'billing' | 'wallet' | 'ledger' | 'orders' | 'model-policies' | 'org-quotas' | 'quota' | 'orgs'>('overview')
const superAdmin = computed(() => isSuperAdmin())
const tenantAdmin = computed(() => isTenantAdmin())
const canManageTenant = computed(() => superAdmin.value || tenantAdmin.value)

// 2026-12-23：租户页也提供「组织管理」（下一级）与统一「额度与用量」。
// super_admin 见全部旧 tab + 新 tab；tenant_admin 只见本租户可用的三页。
const tenantOrgs = ref<Org[]>([])
const tenantOrgsLoading = ref(false)
const tenantOrgsError = ref('')
const tenantOrgMsg = ref('')
const newOrgCode = ref('')
const newOrgName = ref('')
const newOrgDesc = ref('')
const creatingTenantOrg = ref(false)
const deletingOrgId = ref<number | null>(null)

async function loadTenantOrgs() {
  tenantOrgsLoading.value = true
  tenantOrgsError.value = ''
  try {
    tenantOrgs.value = await getOrgs(tenantCode.value)
  } catch (e: unknown) {
    tenantOrgsError.value = surfaceError(e, { key: 'quotaUsage.tenant.orgsEmpty' })
  } finally {
    tenantOrgsLoading.value = false
  }
}

async function submitCreateTenantOrg() {
  if (!canManageTenant.value || creatingTenantOrg.value) return
  if (!newOrgCode.value.trim() || !newOrgName.value.trim()) {
    tenantOrgsError.value = t('quotaUsage.tenant.orgCodeRequired')
    return
  }
  creatingTenantOrg.value = true
  tenantOrgsError.value = ''
  tenantOrgMsg.value = ''
  try {
    await createOrg({
      tenant_id: tenantCode.value,
      code: newOrgCode.value.trim(),
      name: newOrgName.value.trim(),
      description: newOrgDesc.value.trim(),
    })
    newOrgCode.value = ''
    newOrgName.value = ''
    newOrgDesc.value = ''
    tenantOrgMsg.value = t('quotaUsage.tenant.orgCreated')
    await loadTenantOrgs()
  } catch (e: unknown) {
    tenantOrgsError.value = surfaceError(e, { key: 'quotaUsage.tenant.orgCreateFailed' })
  } finally {
    creatingTenantOrg.value = false
  }
}

async function removeTenantOrg(o: Org) {
  if (!canManageTenant.value) return
  if (!(await confirmDialog(t('quotaUsage.tenant.deleteOrgConfirm', { name: o.name })))) return
  deletingOrgId.value = o.id
  tenantOrgsError.value = ''
  try {
    await deleteOrg(o.id)
    tenantOrgMsg.value = t('quotaUsage.tenant.orgDeleted')
    await loadTenantOrgs()
  } catch (e: unknown) {
    tenantOrgsError.value = surfaceError(e, { key: 'quotaUsage.tenant.orgDeleteFailed' })
  } finally {
    deletingOrgId.value = null
  }
}
const statsDays = ref(7)
const billingDays = ref(7)
const billingOwnerUser = ref('')
const billing = ref<MaasConsumptionDetail | null>(null)
const billingLoading = ref(false)
const projectedBilling = computed(() => billing.value?.source === 'request_metrics')

function billingSum(values: (number | null | undefined)[]): number | null {
  let sum = 0
  for (const value of values) {
    if (value == null) return null
    sum += value
  }
  return sum
}

const billingTotals = computed(() => {
  const rows = billing.value?.rows ?? []
  return {
    upstream: rows.length === 0 ? 0 : rows.every(row => row.upstream_cost_usd == null)
      ? null : rows.reduce((sum, row) => sum + (row.upstream_cost_usd ?? 0), 0),
    revenue: billingSum(rows.map(row => projectedBilling.value ? row.estimated_revenue_usd : row.tenant_revenue_usd)),
    margin: billingSum(rows.map(row => projectedBilling.value ? row.estimated_margin_usd : row.gross_margin_usd)),
    missingCost: rows.reduce((sum, row) => sum + (row.cost_rows_without_usd_evidence ?? 0), 0),
    missingCancellation: rows.reduce((sum, row) => sum + (row.billed_without_cancellation_evidence ?? 0), 0),
  }
})

// 使用 useSpanDaysRange 管理账单时间范围与天数的双向绑定
const { presets: billingPresets, rangeValue: billingDateRange, applyRange: applyBillingRange } = useSpanDaysRange(billingDays, [
  { days: 1, labelKey: 'common.dateRange.preset.today' },
  { days: 7, labelKey: 'common.dateRange.preset.last7d' },
  { days: 30, labelKey: 'common.dateRange.preset.last30d' },
  { days: 90, labelKey: 'dashboard.range.last90d' },
])

// 应用账单日期范围变更
function handleBillingRangeApply(range: KxDateRange) {
  applyBillingRange(range)
  onBillingFilterChange()
}

const showEdit = ref(false)
const maasWallet = ref<MaasWallet | null>(null)
// 租户级信用上限/策略（2026-12-16 缺口 #7：新增写点 GET/PATCH tenants/{code}/wallet）
const tenantWallet = ref<{ balance_credits: number | null; credit_limit_credits: number | null; credit_policy: string } | null>(null)
const tenantLimitInput = ref<string>('')
const tenantUnlimited = ref(false)
const tenantPolicyInput = ref<string>('warn')
const tenantWalletSaving = ref(false)
const tenantWalletMsg = ref('')
const maasLedger = ref<MaasLedgerEntry[]>([])
const maasOrders = ref<MaasBillingOrder[]>([])
const adjustAmount = ref('')
const adjustNote = ref('')
const grantAmount = ref('')
const grantNote = ref('')
const adjustSaving = ref(false)
const grantSaving = ref(false)
const confirmSaving = ref<number | null>(null)
const showCost = isPlatformOpsView()

// Three-tier quota state
const quotaSummary = ref<ThreeTierQuotaSummary | null>(null)
const quotaLoading = ref(false)
const orgQuotas = ref<OrgQuotaInfo[]>([])
const selectedOrgId = ref<number | null>(null)
// 2026-09-30 统计 UI 优化轮：统计 tab 分布表指标切换（按 Token / 按积分），
// 概览 tab KPI sparkline 数据（近 7 天 daily 序列，独立于 stats tab 的窗口）。
const statsMetric = ref<'token' | 'credits'>('token')
const overviewDaily = ref<TenantDailyStat[]>([])
const keyAppFilter = ref('')
const keyOwnerFilter = ref('')
const highlightKeyId = ref<number | null>(null)
const showCreateUser = ref(false)
const newUser = ref({
  username: '',
  password: '',
  display_name: '',
  email: '',
  role: 'tenant_admin',
})
const createUserSaving = ref(false)

// ── 角色口径（与后端 admin/users.go 同源，2026-11-26 角色治理轮）──
// super_admin 是平台级身份，**只允许落在 default 租户** ⇒ 本页（租户详情）
// 面向任何非 default 租户时都只给「租户管理员 / 普通用户」两个选项。
const ROLE_SUPER_ADMIN = 'super_admin'
const ROLE_TENANT_ADMIN = 'tenant_admin'
const ROLE_USER = 'user'
const DEFAULT_TENANT_CODE = 'default'

const roleOptions = computed(() =>
  tenantCode.value === DEFAULT_TENANT_CODE
    ? [ROLE_SUPER_ADMIN, ROLE_TENANT_ADMIN, ROLE_USER]
    : [ROLE_TENANT_ADMIN, ROLE_USER],
)

function roleLabel(r: string) {
  if (r === ROLE_SUPER_ADMIN) return t('tenants.detail.roleSuperAdmin')
  if (r === ROLE_TENANT_ADMIN) return t('tenants.detail.roleTenantAdmin')
  if (r === ROLE_USER) return t('tenants.detail.roleUser')
  return r
}

// ── 变更角色（2026-11-26 角色治理轮）──────────────────────────────
// 租户详情页里的账号也能就地改角色：live 上租户 chenb 下的 super_admin
// 账号就是靠这条路收掉的（产品诉求：「用户管理」要能变更角色）。
const showRoleDialog = ref(false)
const roleTarget = ref<TenantUser | null>(null)
const roleDraft = ref<string>(ROLE_TENANT_ADMIN)
const roleSaving = ref(false)

function openRoleDialog(u: TenantUser) {
  roleTarget.value = u
  roleDraft.value = u.role
  showRoleDialog.value = true
}

async function submitRoleChange() {
  const target = roleTarget.value
  if (!target) return
  if (roleDraft.value === target.role) {
    showRoleDialog.value = false
    return
  }
  roleSaving.value = true
  error.value = ''
  try {
    await updateUser(target.id, { role: roleDraft.value })
    showRoleDialog.value = false
    await loadUsers()
  } catch (e: unknown) {
    error.value = surfaceError(e, { key: 'tenants.detail.changeRoleFailed' })
  } finally {
    roleSaving.value = false
  }
}

function fmtTokensCompact(n?: number | null): string {
  const v = n ?? 0
  if (v >= 1e9) return `${(v / 1e9).toFixed(2)}B`
  if (v >= 1e6) return `${(v / 1e6).toFixed(2)}M`
  if (v >= 1e3) return `${(v / 1e3).toFixed(1)}K`
  return String(v)
}
function fmtLatency(ms?: number | null): string {
  const v = ms ?? 0
  if (v <= 0) return '—'
  if (v >= 1000) return `${(v / 1000).toFixed(v >= 10000 ? 1 : 2)}s`
  return `${Math.round(v)}ms`
}
function fmtAxisCompact(v: number): string {
  if (Math.abs(v) >= 1e9) return `${(v / 1e9).toFixed(1)}B`
  if (Math.abs(v) >= 1e6) return `${(v / 1e6).toFixed(1)}M`
  if (Math.abs(v) >= 1e3) return `${(v / 1e3).toFixed(0)}K`
  return String(Math.round(v))
}

async function loadOverviewDaily() {
  try {
    const s = await getTenantStats(tenantCode.value, 7)
    overviewDaily.value = s.daily ?? []
  } catch {
    overviewDaily.value = [] // 概览 sparkline 失败静默降级，不阻塞页面
  }
}

function resetTenantScopedState() {
  users.value = []
  keys.value = []
  stats.value = null
  maasWallet.value = null
  maasLedger.value = []
  maasOrders.value = []
  billing.value = null
}

async function loadTenant() {
  loading.value = true
  error.value = ''
  resetTenantScopedState()
  try {
    tenant.value = await getTenant(tenantCode.value)
    // 概览 KPI sparkline 用近 7 天 daily（轻查询，独立窗口，失败静默）。
    if (superAdmin.value) void loadOverviewDaily()
    if (activeTab.value === 'users') await loadUsers()
    if (activeTab.value === 'keys') await loadKeys()
    if (activeTab.value === 'stats') await loadStats()
    applyRouteFocus()
  } catch (e: unknown) {
    error.value = surfaceError(e, { key: 'common.feedback.loadFailed' })
  } finally {
    loading.value = false
  }
}

async function loadUsers() {
  try {
    users.value = await getTenantUsers(tenantCode.value)
  } catch (e: unknown) {
    error.value = surfaceError(e, { key: 'tenants.detail.loadUsersFailed' })
  }
}

async function loadKeys() {
  try {
    keys.value = await getTenantKeys(tenantCode.value)
  } catch (e: unknown) {
    error.value = surfaceError(e, { key: 'tenants.detail.loadKeysFailed' })
  }
}

// 代际号防竞态（2026-10-01 第十八轮 ④ 收敛至 useRaceGuard，原样板
// useReconciliationPage.ts 的 fetchGen）：快速切换统计窗口（7/30/90 天）
// 时旧响应后到不得覆盖新结果；组件卸载后 in-flight 响应一律作废。
const statsRace = useRaceGuard()
async function loadStats() {
  const gen = statsRace.begin()
  try {
    const next = await getTenantStats(tenantCode.value, statsDays.value)
    if (statsRace.stale(gen)) return
    stats.value = next
  } catch (e: unknown) {
    if (statsRace.stale(gen)) return
    error.value = surfaceError(e, { key: 'tenants.detail.loadStatsFailed' })
  }
}

// 2026-12-06 加载用量统计汇总
async function loadUsageStatsData() {
  usageStatsLoading.value = true
  try {
    usageStats.value = await getUsageStats({ scope: 'tenant', tenantId: tenantCode.value })
  } catch (e: unknown) {
    console.warn('Failed to load usage stats:', e)
  } finally {
    usageStatsLoading.value = false
  }
}

// ── 统计 tab（2026-09-30 统计 UI 优化轮重做）──────────────────────
const statsDaily = computed<TenantDailyStat[]>(() => stats.value?.daily ?? [])
const statsDayLabels = computed(() => statsDaily.value.map((d) => d.date.slice(5)))
const statsHasDays = computed(() => statsDaily.value.length > 0)
const statsFailTotal = computed(() => statsDaily.value.reduce((a, d) => a + (d.errors ?? 0), 0))
const statsDailyAvg = computed(() => {
  const n = statsDaily.value.length
  return n > 0 ? Math.round((stats.value?.total_requests ?? 0) / n) : null
})
const statsDayDelta = computed(() => {
  const rows = statsDaily.value
  if (rows.length < 2) return null
  const prev = rows[rows.length - 2].requests ?? 0
  const last = rows[rows.length - 1].requests ?? 0
  if (prev <= 0) return null
  return ((last - prev) / prev) * 100
})
const visibleKeys = computed(() => keys.value.filter((k) => {
  if (keyAppFilter.value && k.application_code !== keyAppFilter.value) return false
  if (keyOwnerFilter.value && k.owner_user !== keyOwnerFilter.value) return false
  return true
}))

// 2026-10-03：租户详情页内嵌的「用户」与「密钥」两张表之前完全按后端返回顺序。
// 同仓 TenantsView 已经按名称排了，这里不排就是同一个实体两套行为。
// 两张表首列都是 ID（代理列），人认的分别是用户名与密钥别名，所以按那个排。
const sortedUsers = computed(() => sortByName(users.value, (a, b) => a.id - b.id, ['username']))

// 密钥表：别名优先（人写的名字），没有别名时退到 key_prefix。
const sortedVisibleKeys = computed(() =>
  sortByName(visibleKeys.value, (a, b) => a.id - b.id, ['key_alias', 'key_prefix']),
)
// 概览 sparkline：近 7 天 daily 序列。
const spark7d = (key: 'requests' | 'tokens' | 'credits') => overviewDaily.value.map((d) => d[key] ?? 0)
// 概览副指标同样取自近 7 天序列（与 stats tab 的窗口解耦）。
const overviewFail7d = computed(() => overviewDaily.value.reduce((a, d) => a + (d.errors ?? 0), 0))
const overviewDailyAvg = computed(() => {
  const n = overviewDaily.value.length
  return n > 0 ? Math.round(overviewDaily.value.reduce((a, d) => a + (d.requests ?? 0), 0) / n) : null
})

const statsReqChartConfig = computed(() =>
  createComboChartConfig('bar', statsDayLabels.value, [
    { label: t('common.status.success'), data: statsDaily.value.map((d) => d.success), backgroundColor: chartColors.blue + 'cc', borderColor: chartColors.blue, stack: 'req' },
    { label: t('common.status.failed'), data: statsDaily.value.map((d) => d.errors), backgroundColor: chartColors.red + 'cc', borderColor: chartColors.red, stack: 'req' },
  ], { scales: { y: { stacked: true, beginAtZero: true } } }),
)

const statsTokChartConfig = computed(() =>
  createComboChartConfig('line', statsDayLabels.value, [
    { label: 'Token', data: statsDaily.value.map((d) => d.tokens), borderColor: chartColors.blue, backgroundColor: 'rgba(64, 158, 255, 0.16)', fill: true },
    { label: t('common.unit.credits'), data: statsDaily.value.map((d) => d.credits), type: 'bar', backgroundColor: chartColors.orange + '99', yAxisID: 'y1' },
  ], {
    scales: {
      y: { beginAtZero: true, ticks: { callback: (v: string | number) => fmtAxisCompact(Number(v)) } },
      y1: { position: 'right', beginAtZero: true, grid: { drawOnChartArea: false }, ticks: { callback: (v: string | number) => fmtAxisCompact(Number(v)) } },
    },
  }),
)

const statsReqCanvas = ref<HTMLCanvasElement | null>(null)
const statsTokCanvas = ref<HTMLCanvasElement | null>(null)
const { initChart: initStatsReqChart, destroyChart: destroyStatsReqChart, isDisposed: statsReqDisposed } = useChart(statsReqCanvas, statsReqChartConfig)
const { initChart: initStatsTokChart, destroyChart: destroyStatsTokChart, isDisposed: statsTokDisposed } = useChart(statsTokCanvas, statsTokChartConfig)

let statsChartsAlive = true
async function refreshStatsCharts() {
  if (!statsChartsAlive) return
  if (!statsHasDays.value) {
    destroyStatsReqChart()
    destroyStatsTokChart()
    return
  }
  await nextTick()
  if (!statsChartsAlive) return
  if (!statsReqDisposed()) initStatsReqChart()
  if (!statsTokDisposed()) initStatsTokChart()
}
watch([statsReqChartConfig, statsTokChartConfig], () => void refreshStatsCharts(), { deep: true })
onBeforeUnmount(() => {
  statsChartsAlive = false
})

// 分布表指标切换：按 Token / 按积分（排序与占比条基准）。
function statsMetricValue(row: { tokens: number; credits: number }): number {
  return statsMetric.value === 'token' ? row.tokens : row.credits
}
const statsModelSorted = computed(() =>
  [...(stats.value?.by_model ?? [])].sort((a, b) => statsMetricValue(b) - statsMetricValue(a)),
)
const statsModelMax = computed(() => statsModelSorted.value.reduce((m, r) => Math.max(m, statsMetricValue(r)), 0))
const statsAppSorted = computed(() =>
  [...(stats.value?.by_application ?? [])].sort((a, b) => statsMetricValue(b) - statsMetricValue(a)),
)
const statsAppMax = computed(() => statsAppSorted.value.reduce((m, r) => Math.max(m, statsMetricValue(r)), 0))
const statsModelTotalReq = computed(() => (stats.value?.by_model ?? []).reduce((a, r) => a + r.requests, 0))

async function loadWallet() {
  try {
    maasWallet.value = await getAdminMaasWallet(tenantCode.value)
  } catch (e: unknown) {
    error.value = surfaceError(e, { key: 'tenants.detail.loadWalletFailed' })
  }
}

async function loadTenantWallet() {
  try {
    const r = await getTenantWallet(tenantCode.value)
    tenantWallet.value = r.wallet
    tenantUnlimited.value = r.wallet.credit_limit_credits == null
    tenantLimitInput.value = r.wallet.credit_limit_credits == null
      ? ''
      : String(r.wallet.credit_limit_credits)
    tenantPolicyInput.value = r.wallet.credit_policy || 'warn'
  } catch {
    // 老后端/无钱包行：静默（区块仍展示默认值）
    tenantWallet.value = null
  }
}

async function saveTenantWallet() {
  tenantWalletSaving.value = true
  tenantWalletMsg.value = ''
  try {
    const body: { credit_limit_credits?: number | 'unlimited'; credit_policy?: 'warn' | 'block' } = {}
    // 后端 parseCreditLimit：null = keep；"unlimited" 才写 NULL（2026-12-16 复审修复 高-1）。
    if (tenantUnlimited.value) body.credit_limit_credits = 'unlimited'
    else if (tenantLimitInput.value !== '') body.credit_limit_credits = Number(tenantLimitInput.value)
    if (tenantPolicyInput.value === 'warn' || tenantPolicyInput.value === 'block') {
      body.credit_policy = tenantPolicyInput.value
    }
    const r = await updateTenantWallet(tenantCode.value, body)
    tenantWallet.value = r.wallet
    tenantUnlimited.value = r.wallet.credit_limit_credits == null
    tenantLimitInput.value = r.wallet.credit_limit_credits == null ? '' : String(r.wallet.credit_limit_credits)
    tenantPolicyInput.value = r.wallet.credit_policy || 'warn'
    tenantWalletMsg.value = t('tenants.detail.wallet.limitSaved')
  } catch {
    tenantWalletMsg.value = t('tenants.detail.wallet.limitSaveFailed')
  } finally {
    tenantWalletSaving.value = false
  }
}

async function loadLedger() {
  try {
    const res = await getAdminMaasLedger(tenantCode.value, 100)
    maasLedger.value = res.items ?? []
  } catch (e: unknown) {
    error.value = surfaceError(e, { key: 'tenants.detail.loadLedgerFailed' })
  }
}

async function loadOrders() {
  try {
    const res = await getAdminMaasTenantOrders(tenantCode.value, 50)
    maasOrders.value = res.items ?? []
  } catch (e: unknown) {
    error.value = surfaceError(e, { key: 'tenants.detail.loadOrdersFailed' })
  }
}

async function loadBilling() {
  billingLoading.value = true
  try {
    billing.value = await getAdminMaasConsumptionDetail(tenantCode.value, billingDays.value, billingOwnerUser.value)
  } catch (e: unknown) {
    error.value = surfaceError(e, { key: 'tenants.detail.loadBillingDetailsFailed' })
  } finally {
    billingLoading.value = false
  }
}

async function loadQuotaSummary() {
  quotaLoading.value = true
  error.value = ''
  try {
    quotaSummary.value = await getThreeTierQuotaSummary(tenantCode.value)
    if (quotaSummary.value?.organizations) {
      orgQuotas.value = quotaSummary.value.organizations
    }
  } catch (e: unknown) {
    error.value = surfaceError(e, { key: 'tenants.detail.loadQuotasSummaryFailed' })
  } finally {
    quotaLoading.value = false
  }
}

async function submitAdjust() {
  const amount = parseInt(adjustAmount.value, 10)
  if (!amount || Number.isNaN(amount)) {
    error.value = t('tenants.detail.wallet.invalidAdjustAmount')
    return
  }
  adjustSaving.value = true
  error.value = ''
  try {
    await adjustAdminMaasCredits(tenantCode.value, amount, adjustNote.value.trim())
    adjustAmount.value = ''
    adjustNote.value = ''
    await Promise.all([loadWallet(), loadLedger()])
  } catch (e: unknown) {
    error.value = surfaceError(e, { key: 'tenants.detail.adjustFailed' })
  } finally {
    adjustSaving.value = false
  }
}

async function submitGrant() {
  const amount = parseInt(grantAmount.value, 10)
  if (!amount || Number.isNaN(amount) || amount <= 0) {
    error.value = t('tenants.detail.wallet.invalidGrantAmount')
    return
  }
  grantSaving.value = true
  error.value = ''
  try {
    await grantAdminMaasCredits(tenantCode.value, amount, grantNote.value.trim())
    grantAmount.value = ''
    grantNote.value = ''
    await Promise.all([loadWallet(), loadLedger()])
  } catch (e: unknown) {
    error.value = surfaceError(e, { key: 'tenants.detail.grantFailed' })
  } finally {
    grantSaving.value = false
  }
}

async function confirmOrder(orderId: number) {
  confirmSaving.value = orderId
  error.value = ''
  try {
    // ★ 这里的 note 是【落库的审计数据】（后端 maas/orders.go:465 写入
    //   billing_orders.note），**不是界面文案** ⇒ 刻意保持中文、不本地化：
    //   ① 该字段在前端【无任何显示点】（MaasBillingOrder 类型里没有 note 字段）；
    //   ② 账本 tab 的备注列读的是 ledger 表的另一列（该处 note 传的是空串）；
    //   ③ 本地化它＝【落库内容随操作者当时的界面语言变化】⇒ 同一笔操作在不同语言下
    //      会写入不同文本 ⇒ 审计数据不再语言无关。
    //   ⇒ 若将来要把这条备注显示出来（例如加订单备注列），再一并做本地化。
    await confirmAdminMaasOrder(orderId, '管理员手动确认到账')
    await Promise.all([loadOrders(), loadWallet(), loadLedger()])
  } catch (e: unknown) {
    error.value = surfaceError(e, { key: 'tenants.detail.confirmFailed' })
  } finally {
    confirmSaving.value = null
  }
}

function poolLabel(p: string | null | undefined) {
  if (!p) return '—'
  return enumLabel('tenants.maas.pool.', p)
}

function orderStatusLabel(s: string) {
  return enumLabel('tenants.maas.orderStatus.', s)
}

function fmtPrice(cents: number) {
  return (cents / 100).toFixed(2)
}

function fmtCredits(n: number) {
  const sign = n > 0 ? '+' : ''
  return sign + n.toLocaleString(localeRef.value)
}

function ledgerTypeLabel(t: string) {
  return enumLabel('tenants.maas.ledgerType.', t)
}

const tenantTabs = ['overview', 'users', 'keys', 'stats', 'billing', 'wallet', 'ledger', 'orders', 'model-policies', 'org-quotas', 'quota', 'orgs'] as const
type TenantTab = typeof tenantTabs[number]

const visibleTabs = computed<TenantTab[]>(() => {
  if (superAdmin.value) return [...tenantTabs]
  // tenant_admin：仅本租户页面（概览 / 统一额度与用量 / 组织管理）。
  return ['overview', 'quota', 'orgs']
})

function applyRouteFocus() {
  const tab = route.query.tab
  if (typeof tab === 'string' && (visibleTabs.value as readonly string[]).includes(tab)) {
    void switchTab(tab as TenantTab)
  }
  if (typeof route.query.app === 'string') keyAppFilter.value = route.query.app
  if (typeof route.query.owner === 'string') keyOwnerFilter.value = route.query.owner
  if (typeof route.query.key_id === 'string') {
    const kid = Number.parseInt(route.query.key_id, 10)
    if (!Number.isNaN(kid)) {
      highlightKeyId.value = kid
      // 高亮 3 秒后自动清除
      setTimeout(() => { highlightKeyId.value = null }, 3000)
    }
  }
}

function formatDayDelta(v: number | null): string {
  if (v == null) return ''
  return `${v > 0 ? '+' : ''}${v.toFixed(1)}%`
}

function openAppKeys(code: string) {
  keyAppFilter.value = code
  keyOwnerFilter.value = ''
  void switchTab('keys')
}

async function switchTab(t: TenantTab) {
  if (!visibleTabs.value.includes(t)) return
  activeTab.value = t
  if (t === 'orgs') await loadTenantOrgs()
  if (t === 'users' && users.value.length === 0) await loadUsers()
  if (t === 'keys' && keys.value.length === 0) await loadKeys()
  if (t === 'stats' && !stats.value) await loadStats()
  if (t === 'billing' && !billing.value) await loadBilling()
  if (t === 'wallet' && !maasWallet.value) await loadWallet()
  if (t === 'wallet' && !tenantWallet.value) await loadTenantWallet()
  if (t === 'ledger' && maasLedger.value.length === 0) await loadLedger()
  if (t === 'orders' && maasOrders.value.length === 0) await loadOrders()
  if (t === 'org-quotas' && !quotaSummary.value) await loadQuotaSummary()
}

function onBillingFilterChange() {
  if (activeTab.value === 'billing') void loadBilling()
}

async function toggleUserEnabled(u: TenantUser) {
  try {
    await updateUser(u.id, { enabled: !u.enabled })
    await loadUsers()
  } catch (e: unknown) {
    error.value = surfaceError(e, { key: 'common.feedback.operationFailed' })
  }
}

async function submitCreateUser() {
  if (!newUser.value.username || !newUser.value.password) {
    error.value = t('tenants.detail.usernameRequired')
    return
  }
  if (newUser.value.password.length < 8) {
    error.value = t('tenants.detail.passwordTooShort')
    return
  }
  createUserSaving.value = true
  error.value = ''
  try {
    await createUser({
      username: newUser.value.username,
      password: newUser.value.password,
      display_name: newUser.value.display_name,
      email: newUser.value.email,
      role: newUser.value.role,
      tenant_id: tenantCode.value,
    })
    showCreateUser.value = false
    // 重置表单
    newUser.value = {
      username: '',
      password: '',
      display_name: '',
      email: '',
      role: 'tenant_admin',
    }
    await loadUsers()
  } catch (e: unknown) {
    error.value = surfaceError(e, { key: 'tenants.detail.createUserFailed' })
  } finally {
    createUserSaving.value = false
  }
}

function cancelCreateUser() {
  showCreateUser.value = false
  newUser.value = {
    username: '',
    password: '',
    display_name: '',
    email: '',
    role: 'tenant_admin',
  }
  error.value = ''
}

function openEdit() {
  showEdit.value = true
}

function statusColor(s: string) {
  return TENANT_STATUS_COLORS[s] || 'badge-gray'
}

function statusLabel(s: string) {
  return tenantStatusLabel(s)
}

function fmtTime(s: string) {
  if (!s) return '-'
  return formatDateTime(s, { locale: localeRef.value })
}

function fmtNum(n?: number | null) {
  if (n == null) return '-'
  return n.toLocaleString()
}

function fmtCost(n?: number | null) {
  if (n == null) return '-'
  return '$' + n.toFixed(2)
}

// 三级配额制（2026-11-27）：用户/组织钱包余额格（无钱包 = 未配置额度 = 不限）。
function fmtWalletBalance(w?: { balance_credits: number | null; credit_limit_credits: number | null } | null) {
  if (!w) return '∞'
  const bal = w.balance_credits == null ? 0 : w.balance_credits
  const limit = w.credit_limit_credits == null ? '∞' : w.credit_limit_credits.toLocaleString()
  return `${bal.toLocaleString()} / ${limit}`
}

function fmtRate(value?: number | null) {
  if (value == null || !Number.isFinite(value)) return '—'
  return `${(value * 100).toFixed(1)}%`
}

function maasLink(path: string) {
  return { path, query: { tenant: tenantCode.value } }
}

onMounted(() => {
  loadTenant()
  loadUsageStatsData()
})
watch(() => route.params.tenantId, () => {
  loadTenant()
  loadUsageStatsData()
})
</script>

<template>
  <div class="tenant-detail">
    <div v-if="error" class="alert alert-danger" style="margin-bottom:12px">{{ error }}</div>

    <div v-if="loading && !tenant" class="loading">{{ $t('common.feedback.loading') }}</div>

    <div v-else-if="tenant">
      <!-- Header -->
      <div class="tenant-header">
        <button class="btn-back" @click="router.push('/tenants')">← {{ $t('tenants.detail.backToTenants') }}</button>
        <div class="header-main">
          <h1>
            <strong>{{ tenant.name }}</strong>
            <span class="badge" :class="statusColor(tenant.status)">{{ statusLabel(tenant.status) }}</span>
          </h1>
          <div class="header-meta">
            <code class="code-badge">{{ tenant.code }}</code>
            <span v-if="tenant.contact_email"><Message /> {{ tenant.contact_email }}</span>
            <span><Clock /> {{ fmtTime(tenant.created_at) }}</span>
          </div>
          <p v-if="tenant.description" class="description">{{ tenant.description }}</p>
        </div>
        <button v-if="superAdmin" class="btn btn-primary" @click="openEdit">{{ $t('common.button.edit') }}</button>
      </div>

      <!-- Tabs（2026-12-23：新增统一「额度与用量」与「组织管理」；tenant_admin 仅见本租户三页） -->
      <div class="tabs">
        <button :class="{ active: activeTab === 'overview' }" data-testid="tenant-tab-overview" @click="switchTab('overview')">{{ $t('tenants.detail.tabs.overview') }}</button>
        <button v-if="superAdmin" :class="{ active: activeTab === 'users' }" @click="switchTab('users')">{{ $t('tenants.detail.tabs.users') }} ({{ tenant.user_count }})</button>
        <button v-if="superAdmin" :class="{ active: activeTab === 'keys' }" @click="switchTab('keys')">{{ $t('tenants.detail.tabs.keys') }} ({{ tenant.api_key_count }})</button>
        <button v-if="superAdmin" :class="{ active: activeTab === 'model-policies' }" @click="switchTab('model-policies')">{{ $t('tenants.detail.tabs.modelPolicies') }}</button>
        <button v-if="superAdmin" :class="{ active: activeTab === 'stats' }" @click="switchTab('stats')">{{ $t('tenants.detail.tabs.stats') }}</button>
        <button v-if="superAdmin" :class="{ active: activeTab === 'billing' }" @click="switchTab('billing')">{{ $t('tenants.detail.tabs.billing') }}</button>
        <button v-if="superAdmin" :class="{ active: activeTab === 'wallet' }" @click="switchTab('wallet')">{{ $t('tenants.detail.tabs.wallet') }}</button>
        <button v-if="superAdmin" :class="{ active: activeTab === 'orders' }" @click="switchTab('orders')">{{ $t('tenants.detail.tabs.orders') }}</button>
        <button v-if="superAdmin" :class="{ active: activeTab === 'ledger' }" @click="switchTab('ledger')">{{ $t('tenants.detail.tabs.ledger') }}</button>
        <button v-if="superAdmin" :class="{ active: activeTab === 'org-quotas' }" @click="switchTab('org-quotas')">{{ $t('tenants.detail.tabs.orgQuotas') }}</button>
        <button :class="{ active: activeTab === 'orgs' }" data-testid="tenant-tab-orgs" @click="switchTab('orgs')">{{ t('quotaUsage.tabs.orgs') }}</button>
        <button :class="{ active: activeTab === 'quota' }" data-testid="tenant-tab-quota" @click="switchTab('quota')">{{ t('quotaUsage.tabs.quota') }}</button>
      </div>

      <!-- Overview Tab（2026-09-30 统计 UI 优化轮：KPI 升级为 主值+副指标+sparkline） -->
      <div v-if="activeTab === 'overview'" class="tab-content">
        <div class="stat-cards stat-cards--kpi">
          <StatCard :label="$t('tenants.detail.overview.userCount')">
            <template #value>{{ tenant.user_count }}</template>
            <template #sub>{{ $t('tenants.detail.overview.keyCountUnit', { n: tenant.api_key_count }) }}</template>
          </StatCard>
          <StatCard :label="$t('tenants.detail.overview.keyCount')">
            <template #value>{{ tenant.api_key_count }}</template>
            <template #sub>{{ $t('tenants.detail.overview.uniqueModels', { n: stats?.unique_models ?? '—' }) }}</template>
          </StatCard>
          <StatCard :label="$t('tenants.detail.overview.requests7d')">
            <template #value>{{ fmtNum(tenant.requests_7d) }}</template>
            <template #sub>{{ $t('tenants.detail.overview.requests7dFailed', { n: fmtNum(overviewFail7d), p: (tenant.requests_7d ?? 0) > 0 ? ((overviewFail7d / (tenant.requests_7d ?? 0)) * 100).toFixed(1) : '0.0' }) }}</template>
            <template #spark><SparkBars :data="spark7d('requests')" color-token="--accent" /></template>
          </StatCard>
          <StatCard :label="$t('tenants.detail.overview.tokens7d')">
            <template #value>{{ fmtTokensCompact(tenant.tokens_7d) }}</template>
            <template #sub>{{ $t('tenants.detail.overview.dailyAvgRequests', { n: fmtNum(overviewDailyAvg) }) }}</template>
            <template #spark><SparkBars :data="spark7d('tokens')" color-token="--probe-cyan" /></template>
          </StatCard>
          <StatCard :label="$t('tenants.detail.overview.fee7d')" tone="success">
            <template #value>
              <span class="stat-value stat-value--fee">
                <FeeCostCell
                  inline
                  :credits="tenant.credits_7d"
                  :cost-usd="tenant.cost_7d_usd"
                  :show-cost="showCost"
                />
              </span>
            </template>
            <template #sub>{{ $t('tenants.detail.overview.credits', { n: fmtNum(tenant.credits_7d) }) }}</template>
            <template #spark><SparkBars :data="spark7d('credits')" color-token="--success" /></template>
          </StatCard>
          <StatCard :label="$t('tenants.detail.overview.totalRequestsHistory')">
            <template #value>{{ fmtNum(tenant.total_requests) }}</template>
            <template #sub>{{ $t('tenants.detail.overview.sinceCreated', { t: fmtTime(tenant.created_at) }) }}</template>
          </StatCard>
        </div>

        <div class="maas-shortcuts">
          <h3>{{ $t('tenants.detail.overview.maasServiceTitle') }}</h3>
          <p class="maas-shortcuts-desc">{{ $t('tenants.detail.overview.maasShortcutsDesc') }}</p>
          <div class="maas-shortcut-grid">
            <RouterLink :to="maasLink('/tenant/models')" class="maas-shortcut-card">
              <span class="maas-shortcut-icon"><Cpu /></span>
              <span class="maas-shortcut-label">{{ $t('common.terms.standardModel') }}</span>
            </RouterLink>
            <RouterLink :to="maasLink('/tenant/pricing')" class="maas-shortcut-card">
              <span class="maas-shortcut-icon"><CreditCard /></span>
              <span class="maas-shortcut-label">{{ $t('tenants.detail.overview.planAndTopup') }}</span>
            </RouterLink>
            <RouterLink :to="maasLink('/tenant/usage')" class="maas-shortcut-card">
              <span class="maas-shortcut-icon"><TrendCharts /></span>
              <span class="maas-shortcut-label">{{ $t('tenants.detail.overview.usageStats') }}</span>
            </RouterLink>
            <RouterLink :to="maasLink('/tenant/account')" class="maas-shortcut-card">
              <span class="maas-shortcut-icon"><Money /></span>
              <span class="maas-shortcut-label">{{ $t('tenants.detail.overview.accountCenter') }}</span>
            </RouterLink>
            <button v-if="superAdmin" type="button" class="maas-shortcut-card maas-shortcut-card--tab" @click="switchTab('wallet')">
              <span class="maas-shortcut-icon"><Wallet /></span>
              <span class="maas-shortcut-label">{{ $t('tenants.detail.overview.walletManagement') }}</span>
            </button>
            <button v-if="superAdmin" type="button" class="maas-shortcut-card maas-shortcut-card--tab" @click="switchTab('ledger')">
              <span class="maas-shortcut-icon"><Document /></span>
              <span class="maas-shortcut-label">{{ $t('tenants.detail.overview.ledgerEntries') }}</span>
            </button>
            <button v-if="!superAdmin" type="button" class="maas-shortcut-card maas-shortcut-card--tab" @click="switchTab('quota')">
              <span class="maas-shortcut-icon"><Wallet /></span>
              <span class="maas-shortcut-label">{{ t('quotaUsage.tabs.quota') }}</span>
            </button>
          </div>
        </div>
      </div>

      <!-- Users Tab -->
      <div v-if="activeTab === 'users'" class="tab-content">
        <div style="margin-bottom: 16px; display: flex; justify-content: flex-end;">
          <button class="btn btn-primary" @click="showCreateUser = true">
            <span style="margin-right: 4px;">+</span> {{ $t('tenants.detail.createUserBtn') }}
          </button>
        </div>
        <table class="table" style="width:100%">
          <thead>
            <tr><th>ID</th><th>{{ $t('common.terms.username') }}</th><th>{{ $t('common.terms.displayName') }}</th><th>{{ $t('common.terms.org') }}</th><th>{{ $t('tenants.detail.userBalanceCol') }}</th><th>{{ $t('tenants.detail.orgBalanceCol') }}</th><th>{{ $t('common.terms.email') }}</th><th>{{ $t('common.terms.role') }}</th><th>{{ $t('common.terms.status') }}</th><th>{{ $t('tenants.detail.lastLoginCol') }}</th><th>{{ $t('common.actions') }}</th></tr>
          </thead>
          <tbody>
            <tr v-for="u in sortedUsers" :key="u.id">
              <td>{{ u.id }}</td>
              <td><strong>{{ u.username }}</strong></td>
              <td>{{ u.display_name || '-' }}</td>
              <td><span v-if="u.org" class="badge badge-blue">{{ u.org.name }}</span><span v-else>-</span></td>
              <td><span class="mono" :class="{ 'wallet-negative': (u.wallet?.balance_credits ?? 0) < 0 }">{{ fmtWalletBalance(u.wallet) }}</span></td>
              <td><span class="mono" :class="{ 'wallet-negative': (u.org_wallet?.balance_credits ?? 0) < 0 }">{{ fmtWalletBalance(u.org_wallet) }}</span></td>
              <td>{{ u.email || '-' }}</td>
              <td><span class="badge" :class="u.role === 'super_admin' ? 'badge-purple' : 'badge-blue'">{{ roleLabel(u.role) }}</span></td>
              <td><span class="badge" :class="u.enabled ? 'badge-green' : 'badge-red'">{{ u.enabled ? $t('common.status.enabled') : $t('common.status.disabled') }}</span></td>
              <td class="mono">{{ fmtTime(u.last_login_at || '') }}</td>
              <td>
                <button class="btn btn-ghost btn-sm" @click="toggleUserEnabled(u)">
                  {{ u.enabled ? $t('common.status.disabled') : $t('common.status.enabled') }}
                </button>
                <button class="btn btn-ghost btn-sm" data-testid="tenant-user-change-role-btn" @click="openRoleDialog(u)">
                  {{ $t('tenants.detail.changeRoleBtn') }}
                </button>
              </td>
            </tr>
            <tr v-if="users.length === 0">
              <td colspan="11" style="text-align:center; padding:40px; color: var(--muted)">{{ $t('tenants.detail.users.emptyNoResult') }}</td>
            </tr>
          </tbody>
        </table>
      </div>

      <!-- Keys Tab -->
      <div v-if="activeTab === 'keys'" class="tab-content">
        <div v-if="keyAppFilter || keyOwnerFilter" class="stats-asof">
          <span v-if="keyAppFilter">{{ $t('tenants.detail.keys.filterApp', { v: keyAppFilter }) }}</span>
          <span v-if="keyOwnerFilter">{{ $t('tenants.detail.keys.filterOwner', { v: keyOwnerFilter }) }}</span>
          <button type="button" class="btn btn-ghost btn-sm" @click="keyAppFilter = ''; keyOwnerFilter = ''">{{ $t('tenants.detail.keys.clearFilter') }}</button>
        </div>
        <table class="table" style="width:100%">
          <thead>
            <tr><th>ID</th><th>{{ $t('tenants.detail.keys.colKeyPrefix') }}</th><th>{{ $t('tenants.detail.keys.colAlias') }}</th><th>{{ $t('common.terms.application') }}</th><th>{{ $t('common.terms.status') }}</th><th>{{ $t('common.terms.requestCount') }}</th><th>{{ $t('common.terms.fee') }}</th><th>{{ $t('tenants.detail.keys.colCreated') }}</th></tr>
          </thead>
          <tbody>
            <tr v-for="k in sortedVisibleKeys" :key="k.id" :class="{ 'highlight-row': highlightKeyId === k.id }">
              <td>{{ k.id }}</td>
              <td><code>{{ k.key_prefix }}</code></td>
              <td>{{ k.key_alias || '-' }}</td>
              <td><span class="badge badge-blue">{{ k.application_code || '-' }}</span></td>
              <td><span class="badge" :class="k.enabled ? 'badge-green' : 'badge-red'">{{ k.enabled ? $t('common.status.enabled') : $t('common.status.disabled') }}</span></td>
              <td>{{ fmtNum(k.total_requests) }}</td>
              <td>
                <span v-if="showCost">{{ fmtCost(k.total_cost_usd) }}</span>
                <span v-else>—</span>
              </td>
              <td class="mono">{{ fmtTime(k.created_at) }}</td>
            </tr>
            <tr v-if="visibleKeys.length === 0">
              <td colspan="8" style="text-align:center; padding:40px; color: var(--muted)">{{ $t('tenants.detail.keys.emptyNoResult') }}</td>
            </tr>
          </tbody>
        </table>
      </div>

      <!-- Model Policies Tab (Round 48, 2026-06-21) -->
      <div v-if="activeTab === 'model-policies'" class="tab-content">
        <TenantModelPolicyPanel :tenant-code="tenant.code" />
      </div>

      <!-- Stats Tab（2026-09-30 统计 UI 优化轮重做：KPI 8 卡 + 双趋势图 + 占比条分布） -->
      <div v-if="activeTab === 'stats'" class="tab-content">
        <div class="stats-toolbar">
          <label>{{ $t('common.terms.timeWindow') }}:</label>
          <div class="window-chips">
            <button
              v-for="d in [7, 30, 90, 365]"
              :key="d"
              class="chip"
              :class="{ active: statsDays === d }"
              type="button"
              @click="statsDays = d; loadStats()"
            >{{ $t('tenants.detail.stats.lastNDays', { n: d }) }}</button>
          </div>
          <span class="text-muted stats-asof">{{ $t('tenants.detail.stats.dataAsOf', { t: fmtTime(stats?.updated_at ?? stats?.window_end ?? '') }) }}</span>
        </div>

        <div v-if="stats" class="stat-cards stat-cards--kpi">
          <StatCard :label="$t('tenants.detail.stats.totalRequests')">
            <template #value>{{ fmtNum(stats.total_requests) }}</template>
            <template #sub>{{ $t('common.status.failed') }} <span style="color:var(--danger)">{{ fmtNum(statsFailTotal) }}</span>{{ $t('tenants.detail.stats.failedRate', { p: stats.total_requests > 0 ? ((statsFailTotal / stats.total_requests) * 100).toFixed(1) : '0.0' }) }}</template>
          </StatCard>
          <StatCard :label="$t('tenants.detail.stats.totalTokens')">
            <template #value>{{ fmtTokensCompact(stats.total_tokens) }}</template>
            <template #sub>{{ $t('tenants.detail.stats.tokenBreakdown', { input: fmtTokensCompact(stats.input_tokens), output: fmtTokensCompact(stats.output_tokens), cacheRead: fmtTokensCompact(stats.cache_read_tokens), cacheWrite: fmtTokensCompact(stats.cache_write_tokens) }) }}</template>
          </StatCard>
          <StatCard :label="$t('tenants.detail.stats.totalFee')" tone="success">
            <template #value>
              <span class="stat-value stat-value--fee">
                <FeeCostCell inline :credits="stats.total_credits" :cost-usd="stats.total_cost_usd" :show-cost="showCost" />
              </span>
            </template>
            <template #sub>{{ $t('tenants.detail.stats.credits', { n: fmtNum(stats.total_credits) }) }}<template v-if="showCost"> · {{ $t('tenants.detail.stats.costAmount', { v: fmtCost(stats.total_cost_usd) }) }}<template v-if="stats.cost_rows_outside_usd"> · {{ $t('tenants.detail.usdCoverage', { n: stats.cost_rows_outside_usd }) }}</template></template></template>
          </StatCard>
          <StatCard :label="$t('tenants.detail.stats.dailyAvgRequests')">
            <template #value>{{ fmtNum(statsDailyAvg) }}</template>
            <template #sub>
              <template v-if="statsDayDelta != null">{{ $t('tenants.detail.stats.vsPreviousDay', { v: formatDayDelta(statsDayDelta) }) }}</template>
              <template v-else>{{ $t('tenants.detail.stats.windowDays', { n: stats.days }) }}</template>
            </template>
          </StatCard>
          <StatCard :label="$t('tenants.detail.stats.uniqueKeys')">
            <template #value>{{ stats.unique_keys }}</template>
            <template #sub>{{ $t('tenants.detail.stats.uniqueKeysHint') }}</template>
          </StatCard>
          <StatCard :label="$t('tenants.detail.stats.uniqueModels')">
            <template #value>{{ stats.unique_models }}</template>
            <template #sub>{{ $t('tenants.detail.stats.uniqueModelsHint') }}</template>
          </StatCard>
          <StatCard :label="$t('tenants.detail.stats.uniqueApps')">
            <template #value>{{ stats.unique_apps }}</template>
            <template #sub>{{ $t('tenants.detail.stats.uniqueAppsHint') }}</template>
          </StatCard>
          <StatCard :label="$t('tenants.detail.stats.avgLatency')">
            <template #value>{{ fmtLatency(stats.avg_latency_ms) }}</template>
            <template #sub>{{ $t('tenants.detail.stats.avgLatencyHint') }}</template>
          </StatCard>
        </div>

        <div v-if="stats && statsHasDays" class="stats-trend-grid">
          <div class="stats-trend-card">
            <div class="stats-trend-title">{{ $t('tenants.detail.stats.trendRequestsTitle') }}</div>
            <div class="stats-trend-body"><canvas ref="statsReqCanvas" /></div>
          </div>
          <div class="stats-trend-card">
            <div class="stats-trend-title">{{ $t('tenants.detail.stats.trendTokensTitle') }}</div>
            <div class="stats-trend-body"><canvas ref="statsTokCanvas" /></div>
          </div>
        </div>

        <div v-if="stats" class="stats-tables">
          <div class="stats-tables-header">
            <h3>{{ $t('tenants.detail.stats.modelDistributionTitle') }}</h3>
            <span class="spacer"></span>
            <div class="window-chips">
              <button class="chip" :class="{ active: statsMetric === 'token' }" type="button" @click="statsMetric = 'token'">{{ $t('tenants.detail.stats.byToken') }}</button>
              <button class="chip" :class="{ active: statsMetric === 'credits' }" type="button" @click="statsMetric = 'credits'">{{ $t('tenants.detail.stats.byCredits') }}</button>
            </div>
          </div>
          <table class="table">
            <thead><tr><th>{{ $t('common.terms.model') }}</th><th class="text-right">{{ $t('common.terms.request') }}</th><th class="text-right">Token</th><th class="text-right">{{ $t('common.unit.credits') }}</th><th class="text-right">{{ $t('common.terms.fee') }}</th></tr></thead>
            <tbody>
              <tr v-for="m in statsModelSorted" :key="m.model">
                <td>
                  <BarCell :pct="statsModelMax > 0 ? (statsMetricValue(m) / statsModelMax) * 100 : 0">
                    <template #name>
                      <code>{{ m.model }}</code>
                      <span v-if="statsModelTotalReq > 0" class="cell-sub">{{ ((m.requests / statsModelTotalReq) * 100).toFixed(1) }}%</span>
                    </template>
                  </BarCell>
                </td>
                <td class="text-right">{{ fmtNum(m.requests) }}</td>
                <td class="text-right">{{ fmtTokensCompact(m.tokens) }}</td>
                <td class="text-right">{{ fmtNum(m.credits) }}</td>
                <td>
                  <FeeCostCell :credits="m.credits" :cost-usd="m.cost_usd" :show-cost="showCost" />
                </td>
              </tr>
              <tr v-if="statsModelSorted.length === 0"><td colspan="5" class="table-empty">{{ $t('tenants.detail.stats.emptyNoResult') }}</td></tr>
            </tbody>
          </table>

          <div class="stats-tables-header">
            <h3>{{ $t('tenants.detail.stats.appDistributionTitle') }}</h3>
            <span class="spacer"></span>
            <span class="text-muted" style="font-size:12px">{{ $t('tenants.detail.appDistributionHint') }}</span>
          </div>
          <table class="table">
            <thead><tr><th>{{ $t('common.terms.application') }}</th><th class="text-right">{{ $t('common.terms.request') }}</th><th class="text-right">Token</th><th class="text-right">{{ $t('common.unit.credits') }}</th><th class="text-right">{{ $t('common.terms.fee') }}</th></tr></thead>
            <tbody>
              <tr v-for="a in statsAppSorted" :key="a.application_code" class="stats-app-row" @click="openAppKeys(a.application_code)">
                <td>
                  <BarCell :pct="statsAppMax > 0 ? (statsMetricValue(a) / statsAppMax) * 100 : 0" tone="cyan">
                    <template #name><span class="badge badge-blue">{{ a.application_code || '—' }}</span></template>
                  </BarCell>
                </td>
                <td class="text-right">{{ fmtNum(a.requests) }}</td>
                <td class="text-right">{{ fmtTokensCompact(a.tokens) }}</td>
                <td class="text-right">{{ fmtNum(a.credits) }}</td>
                <td>
                  <FeeCostCell :credits="a.credits" :cost-usd="a.cost_usd" :show-cost="showCost" />
                </td>
              </tr>
              <tr v-if="statsAppSorted.length === 0"><td colspan="5" class="table-empty">{{ $t('tenants.detail.stats.emptyNoResult') }}</td></tr>
            </tbody>
          </table>
        </div>
      </div>

      <!-- Billing Audit Tab -->
      <div v-if="activeTab === 'billing'" class="tab-content">
        <div class="stats-toolbar billing-toolbar">
          <div class="filter-time-range">
            <label>{{ $t('common.terms.timeWindow') }}:</label>
            <KxDateRangePicker 
              :model-value="billingDateRange"
              :presets="billingPresets"
              :max-span-days="365"
              :presets-only="true"
              @apply="handleBillingRangeApply"
            />
          </div>
          <label for="billing-owner-user">{{ $t('common.terms.user') }}:</label>
          <input id="billing-owner-user" v-model="billingOwnerUser" class="billing-user-input" :placeholder="$t('tenants.detail.billing.ownerFilterPlaceholder')" @keyup.enter="loadBilling" />
          <button class="btn btn-primary btn-sm" :disabled="billingLoading" @click="loadBilling">{{ billingLoading ? $t('common.feedback.loading') : $t('common.terms.query') }}</button>
        </div>

        <div v-if="billing" class="stat-cards">
          <div class="stat-card"><div class="stat-label">{{ $t('tenants.detail.billing.statCombos') }}</div><div class="stat-value">{{ billing.rows.length }}</div></div>
          <div class="stat-card"><div class="stat-label">{{ $t('tenants.detail.billing.statCredits') }}</div><div class="stat-value">{{ fmtNum(billing.rows.reduce((sum, row) => sum + row.credits_charged, 0)) }}</div></div>
          <div class="stat-card"><div class="stat-label">{{ $t('tenants.detail.billing.statUpstreamCost') }}</div><div class="stat-value">{{ fmtCost(billingTotals.upstream) }}</div></div>
          <div class="stat-card"><div class="stat-label">{{ projectedBilling ? $t('tenants.detail.estimatedRevenue') : $t('tenants.detail.billing.statRevenue') }}</div><div class="stat-value">{{ fmtCost(billingTotals.revenue) }}</div></div>
          <div class="stat-card"><div class="stat-label">{{ projectedBilling ? $t('tenants.detail.estimatedMargin') : $t('tenants.detail.billing.statMargin') }}</div><div class="stat-value" :class="{ 'negative-value': (billingTotals.margin ?? 0) < 0 }">{{ fmtCost(billingTotals.margin) }}</div></div>
          <div class="stat-card"><div class="stat-label">{{ $t('tenants.detail.billing.statCancelledBilled') }}</div><div class="stat-value">{{ fmtNum(billing.rows.reduce((sum, row) => sum + row.cancelled_billed_requests, 0)) }}</div></div>
        </div>
        <p v-if="projectedBilling" class="text-muted billing-note">{{ $t('tenants.detail.creditReferenceNotice') }}</p>
        <p v-if="billingTotals.missingCost" class="text-muted billing-note">{{ $t('tenants.detail.usdCoverage', { n: billingTotals.missingCost }) }}</p>
        <p v-if="billingTotals.missingCancellation" class="text-muted billing-note">{{ $t('tenants.detail.cancellationCoverage', { n: billingTotals.missingCancellation }) }}</p>

        <div class="billing-table-wrap">
          <table class="table billing-table">
            <thead><tr><th>{{ $t('common.terms.user') }}</th><th>{{ $t('common.terms.provider') }}</th><th>{{ $t('common.credentialFallback') }}</th><th>{{ $t('common.terms.model') }}</th><th>{{ $t('common.terms.request') }}</th><th>{{ $t('tenants.detail.billing.colTokenInOut') }}</th><th>{{ $t('tenants.detail.billing.colCacheReadWrite') }}</th><th>{{ $t('common.unit.credits') }}</th><th>{{ $t('common.terms.cost') }}</th><th>{{ projectedBilling ? $t('tenants.detail.estimatedRevenue') : $t('tenants.detail.billing.colRevenue') }}</th><th>{{ projectedBilling ? $t('tenants.detail.estimatedMarginRate') : $t('tenants.detail.billing.colMarginRate') }}</th><th>{{ $t('tenants.detail.billing.colCancelledBilled') }}</th></tr></thead>
            <tbody>
              <tr v-for="row in billing?.rows || []" :key="JSON.stringify([row.provider_id, row.credential_id, row.canonical_id, row.owner_user, row.model])">
                <td>{{ row.owner_user || $t('tenants.detail.billing.unlabeled') }}</td><td>{{ row.provider_name || $t('tenants.detail.billing.unlabeled') }}</td><td><code>{{ row.credential_label || row.credential_id || $t('tenants.detail.billing.unlabeled') }}</code></td><td><code>{{ row.model }}</code></td>
                <td>{{ fmtNum(row.requests) }}</td><td class="mono">{{ fmtNum(row.prompt_tokens) }} / {{ fmtNum(row.completion_tokens) }}</td><td class="mono">{{ fmtNum(row.cache_read_tokens) }} / {{ fmtNum(row.cache_write_tokens) }}</td><td class="mono">{{ fmtNum(row.credits_charged) }}</td>
                <td>{{ fmtCost(row.upstream_cost_usd) }}</td><td>{{ fmtCost(projectedBilling ? row.estimated_revenue_usd : row.tenant_revenue_usd) }}</td><td :class="{ 'negative-value': ((projectedBilling ? row.estimated_margin_rate : row.gross_margin_rate) ?? 0) < 0 }">{{ fmtRate(projectedBilling ? row.estimated_margin_rate : row.gross_margin_rate) }}</td>
                <td><span v-if="row.cancelled_billed_requests" class="badge badge-yellow">{{ row.cancelled_billed_requests }}</span><span v-else>—</span></td>
              </tr>
              <tr v-if="!billingLoading && (!billing || billing.rows.length === 0)"><td colspan="12" class="table-empty">{{ $t('tenants.detail.billing.emptyNoResult') }}</td></tr>
            </tbody>
          </table>
        </div>
      </div>

      <!-- Wallet Tab -->
      <div v-if="activeTab === 'wallet'" class="tab-content">
        <div v-if="maasWallet" class="stat-cards">
          <div class="stat-card">
            <div class="stat-label">{{ $t('tenants.account.walletQuotaRemaining') }}</div>
            <div class="stat-value">{{ fmtNum(maasWallet.quota_remaining) }}</div>
          </div>
          <div class="stat-card">
            <div class="stat-label">{{ $t('tenants.account.walletGrantedBalance') }}</div>
            <div class="stat-value">{{ fmtNum(maasWallet.granted_balance) }}</div>
          </div>
          <div class="stat-card">
            <div class="stat-label">{{ $t('tenants.account.walletPurchasedBalance') }}</div>
            <div class="stat-value">{{ fmtNum(maasWallet.purchased_balance) }}</div>
          </div>
          <div class="stat-card">
            <div class="stat-label">{{ $t('tenants.account.walletTotalAvailable') }}</div>
            <div class="stat-value">{{ fmtNum(maasWallet.total_available) }}</div>
          </div>
        </div>

        <div class="adjust-form">
          <h3>{{ $t('tenants.detail.wallet.grantTitle') }}</h3>
          <div class="adjust-row">
            <label>{{ $t('tenants.detail.wallet.grantAmountLabel') }}</label>
            <input v-model="grantAmount" type="number" min="1" :placeholder="$t('tenants.detail.wallet.grantAmountPlaceholder')" />
          </div>
          <div class="adjust-row">
            <label>{{ $t('common.terms.remark') }}</label>
            <input v-model="grantNote" type="text" :placeholder="$t('tenants.detail.wallet.grantReasonPlaceholder')" />
          </div>
          <button class="btn btn-primary btn-sm" :disabled="grantSaving" @click="submitGrant">
            {{ grantSaving ? $t('tenants.detail.wallet.grantSubmitting') : $t('tenants.detail.wallet.grantButton') }}
          </button>
        </div>

        <div class="adjust-form">
          <h3>{{ $t('tenants.detail.wallet.limitTitle') }}</h3>
          <div class="adjust-row">
            <label>{{ $t('tenants.detail.wallet.limitLabel') }}</label>
            <input v-if="!tenantUnlimited" v-model="tenantLimitInput" type="number" step="1" />
            <label>
              <input type="checkbox" v-model="tenantUnlimited" />
              {{ $t('tenants.detail.wallet.limitUnlimited') }}
            </label>
          </div>
          <div class="adjust-row">
            <label>{{ $t('tenants.detail.wallet.limitPolicyLabel') }}</label>
            <select v-model="tenantPolicyInput">
              <option value="warn">warn</option>
              <option value="block">block</option>
            </select>
          </div>
          <button class="btn btn-primary btn-sm" :disabled="tenantWalletSaving" @click="saveTenantWallet">
            {{ tenantWalletSaving ? $t('tenants.detail.wallet.adjustSubmitting') : $t('orgs.detail.save') }}
          </button>
          <span v-if="tenantWalletMsg" class="wallet-msg">{{ tenantWalletMsg }}</span>
        </div>

        <div class="adjust-form">
          <h3>{{ $t('tenants.detail.wallet.adjustTitle') }}</h3>
          <div class="adjust-row">
            <label>{{ $t('tenants.detail.wallet.adjustAmountLabel') }}</label>
            <input v-model="adjustAmount" type="number" :placeholder="$t('tenants.detail.wallet.adjustAmountPlaceholder')" />
          </div>
          <div class="adjust-row">
            <label>{{ $t('common.terms.remark') }}</label>
            <input v-model="adjustNote" type="text" :placeholder="$t('tenants.detail.wallet.adjustReasonPlaceholder')" />
          </div>
          <button class="btn btn-primary btn-sm" :disabled="adjustSaving" @click="submitAdjust">
            {{ adjustSaving ? $t('tenants.detail.wallet.adjustSubmitting') : $t('tenants.detail.wallet.adjustButton') }}
          </button>
        </div>
      </div>

      <!-- Orders Tab -->
      <div v-if="activeTab === 'orders'" class="tab-content">
        <table class="table" style="width:100%">
          <thead>
            <tr>
              <th>{{ $t('tenants.detail.orders.orderIdCol') }}</th>
              <th>{{ $t('common.terms.type') }}</th>
              <th>{{ $t('tenants.detail.orders.amountCol') }}</th>
              <th>{{ $t('common.unit.credits') }}</th>
              <th>{{ $t('common.terms.status') }}</th>
              <th>{{ $t('common.time') }}</th>
              <th>{{ $t('common.actions') }}</th>
            </tr>
          </thead>
          <tbody>
            <tr v-for="o in maasOrders" :key="o.id">
              <td class="mono">{{ o.order_no }}</td>
              <td>{{ o.order_type === 'subscribe' ? $t('tenants.detail.orders.typeSubscribe') : $t('tenants.detail.orders.typeTopup') }}</td>
              <td>¥{{ fmtPrice(o.amount_cents) }}</td>
              <td>{{ fmtNum(o.credits) }}</td>
              <td>{{ orderStatusLabel(o.status) }}</td>
              <td class="mono">{{ fmtTime(o.created_at) }}</td>
              <td>
                <button
                  v-if="o.status === 'pending'"
                  class="btn btn-ghost btn-sm"
                  :disabled="confirmSaving === o.id"
                  @click="confirmOrder(o.id)"
                >
                  {{ confirmSaving === o.id ? $t('tenants.detail.orders.confirmingPayment') : $t('tenants.detail.orders.confirmPayment') }}
                </button>
                <span v-else>—</span>
              </td>
            </tr>
            <tr v-if="maasOrders.length === 0">
              <td colspan="7" style="text-align:center; padding:40px; color: var(--muted)">{{ $t('tenants.detail.orders.emptyNoResult') }}</td>
            </tr>
          </tbody>
        </table>
      </div>

      <!-- Ledger Tab -->
      <div v-if="activeTab === 'ledger'" class="tab-content">
 <table class="table" style="width:100%">
   <thead>
     <tr>
<th>{{ $t('common.time') }}</th>
       <th>{{ $t('common.terms.type') }}</th>
       <th>{{ $t('tenants.detail.ledger.poolCol') }}</th>
       <th style="text-align:right">{{ $t('tenants.detail.ledger.changeCol') }}</th>
<th style="text-align:right">{{ $t('tenants.detail.ledger.balanceCol') }}</th>
       <th>{{ $t('tenants.detail.ledger.referenceCol') }}</th>
       <th>{{ $t('common.terms.remark') }}</th>
     </tr>
          </thead>
          <tbody>
     <tr v-for="e in maasLedger" :key="e.id">
       <td class="mono">{{ fmtTime(e.created_at) }}</td>
       <td>{{ ledgerTypeLabel(e.entry_type) }}</td>
       <td>{{ poolLabel(e.pool) }}</td>
       <td class="mono" style="text-align:right">{{ fmtCredits(e.amount) }}</td>
       <td class="mono" style="text-align:right">{{ fmtNum(e.balance_after) }}</td>
       <td class="mono">{{ e.ref_type || '—' }} {{ e.ref_id || '' }}</td>
       <td>{{ e.note || '—' }}</td>
     </tr>
            <tr v-if="maasLedger.length === 0">
       <td colspan="7" style="text-align:center; padding:40px; color: var(--muted)">{{ $t('tenants.detail.ledger.emptyNoResult') }}</td>
     </tr>
   </tbody>
        </table>
      </div>

      <!-- Organizations & Users Quota Tab -->
      <div v-if="activeTab === 'org-quotas'" class="tab-content">
        <UsageStatsCard :stats="usageStats" :loading="usageStatsLoading" />
 <div v-if="quotaLoading" class="loading" style="padding: 40px; text-align: center;">{{ $t('tenants.detail.orgQuota.loading') }}</div>
        <div v-else-if="quotaSummary">
   <!-- Tenant-level quota summary -->
   <div class="stat-cards">
     <div class="stat-card">
       <div class="stat-label">{{ $t('tenants.detail.orgQuota.tenantBalance') }}</div>
<div class="stat-value">{{ fmtNum(quotaSummary.tenant_balance) }}</div>
       <div v-if="quotaSummary.tenant_limit" style="font-size: 0.85rem; color: var(--muted); margin-top: 4px;">{{ $t('tenants.detail.orgQuota.tenantLimit', { amount: fmtNum(quotaSummary.tenant_limit) }) }}</div>
     </div>
     <div class="stat-card">
       <div class="stat-label">{{ $t('tenants.detail.orgQuota.orgCount') }}</div>
       <div class="stat-value">{{ quotaSummary.organizations.length }}</div>
     </div>
     <div class="stat-card">
<div class="stat-label">{{ $t('tenants.detail.orgQuota.userCount') }}</div>
       <div class="stat-value">{{ quotaSummary.users.length }}</div>
     </div>
     <div class="stat-card">
       <div class="stat-label">{{ $t('tenants.detail.orgQuota.updatedAt') }}</div>
       <div class="stat-value" style="font-size: 0.9rem; font-family: monospace;">{{ fmtTime(quotaSummary.timestamp) }}</div>
     </div>
          </div>

   <!-- Organizations table -->
   <div style="margin-top: 32px;">
            <h3 style="margin-bottom: 16px;">{{ $t('tenants.detail.orgQuota.orgDistributionTitle') }}</h3>
     <table class="table" style="width:100%">
       <thead>
         <tr>
    <th>{{ $t('tenants.detail.orgQuota.colOrgName') }}</th>
    <th style="text-align:right">{{ $t('tenants.detail.orgQuota.colBalance') }}</th>
    <th style="text-align:right">{{ $t('tenants.detail.orgQuota.colLimit') }}</th>
    <th style="text-align:right">{{ $t('tenants.detail.orgQuota.colUtilization') }}</th>
    <th>{{ $t('tenants.detail.orgQuota.colStatus') }}</th>
         </tr>
       </thead>
<tbody>
         <tr v-for="org in quotaSummary.organizations" :key="org.org_id">
    <td>
      <router-link
        :to="{ path: `/orgs/${org.org_id}/users`, query: { org: org.org_name } }"
        style="color: var(--primary); text-decoration: none; cursor: pointer;"
      >
        {{ org.org_name }}
      </router-link>
           </td>
    <td class="mono" style="text-align:right">{{ fmtNum(org.balance_credits) }}</td>
    <td class="mono" style="text-align:right">{{ org.limit_credits !== undefined ? fmtNum(org.limit_credits) : $t('tenants.detail.orgQuota.unlimited') }}</td>
           <td class="mono" style="text-align:right">{{ org.utilization !== undefined ? org.utilization.toFixed(1) : '—' }}%</td>
    <td>
      <span 
 v-if="org.balance_credits < 0"
 style="color: var(--danger); font-weight: 500;">
        {{ $t('tenants.detail.orgQuota.statusOverLimit') }}
      </span>
      <span 
 v-else-if="org.balance_credits < (org.limit_credits ?? 1000000) * 0.2"
        style="color: var(--warning-dark); font-weight: 500;">
        {{ $t('tenants.detail.orgQuota.statusNearLimit') }}
      </span>
      <span 
        v-else
 style="color: var(--success-dark); font-weight: 500;">
        {{ $t('tenants.detail.orgQuota.statusNormal') }}
      </span>
    </td>
         </tr>
  <tr v-if="quotaSummary.organizations.length === 0">
    <td colspan="5" style="text-align:center; padding:40px; color: var(--muted);">{{ $t('tenants.detail.orgQuota.emptyOrgs') }}</td>
  </tr>
       </tbody>
     </table>
   </div>

   <!-- Users table (sample) -->
   <div style="margin-top: 32px;">
     <h3 style="margin-bottom: 16px;">{{ $t('tenants.detail.orgQuota.userDistributionTitle') }}</h3>
     <table class="table" style="width:100%">
<thead>
         <tr>
    <th>{{ $t('tenants.detail.orgQuota.colUsername') }}</th>
    <th style="text-align:right">{{ $t('tenants.detail.orgQuota.colBalance') }}</th>
    <th style="text-align:right">{{ $t('tenants.detail.orgQuota.colLimit') }}</th>
    <th style="text-align:right">{{ $t('tenants.detail.orgQuota.colUtilization') }}</th>
    <th>{{ $t('tenants.detail.orgQuota.colStatus') }}</th>
  </tr>
       </thead>
       <tbody>
  <tr v-for="(user, idx) in quotaSummary.users.slice(0, 20)" :key="user.user_id">
           <td class="mono">{{ user.username }}</td>
           <td class="mono" style="text-align:right">{{ fmtNum(user.balance_credits) }}</td>
           <td class="mono" style="text-align:right">{{ user.limit_credits !== undefined ? fmtNum(user.limit_credits) : $t('tenants.detail.orgQuota.unlimited') }}</td>
    <td class="mono" style="text-align:right">{{ user.utilization !== undefined ? user.utilization.toFixed(1) : '—' }}%</td>
    <td>
      <span 
        v-if="user.balance_credits < 0"
        style="color: var(--danger); font-weight: 500;">
        {{ $t('tenants.detail.orgQuota.statusOverLimit') }}
      </span>
      <span 
        v-else-if="user.balance_credits < (user.limit_credits ?? 1000000) * 0.2"
        style="color: var(--warning-dark); font-weight: 500;">
        {{ $t('tenants.detail.orgQuota.statusNearLimit') }}
      </span>
      <span 
        v-else
        style="color: var(--success-dark); font-weight: 500;">
        {{ $t('tenants.detail.orgQuota.statusNormal') }}
      </span>
    </td>
  </tr>
         <tr v-if="quotaSummary.users.length === 0">
           <td colspan="5" style="text-align:center; padding:40px; color: var(--muted);">{{ $t('tenants.detail.orgQuota.emptyUsers') }}</td>
         </tr>
       </tbody>
            </table>
     <div v-if="quotaSummary.users.length > 20" style="margin-top: 12px; color: var(--muted); font-size: 0.9rem;">
       {{ $t('tenants.detail.orgQuota.userCountTruncated', { count: quotaSummary.users.length }) }}
     </div>
          </div>
 </div>
        <div v-else style="text-align: center; padding: 40px; color: var(--muted);">{{ $t('tenants.detail.orgQuota.emptyQuota') }}</div>
      </div>

      <!-- 组织管理 Tab（2026-12-23：租户页直接管理下一级组织） -->
      <div v-if="activeTab === 'orgs'" class="tab-content" data-testid="tenant-pane-orgs">
        <div class="orgs-header">
          <h3>{{ t('quotaUsage.tenant.orgsTitle') }}</h3>
          <RouterLink to="/orgs" class="btn btn-ghost btn-sm">{{ t('quotaUsage.tabs.orgs') }} →</RouterLink>
        </div>
        <div v-if="tenantOrgsError" class="alert alert-danger">{{ tenantOrgsError }}</div>
        <p v-if="tenantOrgMsg" class="ok-msg">{{ tenantOrgMsg }}</p>
        <form v-if="canManageTenant" class="org-create-form" @submit.prevent="submitCreateTenantOrg">
          <input v-model="newOrgCode" :placeholder="t('quotaUsage.tenant.orgCode')" data-testid="tenant-org-code" />
          <input v-model="newOrgName" :placeholder="t('quotaUsage.tenant.orgName')" data-testid="tenant-org-name" />
          <input v-model="newOrgDesc" :placeholder="t('quotaUsage.tenant.orgDesc')" data-testid="tenant-org-desc" />
          <button type="submit" class="btn btn-primary btn-sm" :disabled="creatingTenantOrg" data-testid="tenant-org-create">
            {{ creatingTenantOrg ? t('quotaUsage.saving') : t('quotaUsage.tenant.createOrg') }}
          </button>
        </form>
        <div v-if="tenantOrgsLoading" class="loading">{{ t('quotaUsage.tenant.loadingOrgs') }}</div>
        <table v-else class="table" style="width:100%">
          <thead>
            <tr>
              <th>{{ t('quotaUsage.org.nameLabel') }}</th>
              <th>Code</th>
              <th>{{ t('quotaUsage.tabs.members') }}</th>
              <th>{{ $t('common.terms.status') }}</th>
              <th>{{ $t('common.actions') }}</th>
            </tr>
          </thead>
          <tbody>
            <tr v-for="o in tenantOrgs" :key="o.id" :data-testid="`tenant-org-row-${o.id}`">
              <td><strong>{{ o.name }}</strong></td>
              <td><code>{{ o.code }}</code></td>
              <td>{{ o.member_count ?? 0 }}</td>
              <td>
                <span class="badge" :class="o.enabled ? 'badge-green' : 'badge-red'">
                  {{ o.enabled ? $t('common.status.enabled') : $t('common.status.disabled') }}
                </span>
              </td>
              <td class="org-actions">
                <RouterLink :to="`/orgs/${o.id}`" class="btn btn-ghost btn-sm">{{ t('quotaUsage.tenant.viewOrg') }}</RouterLink>
                <button
                  v-if="canManageTenant"
                  class="btn btn-ghost btn-sm"
                  style="color: var(--danger)"
                  :disabled="deletingOrgId === o.id"
                  :data-testid="`tenant-org-delete-${o.id}`"
                  @click="removeTenantOrg(o)"
                >{{ t('quotaUsage.tenant.deleteOrg') }}</button>
              </td>
            </tr>
            <tr v-if="tenantOrgs.length === 0">
              <td colspan="5" style="text-align:center; padding:40px; color: var(--muted)">{{ t('quotaUsage.tenant.orgsEmpty') }}</td>
            </tr>
          </tbody>
        </table>
      </div>

      <!-- 额度与用量 Tab（统一面板：一次性钱包 + 周期性额度 + 用量查询） -->
      <div v-if="activeTab === 'quota'" class="tab-content" data-testid="tenant-pane-quota">
        <QuotaUsagePanel
          scope="tenant"
          :subject-key="tenantCode"
          :tenant-id="tenantCode"
          :can-manage="canManageTenant"
        />
      </div>
    </div>

    <TenantEditDialog v-if="showEdit && tenant" :tenant="tenant" @close="showEdit = false; loadTenant()" @updated="loadTenant" />
    
    <!-- Create User Dialog -->
    <el-dialog v-model="showCreateUser" :title="$t('tenants.detail.createUserTitle')" width="500px" style="max-height: 80vh; overflow-y: auto;">
      <el-form :model="newUser" label-width="100px">
        <el-form-item :label="$t('tenants.detail.usernameLabel')" required>
          <el-input v-model="newUser.username" :placeholder="$t('tenants.detail.usernamePlaceholder')" />
        </el-form-item>
        <el-form-item :label="$t('tenants.detail.passwordLabel')" required>
          <el-input v-model="newUser.password" type="password" :placeholder="$t('tenants.detail.passwordPlaceholder')" show-password />
        </el-form-item>
        <el-form-item :label="$t('tenants.detail.displayNameLabel')">
          <el-input v-model="newUser.display_name" :placeholder="$t('tenants.detail.displayNamePlaceholder')" />
        </el-form-item>
        <el-form-item :label="$t('tenants.detail.emailLabel')">
          <el-input v-model="newUser.email" type="email" :placeholder="$t('tenants.detail.emailPlaceholder')" />
        </el-form-item>
        <el-form-item :label="$t('tenants.detail.roleLabel')">
          <!-- role options are tenant-scoped: no super_admin outside the default tenant -->
          <el-select v-model="newUser.role" style="width: 100%" data-testid="tenant-create-user-role">
            <el-option v-for="r in roleOptions" :key="r" :label="roleLabel(r)" :value="r" />
          </el-select>
        </el-form-item>
      </el-form>
      <div v-if="error" style="color: var(--danger); margin-bottom: 16px;">{{ error }}</div>
      <template #footer>
        <span class="dialog-footer">
          <el-button @click="cancelCreateUser">{{ $t('tenants.detail.cancel') }}</el-button>
          <el-button type="primary" @click="submitCreateUser" :loading="createUserSaving">{{ $t('tenants.detail.create') }}</el-button>
        </span>
      </template>
    </el-dialog>
    <!-- Role Change Dialog（2026-11-26 角色治理轮） -->
    <el-dialog v-model="showRoleDialog" :title="$t('tenants.detail.changeRoleTitle')" width="480px" style="max-height: 80vh; overflow-y: auto;">
      <el-form :model="roleTarget ?? {}" label-width="100px">
        <el-form-item :label="$t('tenants.detail.currentRoleLabel')">
          <span>{{ roleTarget ? roleLabel(roleTarget.role) : '-' }}</span>
        </el-form-item>
        <el-form-item :label="$t('tenants.detail.roleLabel')">
          <el-select v-model="roleDraft" style="width: 100%" data-testid="tenant-user-role-select">
            <el-option v-for="r in roleOptions" :key="r" :label="roleLabel(r)" :value="r" />
          </el-select>
        </el-form-item>
      </el-form>
      <div v-if="error" style="color: var(--danger); margin-bottom: 16px;">{{ error }}</div>
      <template #footer>
        <span class="dialog-footer">
          <el-button @click="showRoleDialog = false">{{ $t('common.cancel') }}</el-button>
          <el-button type="primary" data-testid="tenant-user-role-save" @click="submitRoleChange" :loading="roleSaving">{{ $t('common.save') }}</el-button>
        </span>
      </template>
    </el-dialog>
  </div>
</template>

<style scoped>
.orgs-header { display:flex; align-items:center; justify-content:space-between; gap:8px; }
.org-create-form { display:flex; flex-wrap:wrap; gap:8px; align-items:center; }
.org-create-form input {
  padding: 6px 8px; border: 1px solid var(--border); border-radius: 6px;
  font-size: 13px; background: var(--bg); color: var(--text); min-width: 150px;
}
.org-actions { display:flex; gap:8px; flex-wrap:wrap; }
.ok-msg { font-size:12px; color:var(--success); }
.tenant-header {
  display: flex;
  align-items: center;
  gap: 16px;
  margin-bottom: 16px;
  padding: 16px;
  background: var(--card);
  border: 1px solid var(--border);
  border-radius: 8px;
}
.btn-back {
  padding: 4px 12px;
  background: transparent;
  border: 1px solid var(--border);
  border-radius: 4px;
  color: var(--text);
  cursor: pointer;
  font-size: 13px;
}
.btn-back:hover { background: color-mix(in srgb, var(--on-primary) 5%, transparent); }
.header-main { flex: 1; }
.header-main h1 {
  font-size: 24px;
  margin: 0 0 8px;
  display: flex;
  align-items: center;
  gap: 12px;
}
.header-meta {
  display: flex;
  gap: 16px;
  font-size: 12px;
  color: var(--muted);
  align-items: center;
}
.code-badge {
  background: var(--bg);
  padding: 2px 8px;
  border-radius: 4px;
  font-family: 'SF Mono', 'Fira Code', monospace;
}
.description {
  font-size: 13px;
  color: var(--text);
  margin: 8px 0 0;
}

.tabs {
  display: flex;
  border-bottom: 1px solid var(--border);
  margin-bottom: 16px;
}
.tabs button {
  padding: 8px 16px;
  background: transparent;
  border: none;
  color: var(--muted);
  cursor: pointer;
  font-size: 13px;
  border-bottom: 2px solid transparent;
}
.tabs button.active {
  color: var(--accent-h);
  border-bottom-color: var(--accent-h);
}

.tab-content {
  background: var(--card);
  border: 1px solid var(--border);
  border-radius: 8px;
  padding: 16px;
}

.stat-cards {
  display: grid;
  grid-template-columns: repeat(auto-fit, minmax(160px, 1fr));
  gap: 12px;
  margin-bottom: 16px;
}
.stat-card {
  background: var(--bg);
  border: 1px solid var(--border);
  border-radius: 8px;
  padding: 16px;
  text-align: center;
}
.stat-label { font-size: 12px; color: var(--muted); margin-bottom: 4px; }
.stat-value { font-size: 24px; font-weight: 600; color: var(--text); }
.stat-value--fee :deep(.fee-main) {
  font-size: inherit;
  font-weight: inherit;
}
.stat-value--fee :deep(.fee-cost-sub) {
  font-size: 12px;
  font-weight: 400;
}

.badge-purple { background: color-mix(in srgb, var(--accent) 15%, transparent); color: var(--accent-h); padding: 2px 8px; border-radius: 8px; font-size: 11px; }
.badge-blue { background: var(--info-bg); color: var(--accent-h); padding: 2px 8px; border-radius: 8px; font-size: 11px; }
.badge-red { background: var(--danger-bg); color: var(--danger-dark); padding: 2px 8px; border-radius: 8px; font-size: 11px; }
.badge-green { background: var(--success-bg); color: var(--success-dark); padding: 2px 8px; border-radius: 8px; font-size: 11px; }
.badge-yellow { background: var(--warning-bg); color: var(--warning-dark); padding: 2px 8px; border-radius: 8px; font-size: 11px; }
.badge-gray { background: var(--bg); color: var(--muted); padding: 2px 8px; border-radius: 8px; font-size: 11px; }
:global(html[data-theme='dark'] .badge-red) { color: var(--danger); }
:global(html[data-theme='dark'] .badge-green) { color: var(--success); }

.mono { font-family: 'SF Mono', 'Fira Code', monospace; font-size: 12px; }
.wallet-negative { color: var(--danger); font-weight: 600; }

.stats-toolbar {
  display: flex;
  align-items: center;
  gap: 8px;
  margin-bottom: 12px;
}
.stats-toolbar select {
  padding: 4px 8px;
  background: var(--bg);
  border: 1px solid var(--border);
  border-radius: 4px;
  color: var(--text);
  font-size: 13px;
}
.billing-toolbar { flex-wrap: wrap; }
.billing-user-input {
  min-width: 220px;
  padding: 4px 8px;
  background: var(--bg);
  border: 1px solid var(--border);
  border-radius: 4px;
  color: var(--text);
  font-size: 13px;
}
.billing-table-wrap { overflow-x: auto; }
.billing-table { min-width: 1100px; }
.billing-table th, .billing-table td { white-space: nowrap; }
.table-empty { text-align: center; padding: 40px; color: var(--muted); }
.negative-value { color: var(--danger); }
.stats-tables h3 { font-size: 14px; margin: 16px 0 8px; color: var(--muted); }
.adjust-form {
  margin-top: 16px;
  padding-top: 16px;
  border-top: 1px solid var(--border);
}
.adjust-form h3 { font-size: 14px; margin: 0 0 12px; color: var(--muted); }
.adjust-row {
  display: flex;
  align-items: center;
  gap: 12px;
  margin-bottom: 8px;
}
.adjust-row label {
  width: 80px;
  font-size: 13px;
  color: var(--muted);
  flex-shrink: 0;
}
.adjust-row input {
  flex: 1;
  padding: 4px 8px;
  background: var(--bg);
  border: 1px solid var(--border);
  border-radius: 4px;
  color: var(--text);
  font-size: 13px;
}
.loading { text-align: center; padding: 40px; color: var(--muted); }
.alert { padding: 8px 12px; border-radius: 4px; font-size: 13px; }
.alert-danger { background: var(--danger-bg); color: var(--danger); border: 1px solid var(--danger-bd); }

.maas-shortcuts {
  margin-top: 16px;
  padding-top: 16px;
  border-top: 1px solid var(--border);
}
.maas-shortcuts h3 {
  margin: 0 0 4px;
  font-size: 16px;
}
.maas-shortcuts-desc {
  margin: 0 0 12px;
  font-size: 12px;
  color: var(--muted);
}
.maas-shortcut-grid {
  display: grid;
  grid-template-columns: repeat(auto-fit, minmax(140px, 1fr));
  gap: 8px;
}
.maas-shortcut-card {
  display: flex;
  flex-direction: column;
  align-items: center;
  gap: 4px;
  padding: 12px 8px;
  background: var(--bg);
  border: 1px solid var(--border);
  border-radius: 8px;
  text-decoration: none;
  color: var(--text);
  cursor: pointer;
  font: inherit;
  transition: border-color .15s var(--kx-motion-ease-out), background .15s var(--kx-motion-ease-out);
}
.maas-shortcut-card:hover {
  border-color: var(--accent-h);
  background: color-mix(in srgb, var(--accent) 06%, transparent);
}
.maas-shortcut-card--tab {
  background: transparent;
}
.maas-shortcut-icon { font-size: 20px; }
.maas-shortcut-label { font-size: 12px; font-weight: 500; }

@media (max-width: 768px) {
  .billing-toolbar { align-items: stretch; }
  .billing-user-input { min-width: 0; flex: 1 1 100%; }
  .billing-toolbar .btn { width: 100%; }
}

/* ── 2026-09-30 统计 UI 优化轮：KPI 网格 / 时间窗 chips / 趋势图卡 ── */
.stat-cards--kpi {
  display: grid;
  grid-template-columns: repeat(auto-fit, minmax(200px, 1fr));
  gap: 12px;
}
.window-chips {
  display: inline-flex;
  gap: 4px;
}
.chip {
  border: 1px solid var(--border);
  background: transparent;
  color: var(--muted);
  border-radius: 999px;
  padding: 3px 12px;
  font-size: 12px;
  cursor: pointer;
}
.chip:hover {
  color: var(--accent);
  border-color: var(--accent);
}
.chip.active {
  background: var(--bg-subtle);
  border-color: var(--accent);
  color: var(--accent);
  font-weight: 600;
}
.stats-asof {
  font-size: 12px;
  margin-left: auto;
}
.stats-app-row { cursor: pointer; }
.stats-trend-grid {
  display: grid;
  grid-template-columns: 1fr 1fr;
  gap: 12px;
  margin: 12px 0 4px;
}
@media (max-width: 1024px) {
  .stats-trend-grid { grid-template-columns: 1fr; }
}
.stats-trend-card {
  background: var(--card);
  border: 1px solid var(--border);
  border-radius: 8px;
  padding: 12px;
}
.stats-trend-title {
  font-weight: 600;
  font-size: 14px;
  margin-bottom: 8px;
}
.stats-trend-body {
  height: 240px;
  position: relative;
}
.stats-trend-body canvas {
  width: 100% !important;
  height: 100% !important;
}
.stats-tables-header {
  display: flex;
  align-items: center;
  gap: 8px;
  margin: 16px 0 8px;
  flex-wrap: wrap;
}
.stats-tables-header .spacer { flex: 1; }
.cell-sub {
  font-size: 11px;
  color: var(--muted);
}

/* ── 2026-10-27 第 17 增量（AI 痕迹门 V3）：图标尺寸 ──
   element-plus 图标是裸 <svg viewBox="0 0 1024 1024">，**不带 width/height**
   ⇒ 浏览器按包含块宽度渲染（会撑爆布局）⇒ 必须显式定尺寸。
   尺寸沿用原字形的 font-size 观感（字形墨迹 ≈ 0.7em）。 */
.maas-shortcut-icon > svg { width: 18px; height: 18px; }

/* ── 2026-11-17 用户详情抽屉高频密钥点击高亮 ── */
.highlight-row {
  background-color: color-mix(in srgb, var(--accent) 15%, transparent);
  animation: highlight-fade 3s ease-out;
}
@keyframes highlight-fade {
  0% { background-color: color-mix(in srgb, var(--accent) 25%, transparent); }
  100% { background-color: transparent; }
}

/* ── 2026-11-19 时间选择器统一布局 ── */
.filter-time-range {
  display: flex;
  align-items: center;
  gap: 8px;
}

.filter-time-range label {
  margin: 0;
  font-size: 13px;
  color: var(--text-muted);
  white-space: nowrap;
}
</style>
