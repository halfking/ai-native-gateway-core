<script setup lang="ts">
import { useI18n } from 'vue-i18n'
import { surfaceError } from '../i18n/errorSurface'
import { ArrowDown, ArrowUp, Check, Close, Rank, Refresh } from '@element-plus/icons-vue'
import { formatDateTime, formatTimeOnly } from '../utils/datetime'
import { ref, computed, nextTick, onMounted, watch } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import {
  listWorkTypes, getWorkType, createWorkType, updateWorkType, deleteWorkType,
  putWorkTypeRoutes, getWorkTypeStats, syncWorkTypesFromACC,
  PROFILES, CATEGORIES,
  groupRoutesByLayer, normalizeRouteTier,
  type WorkTypeConfig, type WorkTypeStats, type ModelRoute, type ModelRouteTier, type WorkTypeSyncMeta,
} from '../api-work-types'
import {
  getAutoRouteAudit, getAutoRouteDecisions,
  type AutoRouteAudit, type AutoRouteDecision,
} from '../api-autoroute'
import { probeModel, type ProbeResult } from '../api'
import { useL1TaskTypes } from '../composables/useL1TaskTypes'
import ModelPicker from '../components/ModelPicker.vue'
import WorkTypeLearningPanel from '../components/WorkTypeLearningPanel.vue'
import { confirmDialog } from '../composables/useConfirmDialog'
import KxDateRangePicker from '../components/ui/KxDateRangePicker.vue'
import { useRangeDays } from '../composables/useSpanDaysRange'

const { t } = useI18n()


// Per-layer cap. Three tiers (primary/secondary/fallback) × 5 models = 15 routes max
// per work type, which is well below the historical 3-row hard limit but
// generous enough for operators to build a real priority sequence.
const MAX_ROUTES_PER_LAYER = 5

// Keep all configured tiers editable. The backend replaces the complete route
// set on save, so omitting a tier would delete routes that were not rendered.
const EDITABLE_TIERS: ModelRouteTier[] = ['primary', 'secondary', 'fallback']

const route = useRoute()
const router = useRouter()

const detailKey = computed(() => {
  const p = route.params.key
  if (typeof p === 'string' && p && p !== 'settings') return p
  return ''
})

const isDetailView = computed(() => Boolean(detailKey.value))
const activeTab = computed(() => isDetailView.value || route.path.endsWith('/settings') ? 'settings' : 'overview')
const candidateSection = ref<HTMLElement | null>(null)
watch(candidateSection, (section) => {
  if (section && route.hash === '#candidate-models') section.focus()
})

// ── Overview data ─────────────────────────────────────
// 2026-11-19 时间范围统一轮：统计窗口从固定 24h 参数化（后端 ?days=），
// 与全站 KxDateRangePicker 同一 span 口径；默认仍 1 天（= 旧行为 24h 窗）。
const statsDays = ref(1)
// ★ 2026-11-23 批判式审计轮：改用 useRangeDays（此前用 useSpanDaysRange，
//   把用户选的自定义区间压成「跨度天数」）。
//   后端 work-types/stats 现已支持真实区间 start/end（admin/work_types.go
//   parseStatsTimeRange）⇒ 前端压成 days 等于把能力扔掉：界面显示
//   2026-09-01~2026-09-10，数据却是「最近 10 天」（静默错误答案）。
const {
  presets: dayPresets,
  rangeValue: statsRange,
  customRange: statsCustomRange,
  applyRange: applyStatsRange,
} = useRangeDays(statsDays, [
  { days: 1, labelKey: 'common.dateRange.preset.today' },
  { days: 7, labelKey: 'common.dateRange.preset.last7d' },
  { days: 30, labelKey: 'common.dateRange.preset.last30d' },
  { days: 90, labelKey: 'dashboard.range.last90d' },
])
/** 窗口标签（跟随后端返回；缺省 24h 兼容旧响应） */
const windowLabel = computed(() => stats.value?.window ?? '24h')

const audit = ref<AutoRouteAudit>({
  total_auto_requests: 0, success_rate: 0,
  task_distribution: {}, profile_distribution: {}, top_chosen_models: [],
})
const stats = ref<WorkTypeStats | null>(null)
const decisions = ref<AutoRouteDecision[]>([])
const loading = ref(false)

async function loadOverview() {
  loading.value = true
  try {
    const [a, s, d] = await Promise.all([
      getAutoRouteAudit(),
      getWorkTypeStats(statsCustomRange.value
        ? { start: statsCustomRange.value.start, end: statsCustomRange.value.end }
        : { days: statsDays.value }),
      getAutoRouteDecisions(10),
    ])
    audit.value = a
    stats.value = s
    syncMeta.value = s.sync_meta ?? null
    decisions.value = d
  } catch (e) {
    console.error('loadOverview', e)
  } finally {
    loading.value = false
  }
}

// 窗口切换即重拉（时间范围是统计的语义组成部分，不是独立筛选）。
watch(statsDays, () => { loadOverview() })

const wtStatsEntries = computed(() => {
  if (!stats.value) return []
  return Object.values(stats.value.by_work_type)
    .sort((a, b) => (b.count_window ?? b.count_24h) - (a.count_window ?? a.count_24h))
    .slice(0, 10)
})

const wtStatsMax = computed(() => Math.max(...wtStatsEntries.value.map(e => e.count_window ?? e.count_24h), 1))

function distEntries(d: Record<string, number>): Array<[string, number]> {
  return Object.entries(d).sort((a, b) => b[1] - a[1])
}
function distMax(d: Record<string, number>): number {
  return Math.max(...Object.values(d), 1)
}
function fmt(n: number | undefined, digits = 1): string {
  if (n === undefined || n === null || isNaN(n)) return '-'
  return n.toFixed(digits)
}
// L1 task types come from useL1TaskTypes composable (DB-backed, refreshed on
// mount via listL1TaskTypes()). The composable seeds canonical 8 immediately
// so first paint isn't blank, then swaps in the live DB-derived list once
// the response lands.
const { l1TaskTypes, l1Label, refreshL1TaskTypes } = useL1TaskTypes()
function profileLabel(key: string): string {
  return PROFILES.find(p => p.key === key)?.label ?? key
}

function routeSummary(wt: WorkTypeConfig): string[] {
  const routes = wt.model_routes ?? []
  return routes
    .filter(r => r.enabled !== false && r.canonical_name)
    .sort((a, b) => {
      // Mirror the backend ordering (tier rank ASC, weight DESC) so the
      // summary chip strip matches what the editor shows.
      const tierRank: Record<ModelRouteTier, number> = { primary: 0, secondary: 1, fallback: 2 }
      const ta = tierRank[normalizeRouteTier(a)] ?? 1
      const tb = tierRank[normalizeRouteTier(b)] ?? 1
      if (ta !== tb) return ta - tb
      return b.weight - a.weight
    })
    .map(r => r.canonical_name)
}

function routeTierCount(wt: WorkTypeConfig, tier: ModelRouteTier): number {
  const routes = wt.model_routes ?? []
  return routes.filter(r => r.enabled !== false && r.canonical_name && normalizeRouteTier(r) === tier).length
}

// ── Settings / CRUD ───────────────────────────────────
const workTypes = ref<WorkTypeConfig[]>([])
const settingsLoading = ref(false)
const settingsError = ref('')
let settingsGeneration = 0
const syncMsg = ref('')
const syncOk = ref<boolean | null>(null)
const syncMeta = ref<WorkTypeSyncMeta | null>(null)

const showCreateModal = ref(false)
const createForm = ref({
  key: '', label: '', category: '通用', l1_task_type: 'chat',
  default_profile: 'smart' as 'smart' | 'speed_first' | 'cost_first',
  tags: '', prompt_keywords: '', sort_order: 0, enabled: true,
  acc_task_type: '',
})
const createError = ref('')

const detail = ref<WorkTypeConfig | null>(null)
const detailForm = ref({
  label: '', category: '通用', l1_task_type: 'chat',
  default_profile: 'smart' as 'smart' | 'speed_first' | 'cost_first',
  tags: '', prompt_keywords: [] as string[], sort_order: 0,
  acc_task_type: '',
})
const detailSaving = ref(false)
const toggleSaving = ref(false)
const detailMsg = ref('')

const keywordInput = ref('')

function addKeyword() {
  const raw = keywordInput.value.trim()
  if (!raw) return
  const parts = raw.split(/[,，]/).map(s => s.trim()).filter(Boolean)
  for (const kw of parts) {
    if (!detailForm.value.prompt_keywords.includes(kw)) {
      detailForm.value.prompt_keywords.push(kw)
    }
  }
  keywordInput.value = ''
}

function removeKeyword(kw: string) {
  const idx = detailForm.value.prompt_keywords.indexOf(kw)
  if (idx >= 0) detailForm.value.prompt_keywords.splice(idx, 1)
}

function onKeywordKeydown(e: KeyboardEvent) {
  if (e.key === 'Enter' || e.key === ',') {
    e.preventDefault()
    addKeyword()
  } else if (e.key === 'Backspace' && !keywordInput.value && detailForm.value.prompt_keywords.length) {
    removeKeyword(detailForm.value.prompt_keywords[detailForm.value.prompt_keywords.length - 1])
  }
}

// routesDraft is keyed by editable tier so each layer is independent.
// Within a layer, priority is order in the array (weight is derived
// when saving so we never lose data even if the operator drags rows
// around).
type DraftRoute = ModelRoute & { draftKey: number }
let nextDraftKey = 0
const routesDraft = ref<Record<ModelRouteTier, DraftRoute[]>>({
  primary: [],
  secondary: [],
  fallback: [],
})
const routesSaving = ref(false)
const routesMsg = ref('')
const routesError = ref('')

const testResults = ref<Record<string, ProbeResult>>({})
const testErrors = ref<Record<string, string>>({})
const testingModel = ref<string | null>(null)
const testingAll = ref(false)

// Drag state — one shared "from" index per tier so all three layers can be
// re-ordered independently without cross-layer bookkeeping.
const dragState = ref<{ tier: ModelRouteTier | null; index: number | null }>({
  tier: null,
  index: null,
})

function useSavedRoutes(routes?: ModelRoute[]) {
  const grouped = groupRoutesByLayer(routes)
  const draftRows = (rows: ModelRoute[]) => rows.map(rt => ({ ...rt, draftKey: ++nextDraftKey }))
  routesDraft.value = {
    primary: draftRows(grouped.primary),
    secondary: draftRows(grouped.secondary),
    fallback: draftRows(grouped.fallback),
  }
}

function freshRouteRow(tier: ModelRouteTier): DraftRoute {
  return {
    canonical_name: '',
    weight: 1,
    min_score: 0,
    enabled: true,
    tier,
    task_quality_score: 0,
    draftKey: ++nextDraftKey,
  }
}

function onRouteDragStart(tier: ModelRouteTier, index: number) {
  dragState.value = { tier, index }
}

function moveRoute(tier: ModelRouteTier, from: number, to: number) {
  const list = [...routesDraft.value[tier]]
  if (to < 0 || to >= list.length) return
  const [row] = list.splice(from, 1)
  list.splice(to, 0, row)
  routesDraft.value[tier] = list.map((rt, index) => ({ ...rt, weight: list.length - index }))
}

async function moveRouteWithFocus(event: MouseEvent, tier: ModelRouteTier, from: number, to: number) {
  const button = event.currentTarget as HTMLButtonElement
  const row = button.closest('li')
  moveRoute(tier, from, to)
  await nextTick()
  const next = button.disabled ? row?.querySelector<HTMLButtonElement>('.route-move:not(:disabled)') : button
  next?.focus()
}

function onRouteDragOver(event: DragEvent, tier: ModelRouteTier, index: number) {
  event.preventDefault()
  const { tier: fromTier, index: fromIndex } = dragState.value
  if (fromTier !== tier || fromIndex === null || fromIndex === index) return
  moveRoute(tier, fromIndex, index)
  dragState.value = { tier, index }
}

function onRouteDragEnd() {
  dragState.value = { tier: null, index: null }
}

function addRouteRow(tier: ModelRouteTier, canonicalName = '') {
  const rows = routesDraft.value[tier]
  if (rows.length >= MAX_ROUTES_PER_LAYER) return
  const lowest = rows.length ? Math.min(...rows.map(row => Math.round(row.weight * 100))) : 200
  // The database stores two decimal places. When there is no smaller
  // positive weight, give the existing order fresh room for an append.
  if (lowest <= 1) rows.forEach((row, index) => { row.weight = rows.length - index + 1 })
  const weight = lowest <= 1 ? 1 : Math.floor(lowest / 2) / 100
  rows.push({ ...freshRouteRow(tier), canonical_name: canonicalName, weight })
}

const draftModels = computed(() => EDITABLE_TIERS.flatMap(tier =>
  routesDraft.value[tier].map(row => row.canonical_name.trim().toLowerCase()).filter(Boolean),
))
const suggestionTier = computed(() => {
  const preferred = draftModels.value.length
    ? (['secondary', 'fallback', 'primary'] as const)
    : EDITABLE_TIERS
  return preferred.find(tier => routesDraft.value[tier].length < MAX_ROUTES_PER_LAYER)
})

function stageSuggestion(model: string) {
  if (suggestionTier.value && !draftModels.value.includes(model.toLowerCase())) {
    addRouteRow(suggestionTier.value, model)
  }
}

function removeRouteRow(tier: ModelRouteTier, index: number) {
  const list = [...routesDraft.value[tier]]
  const [removed] = list.splice(index, 1)
  routesDraft.value = { ...routesDraft.value, [tier]: list }
  // Clear any stale test result for the removed model so a future row
  // picking the same canonical_name does not show a misleading ✔.
  if (removed?.canonical_name) {
    delete testResults.value[removed.canonical_name]
    delete testErrors.value[removed.canonical_name]
  }
}

function totalRouteCount(): number {
  return EDITABLE_TIERS.reduce((total, tier) => total + routesDraft.value[tier].length, 0)
}

function tierTextKey(tier: ModelRouteTier, kind: 'add' | 'empty'): string {
  const suffix = tier[0].toUpperCase() + tier.slice(1)
  return `workTypes.layers.${kind}${suffix}`
}

function syncDetailForm(wt: WorkTypeConfig) {
  detailForm.value = {
    label: wt.label,
    category: wt.category,
    l1_task_type: wt.l1_task_type,
    default_profile: wt.default_profile,
    tags: wt.tags.join(', '),
    prompt_keywords: [...wt.prompt_keywords],
    sort_order: wt.sort_order,
    acc_task_type: wt.acc_task_type ?? '',
  }
}

async function loadSettings() {
  const key = detailKey.value
  if (key && detail.value?.key === key && (routesSaving.value || detailSaving.value || toggleSaving.value)) return
  const generation = ++settingsGeneration
  settingsLoading.value = true
  settingsError.value = ''
  if (detail.value?.key !== key) {
    detail.value = null
    routesMsg.value = ''
    routesError.value = ''
    detailMsg.value = ''
    keywordInput.value = ''
  }
  try {
    if (key) {
      const result = await getWorkType(key)
      if (generation !== settingsGeneration) return
      detail.value = result
      syncDetailForm(result)
      useSavedRoutes(result.model_routes)
      testResults.value = {}
      testErrors.value = {}
    } else {
      const result = await listWorkTypes(true)
      if (generation === settingsGeneration) workTypes.value = result
    }
  } catch (e) {
    if (generation === settingsGeneration) settingsError.value = surfaceError(e)
  } finally {
    if (generation === settingsGeneration) settingsLoading.value = false
  }
}

function openCreate() {
  createForm.value = {
    key: '', label: '', category: '通用', l1_task_type: 'chat',
    default_profile: 'smart', tags: '', prompt_keywords: '',
    sort_order: workTypes.value.length + 1, enabled: true,
    acc_task_type: '',
  }
  createError.value = ''
  showCreateModal.value = true
}

async function saveCreate() {
  createError.value = ''
  const tags = createForm.value.tags.split(/[,，]/).map(s => s.trim()).filter(Boolean)
  const kw = createForm.value.prompt_keywords.split(/[,，]/).map(s => s.trim()).filter(Boolean)
  try {
    const payload: Partial<WorkTypeConfig> & { key: string; label: string; category: string; l1_task_type: string } = {
      key: createForm.value.key.trim(),
      label: createForm.value.label.trim(),
      category: createForm.value.category,
      l1_task_type: createForm.value.l1_task_type,
      default_profile: createForm.value.default_profile,
      tags, prompt_keywords: kw,
      sort_order: createForm.value.sort_order,
      enabled: createForm.value.enabled,
    }
    const accType = createForm.value.acc_task_type.trim()
    if (accType) payload.acc_task_type = accType
    else payload.acc_task_type = null
    const wt = await createWorkType(payload)
    showCreateModal.value = false
    openDetail(wt.key)
  } catch (e) {
    createError.value = String(e)
  }
}

async function saveDetailMeta() {
  const key = detailKey.value
  if (!key || detail.value?.key !== key || detailSaving.value || toggleSaving.value) return
  detailSaving.value = true
  detailMsg.value = ''
  const tags = detailForm.value.tags.split(/[,，]/).map(s => s.trim()).filter(Boolean)
  // Flush any pending keyword input before save
  if (keywordInput.value.trim()) addKeyword()
  try {
    const payload: Partial<WorkTypeConfig> = {
      label: detailForm.value.label.trim(),
      category: detailForm.value.category,
      l1_task_type: detailForm.value.l1_task_type,
      default_profile: detailForm.value.default_profile,
      tags,
      prompt_keywords: [...detailForm.value.prompt_keywords],
      sort_order: detailForm.value.sort_order,
    }
    const accType = detailForm.value.acc_task_type.trim()
    if (accType) payload.acc_task_type = accType
    else payload.acc_task_type = null
    const result = await updateWorkType(key, payload)
    if (detail.value?.key !== key) return
    detail.value = { ...result, model_routes: detail.value.model_routes }
    syncDetailForm(detail.value)
    detailMsg.value = t('workTypes.savedOk')
  } catch (e) {
    if (detail.value?.key === key) detailMsg.value = surfaceError(e)
  } finally {
    detailSaving.value = false
  }
}

async function toggleEnabled() {
  const key = detailKey.value
  if (!key || detail.value?.key !== key || toggleSaving.value || detailSaving.value) return
  const next = !detail.value.enabled
  const action = next ? t('workTypes.detail.errors.confirmEnable') : t('workTypes.detail.errors.confirmDisable')
  if (!next && !(await confirmDialog(t('workTypes.detail.errors.toggleConfirm', { action, name: detail.value.label })))) return
  if (detail.value?.key !== key || toggleSaving.value || detailSaving.value) return
  toggleSaving.value = true
  try {
    if (next) {
      await updateWorkType(key, { enabled: true })
    } else {
      await deleteWorkType(key)
    }
    if (detail.value?.key === key) detail.value = { ...detail.value, enabled: next }
  } catch (e) {
    if (detail.value?.key === key) detailMsg.value = surfaceError(e)
  } finally {
    toggleSaving.value = false
  }
}

async function saveRoutes() {
  const key = detailKey.value
  if (!key || detail.value?.key !== key || routesSaving.value) return
  routesMsg.value = ''
  routesError.value = ''
  if (draftModels.value.length !== totalRouteCount()) {
    routesError.value = t('workTypes.candidates.incomplete')
    return
  }
  if (new Set(draftModels.value).size !== draftModels.value.length) {
    routesError.value = t('workTypes.candidates.duplicate')
    return
  }
  if (EDITABLE_TIERS.some(tier => routesDraft.value[tier].some(
    row => !Number.isFinite(row.weight) || row.weight < 0.01 || row.weight > 999.99,
  ))) {
    routesError.value = t('workTypes.candidates.invalidWeight')
    return
  }
  const payload = EDITABLE_TIERS.flatMap(tier => routesDraft.value[tier].map(rt => ({
    canonical_name: rt.canonical_name.trim(),
    tier,
    enabled: rt.enabled,
    weight: Math.round(rt.weight * 100) / 100,
    min_score: Number.isFinite(rt.min_score) ? rt.min_score : 0,
    task_quality_score: Number.isFinite(rt.task_quality_score)
      ? Math.max(0, Math.min(100, rt.task_quality_score))
      : 0,
  })))
  routesSaving.value = true
  try {
    const result = await putWorkTypeRoutes(key, payload)
    if (detail.value?.key !== key) {
      if (activeTab.value === 'settings' && !detailKey.value) await loadSettings()
      return
    }
    detail.value = { ...detail.value, model_routes: result.model_routes }
    useSavedRoutes(result.model_routes)
    routesMsg.value = t('workTypes.savedOk')
  } catch (e) {
    if (detail.value?.key === key) routesError.value = surfaceError(e)
  } finally {
    routesSaving.value = false
  }
}

async function testRoute(rt: ModelRoute) {
  const name = rt.canonical_name.trim()
  if (!name) return
  testingModel.value = name
  delete testErrors.value[name]
  try {
    testResults.value[name] = await probeModel(name, [{ role: 'user', content: 'ping' }], 8)
  } catch (e) {
    testErrors.value[name] = surfaceError(e, { key: 'workTypes.testFailedShort' })
    delete testResults.value[name]
  } finally {
    if (testingModel.value === name) testingModel.value = null
  }
}

async function testAllRoutes() {
  testingAll.value = true
  const all: ModelRoute[] = []
  for (const tier of EDITABLE_TIERS) {
    for (const rt of routesDraft.value[tier]) {
      if (rt.enabled !== false && rt.canonical_name.trim()) all.push(rt)
    }
  }
  for (const rt of all) {
    await testRoute(rt)
  }
  testingAll.value = false
}

async function doSyncACC() {
  syncMsg.value = ''
  syncOk.value = null
  try {
    const r = await syncWorkTypesFromACC()
    syncOk.value = r.synced
    syncMsg.value = r.message
    syncMeta.value = r.sync_meta ?? syncMeta.value
    await loadSettings()
    await loadOverview()
  } catch (e) {
    syncOk.value = false
    syncMsg.value = String(e)
  }
}

function goTab(tab: 'overview' | 'settings') {
  router.push(tab === 'settings' ? '/routing-v2/work-types/settings' : '/routing-v2/work-types')
}

function openDetail(key: string) {
  router.push(detailLocation(key))
}

function detailLocation(key: string) {
  return { path: `/routing-v2/work-types/${encodeURIComponent(key)}`, hash: '#candidate-models' }
}

watch([activeTab, detailKey], ([tab]) => {
  if (tab === 'settings') void loadSettings()
  else {
    settingsGeneration += 1
    settingsLoading.value = false
  }
}, { immediate: true })

onMounted(() => {
  void loadOverview()
  void refreshL1TaskTypes()
})
</script>

<template>
  <div class="work-types-view" :class="{ 'work-types-view--detail': isDetailView }">
    <div class="top-bar">
      <div class="top-bar-head">
        <router-link to="/routing-v2" class="back-link">{{ t('workTypes.topBar.backToRouting') }}</router-link>
        <h2>{{ t('workTypes.topBar.title') }}</h2>
        <div class="seg-tabs">
          <button class="seg-tab" :class="{ active: activeTab === 'overview' }" @click="goTab('overview')">{{ t('workTypes.topBar.tabOverview') }}</button>
          <button class="seg-tab" :class="{ active: activeTab === 'settings' }" @click="goTab('settings')">{{ t('workTypes.topBar.tabSettings') }}</button>
        </div>
        <button
          class="btn btn-sm btn-ghost refresh-btn"
          :disabled="activeTab === 'settings' && (settingsLoading || (isDetailView && (routesSaving || detailSaving || toggleSaving)))"
          :title="t('workTypes.topBar.refresh')"
          @click="activeTab === 'overview' ? loadOverview() : loadSettings()"
        ><Refresh /></button>
      </div>
      <div class="hero-stats">
        <span class="chip">{{ t('workTypes.topBar.chipAutoWindow', { window: windowLabel }) }} <strong>{{ stats?.total_auto ?? audit.total_auto_requests }}</strong></span>
        <span class="chip">{{ t('workTypes.topBar.chipType') }} <strong>{{ workTypes.length || wtStatsEntries.length }}</strong></span>
        <span class="chip">{{ t('workTypes.topBar.chipSuccessRate') }} <strong>{{ fmt(audit.success_rate * 100, 1) }}%</strong></span>
        <span v-if="syncMeta?.last_synced_at" class="chip">{{ t('workTypes.topBar.chipLastSync') }} <strong>{{ formatDateTime(syncMeta.last_synced_at) }}</strong></span>
      </div>
      <!-- 2026-11-19 时间范围统一轮：统计窗口与全站 KxDateRangePicker 同口径 -->
      <div v-if="activeTab === 'overview'" class="wt-range-bar">
        <span class="wt-range-label">{{ t('common.dateRange.title') }}</span>
        <KxDateRangePicker
          :model-value="statsRange"
          :presets="dayPresets"
          :max-span-days="90"
          :disabled="loading"
          @apply="applyStatsRange"
        />
      </div>
    </div>

    <!-- ═══ Overview ═══ -->
    <div v-if="activeTab === 'overview'" class="tab-content">
      <div class="overview-grid">
        <div class="card compact-card">
          <div class="section-head tight">
            <span class="layer-tag l1">L1</span>
            <h3>{{ t('workTypes.overview.autoStatsTitle') }}</h3>
          </div>
          <div class="stat-row">
            <div class="stat-block">
              <div class="stat-val">{{ audit.total_auto_requests }}</div>
              <div class="stat-lbl">{{ t('workTypes.overview.req7d') }}</div>
            </div>
            <div class="stat-block">
              <div class="stat-val">{{ fmt(audit.success_rate * 100, 1) }}%</div>
              <div class="stat-lbl">{{ t('workTypes.overview.successRate') }}</div>
            </div>
          </div>
          <div class="dist-mini">
            <div class="dist-col">
              <h4>{{ t('workTypes.overview.l1TasksTitle') }}</h4>
              <div v-for="[task, count] in distEntries(audit.task_distribution).slice(0, 5)" :key="task" class="dist-row">
                <span class="dist-label">{{ l1Label(task) }}</span>
                <div class="dist-bar-bg"><div class="dist-bar-fill" :style="{ width: (count / distMax(audit.task_distribution) * 100) + '%' }" /></div>
                <span class="dist-count">{{ count }}</span>
              </div>
            </div>
          </div>
        </div>

        <div class="card compact-card">
          <div class="section-head tight">
            <span class="layer-tag l1">WT</span>
            <h3>{{ t('workTypes.overview.wtDistWindow', { window: windowLabel }) }}</h3>
          </div>
          <div v-if="loading" class="loading-hint">{{ t('workTypes.loading') }}</div>
          <div v-else-if="wtStatsEntries.length" class="dist-col full">
            <div v-for="e in wtStatsEntries" :key="e.key" class="dist-row clickable" @click="router.push({ path: '/routing-v2', query: { tab: 'analytics', row: 'work_type', filter: e.key } })">
              <span class="dist-label" :title="e.key">{{ e.label }}</span>
              <div class="dist-bar-bg"><div class="dist-bar-fill accent" :style="{ width: ((e.count_window ?? e.count_24h) / wtStatsMax * 100) + '%' }" /></div>
              <span class="dist-count">{{ e.count_window ?? e.count_24h }}</span>
            </div>
          </div>
          <div v-else class="text-muted">{{ t('workTypes.overview.wtNoDataWindow', { window: windowLabel }) }}</div>
        </div>

        <div class="card compact-card">
          <div class="section-head tight"><h3>{{ t('workTypes.overview.modelTopWindow', { window: windowLabel }) }}</h3></div>
          <table v-if="stats?.top_models?.length" class="dense-table">
            <thead><tr><th>{{ t('workTypes.overview.modelTopTableModel') }}</th><th>{{ t('workTypes.overview.modelTopTableCount') }}</th></tr></thead>
            <tbody>
              <tr v-for="m in stats.top_models.slice(0, 8)" :key="m.model">
                <td class="model-name">{{ m.model }}</td>
                <td>{{ m.count }}</td>
              </tr>
            </tbody>
          </table>
          <div v-else class="text-muted">{{ t('workTypes.overview.noDataText') }}</div>
        </div>

        <div class="card compact-card span-2">
          <div class="section-head tight"><h3>{{ t('workTypes.overview.recentDecisionsTitle') }}</h3></div>
          <div class="table-wrap">
            <table v-if="decisions.length" class="dense-table">
              <thead><tr><th>{{ t('workTypes.overview.decisionsTableTime') }}</th><th>{{ t('workTypes.overview.decisionsTableL1') }}</th><th>{{ t('workTypes.overview.decisionsTableProfile') }}</th><th>{{ t('workTypes.overview.decisionsTableModel') }}</th><th>{{ t('workTypes.overview.decisionsTableStatus') }}</th></tr></thead>
              <tbody>
                <tr v-for="d in decisions" :key="d.request_id">
                  <td>{{ formatTimeOnly(d.ts) }}</td>
                  <td><span class="badge badge-blue">{{ d.task_type || '-' }}</span></td>
                  <td>{{ d.auto_profile || '-' }}</td>
                  <td class="model-name">{{ d.outbound_model || d.auto_decision?.chosen_model || '-' }}</td>
                  <td><span :class="d.success ? 'badge badge-green' : 'badge badge-red'"><Check v-if="d.success" /><Close v-else /></span></td>
                </tr>
              </tbody>
            </table>
            <div v-else class="text-muted">{{ t('workTypes.overview.decisionsNoData') }}</div>
          </div>
        </div>
      </div>
    </div>

    <!-- ═══ Settings — Detail ═══ -->
    <div v-if="isDetailView && detail" class="tab-content detail-layout">
      <div v-if="settingsError" class="alert alert-danger" role="alert">{{ settingsError }}</div>
      <div class="detail-header card">
        <button class="btn btn-sm btn-ghost" @click="router.push('/routing-v2/work-types/settings')">{{ t('workTypes.detail.backToList') }}</button>
        <div class="detail-title-block">
          <h3>{{ detail.label }}</h3>
          <code class="key-code">{{ detail.key }}</code>
        </div>
        <span :class="detail.enabled ? 'badge badge-green' : 'badge badge-red'">
          {{ detail.enabled ? t('workTypes.enabled') : t('workTypes.disabled') }}
        </span>
        <button
          class="btn btn-sm"
          :class="detail.enabled ? 'btn-ghost' : 'btn-primary'"
          :disabled="toggleSaving || detailSaving || settingsLoading"
          @click="toggleEnabled"
        >
          {{ detail.enabled ? t('workTypes.disable') : t('workTypes.enable') }}
        </button>
      </div>

      <div class="detail-grid">
        <section class="card detail-section">
          <div class="section-head">
            <span class="layer-tag l1">WT</span>
            <h3>{{ t('workTypes.detail.basicConfig') }}</h3>
            <button class="btn btn-primary btn-sm" :disabled="detailSaving || toggleSaving || settingsLoading" @click="saveDetailMeta">
              {{ detailSaving ? t('workTypes.saving') : t('workTypes.save') }}
            </button>
          </div>
          <div v-if="detailMsg" class="inline-msg">{{ detailMsg }}</div>
          <div class="detail-form">
            <label>{{ t('workTypes.modal.fields.name') }}<input v-model="detailForm.label" class="input" /></label>
            <label>{{ t('workTypes.modal.fields.category') }}
              <select v-model="detailForm.category" class="input">
                <option v-for="c in CATEGORIES" :key="c" :value="c">{{ c }}</option>
              </select>
            </label>
            <label>{{ t('workTypes.modal.fields.l1Task') }}
              <select v-model="detailForm.l1_task_type" class="input">
                <option v-for="t in l1TaskTypes" :key="t.key" :value="t.key">{{ t.label }}</option>
              </select>
            </label>
            <label>{{ t('workTypes.modal.fields.profile') }}
              <select v-model="detailForm.default_profile" class="input">
                <option v-for="p in PROFILES" :key="p.key" :value="p.key">{{ p.label }}</option>
              </select>
            </label>
            <label>{{ t('workTypes.modal.fields.sortOrder') }}<input v-model.number="detailForm.sort_order" type="number" class="input" /></label>
            <label class="span-2">{{ t('workTypes.modal.fields.tags') }}<input v-model="detailForm.tags" class="input" /></label>
          </div>
        </section>

        <section class="card detail-section detail-section--intent">
          <div class="section-head">
            <span class="layer-tag intent-tag">IR</span>
            <h3>{{ t('workTypes.detail.intentRecogTitle') }}</h3>
            <span class="text-muted">{{ t('workTypes.detail.keywordCountLabel', { n: detailForm.prompt_keywords.length }) }}</span>
          </div>
          <p class="text-muted intent-hint">{{ t('workTypes.detail.intentRecogHint') }}</p>
          <div class="keyword-chips">
            <span
              v-for="kw in detailForm.prompt_keywords"
              :key="kw"
              class="kw-chip"
            >
              <span class="kw-chip-label">{{ kw }}</span>
              <button
                type="button"
                class="kw-chip-x"
                :title="t('workTypes.detail.removeKeyword')"
                :aria-label="`${t('workTypes.detail.removeKeyword')}: ${kw}`"
                @click="removeKeyword(kw)"
              ><Close /></button>
            </span>
            <input
              v-model="keywordInput"
              class="kw-input"
              :placeholder="detailForm.prompt_keywords.length ? '' : t('workTypes.detail.promptKeywordsPlaceholder')"
              @keydown="onKeywordKeydown"
              @blur="addKeyword"
            />
          </div>
          <div class="acc-mapping">
            <label>
              <span class="field-label">{{ t('workTypes.detail.accTaskTypeLabel') }}</span>
              <input
                v-model="detailForm.acc_task_type"
                class="input"
                :placeholder="t('workTypes.detail.accTaskTypePlaceholder')"
              />
            </label>
            <p class="text-muted field-hint">{{ t('workTypes.detail.accTaskTypeHint') }}</p>
          </div>
          <div class="intent-actions">
            <button class="btn btn-primary btn-sm" :disabled="detailSaving || toggleSaving || settingsLoading" @click="saveDetailMeta">
              {{ detailSaving ? t('workTypes.saving') : t('workTypes.save') }}
            </button>
          </div>
        </section>

        <section
          id="candidate-models"
          ref="candidateSection"
          class="card detail-section detail-section--routes"
          tabindex="-1"
          aria-labelledby="candidate-models-title"
        >
          <div class="section-head">
            <h3 id="candidate-models-title">{{ t('workTypes.detail.modelTypeRoutes') }}</h3>
            <span class="text-muted route-hint">{{ t('workTypes.layers.maxRoutesPerLayer', { n: MAX_ROUTES_PER_LAYER }) }}</span>
            <button class="btn btn-primary btn-sm" :disabled="routesSaving || settingsLoading" @click="saveRoutes">
              {{ routesSaving ? t('workTypes.saving') : t('workTypes.saveBtn') }}
            </button>
          </div>
          <div v-if="routesError" class="alert alert-danger" role="alert">{{ routesError }}</div>
          <div v-else-if="routesMsg" class="inline-msg" role="status">{{ routesMsg }}</div>

          <WorkTypeLearningPanel
            :key="detail.key"
            :work-type-key="detail.key"
            :work-type-enabled="detail.enabled"
            :draft-models="draftModels"
            :can-stage="Boolean(suggestionTier) && !routesSaving"
            @stage="stageSuggestion"
          />

          <div v-if="!totalRouteCount()" class="empty-routes">
            {{ t('workTypes.detail.emptyRoutes') }}
          </div>

          <div class="layer-stack">
            <div
              v-for="tier in EDITABLE_TIERS"
              :key="tier"
              class="layer-block"
              :class="`layer-block--${tier}`"
            >
              <header class="layer-head">
                <span class="layer-pill" :class="`layer-pill--${tier}`">
                  {{ t(`workTypes.layers.${tier}`) }}
                </span>
                <span class="layer-count">{{ routesDraft[tier].length }}/{{ MAX_ROUTES_PER_LAYER }}</span>
                <span class="layer-hint">{{ t(`workTypes.layers.${tier}Hint`) }}</span>
                <span class="layer-spacer"></span>
                <button
                  class="btn btn-ghost btn-sm"
                  :disabled="routesSaving || routesDraft[tier].length >= MAX_ROUTES_PER_LAYER"
                  @click="addRouteRow(tier)"
                >{{ t(tierTextKey(tier, 'add')) }}</button>
              </header>

              <div v-if="!routesDraft[tier].length" class="layer-empty">
                {{ t(tierTextKey(tier, 'empty')) }}
              </div>

              <ol class="route-cards">
                <li
                  v-for="(rt, i) in routesDraft[tier]"
                  :key="rt.draftKey"
                  class="route-card"
                  :class="{
                    'route-card--disabled': rt.enabled === false,
                    'route-card--dragging': dragState.tier === tier && dragState.index === i,
                  }"
                  :draggable="!routesSaving"
                  @dragstart="onRouteDragStart(tier, i)"
                  @dragover="onRouteDragOver($event, tier, i)"
                  @dragend="onRouteDragEnd"
                >
                  <div class="route-card-head">
                    <span class="route-drag-handle" :title="t('workTypes.layers.dragToReorder')" aria-hidden="true"><Rank /></span>
                    <span class="route-index">{{ t('workTypes.detail.routeNum', { n: i + 1 }) }}</span>
                    <span class="route-tier-tag">{{ t('workTypes.detail.routeTier') }}: {{ t(`workTypes.layers.${tier}`) }}</span>
                    <label class="route-enabled">
                      <input type="checkbox" v-model="rt.enabled" :disabled="routesSaving" />
                      {{ t('workTypes.detail.routeEnabled') }}
                    </label>
                    <button
                      class="btn btn-ghost btn-sm route-move"
                      :aria-label="t('workTypes.candidates.moveUp')"
                      :disabled="routesSaving || i === 0"
                      @click="moveRouteWithFocus($event, tier, i, i - 1)"
                    ><ArrowUp class="route-move-icon" /></button>
                    <button
                      class="btn btn-ghost btn-sm route-move"
                      :aria-label="t('workTypes.candidates.moveDown')"
                      :disabled="routesSaving || i === routesDraft[tier].length - 1"
                      @click="moveRouteWithFocus($event, tier, i, i + 1)"
                    ><ArrowDown class="route-move-icon" /></button>
                    <button class="btn btn-ghost btn-sm route-remove" :disabled="routesSaving" @click="removeRouteRow(tier, i)">{{ t('workTypes.detail.removeRoute') }}</button>
                  </div>
                  <div class="route-picker-row">
                    <span class="field-label">{{ t('workTypes.detail.canonicalModel') }}</span>
                    <ModelPicker
                      v-model="rt.canonical_name"
                      :disabled="routesSaving"
                      :placeholder="t('workTypes.detail.selectModelPlaceholder')"
                      :title="`${detail.label} · ${t(`workTypes.layers.${tier}`)} · ${t('workTypes.detail.routeNum', { n: i + 1 })}`"
                    />
                  </div>
                  <div class="route-fields">
                    <label>{{ t('workTypes.detail.weight') }}
                      <input v-model.number="rt.weight" type="number" step="0.01" min="0.01" max="999.99" class="input compact" :disabled="routesSaving" />
                    </label>
                    <label>{{ t('workTypes.detail.minScore') }}
                      <input v-model.number="rt.min_score" type="number" step="0.1" class="input compact" :disabled="routesSaving" />
                    </label>
                    <button
                      class="btn btn-ghost btn-sm"
                      :disabled="!rt.canonical_name.trim() || testingModel === rt.canonical_name"
                      @click="testRoute(rt)"
                    >
                      {{ testingModel === rt.canonical_name ? t('workTypes.testing') : t('workTypes.test') }}
                    </button>
                  </div>
                  <div v-if="testErrors[rt.canonical_name]" class="test-result test-result--fail">
                    {{ testErrors[rt.canonical_name] }}
                  </div>
                  <div v-else-if="testResults[rt.canonical_name]" class="test-result" :class="testResults[rt.canonical_name].success ? 'test-result--ok' : 'test-result--fail'">
                    <span>{{ testResults[rt.canonical_name].success ? t('workTypes.testOk') : t('workTypes.testFail') }}</span>
                    <span v-if="testResults[rt.canonical_name].latency_ms != null">{{ testResults[rt.canonical_name].latency_ms }}ms</span>
                    <span v-if="testResults[rt.canonical_name].model_name">{{ testResults[rt.canonical_name].provider_name }}</span>
                    <span v-if="testResults[rt.canonical_name].error" class="test-err">{{ testResults[rt.canonical_name].error }}</span>
                  </div>
                </li>
              </ol>
            </div>
          </div>

          <div v-if="totalRouteCount()" class="route-actions">
            <button class="btn btn-ghost btn-sm" :disabled="testingAll" @click="testAllRoutes">
              {{ testingAll ? t('workTypes.testingAll') : t('workTypes.testAll') }}
            </button>
          </div>
        </section>
      </div>
    </div>

    <div v-else-if="isDetailView" class="tab-content">
      <div v-if="settingsLoading" class="loading-hint">{{ t('workTypes.loadingDetail') }}</div>
      <div v-else-if="settingsError" class="alert alert-danger" role="alert">{{ settingsError }}</div>
    </div>

    <!-- ═══ Settings — List ═══ -->
    <div v-else-if="activeTab === 'settings'" class="tab-content">
      <div class="card compact-card">
        <div class="card-toolbar">
          <div class="toolbar-left">
            <span class="layer-tag l1">WT</span>
            <span class="toolbar-title">{{ t('workTypes.list.title') }}</span>
            <span class="text-muted">({{ workTypes.length }})</span>
          </div>
          <div class="toolbar-filters">
            <button class="btn btn-sm btn-ghost" @click="doSyncACC" :title="t('workTypes.list.syncFromACCTooltip')">{{ t('workTypes.list.syncFromACC') }}</button>
            <button class="btn btn-primary btn-sm" @click="openCreate">{{ t('workTypes.list.create') }}</button>
          </div>
        </div>
        <p class="list-hint">{{ t('workTypes.list.hint') }}</p>
        <div v-if="syncMsg" class="policy-msg" :class="{ 'sync-ok': syncOk, 'sync-err': syncOk === false }">{{ syncMsg }}</div>
        <div v-if="settingsLoading" class="loading-hint">{{ t('workTypes.loading') }}</div>
        <div v-else-if="settingsError" class="alert alert-danger" role="alert">{{ settingsError }}</div>
        <div v-else class="table-wrap">
          <table class="dense-table list-table">
            <thead>
              <tr>
                <th>{{ t('workTypes.list.tableHeaders.index') }}</th>
                <th>{{ t('workTypes.list.tableHeaders.key') }}</th>
                <th>{{ t('workTypes.list.tableHeaders.name') }}</th>
                <th>{{ t('workTypes.list.tableHeaders.category') }}</th>
                <th>{{ t('workTypes.list.tableHeaders.l1') }}</th>
                <th>{{ t('workTypes.list.tableHeaders.profile') }}</th>
                <th>{{ t('workTypes.list.tableHeaders.routes') }}</th>
                <th>{{ t('workTypes.list.tableHeaders.status') }}</th>
              </tr>
            </thead>
            <tbody>
              <tr
                v-for="(wt, i) in workTypes"
                :key="wt.key"
                class="model-row"
                :class="{ disabled: !wt.enabled }"
                @click="openDetail(wt.key)"
              >
                <td class="num">{{ wt.sort_order || i + 1 }}</td>
                <td><code class="key-code">{{ wt.key }}</code></td>
                <td>
                  <div class="candidate-action">
                    <span>{{ wt.label }}</span>
                    <RouterLink
                      class="btn btn-ghost btn-sm"
                      :to="detailLocation(wt.key)"
                      :aria-label="t('workTypes.candidates.editNamed', { name: wt.label })"
                      @click.stop
                    >{{ t('workTypes.candidates.edit') }}</RouterLink>
                  </div>
                </td>
                <td><span class="badge badge-gray">{{ wt.category }}</span></td>
                <td>{{ l1Label(wt.l1_task_type) }}</td>
                <td>{{ profileLabel(wt.default_profile) }}</td>
                <td class="route-cell">
                  <span v-if="!routeSummary(wt).length" class="text-muted">{{ t('workTypes.list.notConfigured') }}</span>
                  <template v-else>
                    <span class="route-tier-summary">
                      <span class="route-tier-summary__pill route-tier-summary__pill--primary">
                        {{ routeTierCount(wt, 'primary') }} {{ t('workTypes.layers.primary') }}
                      </span>
                      <span class="route-tier-summary__pill route-tier-summary__pill--secondary">
                        {{ routeTierCount(wt, 'secondary') }} {{ t('workTypes.layers.secondary') }}
                      </span>
                      <span v-if="routeTierCount(wt, 'fallback')" class="route-tier-summary__pill">
                        {{ routeTierCount(wt, 'fallback') }} {{ t('workTypes.layers.fallback') }}
                      </span>
                    </span>
                    <span v-for="m in routeSummary(wt)" :key="m" class="route-chip">{{ m }}</span>
                  </template>
                </td>
                <td><span :class="wt.enabled ? 'badge badge-green' : 'badge badge-red'">{{ wt.enabled ? t('workTypes.list.rowEnabled') : t('workTypes.list.rowDisabled') }}</span></td>
              </tr>
            </tbody>
          </table>
        </div>
      </div>
    </div>

    <!-- Create Modal -->
    <div v-if="showCreateModal" class="modal-overlay" @click.self="showCreateModal = false">
      <div class="modal-card">
        <h3>{{ t('workTypes.modal.title') }}</h3>
        <div class="form-grid">
          <label class="span-2">{{ t('workTypes.modal.fields.key') }} <input v-model="createForm.key" :placeholder="t('workTypes.modal.keyPlaceholder')" /></label>
          <label>{{ t('workTypes.modal.fields.name') }} <input v-model="createForm.label" /></label>
          <label>{{ t('workTypes.modal.fields.category') }}
            <select v-model="createForm.category">
              <option v-for="c in CATEGORIES" :key="c" :value="c">{{ c }}</option>
            </select>
          </label>
          <label>{{ t('workTypes.modal.fields.l1Task') }}
            <select v-model="createForm.l1_task_type">
              <option v-for="t in l1TaskTypes" :key="t.key" :value="t.key">{{ t.label }}</option>
            </select>
          </label>
          <label>{{ t('workTypes.modal.fields.profile') }}
            <select v-model="createForm.default_profile">
              <option v-for="p in PROFILES" :key="p.key" :value="p.key">{{ p.label }}</option>
            </select>
          </label>
          <label>{{ t('workTypes.modal.fields.sortOrder') }} <input v-model.number="createForm.sort_order" type="number" /></label>
          <label class="span-2">{{ t('workTypes.modal.fields.tags') }}<input v-model="createForm.tags" /></label>
          <label class="span-2">{{ t('workTypes.modal.fields.promptKeywords') }} <input v-model="createForm.prompt_keywords" /></label>
          <label class="span-2">
            <span class="field-label">{{ t('workTypes.detail.accTaskTypeLabel') }}</span>
            <input v-model="createForm.acc_task_type" :placeholder="t('workTypes.detail.accTaskTypePlaceholder')" />
          </label>
        </div>
        <div v-if="createError" class="alert alert-danger compact-alert">{{ createError }}</div>
        <div class="modal-actions">
          <button class="btn btn-ghost" @click="showCreateModal = false">{{ t('workTypes.modal.cancel') }}</button>
          <button class="btn btn-primary" @click="saveCreate">{{ t('workTypes.modal.submit') }}</button>
        </div>
      </div>
    </div>
  </div>
</template>

<style scoped>
.work-types-view { max-width: none; }
.work-types-view--detail { max-width: min(1400px, 96vw); }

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
.top-bar-head h2 { font-size: 16px; margin: 0; }
.back-link { font-size: 11px; color: var(--muted); text-decoration: none; }
.back-link:hover { color: var(--accent-h); }
.refresh-btn { margin-left: auto; }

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
}
.seg-tab.active {
  background: var(--card);
  color: var(--text);
  font-weight: 600;
  box-shadow: var(--kx-shadow-xs);
}

.hero-stats { display: flex; flex-wrap: wrap; gap: 4px; }
.wt-range-bar {
  display: inline-flex;
  align-items: center;
  gap: 8px;
  font-size: 12px;
  color: var(--text-muted);
}
.wt-range-label { font-weight: 600; white-space: nowrap; }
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

.tab-content { display: flex; flex-direction: column; gap: 8px; }

.overview-grid {
  display: grid;
  grid-template-columns: repeat(2, minmax(0, 1fr));
  gap: 8px;
}
.overview-grid .span-2 { grid-column: span 2; }

.compact-card { padding: 8px 8px; }
.section-head {
  display: flex; align-items: center; gap: 4px;
  margin-bottom: 4px;
  flex-wrap: wrap;
}
.section-head.tight { margin-bottom: 4px; }
.section-head h3 { margin: 0; font-size: 12px; font-weight: 600; }

.layer-tag {
  display: inline-flex; align-items: center; justify-content: center;
  width: 22px; height: 14px;
  border-radius: 3px;
  font-size: 11px; font-weight: 700;
}
.layer-tag.l1 { background: color-mix(in srgb, var(--accent) 22%, transparent); color: var(--accent-h); }
.layer-tag.l2 { background: var(--success-bd); color: var(--success); }
.layer-tag.intent-tag { background: color-mix(in srgb, var(--warning) 20%, transparent); color: var(--warning); width: 26px; }

.detail-section--intent { display: flex; flex-direction: column; gap: 8px; }
.intent-hint { margin: 0; font-size: 11px; line-height: 1.4; }
.keyword-chips {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 4px;
  min-height: 38px;
  padding: 4px 8px;
  background: var(--card);
  border: 1px solid var(--border);
  border-radius: 6px;
}
.kw-chip {
  display: inline-flex;
  align-items: center;
  gap: 4px;
  padding: 2px 4px 2px 8px;
  background: var(--warning-bg);
  border: 1px solid var(--warning-bd);
  border-radius: 99px;
  font-size: 11px;
  color: var(--warning);
  max-width: 100%;
}
.kw-chip-label { white-space: nowrap; overflow: hidden; text-overflow: ellipsis; max-width: 240px; }
.kw-chip-x {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  width: 16px;
  height: 16px;
  padding: 0;
  border: none;
  border-radius: 50%;
  background: transparent;
  color: inherit;
  font-size: 14px;
  line-height: 1;
  cursor: pointer;
}
.kw-chip-x:hover { background: var(--warning-bd); }
.kw-input {
  flex: 1;
  min-width: 160px;
  padding: 4px 4px;
  background: transparent;
  border: none;
  outline: none;
  color: var(--text);
  font-size: 12px;
}
.kw-input:focus { outline: none; }
.acc-mapping { margin-top: 4px; }
.acc-mapping label { display: flex; flex-direction: column; gap: 4px; }
.acc-mapping .field-label { font-size: 11px; color: var(--muted); }
.field-hint { margin: 4px 0 0; font-size: 11px; line-height: 1.4; }
.intent-actions { display: flex; justify-content: flex-end; margin-top: 4px; }

.stat-row { display: flex; gap: 16px; margin-bottom: 8px; }
.stat-block { text-align: center; }
.stat-val { font-size: 16px; font-weight: 700; }
.stat-lbl { font-size: 11px; color: var(--muted); }

.dist-mini { display: grid; grid-template-columns: 1fr; gap: 8px; }
.dist-col.full { width: 100%; }
.dist-col h4 { font-size: 11px;color: var(--muted); margin: 0 0 4px; }
.dist-row.clickable { cursor: pointer; }
.dist-row.clickable:hover { background: var(--bg-subtle); }
.dist-row {
  display: grid;
  grid-template-columns: 72px 1fr 28px;
  align-items: center;
  gap: 4px;
  margin-bottom: 2px;
  font-size: 11px;
}
.dist-label { color: var(--muted); overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.dist-bar-bg { height: 6px; background: color-mix(in srgb, var(--border) 30%, transparent); border-radius: 2px; overflow: hidden; }
.dist-bar-fill { height: 100%; background: var(--success); border-radius: 2px; }
.dist-bar-fill.accent { background: var(--accent); }
.dist-count { text-align: right; font-variant-numeric: tabular-nums; }

.dense-table { font-size: 11px; width: 100%; }
.dense-table thead th { padding: 3px 4px; font-size: 11px; }
.dense-table tbody td { padding: 4px 4px; }
.dense-table .num { color: var(--muted); width: 24px; }
.list-table tbody td { padding: 8px 4px; }
.model-name { font-weight: 500; font-size: 11px; }
.model-row { cursor: pointer; }
.model-row:hover { background: var(--row-hover); }
.model-row.disabled { opacity: 0.55; }
.candidate-action { display: flex; flex-direction: column; align-items: flex-start; gap: 2px; }
.candidate-action a { white-space: nowrap; }

.key-code { font-size: 11px; font-family: ui-monospace, monospace; color: var(--accent-h); }

.card-toolbar {
  display: flex; align-items: center; justify-content: space-between;
  gap: 4px; flex-wrap: wrap;
  margin-bottom: 4px; padding-bottom: 4px;
  border-bottom: 1px solid var(--border);
}
.toolbar-left { display: flex; align-items: center; gap: 4px; }
.toolbar-title { font-size: 12px; font-weight: 600; }
.toolbar-filters { display: flex; gap: 4px; }
.list-hint { font-size: 11px; color: var(--muted); margin: 0 0 8px; }

.route-cell { display: flex; flex-wrap: wrap; gap: 4px; max-width: 280px; }
.route-chip {
  padding: 1px 4px;
  border-radius: 4px;
  font-size: 11px;
  font-family: ui-monospace, monospace;
  background: color-mix(in srgb, var(--accent) 12%, transparent);
  color: var(--accent-h);
  border: 1px solid color-mix(in srgb, var(--accent) 25%, transparent);
}

.loading-hint { padding: 12px; text-align: center; color: var(--muted); font-size: 11px; }
.text-muted { color: var(--muted); }
.policy-msg { font-size: 11px; color: var(--accent-h); margin-bottom: 4px; }
.policy-msg.sync-ok { color: var(--success); }
.policy-msg.sync-err { color: var(--danger); }

/* Detail layout */
.detail-layout { gap: 12px; }
.detail-header {
  display: flex;
  align-items: center;
  gap: 12px;
  flex-wrap: wrap;
  padding: 12px 16px;
}
.detail-title-block { flex: 1; min-width: 200px; }
.detail-title-block h3 { margin: 0 0 4px; font-size: 16px; }
.detail-grid {
  display: grid;
  grid-template-columns: minmax(320px, 1fr) minmax(420px, 1.4fr);
  gap: 12px;
  align-items: start;
}
.detail-section { padding: 16px; }
.detail-section--routes { min-height: 360px; }
.route-move-icon { width: 1em; height: 1em; }
.route-hint { font-size: 11px; margin-right: auto; }

.detail-form {
  display: grid;
  grid-template-columns: 1fr 1fr;
  gap: 12px;
}
.detail-form label {
  display: flex;
  flex-direction: column;
  gap: 4px;
  font-size: 11px;
  color: var(--muted);
}
.detail-form label.span-2 { grid-column: span 2; }
.detail-form .input { font-size: 13px; }
.detail-form .input.compact { max-width: 120px; }

.inline-msg {
  font-size: 11px;
  color: var(--accent-h);
  margin-bottom: 8px;
}

.route-cards { display: flex; flex-direction: column; gap: 12px; }

/* Two-layer UI: one .layer-block per tier (primary, secondary). Each
 * block has its own header (pill + count + hint + add button) and its
 * own list of .route-card items, draggable within the block. */
.layer-stack { display: flex; flex-direction: column; gap: 16px; }
.layer-block {
  border: 1px solid var(--border);
  border-radius: var(--radius);
  padding: 8px 12px 12px;
  background: var(--card);
}
.layer-block--primary { border: 1px solid var(--success); }
.layer-block--secondary { border: 1px solid color-mix(in srgb, var(--accent) 60%, transparent); }
.layer-head {
  display: flex;
  align-items: center;
  gap: 8px;
  flex-wrap: wrap;
  margin-bottom: 8px;
}
.layer-pill {
  display: inline-flex; align-items: center;
  padding: 2px 8px;
  border-radius: 99px;
  font-size: 11px;
  font-weight: 700;
  letter-spacing: 0.01em;
}
.layer-pill--primary {
  background: var(--success-bd);
  color: var(--success);
  border: 1px solid var(--success-bd);
}
.layer-pill--secondary {
  background: color-mix(in srgb, var(--accent) 18%, transparent);
  color: var(--accent-h);
  border: 1px solid color-mix(in srgb, var(--accent) 35%, transparent);
}
.layer-count {
  font-size: 11px;
  color: var(--muted);
  font-variant-numeric: tabular-nums;
}
.layer-hint {
  font-size: 11px;
  color: var(--muted);
  flex: 0 1 auto;
}
.layer-spacer { flex: 1 1 auto; }
.layer-empty {
  padding: 12px;
  text-align: center;
  color: var(--muted);
  font-size: 11px;
  border: 1px dashed var(--border);
  border-radius: var(--radius);
}

.route-card {
  padding: 12px;
  border: 1px solid var(--border);
  border-radius: var(--radius);
  background: var(--bg-subtle);
  list-style: none;
}
.route-card--disabled { opacity: 0.65; }
.route-card--dragging {
  opacity: 0.55;
  border-color: var(--accent);
  background: color-mix(in srgb, var(--accent) 8%, var(--bg-subtle));
}
.route-card[draggable="true"] { cursor: grab; }
.route-card[draggable="true"]:active { cursor: grabbing; }
.route-card-head {
  display: flex;
  align-items: center;
  gap: 8px;
  margin-bottom: 8px;
  flex-wrap: wrap;
}
.route-drag-handle {
  font-size: 14px;
  line-height: 1;
  color: var(--muted);
  padding: 2px 4px;
  border-radius: 4px;
  user-select: none;
  cursor: grab;
}
.route-drag-handle:hover { background: var(--bg); color: var(--text); }
.route-index {
  font-size: 11px;
  font-weight: 700;
  color: var(--muted);
}
.route-tier-tag {
  font-size: 11px;
  color: var(--muted);
  background: var(--bg);
  border: 1px solid var(--border);
  padding: 1px 4px;
  border-radius: 99px;
}
.route-enabled {
  display: flex;
  align-items: center;
  gap: 4px;
  font-size: 11px;
  color: var(--muted);
  margin-right: auto;
}
.route-remove { margin-left: auto; }
.route-picker-row {
  margin-bottom: 8px;
}
.field-label {
  display: block;
  font-size: 11px;
  color: var(--muted);
  margin-bottom: 4px;
  letter-spacing: 0.01em;
}
.route-fields {
  display: flex;
  align-items: flex-end;
  gap: 12px;
  flex-wrap: wrap;
}
.route-fields label {
  display: flex;
  flex-direction: column;
  gap: 4px;
  font-size: 11px;
  color: var(--muted);
}

.route-tier-summary { display: inline-flex; gap: 4px; margin-right: 4px; }
.route-tier-summary__pill {
  padding: 1px 4px;
  border-radius: 99px;
  font-size: 11px;
  font-weight: 600;
  border: 1px solid var(--border);
}
.route-tier-summary__pill--primary {
  background: var(--success-bg);
  color: var(--success);
  border-color: var(--success-bd);
}
.route-tier-summary__pill--secondary {
  background: color-mix(in srgb, var(--accent) 10%, transparent);
  color: var(--accent-h);
  border-color: color-mix(in srgb, var(--accent) 25%, transparent);
}
.empty-routes {
  padding: 24px;
  text-align: center;
  color: var(--muted);
  font-size: 13px;
  border: 1px dashed var(--border);
  border-radius: var(--radius);
  margin-bottom: 12px;
}
.route-actions { margin-top: 12px; padding-top: 12px; border-top: 1px solid var(--border); }

.test-result {
  margin-top: 8px;
  padding: 8px 8px;
  border-radius: 6px;
  font-size: 11px;
  display: flex;
  flex-wrap: wrap;
  gap: 8px;
  align-items: center;
}
.test-result--ok {
  background: var(--success-bg);
  border: 1px solid var(--success-bd);
  color: var(--success);
}
.test-result--fail {
  background: var(--danger-bg);
  border: 1px solid var(--danger-bd);
  color: var(--danger);
}
.test-err { flex: 1 1 100%; word-break: break-word; }

.modal-overlay {
  position: fixed; inset: 0;
  background: var(--overlay-strong);
  display: flex; align-items: center; justify-content: center;
  z-index: 1000;
}
.modal-card {
  background: var(--card);
  border: 1px solid var(--border);
  border-radius: var(--radius);
  padding: 16px;
  width: min(480px, 92vw);
}
.modal-card h3 { margin: 0 0 12px; font-size: 14px; }
.form-grid {
  display: grid;
  grid-template-columns: 1fr 1fr;
  gap: 8px;
}
.form-grid label {
  display: flex; flex-direction: column; gap: 3px;
  font-size: 11px; color: var(--muted);
}
.form-grid label.span-2 { grid-column: span 2; }
.form-grid input, .form-grid select { font-size: 12px; padding: 4px 4px; }
.modal-actions { display: flex; justify-content: flex-end; gap: 8px; margin-top: 12px; }
.compact-alert { margin-top: 8px; padding: 8px; font-size: 11px; }

@media (max-width: 1024px) {
  .overview-grid { grid-template-columns: 1fr; }
  .overview-grid .span-2 { grid-column: span 1; }
  .detail-grid { grid-template-columns: 1fr; }
}

/* ── 2026-10-27 第 17 增量（AI 痕迹门 V3）：图标尺寸 ──
   element-plus 图标是裸 <svg viewBox="0 0 1024 1024">，**不带 width/height**
   ⇒ 浏览器按包含块宽度渲染（会撑爆布局）⇒ 必须显式定尺寸。
   尺寸沿用原字形的 font-size 观感（字形墨迹 ≈ 0.7em）。 */
.refresh-btn > svg { width: 13px; height: 13px; }
.kw-chip-x > svg { width: 10px; height: 10px; }

/* ── 2026-10-27 第 17 增量（AI 痕迹门 V3 · 插值形态）：图标尺寸 ──
   element-plus 图标是裸 <svg viewBox="0 0 1024 1024">，**不带 width/height**
   ⇒ 浏览器按包含块宽度渲染（会撑爆布局）⇒ 必须显式定尺寸。 */
.badge > svg { width: 11px; height: 11px; }
</style>
