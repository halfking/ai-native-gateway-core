<script setup lang="ts">
import { ref, onMounted, computed, watch } from 'vue'
import { surfaceError } from '../i18n/errorSurface'
import { localeRef } from '../i18n'
import { useRoute, useRouter } from 'vue-router'
import { req } from '../api/_core'
import { resolveRouting } from '../api/routing'
import { getDecisions } from '../api/routing'
import { getRequestLogs } from '../api/logs'
import {
  getProbeLaneRequests,
  probeLaneRowToDisplay,
  resolveProbeLaneSource,
  type ProbeLaneRequestRow,
  type ProbeLaneSource,
} from '../api/probe-lane'
import { getSlidingWindow } from '../api/credential-monitor'
import { useCredentialLabels } from '../composables/useCredentialLabels'
import { store, isSuperAdmin } from '../store'
import InferenceTest from '../components/InferenceTest.vue'
import { formatDateTime } from '../utils/datetime'

const route = useRoute()
const router = useRouter()
const modelName = ref((route.query.model as string) || '')
// credentialDisplayName resolves credential id → human label; the composable
// keeps a Map<id,label> refreshed via loadCredentialLabels(), and falls back
// to "凭据 #ID" if the label is missing.
const { credentialDisplayName } = useCredentialLabels()

type TabId = 'nodes' | 'routing' | 'decisions' | 'monitor' | 'logs' | 'probe' | 'pricing'
const tabs: { id: TabId; label: string }[] = [
  { id: 'nodes', label: '节点概览' },
  { id: 'routing', label: '路由路径' },
  { id: 'decisions', label: '决策日志' },
  { id: 'monitor', label: '请求监控' },
  { id: 'logs', label: '请求记录' },
  { id: 'probe', label: '探活操作' },
  { id: 'pricing', label: '价格管理' },
]
const activeTab = ref<TabId>('nodes')
const loadedTabs = ref(new Set<TabId>())
const loading = ref(false)
const isAdmin = computed(() => store.userInfo?.role === 'super_admin')

function switchTab(tab: TabId) {
  activeTab.value = tab
  if (!loadedTabs.value.has(tab)) {
    loadedTabs.value.add(tab)
    void loadTabData(tab)
  }
}

watch(modelName, () => {
  loadedTabs.value = new Set()
  switchTab('nodes')
})

async function loadTabData(tab: TabId) {
  loading.value = true
  try {
    // 2026-10-03：直接访问 /probe-health/detail（没带 ?model=）时 modelName 是空串，
    // 拼出来的是 `/api/admin/probe/model//nodes` —— 空路径段，后端 400，
    // console 每次都留一条错。这个页面所有内容都挂在单个模型上，
    // 没有模型就没什么可取的，直接短路。
    if (!modelName.value) {
      nodes.value = []
      nodeSummary.value = null
      return
    }
    switch (tab) {
      case 'nodes': await loadNodes(); break
      case 'routing': await loadRouting(); break
      case 'decisions': await loadDecisions(); break
      case 'monitor': await loadMonitor(); break
      case 'logs': await loadLogs(); break
      case 'probe': break
      case 'pricing': await loadPricing(); break
    }
  } catch (err) {
    console.error(`Failed to load tab ${tab}:`, err)
    setTabError(tab, surfaceError(err))
  } finally {
    loading.value = false
  }
}

const tabErrors = ref<Record<string, string>>({})
// 请求监控页签的「部分凭据取不到」提示；与 tabErrors 分开，因为它不是错误字符串，
// 而是一句范围说明（统计偏小）。
const monitorError = ref('')
function setTabError(tab: string, msg: string) {
  tabErrors.value = { ...tabErrors.value, [tab]: msg }
}

// ── Tab: 节点概览 ─────────────────────────────────────────────────────────
interface ModelNode {
  raw_model_name: string
  outbound_model_name: string
  probe_priority: string
  state: string
  credential_id: number
  credential_label: string
  provider_id: number
  provider_name: string
  last_verified_at?: string
  next_retry_at?: string
  marked_suspicious_at?: string
  probing_started_at?: string
  consecutive_successes: number
  consecutive_failures: number
  consecutive_watchdog_successes: number
  success_rate_7d?: number
  verification_interval: string
  real_success_24h: number
  real_failure_24h: number
  last_real_request_at?: string
  last_unavailable_reason?: string
  last_err_code?: string
  retry_in: string
  state_duration_minutes: number
}
const nodes = ref<ModelNode[]>([])
const nodeSummary = ref<{ total: number; healthy: number; failing: number; suspicious: number; probing: number } | null>(null)

async function loadNodes() {
  const data = await req<{ model: string; nodes: ModelNode[]; total: number }>(
    'GET',
    `/api/admin/probe/model/${encodeURIComponent(modelName.value)}/nodes`,
  )
  nodes.value = data.nodes || []
  try {
    const sum = await req<{ state_distribution?: Record<string, number> }>(
      'GET',
      `/api/admin/probe/model/${encodeURIComponent(modelName.value)}/state-summary`,
    )
    const dist = sum.state_distribution || {}
    nodeSummary.value = {
      total: nodes.value.length,
      healthy: (dist.healthy || 0) + (dist.healthy_confirmed || 0) + (dist.available || 0),
      failing: (dist.failing || 0) + (dist.broken_confirmed || 0),
      suspicious: dist.suspicious || 0,
      probing: dist.probing || 0,
    }
  } catch {
    nodeSummary.value = null
  }
}

// ── Tab: 路由路径 ─────────────────────────────────────────────────────────
import type { RoutingResolveResponse } from '../api/routing'
import { confirmDialog } from '../composables/useConfirmDialog'
import EmptyState from '../components/EmptyState.vue'
import { useI18n } from 'vue-i18n'

const { t } = useI18n()
const routingResult = ref<RoutingResolveResponse | null>(null)

async function loadRouting() {
  routingResult.value = await resolveRouting(modelName.value)
}

// ── Tab: 决策日志 ─────────────────────────────────────────────────────────
interface Decision {
  ts: string
  request_id: string
  chosen_credential_id: number | null
  chosen_provider_id: number | null
  tier: number | null
  success: boolean
  latency_ms: number | null
  error_class: string | null
  prompt_tokens?: number | null
  completion_tokens?: number | null
  cost_usd?: number | string | null
}
const decisions = ref<Decision[]>([])

async function loadDecisions() {
  const data = await getDecisions({
    model: modelName.value,
    limit: 100,
    since_minutes: 60 * 24 * 7,
  })
  decisions.value = data.decisions || []
}

// ── Tab: 请求监控 ─────────────────────────────────────────────────────────
interface MonitorEntry {
  rid: string
  ts: number
  ok: boolean
  lat: number
  err?: string
}
interface MonitorStats {
  total: number
  success: number
  failed: number
  failure_rate: number
  error_kinds: Record<string, number>
}
const monitorEntries = ref<MonitorEntry[]>([])
const monitorStats = ref<MonitorStats | null>(null)
const monitorWindow = ref<number>(60)

async function loadMonitor() {
  if (nodes.value.length === 0) {
    await loadNodes()
  }
  monitorEntries.value = []
  monitorStats.value = null
  const allEntries: MonitorEntry[] = []
  let totalSuccess = 0
  let totalFailed = 0
  const errorKinds: Record<string, number> = {}
  let hitAny = false
  // 2026-10-03：原来 `catch { // Skip credentials with no live data }`。
  // 「没有实时数据」与「这次请求失败」是两件事，被混成一件之后：
  // 只要有一个凭据成功，stats-row 就照常显示**偏小**的总数，
  // 而那个数字看上去是全量的 —— 失败率会被算低，运维看不出来源不全。
  // 现在分别计数，并在页面上说清「有几个凭据没取到」。
  const failedCreds: string[] = []
  monitorError.value = ''

  for (const node of nodes.value) {
    try {
      const data = await getSlidingWindow(node.credential_id, modelName.value, monitorWindow.value)
      if (!data || !data.entries) continue
      allEntries.push(...data.entries)
      totalSuccess += data.stats?.success || 0
      totalFailed += data.stats?.failed || 0
      const k = data.stats?.error_kinds || {}
      for (const [k2, v] of Object.entries(k)) errorKinds[k2] = (errorKinds[k2] || 0) + v
      hitAny = true
    } catch {
      failedCreds.push(String(node.credential_id))
    }
  }
  if (failedCreds.length > 0) {
    monitorError.value = t('probeHealth.monitorPartialFailed', {
      count: failedCreds.length,
      ids: failedCreds.slice(0, 3).join('、'),
    })
  }
  if (hitAny) {
    allEntries.sort((a, b) => b.ts - a.ts)
    monitorEntries.value = allEntries
    const total = totalSuccess + totalFailed
    monitorStats.value = {
      total,
      success: totalSuccess,
      failed: totalFailed,
      failure_rate: total > 0 ? totalFailed / total : 0,
      error_kinds: errorKinds,
    }
  } else {
    monitorStats.value = {
      total: 0,
      success: 0,
      failed: 0,
      failure_rate: 0,
      error_kinds: {},
    }
  }
}

// ── Tab: 请求记录 ─────────────────────────────────────────────────────────
interface RequestLog {
  ts: string
  request_id: string
  success: boolean
  request_status: 'in_progress' | 'success' | 'failure' | 'rate_limited'
  latency_ms: number | null
  error_kind: string | null
  credential_id: number | null
  credential_label: string | null
  provider_name: string | null
  prompt_tokens: number | null
  completion_tokens: number | null
  cost_usd: number | string | null
  cost_display?: number | string | null
  cost_currency: string | null
}
const requestLogs = ref<RequestLog[]>([])
// ★ 2026-11-02：探测流水有**两个来源**，必须都读（不是一个替代另一个）：
//   · 探测车道端点（/api/admin/probe/lane/requests）—— 车道开启时的**当前**探测；
//   · 历史 lane=probe（/api/logs）—— 车道**未**开启时探测仍在业务表里。
//   车道开启时历史端点只剩隔离开启前的老行；车道未开启时车道端点必然为空。
//   ⇒ 合并展示，并用 laneSource 标注来源（页面据此提示「当前 / 历史」）。
const laneSource = ref<ProbeLaneSource>('none')

/**
 * 把探测车道的一行映射成页面用的 RequestLog 形态。
 *
 * ★ 口径差异（都刻意）：
 *   · credential_id：车道表里是 **text**（业务表也是 TEXT，见
 *     migration 526/707），而页面 RequestLog.credential_id 声明为 number
 *     ⇒ 这里保留为 string，由 credentialDisplayName 之外的展示位兜底；
 *   · request_status：车道表没有该列（存的是 success / status_code）
 *     ⇒ 由 success 派生 success / failure；
 *   · cost_usd：探测**不计费**（方案 §2 第 3 条）⇒ 恒 null，
 *     页面显示「—」而不是编一个 0（0 会被读成「花了 0 块」，是假信息）。
 */
function probeLaneRowToRequestLog(row: ProbeLaneRequestRow): RequestLog {
  const d = probeLaneRowToDisplay(row)
  return {
    ts: d.ts,
    request_id: d.request_id,
    success: d.success,
    request_status: d.request_status,
    latency_ms: d.latency_ms,
    error_kind: d.error_kind,
    credential_id: null,
    credential_label: d.credential_label,
    provider_name: null,
    prompt_tokens: d.prompt_tokens,
    completion_tokens: d.completion_tokens,
    cost_usd: null,
    cost_currency: null,
  }
}

async function loadLogs() {
  // 车道端点：当前探测流水（车道未开时 rows 为空）。
  let laneRows: ProbeLaneRequestRow[] = []
  let laneEnabled = false
  try {
    const lane = await getProbeLaneRequests({ limit: 100 })
    laneRows = lane.rows || []
    laneEnabled = !!lane.lane_enabled
  } catch {
    // 端点不可用（老版本后端 / 未接线）⇒ 静默回落读历史行，不让页面整个挂掉。
    laneRows = []
  }

  if (laneRows.length > 0) {
    requestLogs.value = laneRows.map(probeLaneRowToRequestLog)
    laneSource.value = resolveProbeLaneSource(laneRows.length, laneEnabled)
    return
  }

  // 历史行：业务表上的探测行（车道未开时这是**唯一**来源）。
  // U4：显式 lane=probe_history；服务端回 source=history 作为对拍。
  const data = await getRequestLogs({
    model: modelName.value,
    page_size: 100,
    chrono: true,
    lane: 'probe_history',
  })
  requestLogs.value = (data.items || []) as RequestLog[]
  if (data.source === 'history' || data.lane === 'probe_history') {
    laneSource.value = 'historical'
  } else {
    // lane_enabled 为 false ⇒ 车道未开 ⇒ 现在看到的全是历史行（探测在业务表里）。
    laneSource.value = resolveProbeLaneSource(0, laneEnabled)
  }
}

// ── Tab: 探活操作 ─────────────────────────────────────────────────────────
const probeTriggering = ref<Set<number>>(new Set())
const flashMsg = ref<string>('')

async function triggerProbe(node: ModelNode) {
  if (probeTriggering.value.has(node.credential_id)) return
  const next = new Set(probeTriggering.value)
  next.add(node.credential_id)
  probeTriggering.value = next
  try {
    await req('POST', `/api/providers/${node.provider_id}/probe-history/trigger`, {
      credential_id: node.credential_id,
      raw_model_name: modelName.value,
    })
    flash(`已触发 ${credentialDisplayName(node.credential_id)} 的探活`)
  } catch (err) {
    flash(t('common.feedback.triggerFailedWithReason', { reason: surfaceError(err)}))
  } finally {
    setTimeout(() => {
      const after = new Set(probeTriggering.value)
      after.delete(node.credential_id)
      probeTriggering.value = after
    }, 1000)
  }
}

async function triggerAllProbes() {
  if (!(await confirmDialog(t('probeHealth.probeAllConfirm', { model: modelName.value, n: nodes.value.length })))) return
  for (const node of nodes.value) {
    await triggerProbe(node)
  }
}

let flashTimer: number | null = null
function flash(message: string) {
  flashMsg.value = message
  if (flashTimer) clearTimeout(flashTimer)
  flashTimer = window.setTimeout(() => (flashMsg.value = ''), 3000)
}

// ── Tab: 价格管理 ─────────────────────────────────────────────────────────
interface PricingRow {
  canonical_name: string
  raw_model_name: string
  offer_id: number
  unit_price_in_per_1m: number | null
  unit_price_out_per_1m: number | null
  cache_read_price_per_1m: number | null
  cache_write_price_per_1m: number | null
  currency: string | null
  billing_mode: string | null
  pricing_source: string | null
  available: boolean
  credential_id: number
  credential_label: string
  provider_name: string
}
const pricingData = ref<PricingRow[]>([])

async function loadPricing() {
  try {
    const data = await req<{ rows: PricingRow[]; count: number }>(
      'GET',
      `/api/pricing/table?search=${encodeURIComponent(modelName.value)}&page_size=50`,
    )
    pricingData.value = (data.rows || []).filter(
      (r) => r.raw_model_name === modelName.value || r.canonical_name === modelName.value,
    )
    if (pricingData.value.length === 0) {
      pricingData.value = data.rows || []
    }
  } catch {
    setTabError('pricing', t('probeHealth.detail.pricingUnavailable'))
    pricingData.value = []
  }
}

function goBack() {
  router.push({ path: '/probe-health' })
}

function getStateColor(state: string): string {
  switch (state) {
    case 'healthy':
    case 'healthy_confirmed':
    case 'available':
      return 'var(--success)'
    case 'recovering':
      return 'var(--accent-h)'
    case 'suspicious':
    case 'unavailable':
      return 'var(--warning)'
    case 'failing':
    case 'broken_confirmed':
      return 'var(--danger)'
    case 'probing':
    case 'unknown':
      return 'var(--accent-h)'
    default:
      return 'var(--muted)'
  }
}

function getPriorityBadge(priority: string): string {
  switch (priority) {
    case 'urgent': return 'badge-red'
    case 'suspicious': return 'badge-yellow'
    case 'failing': return 'badge-yellow'
    case 'recovering': return 'badge-blue'
    case 'watchdog': return 'badge-green'
    default: return 'badge-gray'
  }
}

// 审计 R3#10：时间格式化统一走 utils/datetime.ts。
function formatTime(ts?: string): string {
  return formatDateTime(ts, {
    locale: localeRef.value,
    options: { month: '2-digit', day: '2-digit', hour: '2-digit', minute: '2-digit', second: '2-digit' },
  })
}

function formatDuration(minutes: number): string {
  if (minutes < 60) return `${Math.round(minutes)}分钟`
  const hours = Math.floor(minutes / 60)
  const mins = Math.round(minutes % 60)
  return mins > 0 ? `${hours}小时${mins}分钟` : `${hours}小时`
}

function formatNumber(n: number | null | undefined, decimals = 2): string {
  if (n == null) return '—'
  return Number(n).toFixed(decimals)
}

function formatPrice(p: number | string | null | undefined, currency: string | null | undefined): string {
  if (p == null) return '—'
  return `${Number(p).toFixed(4)} ${currency || ''}`.trim()
}

function formatTimestamp(ts: number): string {
  return formatDateTime(ts, { locale: localeRef.value })
}

onMounted(() => {
  switchTab('nodes')
})
</script>

<template>
  <div class="detail-container">
    <div class="detail-header">
      <button @click="goBack" class="btn btn-sm btn-ghost">← 返回列表</button>
      <h1>{{ modelName || '未指定模型' }}</h1>
      <span v-if="nodeSummary" class="state-badges">
        <span class="state-badge state-badge-good">{{ nodeSummary.healthy }} 健康</span>
        <span class="state-badge state-badge-warn">{{ nodeSummary.suspicious }} 可疑</span>
        <span class="state-badge state-badge-bad">{{ nodeSummary.failing }} 失败</span>
        <span class="state-badge state-badge-info">{{ nodeSummary.probing }} 探测中</span>
      </span>
    </div>

    <div class="tabs">
      <button
        v-for="tab in tabs"
        :key="tab.id"
        :class="['tab-btn', { active: activeTab === tab.id }]"
        @click="switchTab(tab.id)"
      >
        {{ tab.label }}
      </button>
    </div>

    <div v-if="flashMsg" class="flash">{{ flashMsg }}</div>

    <div class="tab-content card">
      <EmptyState v-if="loading" :text="$t('common.feedback.loading')" />

      <!--
        2026-10-03：不带 ?model= 直接访问时，页面上所有内容都无从谈起
        （每个 tab 的接口都要一个模型名）。原来只显示「暂无节点数据」，
        看起来像「这个模型没有节点」——实际上根本不知道问的是哪个模型。
        这里把原因和出路都讲清楚。
      -->
      <div v-else-if="!modelName" class="no-model-hint">
        <p class="no-model-hint__title">未指定模型</p>
        <p class="no-model-hint__body">
          这个页面的所有数据（节点、路由、决策、监控、探活、价格）都按单个模型组织，
          需要从模型列表点进来，或在地址后加上 <code>?model=模型名</code>。
        </p>
        <button type="button" class="btn btn-sm" @click="goBack">← 返回模型列表</button>
      </div>

      <div v-else-if="activeTab === 'nodes'">
        <EmptyState v-if="nodes.length === 0" text="暂无节点数据" />
        <div v-else class="node-list">
          <div v-for="node in nodes" :key="node.credential_id" class="node-card">
            <div class="node-header">
              <div>
                <div class="node-label">{{ node.credential_label }}</div>
                <div class="muted-text small">
                  {{ credentialDisplayName(node.credential_id) }} · {{ node.provider_name }}
                </div>
              </div>
              <div class="node-badges">
                <span :class="['badge', getPriorityBadge(node.probe_priority)]">
                  {{ node.probe_priority }}
                </span>
                <span class="badge" :style="{ color: getStateColor(node.state), background: 'rgba(255,255,255,0.06)' }">
                  {{ node.state }}
                </span>
              </div>
            </div>
            <div class="node-stats">
              <div class="node-stat"><span class="muted-text small">连续成功</span><div>{{ node.consecutive_successes }}</div></div>
              <div class="node-stat"><span class="muted-text small">{{ $t('common.terms.consecutiveFailures') }}</span><div class="rate-bad">{{ node.consecutive_failures }}</div></div>
              <div class="node-stat"><span class="muted-text small">{{ $t('common.terms.successRate') }}(7d)</span><div>{{ formatNumber(node.success_rate_7d, 1) }}%</div></div>
              <div class="node-stat"><span class="muted-text small">上次验证</span><div>{{ formatTime(node.last_verified_at) }}</div></div>
              <div class="node-stat"><span class="muted-text small">下次重试</span><div>{{ formatTime(node.next_retry_at) }}</div></div>
              <div class="node-stat"><span class="muted-text small">状态持续</span><div>{{ formatDuration(node.state_duration_minutes) }}</div></div>
              <div class="node-stat"><span class="muted-text small">实际成功(24h)</span><div class="rate-good">{{ node.real_success_24h }}</div></div>
              <div class="node-stat"><span class="muted-text small">实际失败(24h)</span><div class="rate-bad">{{ node.real_failure_24h }}</div></div>
            </div>
            <div v-if="node.last_unavailable_reason" class="node-error">
              <span class="muted-text small">最后错误</span>
              <div class="error-text">{{ node.last_unavailable_reason }}</div>
            </div>
          </div>
        </div>
      </div>

      <div v-else-if="activeTab === 'routing'">
        <EmptyState v-if="!routingResult" text="暂无路由数据" />
        <div v-else>
          <div class="info-grid">
            <div class="info-row"><span class="info-label">客户端模型</span><span>{{ routingResult.client_model }}</span></div>
            <div class="info-row"><span class="info-label">规范化名</span><span>{{ routingResult.canonical_name || '—' }}</span></div>
            <div class="info-row"><span class="info-label">解析路径</span><span class="mono">{{ routingResult.resolution_path }}</span></div>
            <div class="info-row"><span class="info-label">原始模型</span><span>{{ routingResult.raw_models?.join(', ') || '—' }}</span></div>
            <div class="info-row"><span class="info-label">可路由凭据</span><span>{{ routingResult.candidates?.filter(c => c.routable).length || 0 }} / {{ routingResult.candidates?.length || 0 }}</span></div>
          </div>
          <h3 style="margin-top:16px">候选凭据</h3>
          <EmptyState v-if="!routingResult.candidates || routingResult.candidates.length === 0" text="无可用候选" />
          <div v-else style="overflow-x:auto">
            <table class="data-table">

              <thead>
                <tr>
                  <th>{{ $t('common.terms.tier') }}</th>
                  <th>Provider</th>
                  <th>{{ $t('common.credentialFallback') }}</th>
                  <th>{{ $t('common.terms.successRate') }}</th>
                  <th>{{ $t('common.terms.latency') }}P95</th>
                  <th>输入价</th>
                  <th>输出价</th>
                  <th>{{ $t('common.terms.status') }}</th>
                </tr>
              </thead>
              <tbody>
                <tr v-for="c in routingResult.candidates" :key="c.credential_id">
                  <td>T{{ c.tier }}</td>
                  <td>{{ c.provider_name }}</td>
                  <td>
                    {{ c.credential_label || credentialDisplayName(c.credential_id) }}
                    <div v-if="c.runtime_block_reason" class="muted-text small">{{ c.runtime_block_reason }}</div>
                  </td>
                  <td>{{ formatNumber(c.success_rate * 100, 1) }}%</td>
                  <td>{{ c.p95_latency_ms }}ms</td>
                  <td>{{ formatPrice(c.unit_price_in_per_1m, c.currency) }}</td>
                  <td>{{ formatPrice(c.unit_price_out_per_1m, c.currency) }}</td>
                  <td>
                    <span :class="['badge', c.routable ? 'badge-green' : 'badge-red']">
                      {{ c.routable ? $t('common.terms.routable') : $t('common.terms.unavailable') }}
                    </span>
                  </td>
                </tr>
              </tbody>
          
            </table>
          </div>
        </div>
      </div>

      <div v-else-if="activeTab === 'decisions'">
        <EmptyState v-if="decisions.length === 0" text="近 7 天无决策记录" />
        <div v-else style="overflow-x:auto">
          <table class="data-table">

            <thead>
              <tr>
                <th>{{ $t('common.time') }}</th>
                <th>{{ $t('common.terms.requestId') }}</th>
                <th>{{ $t('common.credentialFallback') }}</th>
                <th>{{ $t('common.terms.tier') }}</th>
                <th>{{ $t('common.terms.result') }}</th>
                <th>{{ $t('common.terms.latency') }}</th>
                <th>Tokens</th>
                <th>{{ $t('common.terms.cost') }}</th>
                <th>{{ $t('common.terms.error') }}</th>
              </tr>
            </thead>
            <tbody>
              <tr v-for="d in decisions" :key="d.request_id">
                <td>{{ formatTime(d.ts) }}</td>
                <td class="mono">{{ d.request_id.slice(0, 12) }}…</td>
                <td>{{ d.chosen_credential_id ? credentialDisplayName(d.chosen_credential_id) : '—' }}</td>
                <td>{{ d.tier != null ? 'T' + d.tier : '—' }}</td>
                <td>
                  <span :class="['badge', d.success ? 'badge-green' : 'badge-red']">
                    {{ d.success ? $t('common.status.success') : $t('common.status.failed') }}
                  </span>
                </td>
                <td>{{ d.latency_ms ?? '—' }}ms</td>
                <td>{{ ((d.prompt_tokens || 0) + (d.completion_tokens || 0)) || '—' }}</td>
                <td>{{ d.cost_usd != null ? '$' + formatNumber(Number(d.cost_usd), 4) : '—' }}</td>
                <td>{{ d.error_class || '—' }}</td>
              </tr>
            </tbody>
        
          </table>
        </div>
      </div>

      <div v-else-if="activeTab === 'monitor'">
        <div class="window-controls">
          <span class="muted-text">{{ $t('common.terms.timeWindow') }}:</span>
          <button
            v-for="w in [15, 60, 360, 1440]"
            :key="w"
            :class="['window-btn', { active: monitorWindow === w }]"
            @click="monitorWindow = w; void loadMonitor()"
          >
            {{ w < 60 ? `${w}分钟` : `${w / 60}小时` }}
          </button>
        </div>
        <!-- 2026-10-03：部分凭据取不到时，下面的总数是**偏小**的，必须说清 -->
        <div v-if="monitorError" class="load-error-banner" role="status">{{ monitorError }}</div>
        <div v-if="monitorStats" class="stats-row">
          <div class="stat-mini"><span class="stat-mini-label">请求总数</span><span class="stat-mini-val">{{ monitorStats.total }}</span></div>
          <div class="stat-mini"><span class="stat-mini-label">{{ $t('common.status.success') }}</span><span class="stat-mini-val rate-good">{{ monitorStats.success }}</span></div>
          <div class="stat-mini"><span class="stat-mini-label">{{ $t('common.status.failed') }}</span><span class="stat-mini-val rate-bad">{{ monitorStats.failed }}</span></div>
          <div class="stat-mini"><span class="stat-mini-label">失败率</span><span class="stat-mini-val rate-bad">{{ formatNumber(monitorStats.failure_rate * 100, 1) }}%</span></div>
        </div>
        <div v-if="monitorStats && Object.keys(monitorStats.error_kinds).length > 0" class="error-kinds">
          <span class="muted-text small">错误分类:</span>
          <span v-for="(count, kind) in monitorStats.error_kinds" :key="kind" class="badge badge-red">{{ kind }}: {{ count }}</span>
        </div>
        <EmptyState v-if="monitorEntries.length === 0" text="暂无监控数据" />
        <div v-else style="overflow-x:auto">
          <table class="data-table">

            <thead>
              <tr>
                <th>{{ $t('common.time') }}</th>
                <th>{{ $t('common.terms.result') }}</th>
                <th>{{ $t('common.terms.latency') }}</th>
                <th>{{ $t('common.terms.error') }}</th>
              </tr>
            </thead>
            <tbody>
              <tr v-for="e in monitorEntries.slice(0, 200)" :key="e.rid">
                <td>{{ formatTimestamp(e.ts) }}</td>
                <td>
                  <span :class="['badge', e.ok ? 'badge-green' : 'badge-red']">
                    {{ e.ok ? $t('common.status.success') : $t('common.status.failed') }}
                  </span>
                </td>
                <td>{{ e.lat }}ms</td>
                <td>{{ e.err || '—' }}</td>
              </tr>
            </tbody>
        
          </table>
        </div>
      </div>

      <div v-else-if="activeTab === 'logs'">
        <!--
          ★ 2026-11-02：标注流水来源。
            探测流量有两个来源：物理隔离车道（当前）/ 业务表历史探测行（历史）。
            不标注的话，运维会把「车道未开 ⇒ 只看得到历史行」读成「最近没有探测」。
        -->
        <div v-if="requestLogs.length > 0 && laneSource === 'historical'" class="muted-text small" style="margin-bottom: 8px">
          {{ $t('common.feedback.probeLaneHistoricalHint') }}
        </div>
        <EmptyState v-if="requestLogs.length === 0" text="暂无请求记录" />
        <div v-else style="overflow-x:auto">
          <table class="data-table">

            <thead>
              <tr>
                <th>{{ $t('common.time') }}</th>
                <th>{{ $t('common.terms.requestId') }}</th>
                <th>{{ $t('common.credentialFallback') }}</th>
                <th>{{ $t('common.terms.result') }}</th>
                <th>{{ $t('common.terms.latency') }}</th>
                <th>Prompt</th>
                <th>Completion</th>
                <th>{{ $t('common.terms.cost') }}</th>
                <th>{{ $t('common.terms.error') }}</th>
              </tr>
            </thead>
            <tbody>
              <tr v-for="log in requestLogs" :key="log.request_id">
                <td>{{ formatTime(log.ts) }}</td>
                <td class="mono">{{ log.request_id.slice(0, 12) }}…</td>
                <td>
                  <span v-if="log.credential_label">{{ log.credential_label }}</span>
                  <span v-else-if="log.credential_id">{{ credentialDisplayName(log.credential_id) }}</span>
                  <span v-else>—</span>
                  <div v-if="log.provider_name" class="muted-text small">{{ log.provider_name }}</div>
                </td>
                <td>
                  <span :class="['badge', log.request_status === 'rate_limited' ? 'badge-amber' : log.success ? 'badge-green' : 'badge-red']">
                    {{ log.request_status === 'rate_limited' ? $t('common.terms.rateLimited') : (log.success ? $t('common.status.success') : $t('common.status.failed')) }}
                  </span>
                </td>
                <td>{{ log.latency_ms ?? '—' }}ms</td>
                <td>{{ log.prompt_tokens ?? '—' }}</td>
                <td>{{ log.completion_tokens ?? '—' }}</td>
                <td>
                  <span v-if="log.cost_usd != null">
                    {{ log.cost_display != null ? Number(log.cost_display).toFixed(4) : Number(log.cost_usd).toFixed(4) }}
                  </span>
                  <span v-else>—</span>
                  <span v-if="log.cost_currency" class="muted-text small">{{ log.cost_currency }}</span>
                </td>
                <td>{{ log.error_kind || '—' }}</td>
              </tr>
            </tbody>
        
          </table>
        </div>
      </div>

      <div v-else-if="activeTab === 'probe'">
        <EmptyState v-if="nodes.length === 0" text="请先在「节点概览」标签页加载数据" />
        <div v-else>
          <p class="muted-text">{{ t('ops.overview.callHint') }}</p>
          <div class="probe-toolbar">
            <p class="muted-text">点击「触发探活」手动对指定凭据发起探测：</p>
            <button @click="triggerAllProbes" class="btn btn-sm btn-warning" :disabled="probeTriggering.size > 0">
              全部触发 ({{ nodes.length }})
            </button>
          </div>
          <div v-for="node in nodes" :key="node.credential_id" class="probe-row">
            <div class="probe-info">
              <strong>{{ node.credential_label }}</strong>
              <span class="muted-text small">
                · {{ credentialDisplayName(node.credential_id) }} · {{ node.provider_name }}
                · 状态:
                <span :style="{ color: getStateColor(node.state) }">{{ node.state }}</span>
              </span>
            </div>
            <InferenceTest compact :credential-id="node.credential_id" :model="node.raw_model_name || modelName"
              :can-edit="isSuperAdmin()" />
            <button
              @click="triggerProbe(node)"
              class="btn btn-sm btn-primary"
              :disabled="probeTriggering.has(node.credential_id)"
            >
              {{ probeTriggering.has(node.credential_id) ? '触发中…' : '触发探活' }}
            </button>
          </div>
        </div>
      </div>

      <div v-else-if="activeTab === 'pricing'">
        <EmptyState v-if="!isAdmin" text="仅超级管理员可查看价格" />
        <!--
          2026-10-03：原来写成 text="{{ tabErrors.pricing }}" —— 花括号在引号里
          是**字面量**，不参与插值。loadPricing 失败时用户看到的是一串
          `{{ tabErrors.pricing }}` 而不是「价格数据不可用」。
          「设了状态」与「用户看得见」之间隔着一个冒号，见
          scripts/catch-silent-audit.mjs 的 bindingKind。
        -->
        <EmptyState v-else-if="tabErrors.pricing" :text="tabErrors.pricing" />
        <EmptyState v-else-if="pricingData.length === 0" text="暂无价格数据" />
        <div v-else style="overflow-x:auto">
          <table class="data-table">

            <thead>
              <tr>
                <th>规范化名</th>
                <th>原始模型</th>
                <th>Provider</th>
                <th>{{ $t('common.credentialFallback') }}</th>
                <th>输入价(/1M)</th>
                <th>输出价(/1M)</th>
                <th>缓存读</th>
                <th>缓存写</th>
                <th>币种</th>
                <th>计费</th>
                <th>{{ $t('common.terms.available') }}</th>
              </tr>
            </thead>
            <tbody>
              <tr v-for="p in pricingData" :key="p.offer_id">
                <td>{{ p.canonical_name }}</td>
                <td class="mono">{{ p.raw_model_name }}</td>
                <td>{{ p.provider_name }}</td>
                <td>
                  {{ p.credential_label }}
                  <div class="muted-text small">{{ credentialDisplayName(p.credential_id) }}</div>
                </td>
                <td>{{ formatPrice(p.unit_price_in_per_1m, p.currency) }}</td>
                <td>{{ formatPrice(p.unit_price_out_per_1m, p.currency) }}</td>
                <td>{{ formatPrice(p.cache_read_price_per_1m, p.currency) }}</td>
                <td>{{ formatPrice(p.cache_write_price_per_1m, p.currency) }}</td>
                <td>{{ p.currency || '—' }}</td>
                <td>{{ p.billing_mode || '—' }}</td>
                <td>
                  <span :class="['badge', p.available ? 'badge-green' : 'badge-gray']">
                    {{ p.available ? $t('common.button.yes') : $t('common.button.no') }}
                  </span>
                </td>
              </tr>
            </tbody>
        
          </table>
        </div>
      </div>
    </div>
  </div>
</template>

.load-error-banner {
  margin: 8px 0;
  padding: 6px 10px;
  border: 1px solid var(--warning);
  border-radius: 6px;
  color: var(--warning);
  font-size: 12px;
}

<style scoped>
.detail-container {
  padding: 16px;
}

.detail-header {
  display: flex;
  align-items: center;
  gap: 16px;
  margin-bottom: 16px;
  flex-wrap: wrap;
}

.detail-header h1 {
  font-size: 20px;
  font-weight: 600;
  margin: 0;
}

.state-badges {
  display: flex;
  gap: 8px;
  margin-left: auto;
}

.state-badge {
  padding: 2px 8px;
  border-radius: 999px;
  font-size: 11px;
  font-weight: 600;
  border: 1px solid;
}
.state-badge-good { color: var(--success); border-color: var(--success); }
.state-badge-warn { color: var(--warning); border-color: var(--warning); }
.state-badge-bad { color: var(--danger); border-color: var(--danger); }
.state-badge-info { color: var(--accent-h); border-color: var(--accent-h); }

.flash {
  padding: 8px 16px;
  background: color-mix(in srgb, var(--accent) 15%, transparent);
  color: var(--accent);
  border-radius: var(--radius);
  margin-bottom: 12px;
  font-size: 13px;
}

.tabs {
  display: flex;
  gap: 4px;
  margin-bottom: 16px;
  border-bottom: 1px solid var(--border);
  padding-bottom: 0;
}

.tab-btn {
  background: none;
  border: none;
  color: var(--muted);
  padding: 8px 16px;
  font-size: 13px;
  cursor: pointer;
  border-bottom: 2px solid transparent;
  margin-bottom: -1px;
}

.tab-btn:hover {
  color: var(--text);
}

.tab-btn.active {
  color: var(--accent);
  border-bottom-color: var(--accent);
}

.tab-content {
  padding: 16px;
  min-height: 200px;
}

.empty-state {
  padding: 40px;
  text-align: center;
  color: var(--muted);
}

.node-list {
  display: flex;
  flex-direction: column;
  gap: 12px;
}

.node-card {
  background: var(--bg-subtle);
  border: 1px solid var(--border);
  border-radius: var(--radius);
  padding: 16px;
}

.node-header {
  display: flex;
  justify-content: space-between;
  align-items: start;
  margin-bottom: 12px;
}

.node-label {
  font-weight: 600;
}

.node-badges {
  display: flex;
  gap: 4px;
}

.node-stats {
  display: grid;
  grid-template-columns: repeat(auto-fit, minmax(120px, 1fr));
  gap: 12px;
}

.node-stat {
  display: flex;
  flex-direction: column;
  gap: 2px;
}

.node-error {
  margin-top: 12px;
  padding-top: 12px;
  border-top: 1px solid var(--border);
}

.error-text {
  font-size: 12px;
  color: var(--danger);
  font-family: monospace;
  margin-top: 4px;
}

.info-grid {
  display: flex;
  flex-direction: column;
  gap: 4px;
  padding: 12px;
  background: var(--bg-subtle);
  border-radius: var(--radius);
  border: 1px solid var(--border);
}

.info-row {
  display: flex;
  gap: 8px;
  padding: 4px 0;
}

.info-label {
  color: var(--muted);
  min-width: 100px;
  font-size: 13px;
  flex-shrink: 0;
}

.data-table {
  font-size: 13px;
  width: 100%;
}

.data-table thead th {
  padding: 8px 12px;
  font-size: 11px;
  font-weight: 600;
  text-align: left;
  border-bottom: 1px solid var(--border);
}

.data-table tbody td {
  padding: 8px 12px;
  border-bottom: 1px solid var(--border);
}

.data-table tbody tr:hover {
  background: var(--bg-hover);
}

.mono {
  font-family: monospace;
  font-size: 12px;
}

.window-controls {
  display: flex;
  align-items: center;
  gap: 8px;
  margin-bottom: 12px;
}

.window-btn {
  background: var(--bg);
  border: 1px solid var(--border);
  color: var(--muted);
  padding: 4px 12px;
  border-radius: var(--radius);
  font-size: 12px;
  cursor: pointer;
}

.window-btn:hover {
  color: var(--text);
  border-color: var(--accent);
}

.window-btn.active {
  color: var(--accent);
  border-color: var(--accent);
  background: color-mix(in srgb, var(--accent) 15%, transparent);
}

.stats-row {
  display: flex;
  gap: 24px;
  margin-bottom: 12px;
  padding: 12px;
  background: var(--bg-subtle);
  border-radius: var(--radius);
  border: 1px solid var(--border);
}

.stat-mini {
  display: flex;
  flex-direction: column;
  gap: 4px;
}

.stat-mini-label {
  font-size: 11px;
  color: var(--muted);
}

.stat-mini-val {
  font-size: 20px;
  font-weight: 700;
}

.error-kinds {
  display: flex;
  align-items: center;
  gap: 8px;
  flex-wrap: wrap;
  margin-bottom: 12px;
}

.probe-toolbar {
  display: flex;
  justify-content: space-between;
  align-items: center;
  margin-bottom: 12px;
  padding: 8px 0;
}

.probe-row {
  display: flex;
  justify-content: space-between;
  align-items: center;
  padding: 12px 0;
  border-bottom: 1px solid var(--border);
}

.probe-row:last-child {
  border-bottom: none;
}

.probe-info {
  display: flex;
  flex-direction: column;
  gap: 2px;
}

.badge-green { color: var(--success); border: 1px solid var(--success); }
.badge-red { color: var(--danger); border: 1px solid var(--danger); }
.badge-yellow { color: var(--warning); border: 1px solid var(--warning); }
.badge-blue { color: var(--accent-h); border: 1px solid var(--accent-h); }
.badge-gray { color: var(--muted); border: 1px solid var(--muted); }
.badge {
  display: inline-block;
  padding: 2px 8px;
  border-radius: 999px;
  font-size: 11px;
  font-weight: 600;
}

.muted-text { color: var(--muted); }
.small { font-size: 11px; }
.rate-good { color: var(--success); font-weight: 600; }
.rate-bad { color: var(--danger); font-weight: 600; }

/* 2026-10-03：未指定模型时的说明块。不用 EmptyState 是因为这里要给出
   「为什么」和「怎么办」两段话，而 EmptyState 只有一行文案的位置。 */
.no-model-hint {
  padding: 32px 24px;
  text-align: center;
}
.no-model-hint__title {
  margin: 0 0 8px;
  font-size: 16px;
  font-weight: 600;
  /* --text / --text-muted 在 style.css 的浅色与深色两块里都有定义（:52/:55 与
     :180/:183），所以原写法 var(--text, #1f2937) / var(--text-muted, #6b7280) 的
     字面兜底**永不求值**，是纯死代码 —— 直接删掉，不产生任何视觉变化。 */
  color: var(--text);
}
.no-model-hint__body {
  margin: 0 auto 16px;
  max-width: 520px;
  font-size: 13px;
  line-height: 1.6;
  color: var(--text-muted);
}
.no-model-hint__body code {
  padding: 1px 4px;
  border-radius: 4px;
  /* 原为字面 rgba(127,127,127,0.14)（中灰，双主题同值）。改用 --neutral-bg
     = --kx-muted 15%：仓内中性徽标底色的既有令牌，随主题走。
     对比度实测 13.95→13.40(浅) / 13.52→12.70(深)，均为 AA，肉眼不可辨。 */
  background: var(--neutral-bg);
  font-size: 12px;
}
</style>
