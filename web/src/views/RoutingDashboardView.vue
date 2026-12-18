<script setup lang="ts">
import { useI18n } from 'vue-i18n'
import { surfaceError } from '../i18n/errorSurface'
import { formatDateTime, formatTimeOnly } from '../utils/datetime'
import { ref, computed, onMounted, onUnmounted, watch } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import {
  getAutoRouteIndex, getAutoRouteDecisions, getAutoRouteAudit,
  getCustomerCost, getModelCost, refreshAutoRouteIndex, simulateAutoRoute,
  getAnalyticsMatrix, getAnalyticsFlow, getAnalyticsFunnel, getDecisionReplay,
  DEFAULT_PROFILE_WEIGHTS, TASK_TAGS,
  SPECIFIED_MODEL_TASK_KEY, SPECIFIED_MODEL_DISPLAY_LABEL,
  type AutoRouteIndexEntry, type AutoRouteDecision, type AutoRouteAudit,
  type CustomerCostRow, type ModelCostRow, type ProfileWeights,
  type AnalyticsMatrix, type AnalyticsFlow, type AnalyticsMetric, type AnalyticsWindow, type AnalyticsRange,
  type AnalyticsRowDim, type AnalyticsFunnelStage, type DecisionReplayResponse,
} from '../api-autoroute'
import { useL1TaskTypes } from '../composables/useL1TaskTypes'
import { getWorkTypeStats, type WorkTypeSyncMeta } from '../api-work-types'
import {
  getPolicy, patchPolicy, getScoringWeights, updateScoringWeights,
  resolveRouting, reorderCandidateBindings, patchCandidateBinding,
  type RoutingPolicy, type ScoringWeights, type RoutingResolveResponse,
  type RoutingCandidate, type CandidateBindingReorderItem,
} from '../api'
import SixDimScoreBar from '../components/SixDimScoreBar.vue'
import ModelPicker from '../components/ModelPicker.vue'
import AnalyticsKpiBar from '../components/analytics/AnalyticsKpiBar.vue'
import KxDateRangePicker from '../components/ui/KxDateRangePicker.vue'
import { useRangeDays } from '../composables/useSpanDaysRange'
import HeatmapMatrix from '../components/analytics/HeatmapMatrix.vue'
import RouteFlowSankey from '../components/analytics/RouteFlowSankey.vue'
import { computeSankeyCardHeight, SANKEY_DOM_LEGEND_H, SANKEY_SECTION_HEAD_H } from '../components/analytics/sankeyLayout'
import ModelTaskIndexPanel from '../components/analytics/ModelTaskIndexPanel.vue'
import DecisionDetail from '../components/analytics/DecisionDetail.vue'
import CredentialFunnel from '../components/analytics/CredentialFunnel.vue'
import SmartRoutingConfigPanel from '../components/routing/SmartRoutingConfigPanel.vue'
import SmartRoutingConfigDrawer from '../components/routing/SmartRoutingConfigDrawer.vue'
import NodeDetailDrawer from '../components/NodeDetailDrawer.vue'
import { nodesRef, type LiveNodeStatus } from '../composables/liveStreamStore'
import { useCredentialLabels } from '../composables/useCredentialLabels'
import { isSuperAdmin } from '../store'
import { ApiError } from '../api/_core'
import { assignSpacedPriorities } from '../utils/queueNodeCards'
// 2026-09-13 P3：弹层收敛到 ui/AppModal（方案 §4.5.7）
import AppModal from '../components/ui/AppModal.vue'
import { CaretBottom, CaretRight, Check, Close, Rank, Refresh, StarFilled } from '@element-plus/icons-vue'

const { t } = useI18n()


const RESOLVE_LOG_KEY = 'llmgw_resolve_log'
const RESOLVE_LOG_MAX = 50

interface ResolveLogEntry {
  ts: string
  model: string
  profile: string
  path: string
  routable: number
  total: number
  top_cred: number | null
}

const route = useRoute()
const router = useRouter()
// ★ 2026-11-27 非管理员菜单轮：默认 tab 按角色分流 —— analytics tab 背后的
// matrix/flow 端点是 superAdmin 档（admin/handler.go:1820 传 h.superAdmin wrap）
// ⇒ 非管理员默认落 overview（路由全景只读面板）；URL 显式带 tab 时仍尊重
// 深链（非 super 打开 analytics 会 403 降级为空面板，属登记过的 owner 决策项）。
const superAdmin = isSuperAdmin()
const activeTab = ref<'analytics' | 'overview' | 'policy' | 'live' | 'resolve' | 'smart'>(superAdmin ? 'analytics' : 'overview')

/** Map the synthetic __specified__ task key to its display label. */
function displayTaskKey(key: string): string {
  return key === SPECIFIED_MODEL_TASK_KEY ? SPECIFIED_MODEL_DISPLAY_LABEL : key
}

function tabFromQuery(q: unknown): typeof activeTab.value | null {
  if (q === 'analytics' || q === 'resolve' || q === 'overview' || q === 'policy' || q === 'live' || q === 'smart') return q
  return null
}

// ── Overview ──────────────────────────────────────────
const indexData = ref<AutoRouteIndexEntry[]>([])
const selectedTask = ref<string>('')
const selectedProfile = ref<'smart' | 'speed_first' | 'cost_first'>('smart')
const expandedModel = ref<string>('')
const indexLoading = ref(false)
const layer2Cache = ref<Record<string, RoutingResolveResponse | null>>({})
const layer2Loading = ref<string>('')
const showSmartConfigDrawer = ref(false)

const audit = ref<AutoRouteAudit>({
  total_auto_requests: 0, success_rate: 0,
  task_distribution: {}, profile_distribution: {}, top_chosen_models: [],
})

// ── Analytics (Phase 2a) ─────────────────────────────
// 2026-11-19 时间范围统一轮：窗口从 24h/7d 两档 pills 升级为统一
// KxDateRangePicker（1..90 天档位 + 自定义区间，最大跨度 90 天）。
// 后端 parseAnalyticsWindow 接受 Nd(1..90)；7d 档位保留原标签以命中
// routing_analytics_7d 物化视图，其余窗口自动走基表。
const analyticsSpanDays = ref(7)
// ★ 2026-11-23 批判式审计轮：改用 useRangeDays（此前用 useSpanDaysRange，
//   把用户选的自定义区间压成「跨度天数」）。
//   后端 matrix/flow/funnel 现已支持真实区间 start/end ⇒ 前端压成 days
//   等于把能力扔掉：界面显示 2026-09-01~2026-09-10，数据却是「最近 10 天」。
const {
  presets: analyticsDayPresets,
  rangeValue: analyticsRange,
  customRange: analyticsCustomRange,
  applyRange: applyAnalyticsRange,
} = useRangeDays(analyticsSpanDays, [
  { days: 1, labelKey: 'common.dateRange.preset.today' },
  { days: 7, labelKey: 'common.dateRange.preset.last7d' },
  { days: 30, labelKey: 'common.dateRange.preset.last30d' },
  { days: 90, labelKey: 'dashboard.range.last90d' },
])
const analyticsWindow = computed<AnalyticsWindow>(() => `${analyticsSpanDays.value}d` as AnalyticsWindow)
// ★ 三个分析端点（matrix/flow/funnel）必须**同一窗口** ⇒ 自定义区间统一透传。
const analyticsRangeParams = computed<AnalyticsRange>(() =>
  analyticsCustomRange.value
    ? { start: analyticsCustomRange.value.start, end: analyticsCustomRange.value.end }
    : { window: analyticsWindow.value },
)
const analyticsMetric = ref<AnalyticsMetric>('count')
const analyticsRowDim = ref<AnalyticsRowDim>('task_type')
const matrixData = ref<AnalyticsMatrix | null>(null)
const flowData = ref<AnalyticsFlow | null>(null)
const analyticsLoading = ref(false)

/** card-toolbar chrome (padding + border) above heatmap body. */
const HEATMAP_CARD_CHROME = 42

const heatmapContentHeight = computed(() => {
  const rows = matrixData.value?.rows?.length || 0
  return Math.max(rows ? (rows + 1) * 22 + 40 : 200, 400)
})

const sankeyCardHeight = computed(() =>
  Math.max(computeSankeyCardHeight(flowData.value), 400),
)

const heatmapCardHeight = computed(() => heatmapContentHeight.value + HEATMAP_CARD_CHROME)

const heatmapBodyMinHeight = computed(() =>
  Math.max(0, heatmapContentHeight.value),
)

const sankeySvgMinHeight = computed(() =>
  Math.max(0, sankeyCardHeight.value - SANKEY_SECTION_HEAD_H - SANKEY_DOM_LEGEND_H),
)

const cellDecisions = ref<AutoRouteDecision[]>([])
const cellModalOpen = ref(false)
const cellPopup = ref<{ row: string; col: string; value: number } | null>(null)
const cellLoading = ref(false)
const selectedHeatmapTask = ref('')
const selectedHeatmapModel = ref('')
const showModelTaskIndex = ref(true)
const funnelStages = ref<AnalyticsFunnelStage[]>([])
const funnelLoading = ref(false)
const funnelApproximate = ref(false)
const funnelDataSource = ref<'exact' | 'approximate' | 'mixed' | undefined>()
const funnelSampleN = ref(0)
const funnelConfidence = ref<'high' | 'medium' | 'low' | undefined>()
const funnelConfidenceHint = ref('')
const wtSyncMeta = ref<WorkTypeSyncMeta | null>(null)
const decisionReplayCache = ref<Record<string, DecisionReplayResponse | null>>({})
const decisionReplayLoading = ref('')
const modalDecisionId = ref('')

const analyticsEmpty = computed(() =>
  !analyticsLoading.value &&
  audit.value.total_auto_requests === 0 &&
  (!matrixData.value || matrixData.value.rows.length === 0)
)

async function loadAnalytics() {
  analyticsLoading.value = true
  try {
    const [matrix, flow] = await Promise.all([
      getAnalyticsMatrix(analyticsRangeParams.value, analyticsMetric.value, analyticsRowDim.value),
      getAnalyticsFlow(analyticsRangeParams.value),
    ])
    matrixData.value = matrix
    flowData.value = flow
  } catch (e) {
    console.error('loadAnalytics', e)
  } finally {
    analyticsLoading.value = false
  }
}

async function onMatrixCellClick(row: string, col: string, value: number) {
  // 2026-06-22 axis swap: row is the model, col is the task (or
  // work_type). The cell popup stores them as (model, task) so the
  // modal title and downstream filters map cleanly to the user's
  // mental model: "what did model X do on task Y?".
  cellPopup.value = { row, col, value }
  selectedHeatmapModel.value = row
  selectedHeatmapTask.value = analyticsRowDim.value === 'task_type' ? col : ''
  cellModalOpen.value = true
  cellLoading.value = true
  cellDecisions.value = []
  modalDecisionId.value = ''
  funnelStages.value = []
  try {
    const isSpecified = col === SPECIFIED_MODEL_TASK_KEY
    // For the synthetic __specified__ column, request_logs.task_type
    // is NULL — we cannot pass a task filter; the model row alone
    // narrows the result set for the decisions modal.
    const taskArg = isSpecified ? undefined : (analyticsRowDim.value === 'task_type' ? col : undefined)
    const workTypeArg = analyticsRowDim.value === 'work_type' ? col : undefined
    cellDecisions.value = await getAutoRouteDecisions(
      10,
      taskArg,
      undefined,
      row,
      workTypeArg,
    )
    await loadFunnel(row)
  } catch (e) {
    console.error('onMatrixCellClick', e)
  } finally {
    cellLoading.value = false
  }
}

async function loadFunnel(model: string) {
  if (!model) {
    funnelStages.value = []
    return
  }
  funnelLoading.value = true
  try {
    const res = await getAnalyticsFunnel(model, analyticsRangeParams.value)
    funnelStages.value = res.stages
    funnelApproximate.value = res.meta?.approximate ?? false
    funnelDataSource.value = res.meta?.data_source
    funnelSampleN.value = res.meta?.sample_n ?? res.requests ?? 0
    funnelConfidence.value = res.meta?.confidence
    funnelConfidenceHint.value = res.meta?.confidence_hint ?? ''
  } catch (e) {
    console.error('loadFunnel', e)
    funnelStages.value = []
  } finally {
    funnelLoading.value = false
  }
}

async function loadDecisionReplay(requestId: string) {
  if (!requestId || decisionReplayCache.value[requestId] !== undefined) return
  decisionReplayLoading.value = requestId
  try {
    decisionReplayCache.value[requestId] = await getDecisionReplay(requestId)
  } catch {
    decisionReplayCache.value[requestId] = null
  } finally {
    decisionReplayLoading.value = ''
  }
}

function onExpandDecision(requestId: string) {
  expandedDecision.value = expandedDecision.value === requestId ? '' : requestId
  if (expandedDecision.value) loadDecisionReplay(requestId)
}

function openDecisionModal(requestId: string) {
  modalDecisionId.value = requestId
  loadDecisionReplay(requestId)
}

function closeCellModal() {
  cellModalOpen.value = false
  cellPopup.value = null
  cellDecisions.value = []
  modalDecisionId.value = ''
  selectedHeatmapTask.value = ''
  selectedHeatmapModel.value = ''
  funnelStages.value = []
}

watch([analyticsSpanDays, analyticsMetric, analyticsRowDim], () => {
  if (activeTab.value === 'analytics') loadAnalytics()
})

const profileScoreKey = computed(() => {
  if (selectedProfile.value === 'speed_first') return 'score_speed_first' as const
  if (selectedProfile.value === 'cost_first') return 'score_cost_first' as const
  return 'score_smart' as const
})

const profileLabel = computed(() => {
  if (selectedProfile.value === 'speed_first') return 'Speed'
  if (selectedProfile.value === 'cost_first') return 'Cost'
  return 'Smart'
})

const sortedIndex = computed(() => {
  const key = profileScoreKey.value
  return [...indexData.value].sort((a, b) => (b[key] ?? 0) - (a[key] ?? 0))
})

async function loadIndex() {
  indexLoading.value = true
  try { indexData.value = await getAutoRouteIndex(30) }
  catch (e) { console.error('loadIndex', e) }
  finally { indexLoading.value = false }
}

async function loadLayer2(modelName: string) {
  const key = modelName
  if (layer2Cache.value[key] !== undefined) return
  layer2Loading.value = key
  try {
    layer2Cache.value[key] = await resolveRouting(modelName)
  } catch {
    layer2Cache.value[key] = null
  } finally {
    layer2Loading.value = ''
  }
}

function toggleModel(m: AutoRouteIndexEntry) {
  const id = m.credential_id + ':' + m.raw_model
  if (expandedModel.value === id) {
    expandedModel.value = ''
    return
  }
  expandedModel.value = id
  loadLayer2(m.canonical_name || m.raw_model)
}

function scoreOf(m: AutoRouteIndexEntry): number {
  return m[profileScoreKey.value] ?? 0
}

// ── Policy ────────────────────────────────────────────
const policy = ref<RoutingPolicy | null>(null)
const policyDraft = ref<Partial<RoutingPolicy>>({})
const weights = ref<ScoringWeights>({ price: 10, session_load: 5, failure_penalty: 20, default_price_cny: 5, default_price_usd: 5 })
const weightsDraft = ref<ScoringWeights>({ ...weights.value })
const savingPolicy = ref(false)
const policyMsg = ref('')

const POLICY_FIELDS: { key: keyof RoutingPolicy; label: string; min?: number; max?: number; step?: number }[] = [
  { key: 'algorithm_version',         label: t('routing.algorithmVersion'), min: 1, max: 2, step: 1 },
  { key: 'retry_per_credential',      label: t('routing.retryPerCredential'), min: 0, max: 5, step: 1 },
  { key: 'tier_fallback_max',         label: t('routing.tierFallback'), min: 1, max: 20, step: 1 },
  { key: 'circuit_open_seconds',      label: t('routing.circuitOpen'), min: 1, max: 3600, step: 1 },
  { key: 'circuit_failure_threshold', label: t('routing.circuitThreshold'), min: 1, max: 50, step: 1 },
  { key: 'circuit_max_open_seconds',  label: t('routing.circuitMaxOpen'), min: 1, max: 86400, step: 1 },
]

async function loadPolicy() {
  try {
    const [p, w] = await Promise.all([getPolicy(), getScoringWeights()])
    policy.value = p
    policyDraft.value = { ...p }
    weights.value = w
    weightsDraft.value = { ...w }
  } catch (e) { console.error('loadPolicy', e) }
}

async function savePolicy() {
  savingPolicy.value = true
  policyMsg.value = ''
  try {
    const dirty: Partial<RoutingPolicy> = {}
    for (const f of POLICY_FIELDS) {
      if (policyDraft.value[f.key] !== policy.value![f.key]) (dirty as Record<string, unknown>)[f.key] = policyDraft.value[f.key]
    }
    if (Object.keys(dirty).length > 0) {
      policy.value = await patchPolicy(dirty)
      policyDraft.value = { ...policy.value }
    }
    policyMsg.value = t('routing.savedPolicy')
  } catch (e) { policyMsg.value = t('routing.dashboard.resolve.savePolicyFailedWithReason', { reason: String(e) }) }
  finally { savingPolicy.value = false }
}

async function saveWeights() {
  savingPolicy.value = true
  policyMsg.value = ''
  try {
    await updateScoringWeights(weightsDraft.value)
    weights.value = { ...weightsDraft.value }
    policyMsg.value = t('routing.savedWeights')
  } catch (e) { policyMsg.value = t('routing.dashboard.resolve.savePolicyFailedWithReason', { reason: String(e) }) }
  finally { savingPolicy.value = false }
}

const customerCost = ref<CustomerCostRow[]>([])
const modelCost = ref<ModelCostRow[]>([])

async function loadCosts() {
  try {
    const [customers, models] = await Promise.all([getCustomerCost(10), getModelCost(10)])
    customerCost.value = customers
    modelCost.value = models
  } catch (e) { console.error('loadCosts', e) }
}

// ── Live ──────────────────────────────────────────────
const decisions = ref<AutoRouteDecision[]>([])
const expandedDecision = ref<string>('')
const autoRefresh = ref(true)
let pollTimer: ReturnType<typeof setInterval> | null = null

const simPrompt = ref(t('routing.simulatorPromptDefault'))
const simProfile = ref('smart')
const simResult = ref<{ status: number; decision?: Record<string, unknown>; error?: string } | null>(null)
const simLoading = ref(false)

async function loadAudit() {
  try { audit.value = await getAutoRouteAudit() } catch (e) { console.error('loadAudit', e) }
}
async function loadDecisions() {
  try { decisions.value = await getAutoRouteDecisions(15) } catch (e) { console.error('loadDecisions', e) }
}

async function runSim() {
  simLoading.value = true
  simResult.value = null
  try { simResult.value = await simulateAutoRoute(simPrompt.value, simProfile.value) }
  finally { simLoading.value = false }
}

function startPoll() {
  stopPoll()
  pollTimer = setInterval(() => {
    loadAudit()
    loadDecisions()
    // 2026-08-13: silently re-resolve on the resolve tab so node-status changes
    // (auto-recovery flipping availability_state back to ready, a new circuit
    // open, or another admin's force_enable) appear without a manual re-pick.
    if (activeTab.value === 'resolve' && resolved.value && draggingCredentialId.value === null) refreshResolveSilent()
  }, 5000)
}
function stopPoll() {
  if (pollTimer) { clearInterval(pollTimer); pollTimer = null }
}

// ── Resolve (凭据路由) ─────────────────────────────────
const modelInput = ref('')
const clientProfile = ref('')
const resolution = ref<RoutingResolveResponse | null>(null)
const resolveCandidates = ref<RoutingCandidate[]>([])
const resolving = ref(false)
const resolveErr = ref('')
const resolved = ref(false)
const resolveLog = ref<ResolveLogEntry[]>([])
const draggingCredentialId = ref<number | null>(null)
const reorderSaving = ref(false)
const reorderErr = ref('')
// 2026-08-23: priority toggle per-candidate. Tracks which credential_id is
// mid-flight and the latest pending value so the row disables the toggle
// while PATCH is in flight, avoiding duplicate submissions.
const prioritySaving = ref<number | null>(null)
const priorityPendingValue = ref<Record<number, boolean>>({})
const priorityErr = ref('')
// 2026-08-19: opaque token echoed back to
// /api/routing/candidate-bindings/reorder. Backend refuses mixed-canonical
// reorders and stale revisions; the UI keeps both cases disabled.
const resolveReorderRevision = ref<string>('')
const resolveReorderCanonicalID = ref<number | null>(null)
const resolveReorderRawModel = ref<string | null>(null)
// 统一节点详情抽屉（明细 / 设置共用 NodeDetailDrawer）
const nodeDrawerOpen = ref(false)
const nodeDrawerNode = ref<LiveNodeStatus | null>(null)
const nodeDrawerModel = ref('')
const nodeDrawerTab = ref<'detail' | 'availability' | 'requests' | 'settings'>('availability')
const nodeDrawerSeed = ref<RoutingCandidate | null>(null)
function candidateToNode(c: RoutingCandidate): LiveNodeStatus {
  const live = nodesRef.value.find(n => n.credential_id === c.credential_id)
  if (live) return live
  return {
    credential_id: c.credential_id,
    provider_id: c.provider_id,
    provider_code: c.catalog_code || c.provider_name,
    circuit_state: c.circuit_state ?? undefined,
    availability_state: c.availability_state ?? undefined,
    quota_state: c.quota_state ?? undefined,
    health_status: c.availability_state === 'unreachable' ? 'unreachable' : undefined,
    manual_disabled: false,
    raw_models: c.model_name ? [c.model_name] : undefined,
  }
}

function openCandidateDetail(c: RoutingCandidate) {
  nodeDrawerSeed.value = c
  nodeDrawerNode.value = candidateToNode(c)
  nodeDrawerModel.value = c.model_name
  nodeDrawerTab.value = 'availability'
  nodeDrawerOpen.value = true
}
function openCandidateSettings(c: RoutingCandidate) {
  if (!superAdmin) return
  nodeDrawerSeed.value = c
  nodeDrawerNode.value = candidateToNode(c)
  nodeDrawerModel.value = c.model_name
  nodeDrawerTab.value = 'settings'
  nodeDrawerOpen.value = true
}
async function onCandidateSettingsApplied() {
  await doResolve()
  window.dispatchEvent(new CustomEvent('llm-gateway:models-updated'))
}

const resolveFunnelStages = computed<AnalyticsFunnelStage[]>(() => {
  if (!resolveCandidates.value.length) return []
  const total = resolveCandidates.value.length
  const routable = resolveCandidates.value.filter(c => c.routable).length
  return [
    { key: 'candidates', label: t('routing.candidates'), value: total, hint: t('routing.candidatesHint') },
    { key: 'routable', label: t('routing.routable'), value: routable, hint: t('routing.routableHint') },
    { key: 'success', label: t('routing.success'), value: routable > 0 ? 1 : 0, hint: t('routing.successHint') },
  ]
})

const filteredResolveCandidates = computed(() => resolveCandidates.value)
const resolveUnavailableCount = computed(() =>
  resolveCandidates.value.filter(c => !c.routable).length,
)
const canReorderResolve = computed(() =>
  superAdmin
  && !reorderSaving.value
  && (resolveReorderCanonicalID.value !== null || resolveReorderRawModel.value !== null)
  && Boolean(resolveReorderRevision.value),
)
function resolveReorderDisabledHint(): string {
  if (!superAdmin) return '仅超级管理员可以调整排序。'
  if (reorderSaving.value) return '正在保存排序调整。'
  if (!resolveReorderRevision.value) {
    return '尚未拿到后端修订版本（可能合并了多个原始模型），无法安全调整排序。'
  }
  return '拖动以调整排序'
}

function candidateBlockReason(c: RoutingCandidate): string {
  return c.block_reason || c.runtime_block_reason || 'unavailable'
}

// resolveStateBadge classifies a candidate into a richer availability state for
// the resolve table (2026-08-13). Previously the row showed only a binary
// green/red badge + a raw block_reason; now the badge reflects the actual
// availability_state / circuit_state / quota_state so operators can see at a
// glance WHY a node is unroutable (cooling vs auth_failed vs circuit-open).
function resolveStateBadge(c: RoutingCandidate): { label: string; cls: string } {
  if (c.routable) return { label: t('routing.routable'), cls: 'badge-green' }
  const av = c.availability_state
  if (av === 'suspended') return { label: '已挂起', cls: 'badge-red' }
  if (av === 'auth_failed') return { label: '鉴权失败', cls: 'badge-red' }
  if (av === 'unreachable') return { label: '不可达', cls: 'badge-red' }
  if (av === 'rate_limited') return { label: '限流', cls: 'badge-yellow' }
  if (av === 'cooling') return { label: '冷却中', cls: 'badge-yellow' }
  if (c.circuit_state === 'open') return { label: '熔断', cls: 'badge-red' }
  if (c.circuit_state === 'half_open') return { label: '半开探测', cls: 'badge-yellow' }
  if (c.quota_state && c.quota_state !== 'ok') return { label: '配额耗尽', cls: 'badge-yellow' }
  return { label: t('routing.unavailable'), cls: 'badge-red' }
}

// resolveStateHint returns a compact, human-readable cause line: the earliest
// recovery timestamp as a relative countdown plus the consecutive-failure count.
// Falls back to the raw block_reason when no structured signal is present.
function resolveStateHint(c: RoutingCandidate): string {
  const parts: string[] = []
  const recoverAt = c.availability_recover_at || c.cooling_until || c.quota_recover_at
  if (recoverAt) {
    const rel = fmtTimeUntil(recoverAt)
    if (rel) parts.push('恢复 ' + rel)
  }
  const fails = c.credential_consecutive_failures ?? c.consecutive_failures ?? 0
  if (fails > 0) parts.push(`连续失败 ${fails}`)
  if (parts.length === 0) parts.push(candidateBlockReason(c))
  return parts.join(' · ')
}

// isCandidatePrioritySaving — whether a row's priority toggle is in flight.
// Other rows see "false" so they stay interactive. Tested by the unit spec.
function isCandidatePrioritySaving(c: RoutingCandidate): boolean {
  return prioritySaving.value === c.credential_id
}

function candidatePriorityDisabled(c: RoutingCandidate): boolean {
  // Per-row lock during save, plus a global gate when another row is saving.
  if (!superAdmin) return true
  if (prioritySaving.value !== null) return true
  if (!c.model_name) return true
  return false
}

function onCandidateDragStart(c: RoutingCandidate, event: DragEvent) {
  if (!canReorderResolve.value) {
    event.preventDefault()
    return
  }
  draggingCredentialId.value = c.credential_id
  event.dataTransfer?.setData('text/plain', String(c.credential_id))
  if (event.dataTransfer) event.dataTransfer.effectAllowed = 'move'
}

function onCandidateDragOver(event: DragEvent) {
  if (!canReorderResolve.value || draggingCredentialId.value === null) return
  event.preventDefault()
  if (event.dataTransfer) event.dataTransfer.dropEffect = 'move'
}

async function onCandidateDrop(target: RoutingCandidate, event: DragEvent) {
  event.preventDefault()
  const sourceID = draggingCredentialId.value
  draggingCredentialId.value = null
  if (!superAdmin || sourceID === null || sourceID === target.credential_id || reorderSaving.value) return
  const expectedRevision = resolveReorderRevision.value
  const canonicalID = resolveReorderCanonicalID.value
  const rawModel = resolveReorderRawModel.value
  if (!expectedRevision || (canonicalID === null && rawModel === null)) {
    reorderErr.value = '该模型分组合并了多个规范模型或多个原始模型，无法安全调整优先级。'
    return
  }

  const previous = [...resolveCandidates.value]
  const sourceIndex = previous.findIndex(c => c.credential_id === sourceID)
  const targetIndex = previous.findIndex(c => c.credential_id === target.credential_id)
  if (sourceIndex < 0 || targetIndex < 0) return

  const next = [...previous]
  const [moved] = next.splice(sourceIndex, 1)
  next.splice(targetIndex, 0, moved)
  // Align with queue-perspective cards: spaced priorities (5,10,15…) so
  // resolve drag and dashboard drag share one assignment contract.
  let priorities: number[]
  try {
    priorities = assignSpacedPriorities(next.length)
  } catch (error) {
    reorderErr.value = surfaceError(error, { key: 'routing.dashboard.resolve.reorderFailed' })
    return
  }
  resolveCandidates.value = next.map((candidate, index) => ({
    ...candidate,
    rank: index + 1,
    manual_priority: priorities[index],
  }))
  // Candidates may use several raw_model_name aliases, but they all share
  // the one canonical scope carried by resolveReorderCanonicalID. Preserve
  // each candidate's raw name for audit context; the backend validates every
  // credential belongs to the canonical scope and applies the set atomically.
  const items: CandidateBindingReorderItem[] = next.map((candidate, index) => ({
    credential_id: candidate.credential_id,
    raw_model: candidate.model_name,
    manual_priority: priorities[index],
  }))
  reorderSaving.value = true
  reorderErr.value = ''
  try {
    await reorderCandidateBindings(items, {
      canonicalId: canonicalID ?? undefined,
      rawModel: rawModel ?? undefined,
      expectedRevision,
    })
    await doResolve()
  } catch (e: unknown) {
    resolveCandidates.value = previous
    const fallback = surfaceError(e, { key: 'routing.dashboard.resolve.sortSaveFailed' })
    if (e instanceof ApiError && e.status === 409) {
      reorderErr.value = '排序已过期，已重新查询，请重试。'
      void doResolve()
    } else {
      reorderErr.value = fallback
    }
  } finally {
    reorderSaving.value = false
  }
}

function onCandidateDragEnd() {
  draggingCredentialId.value = null
}

// 2026-08-23: persist priority toggle on a single candidate. PATCH
// /api/routing/candidate-binding/{cred_id}?raw_model=... body {priority: bool},
// then re-resolve so the badge reflects the fresh server value.
async function saveCandidatePriority(c: RoutingCandidate, value: boolean) {
  if (!superAdmin) return
  if (prioritySaving.value !== null) return
  const credId = c.credential_id
  const rawModel = c.model_name
  if (!rawModel) return
  const previous = resolveCandidates.value
  priorityPendingValue.value = { ...priorityPendingValue.value, [credId]: value }
  prioritySaving.value = credId
  priorityErr.value = ''
  // Optimistic update so the toggle feels instant.
  resolveCandidates.value = previous.map(row =>
    row.credential_id === credId ? { ...row, priority: value } : row,
  )
  try {
    await patchCandidateBinding(credId, rawModel, { priority: value })
    await doResolve()
  } catch (e: unknown) {
    // Roll back to server truth on error.
    resolveCandidates.value = previous
    const fallback = surfaceError(e, { key: 'common.feedback.saveFailed' })
    if (e instanceof ApiError && e.status === 403) {
      priorityErr.value = '仅超级管理员可以切换优先凭据。'
    } else {
      priorityErr.value = fallback
    }
  } finally {
    prioritySaving.value = null
    const next = { ...priorityPendingValue.value }
    delete next[credId]
    priorityPendingValue.value = next
  }
}

// 2026-10-03：原来 parse 失败只 `resolveLog.value = []`。
//
// ⚠️ 这一处不是「假话」那么简单，是**静默数据丢失**：
//   loadResolveLog 把损坏的 JSON 变成 []
//   → 用户下一次做一次解析，appendResolveLog → saveResolveLog
//   → localStorage.setItem(写入 [新的一条])
//   ⇒ 整段历史被一次普通操作抹掉，**没有任何提示**。
// 触发场景很普通：半截写入（另一个标签页正写）、旧 schema、浏览器扩展改动。
//
// 现在：先把原始载荷另存到 `<key>.corrupt`（只在还没有备份时），
// 再标记错误并让页面说明；写入照常进行，但原始数据已经不在被覆盖的位置上。
const RESOLVE_LOG_CORRUPT_KEY = 'llmgw_resolve_log.corrupt'
const resolveLogError = ref('')

function loadResolveLog() {
  try {
    const raw = localStorage.getItem(RESOLVE_LOG_KEY)
    resolveLog.value = raw ? JSON.parse(raw) : []
    resolveLogError.value = ''
  } catch (e) {
    let raw = ''
    try { raw = localStorage.getItem(RESOLVE_LOG_KEY) ?? '' } catch { /* 读不出来就算了 */ }
    if (raw && !localStorage.getItem(RESOLVE_LOG_CORRUPT_KEY)) {
      try {
        localStorage.setItem(RESOLVE_LOG_CORRUPT_KEY, raw)
      } catch (err) {
        // 配额满/隐私模式：备份失败也要讲出来，不能装作已备份
        console.error('Failed to back up corrupt resolve log:', err)
        resolveLogError.value = t('routing.dashboard.resolve.localLogFailed')
        resolveLog.value = []
        return
      }
    }
    console.error('Failed to parse resolve log:', e)
    resolveLog.value = []
    resolveLogError.value = raw
      ? '解析本地运行记录失败：原始内容已另存到 llmgw_resolve_log.corrupt，界面上的空列表不是「没有记录」'
      : '解析本地运行记录失败，界面上的空列表不是「没有记录」'
  }
}

function saveResolveLog() {
  localStorage.setItem(RESOLVE_LOG_KEY, JSON.stringify(resolveLog.value.slice(0, RESOLVE_LOG_MAX)))
}

function appendResolveLog(res: RoutingResolveResponse, profile: string) {
  const routable = res.candidates.filter(c => c.routable).length
  const top = res.candidates.find(c => c.routable)
  resolveLog.value.unshift({
    ts: new Date().toISOString(),
    model: res.client_model,
    profile,
    path: res.resolution_path,
    routable,
    total: res.candidates.length,
    top_cred: top?.credential_id ?? null,
  })
  resolveLog.value = resolveLog.value.slice(0, RESOLVE_LOG_MAX)
  saveResolveLog()
}

function clearResolveLog() {
  resolveLog.value = []
  localStorage.removeItem(RESOLVE_LOG_KEY)
}

async function onModelPicked(value: string | string[]) {
  const name = typeof value === 'string' ? value.trim() : ''
  if (!name) return
  modelInput.value = name
  await doResolve()
}

async function doResolve() {
  if (!modelInput.value.trim()) return
  resolving.value = true
  resolveErr.value = ''
  try {
    const profile = clientProfile.value.trim()
    const res = await resolveRouting(modelInput.value.trim(), profile || undefined, true)
    resolution.value = res
    resolveCandidates.value = res.candidates
    resolved.value = true
    const reorderScope = singleCanonicalRevision(res)
    resolveReorderRevision.value = reorderScope.revision
    resolveReorderCanonicalID.value = reorderScope.canonicalID
    resolveReorderRawModel.value = reorderScope.rawModel
    appendResolveLog(res, profile)
  } catch (e: unknown) {
    resolveErr.value = surfaceError(e, { key: 'routing.queryFailed' })
  } finally {
    resolving.value = false
  }
}

// refreshResolveSilent re-resolves without toggling the resolving spinner or
// appending to the log, so the auto-refresh poll updates node statuses in place
// without disrupting an admin who may be mid-interaction. On error the previous
// candidate list is kept (stale-but-better-than-empty).
async function refreshResolveSilent() {
  if (!modelInput.value.trim() || resolving.value) return
  try {
    const profile = clientProfile.value.trim()
    const res = await resolveRouting(modelInput.value.trim(), profile || undefined, true)
    resolution.value = res
    resolveCandidates.value = res.candidates
    const reorderScope = singleCanonicalRevision(res)
    resolveReorderRevision.value = reorderScope.revision
    resolveReorderCanonicalID.value = reorderScope.canonicalID
    resolveReorderRawModel.value = reorderScope.rawModel
  } catch {
    // swallow — keep stale list; next tick retries
  }
}

// singleCanonicalRevision returns the server's reorder revision only when
// every candidate shares the exact same canonical_id (canonical scope) or
// every candidate shares the exact same raw_model_name (legacy fallback for
// bindings whose provider rows have NULL canonical_id). Genuinely mixed
// canonical models or mixed raw_model names stay disabled.
function singleCanonicalRevision(res: RoutingResolveResponse): { revision: string; canonicalID: number | null; rawModel: string | null } {
  if (!res.reorder_revision || res.candidates.length === 0) {
    return { revision: '', canonicalID: null, rawModel: null }
  }
  const canonicalID = res.candidates[0].canonical_id
  if (canonicalID && res.reorder_canonical_id === canonicalID) {
    if (res.candidates.every(c => c.canonical_id === canonicalID)) {
      return { revision: res.reorder_revision, canonicalID, rawModel: null }
    }
  }
  const rawModel = res.candidates[0].model_name
  if (rawModel && res.reorder_raw_model === rawModel) {
    if (res.candidates.every(c => c.model_name === rawModel)) {
      return { revision: res.reorder_revision, canonicalID: null, rawModel }
    }
  }
  return { revision: '', canonicalID: null, rawModel: null }
}

function replayFromLog(entry: ResolveLogEntry) {
  modelInput.value = entry.model
  clientProfile.value = entry.profile
  doResolve()
}

watch(autoRefresh, (v) => { v ? startPoll() : stopPoll() })
watch(activeTab, (tab) => {
  if (tab === 'analytics') { loadAudit(); loadAnalytics() }
  if (tab === 'live') { loadAudit(); loadDecisions(); if (autoRefresh.value) startPoll() }
  else if (tab === 'resolve') { loadResolveLog(); if (autoRefresh.value) startPoll() }
  else stopPoll()
  if (tab === 'policy') { loadPolicy(); loadCosts() }
  if (route.query.tab !== tab) {
    router.replace({ query: { ...route.query, tab } })
  }
})
watch(() => route.query.tab, (q) => {
  const t = tabFromQuery(q)
  if (t && t !== activeTab.value) activeTab.value = t
}, { immediate: true })

// ── Helpers ───────────────────────────────────────────
function fmt(n: number | undefined, digits = 2): string {
  if (n === undefined || n === null || isNaN(n)) return '-'
  return n.toFixed(digits)
}
function fmtMs(ms: number | undefined): string {
  if (!ms || ms <= 0) return '-'
  return ms < 1000 ? `${Math.round(ms)}ms` : `${(ms / 1000).toFixed(1)}s`
}
function fmtCost(n: number | undefined): string {
  if (!n || n <= 0) return '$0'
  return '$' + n.toFixed(4)
}
// fmtTimeUntil renders an ISO timestamp as a short relative countdown for the
// resolve status hint (e.g. "2m", "1h", "已到点"). Returns '' for unparseable
// or past-elapsed timestamps with no near-future boundary.
function fmtTimeUntil(iso: string | null | undefined): string {
  if (!iso) return ''
  const ts = new Date(iso).getTime()
  if (!ts || isNaN(ts)) return ''
  const diffMs = ts - Date.now()
  if (diffMs <= 0) return '已到点'
  const mins = Math.round(diffMs / 60000)
  if (mins < 1) return '<1m'
  if (mins < 60) return `${mins}m`
  const hrs = Math.round(mins / 60)
  if (hrs < 24) return `${hrs}h`
  return `${Math.round(hrs / 24)}d`
}
function maxDimValue(w: ProfileWeights): number {
  return Math.max(w.Price, w.Speed, w.Stability, w.Match, w.Pressure, w.ContextFit, 1)
}
function distEntries(d: Record<string, number>): Array<[string, number]> {
  return Object.entries(d).sort((a, b) => b[1] - a[1])
}
function distMax(d: Record<string, number>): number {
  return Math.max(...Object.values(d), 1)
}
// L1 task types come from useL1TaskTypes composable (DB-backed; canonical 8
// seeded immediately, then live list replaces it after fetch).
const { l1TaskTypes, l1Label: taskLabel, refreshL1TaskTypes } = useL1TaskTypes()
// credentialDisplayName resolves credential id → human label; the composable
// keeps a Map<id,label> refreshed via loadCredentialLabels(), and falls back
// to "凭据 #ID" if the label is missing.
const { credentialDisplayName } = useCredentialLabels()

function asCredentialId(value: unknown): number | null {
  const n = Number(value)
  return Number.isSafeInteger(n) && n > 0 ? n : null
}

const L1_STEPS = computed(() => ['Prompt', '8类分类', t('routing.sixDimScore'), 'Profile', t('routing.chooseModel')])
const L2_STEPS = computed(() => [t('routing.modelParse'), t('routing.tierFallback'), '计费轮次', 'P2C得分', '执行/熔断'])

const heroChips = computed(() => {
  if (activeTab.value === 'analytics') {
    const topTask = distEntries(audit.value.task_distribution)[0]
    const topModel = audit.value.top_chosen_models[0]
    const chips = [
      { label: t('routing.auto'), value: String(audit.value.total_auto_requests) },
      { label: t('routing.successRate'), value: fmt(audit.value.success_rate * 100, 1) + '%' },
      { label: t('routing.topTask'), value: topTask?.[0] || '-' },
      { label: t('routing.topModel'), value: topModel?.model || '-' },
    ]
    if (wtSyncMeta.value) {
      chips.push({ label: t('routing.workTypes'), value: String(wtSyncMeta.value.enabled_count) })
      chips.push({ label: t('routing.mappings'), value: String(wtSyncMeta.value.route_count) })
      if (wtSyncMeta.value.last_synced_at) {
        const d = new Date(wtSyncMeta.value.last_synced_at)
        chips.push({ label: t('routing.accSync'), value: formatDateTime(d) })
      }
    }
    return chips
  }
  if (activeTab.value === 'overview') {
    return [
      { label: t('routing.candidates'), value: String(indexData.value.length) },
      { label: '24h', value: String(audit.value.total_auto_requests) },
      { label: t('routing.successRate'), value: fmt(audit.value.success_rate * 100, 1) + '%' },
    ]
  }
  if (activeTab.value === 'live') {
    const topTask = distEntries(audit.value.task_distribution)[0]
    const topModel = audit.value.top_chosen_models[0]
    return [
      { label: t('routing.auto'), value: String(audit.value.total_auto_requests) },
      { label: t('routing.topTask'), value: topTask?.[0] || '-' },
      { label: t('routing.topModel'), value: topModel?.model || '-' },
    ]
  }
  if (activeTab.value === 'resolve') {
    const routable = resolveCandidates.value.filter(c => c.routable).length
    return [
      { label: t('routing.routable'), value: resolved.value ? String(routable) : '-' },
      { label: t('routing.candidates'), value: resolved.value ? String(resolveCandidates.value.length) : '-' },
      { label: t('routing.records'), value: String(resolveLog.value.length) },
    ]
  }
  return [
    { label: t('routing.algorithm'), value: 'v' + (policy.value?.algorithm_version ?? '-') },
    { label: t('routing.tierFallback'), value: String(policy.value?.tier_fallback_max ?? '-') },
    { label: t('routing.circuit'), value: (policy.value?.circuit_failure_threshold ?? '-') + t('routing.circuitSuffix') },
  ]
})

onMounted(async () => {
  const t = tabFromQuery(route.query.tab)
  if (t) activeTab.value = t
  const rowQ = route.query.row
  if (rowQ === 'work_type' || rowQ === 'task_type') analyticsRowDim.value = rowQ
  if (route.query.filter && typeof route.query.filter === 'string') {
    analyticsRowDim.value = 'work_type'
  }
  // 首屏各数据块彼此独立：并发发出，按各自 loading/error 状态渲染。
  const tasks: Promise<unknown>[] = [loadIndex(), loadAudit()]
  // Refresh L1 task type taxonomy (DB-backed). Composable seeds canonical 8
  // immediately so the toolbar pills + analytics labels are non-blank on first
  // paint even before this fetch completes.
  void refreshL1TaskTypes()
  tasks.push(
    getWorkTypeStats()
      .then((wt) => { wtSyncMeta.value = wt.sync_meta ?? null })
      .catch(() => { /* non-blocking */ }),
  )
  if (activeTab.value === 'analytics') tasks.push(loadAnalytics())
  if (activeTab.value === 'resolve') loadResolveLog()
  await Promise.all(tasks)
})
onUnmounted(() => stopPoll())
</script>

<template>
  <div class="routing-dashboard">
    <!-- Unified top: title + tabs + refresh -->
    <div class="top-bar">
      <div class="top-bar-head">
        <h2>{{ t('routing.dashboard.title') }}</h2>
        <div class="seg-tabs">
          <button class="seg-tab" :class="{ active: activeTab === 'analytics' }" @click="activeTab = 'analytics'">{{ t('routing.dashboard.topBar.tabAnalytics') }}</button>
          <button class="seg-tab" :class="{ active: activeTab === 'overview' }" @click="activeTab = 'overview'">{{ t('routing.dashboard.topBar.tabOverview') }}</button>
          <button class="seg-tab" :class="{ active: activeTab === 'policy' }" @click="activeTab = 'policy'">{{ t('routing.dashboard.topBar.tabPolicy') }}</button>
          <button class="seg-tab" :class="{ active: activeTab === 'live' }" @click="activeTab = 'live'">{{ t('routing.dashboard.topBar.tabLive') }}</button>
          <button class="seg-tab" :class="{ active: activeTab === 'resolve' }" @click="activeTab = 'resolve'">{{ t('routing.dashboard.topBar.tabResolve') }}</button>
          <button class="seg-tab" :class="{ active: activeTab === 'smart' }" @click="activeTab = 'smart'">{{ t('routing.dashboard.topBar.tabSmart') }}</button>
        </div>
        <div class="nav-chips">
          <router-link to="/routing-v2/work-types" class="nav-link-wt chip-link">
            工作类型
            <template v-if="wtSyncMeta">
              <span class="chip-inline">{{ wtSyncMeta.enabled_count }} 启用</span>
              <span class="chip-inline">{{ wtSyncMeta.route_count }} 映射</span>
            </template>
          </router-link>
          <router-link to="/routing-overview" class="nav-link-wt chip-link">
            模型路由全景
          </router-link>
          <router-link to="/routing-policy" class="nav-link-wt chip-link">
            路由策略
          </router-link>
        </div>
        <button class="btn btn-sm btn-ghost refresh-btn" @click="loadIndex(); loadAudit(); activeTab === 'analytics' && loadAnalytics(); activeTab === 'policy' && loadPolicy()" :title="$t('common.button.refresh')"><Refresh /></button>
      </div>

      <!-- L1 / L2 pipeline -->
      <div class="pipeline">
        <div class="pipe-row l1-row">
          <span class="layer-tag l1">L1</span>
          <span class="pipe-title">选模型</span>
          <div class="pipe-steps">
            <template v-for="(s, i) in L1_STEPS" :key="'l1-' + s">
              <span class="pipe-step">{{ s }}</span>
              <span v-if="i < L1_STEPS.length - 1" class="pipe-dot">›</span>
            </template>
          </div>
        </div>
        <div class="pipe-bridge">↓</div>
        <div class="pipe-row l2-row">
          <span class="layer-tag l2">L2</span>
          <span class="pipe-title">选凭据</span>
          <div class="pipe-steps">
            <template v-for="(s, i) in L2_STEPS" :key="'l2-' + s">
              <span class="pipe-step">{{ s }}</span>
              <span v-if="i < L2_STEPS.length - 1" class="pipe-dot">›</span>
            </template>
          </div>
        </div>
      </div>

      <div class="hero-stats">
        <span v-for="c in heroChips" :key="c.label" class="chip">{{ c.label }} <strong>{{ c.value }}</strong></span>
      </div>
    </div>

    <!-- ═══ Tab: Analytics ═══ -->
    <div v-if="activeTab === 'analytics'" class="tab-content">
      <div v-if="analyticsEmpty" class="card compact-card empty-state">
        <p>暂无 Auto 路由数据 — 请前往 <button class="link-btn" @click="activeTab = 'live'">实时决策</button> Tab 使用模拟器产生请求，或等待生产流量写入。</p>
      </div>
      <template v-else>
        <p class="analytics-hint text-muted">{{ analyticsRowDim === 'work_type' ? t('routing.workTypes') : t('routing.task') }}{{ t('routing.dashboard.matchStatsHint') }}</p>
        <div class="card compact-card flat-card">
          <AnalyticsKpiBar :audit="audit" />
        </div>
        <div class="analytics-charts">
          <div class="card compact-card chart-card" :style="{ minHeight: heatmapCardHeight + 'px' }">
            <div class="card-toolbar">
              <div class="toolbar-left">
                <span class="toolbar-title">{{ analyticsRowDim === 'work_type' ? t('routing.workTypes') : t('routing.task') }} × 模型热力图</span>
              </div>
              <div class="toolbar-filters">
                <button
                  v-for="rd in (['task_type', 'work_type'] as AnalyticsRowDim[])"
                  :key="rd"
                  class="profile-pill"
                  :class="{ active: analyticsRowDim === rd }"
                  @click="analyticsRowDim = rd"
                >{{ rd === 'task_type' ? t('routing.l1Task') : t('routing.workTypes') }}</button>
                <span class="toolbar-divider" />
                <KxDateRangePicker
                  :model-value="analyticsRange"
                  :presets="analyticsDayPresets"
                  :max-span-days="90"
                  :disabled="analyticsLoading"
                  @apply="applyAnalyticsRange"
                />
                <span class="toolbar-divider" />
                <button
                  v-for="m in (['count', 'success_rate', 'p95_ms', 'cost_usd'] as AnalyticsMetric[])"
                  :key="m"
                  class="profile-pill"
                  :class="{ active: analyticsMetric === m }"
                  @click="analyticsMetric = m"
                >{{ m === 'count' ? t('routing.metricCount') : m === 'success_rate' ? t('routing.successRate') : m === 'p95_ms' ? t('routing.metricP95') : t('routing.metricCost') }}</button>
              </div>
            </div>
            <HeatmapMatrix
              :data="matrixData"
              :metric="analyticsMetric"
              :row-aliases="matrixData?.meta?.row_aliases"
              :loading="analyticsLoading"
              :min-height="heatmapBodyMinHeight"
              @cell-click="onMatrixCellClick"
            />
          </div>
          <div class="card compact-card chart-card" :style="{ minHeight: sankeyCardHeight + 'px' }">
            <div class="section-head tight"><h3>路由流向</h3><span class="text-muted">任务 → 模型 → 供应商</span></div>
            <RouteFlowSankey :data="flowData" :loading="analyticsLoading" :min-height="sankeySvgMinHeight" />
          </div>
        </div>

        <div v-if="selectedHeatmapTask" class="card compact-card collapsible">
          <div class="card-toolbar clickable" @click="showModelTaskIndex = !showModelTaskIndex">
            <div class="toolbar-left">
              <span class="toolbar-title">模型任务指数</span>
              <span class="text-muted">{{ selectedHeatmapTask }}</span>
            </div>
            <span class="expand-icon"><CaretBottom v-if="showModelTaskIndex" /><CaretRight v-else /></span>
          </div>
          <ModelTaskIndexPanel v-if="showModelTaskIndex" :task-type="selectedHeatmapTask" :top="10" />
        </div>

        <div v-if="selectedHeatmapModel" class="card compact-card">
          <div class="section-head tight">
            <h3>L2 凭据漏斗</h3>
            <span class="text-muted">{{ selectedHeatmapModel }} · {{ analyticsWindow }}</span>
          </div>
          <CredentialFunnel
            :stages="funnelStages"
            :model="selectedHeatmapModel"
            :approximate="funnelApproximate"
            :data-source="funnelDataSource"
            :sample-n="funnelSampleN"
            :confidence="funnelConfidence"
            :confidence-hint="funnelConfidenceHint"
            :loading="funnelLoading"
          />
        </div>
      </template>

      <!-- 2026-09-13 P3：cell 决策弹层迁移 ui/AppModal -->
      <AppModal
        v-if="cellPopup"
        :model-value="cellModalOpen"
        :title="`${cellPopup.row} × ${displayTaskKey(cellPopup.col)}`"
        size="sm"
        @update:model-value="(v: boolean) => { if (!v) closeCellModal() }"
        @close="closeCellModal"
      >
          <div class="text-muted" style="margin:-4px 0 8px;font-size:12px">最近决策</div>
          <div v-if="cellLoading" class="loading-hint">加载…</div>
          <template v-else>
            <div v-if="cellDecisions.length" class="compact-decisions">
              <div
                v-for="d in cellDecisions"
                :key="d.request_id"
                class="dec-row clickable"
                :class="{ active: modalDecisionId === d.request_id }"
                @click="openDecisionModal(d.request_id)"
              >
                <span class="text-muted">{{ formatDateTime(d.ts) }}</span>
                <span class="badge badge-blue">{{ d.task_type || '-' }}</span>
                <span v-if="d.work_type" class="badge badge-gray">{{ d.work_type }}</span>
                <span class="model-name">{{ d.outbound_model || d.auto_decision?.chosen_model || '-' }}</span>
                <span :class="d.success ? 'badge badge-green' : 'badge badge-red'"><Check v-if="d.success" /><Close v-else /></span>
                <span v-if="d.latency_ms" class="text-muted">{{ fmtMs(d.latency_ms) }}</span>
              </div>
            </div>
            <div v-else class="text-muted">该组合暂无最近决策</div>
            <DecisionDetail
              v-if="modalDecisionId"
              :request-id="modalDecisionId"
              :l1="decisionReplayCache[modalDecisionId]?.l1 ?? cellDecisions.find(x => x.request_id === modalDecisionId)?.auto_decision"
              :l2="decisionReplayCache[modalDecisionId]?.l2"
              :loading="decisionReplayLoading === modalDecisionId"
              compact
            />
          </template>
      </AppModal>
    </div>

    <!-- ═══ Tab A: Overview ═══ -->
    <div v-if="activeTab === 'overview'" class="tab-content">
      <div v-if="indexData.length > 0 || indexLoading" class="card compact-card">
        <div class="card-toolbar">
          <div class="toolbar-left">
            <span class="layer-tag l1">L1</span>
            <span class="toolbar-title">{{ t('routing.dashboard.overview.title') }}</span>
            <span v-if="selectedTask" class="task-hint">{{ taskLabel(selectedTask) }}</span>
            <button
              type="button"
              class="btn btn-sm btn-ghost smart-config-btn"
              :title="t('routing.dashboard.overview.smartConfigHint')"
              @click="showSmartConfigDrawer = true"
            >⚙ {{ t('routing.dashboard.overview.smartConfig') }}</button>
          </div>
          <div class="toolbar-filters">
            <button
              v-for="t in l1TaskTypes"
              :key="t.key"
              class="task-pill sm"
              :class="{ active: selectedTask === t.key }"
              :title="TASK_TAGS[t.key]?.join(', ') || t.label"
              @click="selectedTask = selectedTask === t.key ? '' : t.key"
            >{{ t.icon }}</button>
            <span class="toolbar-divider" />
            <button class="profile-pill" :class="{ active: selectedProfile === 'smart' }" @click="selectedProfile = 'smart'">{{ t('routing.dashboard.overview.profileSmart') }}</button>
            <button class="profile-pill" :class="{ active: selectedProfile === 'speed_first' }" @click="selectedProfile = 'speed_first'">{{ t('routing.dashboard.overview.profileSpeed') }}</button>
            <button class="profile-pill" :class="{ active: selectedProfile === 'cost_first' }" @click="selectedProfile = 'cost_first'">{{ t('routing.dashboard.overview.profileCost') }}</button>
          </div>
        </div>
        <div v-if="indexLoading" class="loading-hint">加载索引…</div>
        <div v-else class="table-wrap">
          <table class="dense-table">
            <thead>
              <tr>
                <th>#</th><th>{{ $t('common.terms.model') }}</th><th>{{ profileLabel }}</th><th>P95</th><th>{{ $t('common.terms.successRate') }}</th><th>{{ $t('common.terms.inOutPrice') }}</th><th>{{ $t('common.terms.pressure') }}</th><th></th>
              </tr>
            </thead>
            <tbody>
              <template v-for="(m, i) in sortedIndex.slice(0, 10)" :key="m.credential_id + ':' + m.raw_model">
                <tr
                  class="model-row"
                  :class="{ expanded: expandedModel === m.credential_id + ':' + m.raw_model }"
                  @click="toggleModel(m)"
                >
                  <td class="num">{{ i + 1 }}</td>
                  <td>
                    <div class="model-name">{{ m.canonical_name || m.raw_model }}</div>
                    <div class="model-sub">{{ m.raw_model }}</div>
                  </td>
                  <td>
                    <span class="score-pill" :class="scoreOf(m) >= 70 ? 'good' : ''">{{ fmt(scoreOf(m), 1) }}</span>
                  </td>
                  <td>{{ fmtMs(m.p95_latency_ms) }}</td>
                  <td>{{ fmt((m.success_rate ?? 0) * 100, 0) }}%</td>
                  <td class="price-cell">{{ fmt(m.unit_price_in_per_1m, 2) }}/{{ fmt(m.unit_price_out_per_1m, 2) }}</td>
                  <td>
                    <span v-if="m.pressure_ratio" :class="m.pressure_ratio > 0.7 ? 'text-danger' : 'text-muted'">
                      {{ fmt(m.pressure_ratio * 100, 0) }}%
                    </span>
                    <span v-else class="text-muted">-</span>
                  </td>
                  <td class="expand-icon"><CaretBottom v-if="expandedModel === m.credential_id + ':' + m.raw_model" /><CaretRight v-else /></td>
                </tr>
                <!-- L2 detail -->
                <tr v-if="expandedModel === m.credential_id + ':' + m.raw_model" class="detail-row">
                  <td colspan="8">
                    <div class="expand-grid">
                      <div class="layer-panel l2-accent">
                        <div class="section-head sm">
                          <span class="layer-tag l2">L2</span>
                          <span>凭据调度</span>
                          <span class="section-hint">Tier 1→2→3→9 · plan 优先 PAYG · P2C</span>
                        </div>
                        <div v-if="layer2Loading === (m.canonical_name || m.raw_model)" class="text-muted">加载…</div>
                        <template v-else-if="layer2Cache[m.canonical_name || m.raw_model]">
                          <div class="l2-meta mono">{{ layer2Cache[m.canonical_name || m.raw_model]?.resolution_path ?? '' }}</div>
                          <div class="l2-creds">
                            <div
                              v-for="(c, ci) in (layer2Cache[m.canonical_name || m.raw_model]?.candidates || []).filter((x: any) => x.routable).slice(0, 4)"
                              :key="c.credential_id"
                              class="l2-cred"
                              :class="{ top: ci === 0 }"
                            >
                              <span class="l2-rank">#{{ ci + 1 }}</span>
                              <span class="l2-prov">{{ c.provider_name }}</span>
                              <span class="badge badge-gray">T{{ c.tier }}</span>
                              <span v-if="c.composite_score != null" class="score-pill sm">{{ c.composite_score.toFixed(1) }}</span>
                            </div>
                          </div>
                        </template>
                        <div v-else class="text-muted">无凭据</div>
                      </div>
                      <div class="layer-panel l1-accent">
                        <div class="section-head sm"><span class="layer-tag l1">L1</span><span>6维评分</span></div>
                        <SixDimScoreBar compact :scores="{
                          price_score: m.score_smart,
                          speed_score: m.score_speed_first,
                          stability_score: (m.success_rate ?? 0.9) * 100,
                          match_score: 50,
                          pressure_score: (1 - (m.pressure_ratio ?? 0)) * 100,
                          context_fit: m.context_window ? Math.min(100, m.context_window / 4096) : 50,
                        }" />
                      </div>
                    </div>
                  </td>
                </tr>
              </template>
            </tbody>
          </table>
        </div>
      </div>
      <div v-else-if="!indexLoading" class="card compact-card empty-hint">
        {{ $t('routing.dashboard.overview.emptyHint') }}
      </div>
    </div>

    <!-- ═══ Tab B: Policy ═══ -->
    <div v-if="activeTab === 'policy'" class="tab-content">
      <!-- Profile weights — flat 3-col -->
      <div class="card compact-card flat-card">
        <div class="section-head tight"><span class="layer-tag l1">L1</span><h3>Profile 权重矩阵</h3></div>
        <div class="profile-grid flat">
          <div v-for="(w, name) in DEFAULT_PROFILE_WEIGHTS" :key="name" class="profile-col">
            <div class="profile-col-head">{{ name === 'smart' ? t('routing.profileSmart') : name === 'speed_first' ? t('routing.profileSpeed') : t('routing.profileCost') }}</div>
            <SixDimScoreBar compact :scores="{
              price_score: (w as ProfileWeights).Price / maxDimValue(w as ProfileWeights) * 100,
              speed_score: (w as ProfileWeights).Speed / maxDimValue(w as ProfileWeights) * 100,
              stability_score: (w as ProfileWeights).Stability / maxDimValue(w as ProfileWeights) * 100,
              match_score: (w as ProfileWeights).Match / maxDimValue(w as ProfileWeights) * 100,
              pressure_score: (w as ProfileWeights).Pressure / maxDimValue(w as ProfileWeights) * 100,
              context_fit: (w as ProfileWeights).ContextFit / maxDimValue(w as ProfileWeights) * 100,
            }" />
          </div>
        </div>
      </div>

      <!-- L2 policy + weights — single card, inline -->
      <div class="card compact-card flat-card">
        <div class="section-head tight"><span class="layer-tag l2">L2</span><h3>路由算法与得分系数</h3></div>
        <div class="policy-inline">
          <div class="policy-block">
            <div class="block-label">算法参数</div>
            <div class="inline-fields">
              <label v-for="f in POLICY_FIELDS" :key="f.key" class="inline-field">
                <span>{{ f.label }}</span>
                <input type="number" :min="f.min" :max="f.max" :step="f.step" v-model.number="policyDraft[f.key]" />
              </label>
            </div>
            <button class="btn btn-primary btn-sm" :disabled="savingPolicy" @click="savePolicy">保存策略</button>
          </div>
          <div class="policy-divider" />
          <div class="policy-block">
            <div class="block-label">P2C 综合得分</div>
            <div class="inline-fields">
              <label class="inline-field">
                <span>价格权重</span>
                <input type="number" min="0" max="100" v-model.number="weightsDraft.price" />
              </label>
              <label class="inline-field">
                <span>会话负载</span>
                <input type="number" min="0" max="100" v-model.number="weightsDraft.session_load" />
              </label>
              <label class="inline-field">
                <span>错误惩罚</span>
                <input type="number" min="0" max="100" v-model.number="weightsDraft.failure_penalty" />
              </label>
            </div>
            <button class="btn btn-primary btn-sm" :disabled="savingPolicy" @click="saveWeights">保存权重</button>
          </div>
        </div>
        <div v-if="policyMsg" class="policy-msg">{{ policyMsg }}</div>
      </div>

      <!-- Cost tables -->
      <div class="cost-grid">
        <div class="card compact-card">
          <div class="section-head"><h3>客户成本</h3></div>
          <table v-if="customerCost.length" class="dense-table">
            <thead><tr><th>Key</th><th>24h</th><th>7d</th><th>Auto</th></tr></thead>
            <tbody>
              <tr v-for="c in customerCost" :key="c.api_key_id">
                <td>#{{ c.api_key_id }}</td>
                <td>{{ fmtCost(c.cost_usd_24h) }}</td>
                <td>{{ fmtCost(c.cost_usd_7d) }}</td>
                <td>{{ c.total_auto_requests || 0 }}</td>
              </tr>
            </tbody>
          </table>
          <div v-else class="text-muted">{{ $t('routing.dashboard.policy.customerCostEmpty') }}</div>
        </div>
        <div class="card compact-card">
          <div class="section-head"><h3>模型成本</h3></div>
          <table v-if="modelCost.length" class="dense-table">
            <thead><tr><th>{{ $t('common.terms.model') }}</th><th>{{ $t('common.terms.fee') }}</th><th>{{ $t('common.terms.successRate') }}</th><th>{{ $t('common.terms.request') }}</th></tr></thead>
            <tbody>
              <tr v-for="m in modelCost" :key="m.raw_model">
                <td class="model-name">{{ m.raw_model }}</td>
                <td>{{ fmtCost(m.total_cost_usd) }}</td>
                <td>{{ fmt((m.success_rate ?? 0) * 100, 0) }}%</td>
                <td>{{ m.total_requests || 0 }}</td>
              </tr>
            </tbody>
          </table>
          <div v-else class="text-muted">{{ $t('routing.dashboard.policy.modelCostEmpty') }}</div>
        </div>
      </div>
    </div>

    <!-- ═══ Tab D: Resolve (凭据路由) ═══ -->
    <div v-if="activeTab === 'resolve'" class="tab-content">
      <div class="card compact-card flat-card">
        <div class="section-head tight">
          <span class="layer-tag l2">L2</span>
          <h3>凭据路由解析</h3>
        </div>
        <div class="resolve-controls">
          <div class="resolve-picker">
            <ModelPicker
              v-model="modelInput"
              placeholder="选择模型…"
              title="凭据路由模型"
              @update:model-value="onModelPicked"
            />
          </div>
          <input
            v-model="clientProfile"
            class="resolve-profile"
            placeholder="client profile"
            title="cursor / roocode / cline"
          />
          <button class="btn btn-primary btn-sm" :disabled="resolving || !modelInput.trim()" @click="doResolve">
            {{ resolving ? t('routing.querying') : t('routing.queryRoute') }}
          </button>
        </div>
        <div v-if="resolveErr" class="alert alert-danger compact-alert">{{ resolveErr }}</div>
      </div>

      <div v-if="resolution" class="card compact-card">
        <div class="section-head tight"><h3>模型解析</h3></div>
        <div class="resolve-meta">
          <span><span class="text-muted">{{ $t('common.terms.client') }}：</span><code>{{ resolution.client_model }}</code></span>
          <span><span class="text-muted">{{ $t('common.terms.path') }}：</span>{{ resolution.resolution_path }}</span>
          <span v-if="resolution.canonical_name"><span class="text-muted">Canonical：</span>{{ resolution.canonical_name }}</span>
        </div>
        <div v-if="resolution.plan_order.length" class="plan-order">
          执行顺序（P2C+粘性）：
          <span v-for="(p, i) in resolution.plan_order" :key="p.credential_id">
            {{ i > 0 ? ' → ' : '' }}{{ credentialDisplayName(p.credential_id) }} ({{ p.raw_model }})
          </span>
        </div>
      </div>

      <div v-if="resolved" class="card compact-card">
        <div class="card-toolbar">
          <div class="toolbar-left">
            <span class="layer-tag l2">L2</span>
            <span class="toolbar-title">路由候选 — {{ modelInput }}</span>
            <span v-if="resolveUnavailableCount > 0" class="text-muted">不可用 {{ resolveUnavailableCount }}</span>
            <span v-if="reorderSaving" class="text-muted">保存排序中…</span>
            <span
              v-else-if="superAdmin && resolveCandidates.length > 0 && !canReorderResolve"
              class="text-muted"
            >{{ resolveReorderDisabledHint() }}</span>
          </div>
          <div v-if="reorderErr" class="text-danger reorder-error">{{ reorderErr }}</div>
          <div v-else-if="priorityErr" class="text-danger reorder-error">{{ priorityErr }}</div>
        </div>
        <div v-if="resolveCandidates.length === 0" class="empty-hint">该模型暂无凭据配置</div>
        <div v-else class="table-wrap">
          <table class="dense-table resolve-table">
            <colgroup>
              <col v-if="superAdmin" class="col-drag">
              <col class="col-rank">
              <col class="col-availability">
              <col class="col-provider">
              <col class="col-upstream">
              <col class="col-tier">
              <col class="col-priority">
              <col class="col-actions">
            </colgroup>
            <thead>
              <tr>
                <th v-if="superAdmin" style="width: 24px" aria-label="排序">↕</th>
                <th style="width: 32px">#</th>
                <th style="width: 92px">{{ $t('common.terms.availability') }}</th>
                <th>供应商 / 凭据</th>
                <th style="width: 220px">上游</th>
                <th style="width: 120px">Tier · 权重</th>
                <th style="width: 92px" :title="t('routing.dashboard.resolve.priorityTooltip')">
                  {{ t('routing.dashboard.resolve.colPriority') }}
                </th>
                <th style="width: 120px"></th>
              </tr>
            </thead>
            <tbody>
              <tr
                v-for="(c, i) in filteredResolveCandidates"
                :key="c.credential_id"
                :draggable="canReorderResolve"
                :class="['resolve-row', c.routable ? 'is-routable' : 'is-unroutable', { dragging: draggingCredentialId === c.credential_id }]"
                @dragstart="onCandidateDragStart(c, $event)"
                @dragover="onCandidateDragOver"
                @drop="onCandidateDrop(c, $event)"
                @dragend="onCandidateDragEnd"
              >
                <td v-if="superAdmin" class="drag-cell" :title="resolveReorderDisabledHint()" aria-label="拖动以调整排序"><Rank /></td>
                <td class="rank-cell">{{ i + 1 }}</td>
                <td>
                  <span class="badge" :class="resolveStateBadge(c).cls">
                    {{ resolveStateBadge(c).label }}
                  </span>
                  <div v-if="!c.routable" class="text-muted block-reason">
                    {{ resolveStateHint(c) }}
                  </div>
                </td>
                <td>
                  <div class="provider-name">{{ c.provider_name }}</div>
                  <div class="text-muted">{{ credentialDisplayName(c.credential_id) }} · {{ c.credential_label }}</div>
                </td>
                <td><code class="mono-sm">{{ c.model_name }}</code></td>
                <td>
                  T{{ c.tier }} · w{{ c.weight }}
                  <span
                    v-if="c.manual_priority != null && c.manual_priority !== 99"
                    class="text-muted"
                    title="排序序号：数字越小越靠前，只决定顺序，不保证独占流量"
                  >
                    · p{{ c.manual_priority }}
                  </span>
                </td>
                <td class="priority-cell" :class="{ 'is-saving': isCandidatePrioritySaving(c) }">
                  <label
                    v-if="superAdmin"
                    class="priority-toggle"
                    :title="t('routing.dashboard.resolve.priorityTooltip')"
                  >
                    <input
                      type="checkbox"
                      :checked="!!c.priority"
                      :disabled="candidatePriorityDisabled(c)"
                      :aria-label="`优先凭据 ${credentialDisplayName(c.credential_id)}`"
                      @change="saveCandidatePriority(c, ($event.target as HTMLInputElement).checked)"
                    />
                    <span v-if="c.priority" class="priority-star" aria-hidden="true"><StarFilled /></span>
                  </label>
                  <template v-else>
                    <span
                      v-if="c.priority"
                      class="priority-star"
                      :title="t('routing.dashboard.resolve.priorityTooltip')"
                      :aria-label="t('routing.dashboard.resolve.priorityTooltip')"
                    ><StarFilled /></span>
                    <span v-else class="text-muted">—</span>
                  </template>
                </td>
                <td class="row-actions">
                  <button class="btn btn-ghost btn-sm" type="button" @click="openCandidateDetail(c)">
                    明细
                  </button>
                  <button
                    v-if="superAdmin"
                    class="btn btn-ghost btn-sm"
                    type="button"
                    @click="openCandidateSettings(c)"
                  >
                    设置
                  </button>
                </td>
              </tr>
            </tbody>
          </table>
        </div>
      </div>

      <div v-if="resolved && resolveCandidates.length" class="card compact-card">
        <div class="section-head tight"><h3>本次 L2 漏斗</h3></div>
        <CredentialFunnel :stages="resolveFunnelStages" :model="modelInput" />
      </div>

      <!-- 运行记录损坏时必须说清：空列表不是「没有记录」，
           而且原始内容已另存（见 loadResolveLog 的注释）——数据没被静默抹掉。 -->
      <div v-if="resolveLogError" class="alert alert-warning" role="status">{{ resolveLogError }}</div>

      <div v-if="resolveLog.length" class="card compact-card">
        <div class="card-toolbar">
          <div class="toolbar-left"><span class="toolbar-title">运行记录</span></div>
          <button class="btn btn-ghost btn-sm" @click="clearResolveLog">{{ $t('common.terms.clear') }}</button>
        </div>
        <div class="table-wrap">
          <table class="dense-table">
            <thead>
              <tr><th>{{ $t('common.time') }}</th><th>{{ $t('common.terms.model') }}</th><th>Profile</th><th>{{ $t('common.terms.path') }}</th><th>{{ $t('common.terms.routable') }}</th><th>Top{{ $t('common.credentialFallback') }}</th><th></th></tr>
            </thead>
            <tbody>
              <tr v-for="(e, i) in resolveLog" :key="i">
                <td>{{ formatTimeOnly(e.ts) }}</td>
                <td class="model-name">{{ e.model }}</td>
                <td>{{ e.profile || '—' }}</td>
                <td class="mono-sm text-muted">{{ e.path }}</td>
                <td>{{ e.routable }}/{{ e.total }}</td>
                <td>{{ e.top_cred != null ? '#' + e.top_cred : '—' }}</td>
                <td><button class="btn btn-ghost btn-sm" @click="replayFromLog(e)">重查</button></td>
              </tr>
            </tbody>
          </table>
        </div>
      </div>
    </div>

    <!-- ═══ Tab C: Live ═══ -->
    <div v-if="activeTab === 'live'" class="tab-content">
      <!-- Simulator + distributions merged -->
      <div class="card compact-card flat-card">
        <div class="live-grid">
          <div class="live-sim">
            <div class="section-head tight"><h3>路由模拟</h3></div>
            <div class="sim-row">
              <input v-model="simPrompt" placeholder="输入 prompt 测试 L1→L2…" class="sim-input" />
              <select v-model="simProfile" class="sim-select">
                <option value="smart">智能</option>
                <option value="speed_first">速度</option>
                <option value="cost_first">{{ $t('common.terms.cost') }}</option>
              </select>
              <button class="btn btn-primary btn-sm" :disabled="simLoading" @click="runSim">{{ simLoading ? '…' : t('routing.simulate') }}</button>
            </div>
            <div v-if="simResult" class="sim-out">
              <div v-if="simResult.error" class="alert alert-danger compact-alert">{{ simResult.error }}</div>
              <div v-else-if="simResult.decision" class="sim-pipeline">
                <span class="sim-step l1">L1 {{ (simResult.decision as Record<string, unknown>).task_type }}</span>
                <span class="pipe-dot">→</span>
                <span class="sim-step">{{ fmt(Number((simResult.decision as Record<string, unknown>).confidence) * 100, 0) }}%</span>
                <span class="pipe-dot">→</span>
                <span class="sim-step l2 win">{{ (simResult.decision as Record<string, unknown>).chosen_model }}</span>
                <span class="text-muted">{{ credentialDisplayName(asCredentialId((simResult.decision as Record<string, unknown>).chosen_credential_id)) }}</span>
              </div>
            </div>
          </div>
          <div class="live-dist">
            <div class="dist-mini">
              <div class="dist-col">
                <h4>{{ $t('common.terms.task') }}</h4>
                <div v-for="[task, count] in distEntries(audit.task_distribution).slice(0, 5)" :key="task" class="dist-row">
                  <span class="dist-label">{{ task }}</span>
                  <div class="dist-bar-bg"><div class="dist-bar-fill" :style="{ width: (count / distMax(audit.task_distribution) * 100) + '%' }" /></div>
                  <span class="dist-count">{{ count }}</span>
                </div>
              </div>
              <div class="dist-col">
                <h4>Profile</h4>
                <div v-for="[p, count] in distEntries(audit.profile_distribution).slice(0, 5)" :key="p" class="dist-row">
                  <span class="dist-label">{{ p }}</span>
                  <div class="dist-bar-bg"><div class="dist-bar-fill accent" :style="{ width: (count / distMax(audit.profile_distribution) * 100) + '%' }" /></div>
                  <span class="dist-count">{{ count }}</span>
                </div>
              </div>
            </div>
          </div>
        </div>
      </div>

      <!-- Decisions -->
      <div class="card compact-card">
        <div class="section-head">
          <h3>最近决策</h3>
          <label class="auto-toggle"><input type="checkbox" v-model="autoRefresh" /> 5s</label>
        </div>
        <div class="table-wrap">
          <table v-if="decisions.length" class="dense-table">
            <thead><tr><th>{{ $t('common.time') }}</th><th>{{ $t('common.terms.task') }}</th><th>Profile</th><th>{{ $t('common.terms.model') }}</th><th>{{ $t('common.terms.confidence') }}</th><th>{{ $t('common.terms.status') }}</th><th></th></tr></thead>
            <tbody>
              <template v-for="d in decisions" :key="d.request_id">
                <tr class="model-row" @click="onExpandDecision(d.request_id)">
                  <td>{{ formatTimeOnly(d.ts) }}</td>
                  <td><span class="badge badge-blue">{{ d.task_type || d.auto_decision?.task_type || '-' }}</span></td>
                  <td>{{ d.auto_profile || d.auto_decision?.profile || '-' }}</td>
                  <td class="model-name">{{ d.auto_decision?.chosen_model || d.outbound_model || '-' }}</td>
                  <td>{{ fmt((d.auto_confidence ?? d.auto_decision?.confidence ?? 0) * 100, 0) }}%</td>
                  <td><span :class="d.success ? 'badge badge-green' : 'badge badge-red'"><Check v-if="d.success" /><Close v-else /></span></td>
                  <td class="expand-icon"><CaretBottom v-if="expandedDecision === d.request_id" /><CaretRight v-else /></td>
                </tr>
                <tr v-if="expandedDecision === d.request_id" class="detail-row">
                  <td colspan="7">
                    <DecisionDetail
                      :request-id="d.request_id"
                      :l1="decisionReplayCache[d.request_id]?.l1 ?? d.auto_decision ?? undefined"
                      :l2="decisionReplayCache[d.request_id]?.l2"
                      :loading="decisionReplayLoading === d.request_id"
                      compact
                    />
                  </td>
                </tr>
              </template>
            </tbody>
          </table>
          <div v-else class="text-muted">暂无 auto 决策</div>
        </div>
      </div>
    </div>

    <!-- ═══ Tab: Smart routing config ═══ -->
    <div v-if="activeTab === 'smart'" class="tab-content">
      <SmartRoutingConfigPanel />
    </div>

    <SmartRoutingConfigDrawer
      :open="showSmartConfigDrawer"
      :task-type="selectedTask"
      @close="showSmartConfigDrawer = false"
    />

    <NodeDetailDrawer
      v-model="nodeDrawerOpen"
      :node="nodeDrawerNode"
      :model="nodeDrawerModel"
      :initial-tab="nodeDrawerTab"
      :seed-candidate="nodeDrawerSeed"
      @applied="onCandidateSettingsApplied"
    />
  </div>
</template>

<style scoped>
.routing-dashboard { max-width: none; }

/* Unified top bar */
.top-bar {
  margin-bottom: 8px;
  padding: 8px 8px;
  background: var(--card);
  border: 1px solid var(--border);
  border-radius: var(--radius);
}
.top-bar-head {
  display: flex;
  align-items: center;
  gap: 8px;
  flex-wrap: wrap;
  margin-bottom: 4px;
}
.top-bar-head h2 { font-size: 16px; margin: 0; flex-shrink: 0; }
.refresh-btn { margin-left: auto; }
.nav-chips { display: inline-flex; align-items: center; gap: 4px; flex-wrap: wrap; }
.nav-link-wt {
  font-size: 11px;
  color: var(--accent-h);
  text-decoration: none;
  padding: 3px 8px;
  border: 1px solid var(--border);
  border-radius: 4px;
  white-space: nowrap;
}
.nav-link-wt:hover { background: color-mix(in srgb, var(--accent) 8%, transparent); }
.chip-link { display: inline-flex; align-items: center; gap: 4px; }
.chip-inline {
  font-size: 11px;
  padding: 0 4px;
  border-radius: 3px;
  background: var(--bg-subtle);
  color: var(--muted);
  font-weight: 500;
}

/* Pipeline */
.pipeline { margin-bottom: 4px; }
.pipe-row {
  display: flex;
  align-items: center;
  gap: 4px;
  flex-wrap: wrap;
  padding: 3px 0;
}
.pipe-row.l1-row { color: var(--accent-h); }
.pipe-row.l2-row { color: var(--success); }
.pipe-title { font-size: 11px; font-weight: 600; min-width: 42px; }
.pipe-steps { display: flex; align-items: center; flex-wrap: wrap; gap: 2px; }
.pipe-step {
  font-size: 11px;
  padding: 1px 4px;
  border-radius: 3px;
  background: color-mix(in srgb, currentColor 8%, transparent);
  color: var(--text);
}
.pipe-dot { font-size: 11px; color: var(--muted); padding: 0 1px; }
.pipe-bridge {
  text-align: center;
  font-size: 11px;
  color: var(--muted);
  line-height: 1;
  margin: -2px 0;
  padding-left: 8px;
}

.hero-stats { display: flex; flex-wrap: wrap; gap: 4px; }

/* Segmented tabs (inline in top bar) */
.seg-tabs {
  display: inline-flex;
  gap: 1px;
  padding: 2px;
  background: var(--bg-subtle);
  border: 1px solid var(--border);
  border-radius: 6px;
}
.seg-tab {
  padding: 3px 8px;
  border: none;
  border-radius: 4px;
  background: transparent;
  font-size: 11px;
  color: var(--muted);
  cursor: pointer;
  transition: color .12s var(--kx-motion-ease-out), background .12s var(--kx-motion-ease-out), box-shadow .12s var(--kx-motion-ease-out);
  white-space: nowrap;
}
.seg-tab:hover { color: var(--text); }
.seg-tab.active {
  background: var(--card);
  color: var(--text);
  font-weight: 600;
  box-shadow: var(--kx-shadow-xs);
}

.tab-content { display: flex; flex-direction: column; gap: 8px; }
.analytics-hint { font-size: 11px; margin: 0 0 4px 2px; }
.analytics-charts {
  display: grid;
  grid-template-columns: 1fr 1fr;
  gap: 8px;
  align-items: stretch;
}
.chart-card {
  display: flex;
  flex-direction: column;
  height: 100%;
}
@media (max-width: 768px) {
  .analytics-charts { grid-template-columns: 1fr; }
}
.card-toolbar.clickable { cursor: pointer; user-select: none; }
.collapsible .expand-icon { font-size: 10px; color: var(--muted); }
.decision-detail {
  display: flex;
  flex-direction: column;
  gap: 8px;
  padding: 4px 0;
}

.chip {
  display: inline-flex; align-items: center; gap: 3px;
  padding: 2px 8px;
  background: var(--bg-subtle);
  border: 1px solid var(--border);
  border-radius: 99px;
  font-size: 11px;
  color: var(--muted);
}
.chip strong { color: var(--text); font-weight: 600; }

/* Cards */
.compact-card { padding: 8px 8px; }
.flat-card { box-shadow: none; }
.card-toolbar {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 4px;
  flex-wrap: wrap;
  margin-bottom: 4px;
  padding-bottom: 4px;
  border-bottom: 1px solid var(--border);
}
.toolbar-left { display: flex; align-items: center; gap: 4px; }
.smart-config-btn {
  margin-left: 4px;
  font-size: 11px;
  padding: 2px 8px;
}
.toolbar-title { font-size: 12px; font-weight: 600; }
.toolbar-filters { display: flex; align-items: center; gap: 4px; flex-wrap: wrap; }
/* ★ 第 24 增量：分隔线的 margin 与容器 gap **会相加** ⇒ 原来 gap:3px + margin:0 3px
   渲染出 6px（离阶）；源码层逐值看两个 3px 都是「发丝豁免」⇒ 结构上发现不了 ⇒ 运行时尺抓出。 */
.toolbar-divider { width: 1px; height: 14px; background: var(--border); margin: 0; }
.loading-hint { padding: 12px; text-align: center; color: var(--muted); font-size: 11px; }

.section-head {
  display: flex; align-items: center; gap: 4px;
  margin-bottom: 4px;
}
.section-head.tight { margin-bottom: 4px; }
.section-head h3 { margin: 0; font-size: 12px; font-weight: 600; }
.section-head.sm { margin-bottom: 4px; font-size: 11px; }
.section-hint { font-size: 11px; color: var(--muted); font-weight: 400; margin-left: auto; }
.layer-tag {
  display: inline-flex; align-items: center; justify-content: center;
  width: 22px; height: 14px;
  border-radius: 3px;
  font-size: 11px; font-weight: 700;
  flex-shrink: 0;
}
.layer-tag.l1 { background: color-mix(in srgb, var(--accent) 22%, transparent); color: var(--accent-h); }
.layer-tag.l2 { background: var(--success-bd); color: var(--success); }
.task-hint { font-weight: 400; color: var(--muted); font-size: 11px; }

.task-pill {
  padding: 2px 8px;
  background: var(--bg-subtle);
  border: 1px solid var(--border);
  border-radius: 99px;
  font-size: 11px;
  cursor: pointer;
  transition: border-color .12s var(--kx-motion-ease-out), background .12s var(--kx-motion-ease-out);
  color: var(--text);
}
.task-pill.sm { padding: 1px 4px; font-size: 11px; }
.task-pill:hover { border-color: var(--accent); }
.task-pill.active {
  border-color: var(--accent);
  background: color-mix(in srgb, var(--accent) 12%, var(--bg-subtle));
}

.profile-pill {
  padding: 1px 8px;
  background: transparent;
  border: 1px solid var(--border);
  border-radius: 99px;
  font-size: 11px;
  cursor: pointer;
  color: var(--muted);
}
.profile-pill.active {
  border-color: var(--accent);
  color: var(--accent-h);
  background: color-mix(in srgb, var(--accent) 10%, transparent);
}

.table-wrap { overflow-x: auto; -webkit-overflow-scrolling: touch; }
.dense-table { font-size: 11px; width: 100%; }
.dense-table thead th { padding: 3px 4px; font-size: 11px; white-space: nowrap; }
.dense-table tbody td { padding: 4px 4px; }
.dense-table .num { color: var(--muted); width: 20px; }
.model-name { font-weight: 500; font-size: 11px; }
.model-sub { font-size: 11px; color: var(--muted); }
.price-cell { font-variant-numeric: tabular-nums; font-size: 11px; }
.expand-icon { color: var(--muted); width: 16px; text-align: center; font-size: 9px; }

.score-pill {
  display: inline-block;
  padding: 0 4px;
  border-radius: 99px;
  font-size: 11px;
  font-weight: 600;
  background: var(--neutral-bg);
  color: var(--muted);
}
.score-pill.good { background: var(--success-bg); color: var(--success); }
.score-pill.sm { font-size: 11px; padding: 0 4px; }

/* 2026-07-24: routing-v2 resolve 页候选行（默认全量展示）
 * 不可用行不用 opacity 叠加（半透叠半透在双主题下都糊成一团），
 * 改用 左侧 3px 红色色条 + --kx-danger-soft 浅红背景，token 已含 day/night 两套。
 */
.resolve-row.is-unroutable {
  background: var(--kx-danger-soft);
  box-shadow: inset 3px 0 0 0 var(--kx-danger);
}
.resolve-row.is-unroutable .badge.badge-red {
  /* 强调：badge 在浅红背景上更醒目 */
  border: 1px solid var(--kx-danger);
}
.resolve-row .row-actions {
  display: flex;
  gap: 4px;
  justify-content: flex-end;
  white-space: nowrap;
}
.resolve-row .block-reason {
  font-size: 11px;
  margin-top: 2px;
  font-variant-numeric: tabular-nums;
}

.model-row { cursor: pointer; }
.model-row:hover { background: color-mix(in srgb, var(--kx-text) 4%, transparent); }
.model-row.expanded { background: color-mix(in srgb, var(--accent) 5%, transparent); }
.detail-row td { padding: 4px; background: var(--bg-subtle); border-top: none; }

.expand-grid {
  display: grid;
  grid-template-columns: 1fr minmax(200px, 260px);
  gap: 8px;
  align-items: start;
}
.layer-panel {
  padding: 4px 8px;
  border-radius: 4px;
  background: var(--bg);
}
.layer-panel.l1-accent { border: 1px solid var(--accent); }
.layer-panel.l2-accent { border: 1px solid var(--success); }
.l2-meta { font-size: 11px; color: var(--muted); margin-bottom: 4px; word-break: break-all; }
.l2-meta.mono { font-family: ui-monospace, monospace; font-size: 11px; }
.l2-creds { display: flex; flex-wrap: wrap; gap: 4px; }
.l2-cred {
  display: flex; align-items: center; gap: 4px;
  padding: 2px 4px;
  background: var(--bg-subtle);
  border: 1px solid var(--border);
  border-radius: 3px;
  font-size: 11px;
}
.l2-cred.top { border-color: var(--success); background: color-mix(in srgb, var(--success) 14%, transparent); }
.l2-rank { font-weight: 700; color: var(--muted); font-size: 11px; }
.l2-prov { font-weight: 500; }

/* Policy inline */
.policy-inline {
  display: flex;
  gap: 12px;
  flex-wrap: wrap;
  align-items: flex-start;
}
.policy-block { flex: 1; min-width: 220px; }
.policy-divider { width: 1px; background: var(--border); align-self: stretch; min-height: 60px; }
.block-label { font-size: 11px; color: var(--muted); margin-bottom: 4px; font-weight: 600;letter-spacing: 0.01em; }
.inline-fields {
  display: flex;
  flex-wrap: wrap;
  gap: 4px 8px;
  margin-bottom: 4px;
}
.inline-field {
  display: flex;
  flex-direction: column;
  gap: 2px;
  min-width: 72px;
}
.inline-field span { font-size: 11px; color: var(--muted); }
.inline-field input {
  width: 64px;
  padding: 2px 4px;
  font-size: 11px;
}
.policy-msg { font-size: 11px; color: var(--accent-h); margin-top: 4px; }

.profile-grid {
  display: grid;
  grid-template-columns: repeat(3, minmax(0, 1fr));
  gap: 8px;
}
.profile-grid.flat .profile-col {
  padding: 4px 4px;
  border-right: 1px solid var(--border);
  background: transparent;
  border-radius: 0;
}
.profile-grid.flat .profile-col:last-child { border-right: none; }
.profile-col-head {
  font-size: 11px;
  font-weight: 600;
  margin-bottom: 4px;
  text-align: center;
}

.cost-grid {
  display: grid;
  grid-template-columns: repeat(auto-fit, minmax(260px, 1fr));
  gap: 8px;
}

.compact-alert { padding: 4px 8px; margin-bottom: 0; font-size: 11px; }
.empty-hint { text-align: center; color: var(--muted); font-size: 11px; padding: 16px; }
.empty-state {
  text-align: center;
  color: var(--muted);
  font-size: 12px;
  padding: 24px 16px;
}
.empty-state p { margin: 0; }
.link-btn {
  background: none;
  border: none;
  color: var(--accent-h);
  cursor: pointer;
  font-size: inherit;
  text-decoration: underline;
  padding: 0;
}
.cell-popup { margin-top: 4px; }
.compact-decisions { display: flex; flex-direction: column; gap: 4px; }
.dec-row {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 4px;
  font-size: 11px;
  padding: 4px 0;
  border-bottom: 1px solid var(--border);
}
.dec-row:last-child { border-bottom: none; }
.dec-row.clickable { cursor: pointer; }
.dec-row.clickable:hover { background: var(--bg-subtle); }
.dec-row.active { background: color-mix(in srgb, var(--accent) 8%, transparent); }

.modal-overlay {
  position: fixed;
  inset: 0;
  z-index: 1000;
  background: var(--overlay-strong);
  display: flex;
  align-items: center;
  justify-content: center;
  padding: 16px;
}
.modal-panel {
  width: min(640px, 100%);
  max-height: 85vh;
  overflow-y: auto;
}

/* Live tab */
.live-grid {
  display: grid;
  grid-template-columns: 1fr 1fr;
  gap: 12px;
  align-items: start;
}
.sim-row { display: flex; gap: 4px; }
.sim-input { flex: 1; font-size: 11px; padding: 3px 4px; min-width: 0; }
.sim-select { width: 72px; font-size: 11px; padding: 3px 4px; flex-shrink: 0; }
.sim-out { margin-top: 4px; }
.sim-pipeline { display: flex; flex-wrap: wrap; align-items: center; gap: 4px; font-size: 11px; }
.sim-step {
  padding: 1px 4px;
  border-radius: 3px;
  font-size: 11px;
  background: var(--bg-subtle);
}
.sim-step.l1 { background: color-mix(in srgb, var(--accent) 12%, transparent); color: var(--accent-h); }
.sim-step.l2.win { background: var(--success-bg); color: var(--success); font-weight: 600; }

.dist-mini { display: grid; grid-template-columns: 1fr 1fr; gap: 8px; }
.dist-col h4 { font-size: 11px;color: var(--muted); margin: 0 0 4px; letter-spacing: 0.01em; }
.dist-row {
  display: grid;
  grid-template-columns: 56px 1fr 24px;
  align-items: center;
  gap: 4px;
  margin-bottom: 2px;
  font-size: 11px;
}
.dist-label { color: var(--muted); overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.dist-bar-bg { height: 6px; background: color-mix(in srgb, var(--border) 30%, transparent); border-radius: 2px; overflow: hidden; }
.dist-bar-fill { height: 100%; background: var(--success); border-radius: 2px; }
.dist-bar-fill.accent { background: var(--accent); }
.dist-count { text-align: right; font-variant-numeric: tabular-nums; font-size: 11px; }

.auto-toggle { font-size: 11px; color: var(--muted); display: flex; align-items: center; gap: 3px; cursor: pointer; }
.decision-detail { display: flex; flex-direction: column; gap: 4px; }
.candidates-compact { display: flex; flex-wrap: wrap; gap: 3px; }

.text-muted { color: var(--muted); font-size: 11px; }
.text-danger { color: var(--danger); font-size: 11px; }

.resolve-controls {
  display: flex;
  align-items: center;
  gap: 4px;
  flex-wrap: nowrap;
  margin-bottom: 4px;
}
.resolve-controls .resolve-picker { flex: 1; min-width: 200px; }
.resolve-controls .resolve-profile {
  width: 140px;
  flex-shrink: 0;
  font-size: 11px;
  padding: 3px 4px;
}
.resolve-controls .btn { flex-shrink: 0; }

.resolve-row { display: table-row; }
.resolve-row[draggable="true"] { cursor: grab; }
.resolve-row[draggable="true"]:active { cursor: grabbing; }
.resolve-row.dragging { opacity: .55; }
.resolve-row .drag-cell {
  width: 24px;
  color: var(--muted);
  text-align: center;
  font-size: 15px;
  cursor: grab;
  user-select: none;
}
.resolve-row .rank-cell {
  width: 32px;
  color: var(--muted);
  font-variant-numeric: tabular-nums;
  text-align: right;
}
.resolve-row .priority-cell {
  text-align: center;
  vertical-align: middle;
  white-space: nowrap;
}
.resolve-row .priority-cell .priority-star {
  color: var(--warning);
  font-size: 14px;
  line-height: 1;
}
.resolve-row .priority-cell .priority-toggle {
  display: inline-flex;
  align-items: center;
  gap: 4px;
  cursor: pointer;
  margin: 0;
}
.resolve-row .priority-cell .priority-toggle input[type='checkbox'] {
  width: 14px;
  height: 14px;
  accent-color: var(--warning);
}
.resolve-row .priority-cell.is-saving { opacity: .55; }
.reorder-error { color: var(--kx-danger); font-size: 11px; }
.resolve-picker { min-width: 200px; }
.resolve-profile { font-size: 11px; padding: 3px 4px; }

.resolve-table { table-layout: fixed; }
.resolve-table thead th { white-space: nowrap; }
.resolve-table tbody td { vertical-align: top; }
.resolve-table .col-provider { width: auto; }
.resolve-table .col-provider .provider-name { font-weight: 600; }
.resolve-table .col-upstream { word-break: break-all; }
.resolve-table .col-upstream code { word-break: break-all; display: inline-block; max-width: 100%; }
.resolve-table .row-actions { white-space: nowrap; text-align: right; }
.resolve-table .block-reason { font-size: 11px; margin-top: 2px; }
.resolve-meta { display: flex; flex-wrap: wrap; gap: 8px 16px; font-size: 11px; }
.resolve-meta code { font-size: 11px; }
.plan-order { margin-top: 4px; font-size: 11px; color: var(--muted); word-break: break-all; }
.mono-sm { font-family: ui-monospace, monospace; font-size: 11px; }

@media (max-width: 768px) {
  .top-bar-head { gap: 4px; }
  .seg-tabs { order: 3; width: 100%; justify-content: stretch; }
  .seg-tab { flex: 1; text-align: center; padding: 4px 4px; }
  .refresh-btn { order: 2; margin-left: auto; }
  .pipe-steps { display: none; }
  .pipe-title::after { content: ' · Prompt→Profile→模型 / 解析→Tier→P2C'; font-weight: 400; color: var(--muted); font-size: 11px; }
  .expand-grid { grid-template-columns: 1fr; }
  .profile-grid { grid-template-columns: 1fr; }
  .profile-grid.flat .profile-col { border-right: none; border-bottom: 1px solid var(--border); padding-bottom: 8px; }
  .live-grid { grid-template-columns: 1fr; }
  .dist-mini { grid-template-columns: 1fr; }
  .policy-inline { flex-direction: column; }
  .policy-divider { width: 100%; height: 1px; min-height: 0; }
  .dense-table thead { display: none; }
  .dense-table tbody tr.model-row td:nth-child(n+4):not(:last-child) { display: none; }
}

@media (max-width: 480px) {
  .toolbar-filters { width: 100%; }
  .inline-fields { gap: 4px; }
}

/* ── 2026-10-27 第 17 增量（AI 痕迹门 V3）：图标尺寸 ──
   element-plus 图标是裸 <svg viewBox="0 0 1024 1024">，**不带 width/height**
   ⇒ 浏览器按包含块宽度渲染（会撑爆布局）⇒ 必须显式定尺寸。
   尺寸沿用原字形的 font-size 观感（字形墨迹 ≈ 0.7em）。 */
.refresh-btn > svg { width: 13px; height: 13px; }
.drag-cell > svg { width: 13px; height: 13px; }
.priority-star > svg { width: 12px; height: 12px; }

/* ── 2026-10-27 第 17 增量（AI 痕迹门 V3 · 插值形态）：图标尺寸 ──
   element-plus 图标是裸 <svg viewBox="0 0 1024 1024">，**不带 width/height**
   ⇒ 浏览器按包含块宽度渲染（会撑爆布局）⇒ 必须显式定尺寸。 */
.expand-icon > svg { width: 11px; height: 11px; }
.badge > svg { width: 11px; height: 11px; }
</style>
