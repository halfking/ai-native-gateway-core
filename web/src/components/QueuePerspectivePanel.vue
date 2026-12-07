<script setup lang="ts">
/**
 * QueuePerspectivePanel — 队列透视区（V3.2 FE-A1 → V3.3-OBS OBS-FE2 升级）
 *
 * 实时展示三层队列（pipeline/模型/节点）的深度、拥堵状态和最近请求轨迹，
 * 以及按节点的内联操作（测试 / 强制启用 / 手工禁用下拉）。
 * 数据源：liveStreamStore 的 queue_snapshot / node_update SSE 消息
 * （BE3 pipeline 层 + BE4 节点投影）。
 *
 * 设计约束：
 *   - 颜色必须 var(--kx-*)，禁止硬编码 hex（rule 12）
 *   - OBS-BE3 pipeline 字段缺省时整层隐藏，禁止零值冒充（13号门禁）
 *   - 三态：加载 Skeleton / 空 EmptyState / 错误 ErrorBanner
 *   - 动画只用 transform/opacity
 *
 * 2026-08-28: 接收上层筛选条件（模型/供应商/原厂/客户端/状态），
 *            只显示符合条件的模型分组。条件清空则显示所有。
 */
import { computed, onMounted, onUnmounted, ref, watch } from 'vue'
import { surfaceError } from '../i18n/errorSurface'
import { useI18n } from 'vue-i18n'
import type { LiveStatus, LiveModelCategory } from '../composables/useLiveStream'
import { getFeatured, resolveRouting, reorderCandidateBindings, type CandidateBindingReorderItem, type RoutingCandidate } from '../api/routing'
import { getRequestLogTopModels, type TopRequestModel } from '../api/logs'
import { getSlidingWindow, getSlidingWindowBatch, type CallEntry } from '../api/credential-monitor'
import {
  queueRef,
  nodesRef,
  liveStreamState,
  connectionRef,
  initialDataReceivedRef,
  snapshotRef,
  getNodesForModel,
  getRequestsForCredential,
  getRequestActions,
  type ActionEvent,
  type LiveNodeStatus,
  type LiveRequest,
  type LiveStreamTile,
} from '../composables/liveStreamStore'
import { recentIOForGroup } from '../composables/useModelRecentStatusStrip'
import { isSuperAdmin, isAuthenticated } from '../store'
import { ApiError } from '../api/_core'
import { readLiveStreamPreferences, writeLiveStreamPreferences, type QueueStatusBucket } from '../composables/liveStreamPreferences'
import {
  WINDOW_MINUTES,
  STATS_REFRESH_MS,
  CARD_ENTRY_LIMIT,
  mergeCardWindowEntries,
  assignSpacedPriorities,
  cardWidthFromCapacity,
  credentialDisplayName,
  nodeCapacity,
  orderNodesByRoutingCandidates,
  quotaAllowsPriority,
  sortRoutingCandidates,
} from '../utils/queueNodeCards'
import { credentialDisplayName as credentialLabelById, useCredentialLabels } from '../composables/useCredentialLabels'
import { modelScopeIdentity, resolveModelScopeOwnership, type ModelScopeResolution } from '../utils/modelScopeOwnership'
import RequestProcessingTrail from './RequestProcessingTrail.vue'
import NodeDetailDrawer from './NodeDetailDrawer.vue'
import { openRequestDetailPage } from '../utils/openRequestDetailPage'
import { formatTimeOnly } from '../utils/datetime'
import ModelIOStrips from './ModelIOStrips.vue'
import { CaretRight, Rank, StarFilled } from '@element-plus/icons-vue'

// 2026-08-28: 接收上层筛选条件（从 LiveRequestStreamV2 的 useLiveStreamFilters 传入）
interface Props {
  /** 模型筛选（空集合表示不筛选） */
  modelFilter?: Set<string>
  /** 供应商筛选（空集合表示不筛选） */
  providerFilter?: Set<string>
  /** 原厂筛选（空集合表示不筛选） */
  vendorFilter?: Set<LiveModelCategory>
  /** 客户端筛选（空集合表示不筛选） */
  agentFilter?: Set<string>
  /** 状态筛选（空集合表示不筛选） */
  statusFilter?: Set<LiveStatus>
}

const props = withDefaults(defineProps<Props>(), {
  modelFilter: () => new Set(),
  providerFilter: () => new Set(),
  vendorFilter: () => new Set(),
  agentFilter: () => new Set(),
  statusFilter: () => new Set(),
})

const { t } = useI18n()
const queue = queueRef
const nodes = nodesRef
// 2026-08-23 凭据显示：订阅标签缓存 revision，让异步加载完成后
// 队列深度行的凭据名称自动刷新。
const { labelRevision, credentialLabelForId } = useCredentialLabels()
function credLabelById(id: number | null | undefined): string {
  void labelRevision.value
  return credentialLabelById(id)
}

// OBS-BE3 pipeline 总览：字段缺省（dispatch 未启用/未接线）时整层隐藏。
const pipeline = computed(() => queue.value?.pipeline ?? null)

// 节点统计
const nodeStats = computed(() => {
  const total = nodes.value.length
  const ready = nodes.value.filter(n =>
    n.availability_state === 'ready' &&
    n.circuit_state === 'closed' &&
    n.quota_state === 'ok' &&
    !n.manual_disabled
  ).length
  const suspended = nodes.value.filter(n => n.availability_state === 'suspended').length
  const exhausted = nodes.value.filter(n => n.quota_state?.includes('exhausted')).length
  return { total, ready, suspended, exhausted }
})

// 总队列深度 = 所有模型队列深度之和（总队列是模型队列的上游）
const totalDepth = computed(() => {
  if (!queue.value) return 0
  return queue.value.models.reduce((sum, m) => sum + (m.depth || 0), 0)
})

// 模型队列 Top 5（按深度降序）
const topModels = computed(() => {
  if (!queue.value) return []
  return [...queue.value.models]
    .sort((a, b) => (b.depth || 0) - (a.depth || 0))
    .slice(0, 5)
})

// 节点队列 Top 5（按深度降序）
const topCredentials = computed(() => {
  if (!queue.value) return []
  return [...queue.value.credentials]
    .sort((a, b) => (b.depth || 0) - (a.depth || 0))
    .slice(0, 5)
})

// 拥堵判定：任一层深度超阈值
const CONGESTION_THRESHOLD = 10
const congested = computed(() => {
  if (!queue.value) return false
  return totalDepth.value > CONGESTION_THRESHOLD * 3 ||
    topModels.value.some(m => (m.depth || 0) > CONGESTION_THRESHOLD) ||
    topCredentials.value.some(c => (c.depth || 0) > CONGESTION_THRESHOLD)
})

// 拥堵根因提示：哪一层最堵
const congestionHint = computed(() => {
  if (!congested.value || !queue.value) return ''
  const maxModel = topModels.value[0]
  const maxCred = topCredentials.value[0]
  if (maxCred && (maxCred.depth || 0) >= (maxModel?.depth || 0)) {
    return t('requestJourneys.queuePerspective.congestionNodeQueue', {
      label: credLabelById(maxCred.credential),
      depth: maxCred.depth,
    })
  }
  if (maxModel) {
    return t('requestJourneys.queuePerspective.congestionModelQueue', {
      model: maxModel.model,
      depth: maxModel.depth,
    })
  }
  return t('requestJourneys.queuePerspective.congestionTotal')
})

const hasData = computed(() => queue.value !== null && queue.value.wired)

// streamAwaitingData（2026-10-16 audit）：连接未建立，或本代际的权威
// initial_data 还没到。只有权威帧（含显式空回放）能证明「queue envelope
// 真的不会来」；health/keepalive 旁路帧不算交付，否则队列区会抢跑
// 「队列数据未接入」的误导空态。
const streamAwaitingData = computed(
  () => connectionRef.value !== 'open' || !initialDataReceivedRef.value,
)
const isIdle = computed(() => hasData.value && totalDepth.value === 0)

// ── 队列深度分区：默认折叠，拥堵时自动展开 ─────────────────────────────────
// 队列深度是诊断信息，畅通时收起让模型分组和节点矩阵成为主内容；
// congested 翻转为 true 时自动展开引导排查，恢复后不自动收起。
const savedQueuePreferences = readLiveStreamPreferences().queue
const queueDepthOpen = ref(savedQueuePreferences.depthOpen ?? false)
const hasExplicitDepthPreference = ref(savedQueuePreferences.depthOpen !== undefined)
const expandedModels = ref<Set<string>>(new Set(savedQueuePreferences.expandedModels))
watch(congested, value => {
  // A congestion diagnosis may expand the panel only before the user selects a
  // preferred state. An explicit collapsed state must survive remounts.
  if (value && !hasExplicitDepthPreference.value) queueDepthOpen.value = true
}, { immediate: true })

function toggleQueueDepth() {
  queueDepthOpen.value = !queueDepthOpen.value
  hasExplicitDepthPreference.value = true
  writeLiveStreamPreferences({ queue: { depthOpen: queueDepthOpen.value } })
}

// ── OBS-UI：按模型分组的可用节点（2026-08-17） ─────────────────────────────
//
// 目标：回答"模型 X 现在有哪些可用节点 / 该节点下当前的请求"。
// - 节点来源：LiveNodeStatus.raw_models（后端投影 credential_model_bindings）
// - 请求来源：liveStreamState.requests ∩ 凭据匹配（requestCredential 索引）
//
// 只在 raw_models 真正上报时渲染该区块（缺省隐藏，禁零值冒充）。
// 任一节点的状态字段都缺省显示，不要为"零"渲染为虚假徽标。
interface ModelScopeMeta {
  key: string
  featured: boolean
  hotRequests: number
  aliases: Set<string>
  /**
   * Preferred display name for the scope (canonical_name when available,
   * otherwise the model alias itself). Used as the section title text and
   * as the primary sort key so users can locate a model alphabetically.
   */
  displayName: string
}

interface ModelGroup {
  model: string
  /**
   * Standard (canonical) display name for the model — used for the section
   * title and as the primary sort key so users can locate a model
   * alphabetically. Falls back to `model` when no canonical mapping is known.
   */
  displayName: string
  nodes: LiveNodeStatus[]
  requestCount: number
  featured: boolean
  hotRequests: number
  aliases: string[]
  /** 仅当所有节点都属于同一个完整 canonical binding 列表时可安全重排。 */
  reorderCanonicalId?: number
  /** Raw model retained for node stats and display context. */
  reorderRawModel?: string
  /**
   * 服务端 reorder_revision 透传，缺失时表示当前分组不接受重排
   * （多 canonical / 未在 resolve 列表中）。
   */
  reorderRevision?: string
  /**
   * Raw model aliases the group covers. Used by sliding-window stats to
   * pick a model key under canonical-id scopes (where reorderRawModel is
   * intentionally undefined).
   */
  rawModels: string[]
}

const modelScopeMeta = ref<Map<string, ModelScopeMeta>>(new Map())
const modelScopeAliasIndex = ref<Map<string, string>>(new Map())
const modelCandidatesByRawModel = ref<Map<string, RoutingCandidate[]>>(new Map())
const reorderRevisionsByCanonical = ref<Map<number, string>>(new Map())
// Legacy raw_model-keyed reorder revisions (migration 541) for bindings whose
// provider rows still have NULL canonical_id. The server only emits one of
// reorder_canonical_id / reorder_raw_model per resolve; we keep both maps and
// modelGroups picks the matching one when assembling the reorder scope.
const reorderRevisionsByRawModel = ref<Map<string, string>>(new Map())
const modelScopeLoading = ref(true)
const modelScopeError = ref('')
const selectedNode = ref<LiveNodeStatus | null>(null)
const selectedNodeModel = ref('')
const drawerVisible = ref(false)
let modelScopeAbort: AbortController | null = null

function modelKey(model: string): string {
  return model.trim().toLowerCase()
}

// 点击模型分组中的节点卡片：把「模型 + 节点」一起传给详情抽屉。
// aliases 含分组 scope key 与该组的 raw 模型名，取该节点在此分组下的
// raw 绑定作为 scope 模型（与 monitor/sliding-window/history 的 raw 命名一致）。
function openRequestFromQueue(requestId: string | undefined) {
  if (!requestId) return
  openRequestDetailPage(requestId)
}

function openNode(node: LiveNodeStatus, aliases: string[] = []) {
  selectedNode.value = node
  const aliasSet = aliases.map(modelKey)
  selectedNodeModel.value = node.raw_models?.find(model => aliasSet.includes(modelKey(model)))
    ?? node.raw_models?.[0]
    ?? ''
  drawerVisible.value = true
}

async function loadModelScope() {
  if (modelScopeAbort) modelScopeAbort.abort()
  const controller = new AbortController()
  modelScopeAbort = controller
  modelScopeLoading.value = true
  modelScopeError.value = ''
  const to = new Date()
  const from = new Date(to.getTime() - 72 * 60 * 60 * 1000)
  const [featured, hot] = await Promise.allSettled([
    getFeatured(),
    getRequestLogTopModels({ from: from.toISOString(), to: to.toISOString(), limit: 50 }),
  ])
  if (controller.signal.aborted) {
    modelScopeLoading.value = false
    return
  }
  const scope = new Map<string, ModelScopeMeta>()
  const addScope = (model: string, isFeatured: boolean, hotRequests: number, displayName?: string) => {
    const key = modelKey(model)
    if (!key) return
    const current = scope.get(key)
      ?? { key, featured: false, hotRequests: 0, aliases: new Set<string>(), displayName: model.trim() }
    current.featured ||= isFeatured
    current.hotRequests = Math.max(current.hotRequests, hotRequests)
    current.aliases.add(key)
    // Prefer the longest/most-readable name we've seen for this scope so the
    // section title picks "GPT-4o" over a raw alias like "gpt-4o-2024-08-06"
    // when both resolve to the same canonical model.
    const incoming = (displayName ?? model).trim()
    if (incoming && (!current.displayName || incoming.length > current.displayName.length)) {
      current.displayName = incoming
    }
    scope.set(key, current)
  }
  if (featured.status === 'fulfilled') featured.value.featured_models.forEach(model => addScope(model, true, 0))
  if (hot.status === 'fulfilled') hot.value.items.forEach((model: TopRequestModel) => {
    const display = (model.canonical_name && model.canonical_name.trim()) || model.display_name
    addScope(display, false, model.request_count, display)
  })
  const candidatesByRawModel = new Map<string, RoutingCandidate[]>()
  const revisionsByCanonical = new Map<number, string>()
  const revisionsByRawModel = new Map<string, string>()
  // 2026-09-29：raw_model → 归属作用域不再在 resolveOne 里就地认领。resolve 的
  // raw_models/candidates 来自词法变体矩阵（'glm-5.3-flash' 会把包装词 flash 剥掉
  // 得到 'glm-5.3'），而并发 resolve 的完成顺序不确定 —— 就地"后到者赢、冲突就删"
  // 会让真模型 glm-5.3 的作用域被冒名者吞掉（筛选 glm-5.3 反而看不到 glm-5.3 组）。
  // 改为先收集每个作用域的解析结果，全部 resolve 完成后交给 resolveModelScopeOwnership
  // 按 canonical 身份确定性裁决。
  const resolutionsByScope = new Map<string, ModelScopeResolution>()
  const resolveOne = async (meta: ModelScopeMeta) => {
    const name = [...meta.aliases][0]
    try {
      const resolved = await resolveRouting(name, undefined, false, { signal: controller.signal })
      if (controller.signal.aborted) return
      // Canonical name (when present) is the authoritative standard label for
      // this scope — overwrite any alias-only displayName we collected earlier.
      const canonicalName = resolved.canonical_name?.trim()
      if (canonicalName) meta.displayName = canonicalName
      resolutionsByScope.set(meta.key, {
        scopeKey: meta.key,
        canonicalId: resolved.canonical_id ?? null,
        canonicalName: canonicalName || null,
        rawModels: resolved.raw_models ?? [],
        candidates: (resolved.candidates ?? []).map(candidate => ({
          modelName: candidate.model_name,
          canonicalId: candidate.canonical_id ?? null,
        })),
      })
      for (const candidate of resolved.candidates) {
        const key = modelKey(candidate.model_name)
        const candidates = candidatesByRawModel.get(key) ?? []
        candidates.push(candidate)
        candidatesByRawModel.set(key, candidates)
      }
      // Record a revision only when every resolved candidate shares one
      // canonical_id OR one raw_model_name. Within a canonical scope, raw
      // aliases are all safe to reorder atomically. Within a raw_model
      // scope (legacy fallback when canonical_id is NULL), the candidates
      // must all map to one raw_model_name. Mixed hits stay disabled.
      if (resolved.reorder_revision) {
        const canonicalID = resolved.candidates[0]?.canonical_id
        if (
          canonicalID != null
          && resolved.reorder_canonical_id === canonicalID
          && resolved.candidates.every(c => c.canonical_id === canonicalID)
        ) {
          revisionsByCanonical.set(canonicalID, resolved.reorder_revision)
        } else {
          const rawModel = resolved.candidates[0]?.model_name
          if (
            rawModel
            && resolved.reorder_raw_model === rawModel
            && resolved.candidates.every(c => c.model_name === rawModel)
          ) {
            revisionsByRawModel.set(rawModel, resolved.reorder_revision)
          }
        }
      }
    } catch {
      // Keep exact canonical/featured matches; ambiguous aliases stay hidden.
    }
  }
  // 8 并发分块并行解析，避免特色+热门最多 ~60 个模型的串行长尾。
  const scopeEntries = [...scope.values()]
  const RESOLVE_CONCURRENCY = 8
  for (let index = 0; index < scopeEntries.length; index += RESOLVE_CONCURRENCY) {
    if (controller.signal.aborted) break
    await Promise.all(scopeEntries.slice(index, index + RESOLVE_CONCURRENCY).map(resolveOne))
  }
  if (controller.signal.aborted) {
    modelScopeLoading.value = false
    return
  }
  // 全部作用域解析完成后统一裁决别名归属：同一 canonical 身份的作用域合并成
  // 一个代表（'glm-5.3-flash' 与 'z-ai/glm-5.3-flash' 不再各出一份同名分组），
  // 被合并掉的作用域的特色/热门标记并入代表，然后从 scope 中移除。
  const { representatives, aliasOwner } = resolveModelScopeOwnership([...resolutionsByScope.values()])
  for (const meta of scopeEntries) {
    const resolution = resolutionsByScope.get(meta.key)
    if (!resolution) continue
    const identity = modelScopeIdentity(meta.key, resolution.canonicalId, resolution.canonicalName)
    const representative = representatives.get(identity)
    if (!representative || representative === meta.key) continue
    const owner = scope.get(representative)
    if (owner) {
      owner.featured ||= meta.featured
      owner.hotRequests = Math.max(owner.hotRequests, meta.hotRequests)
    }
    scope.delete(meta.key)
    resolutionsByScope.delete(meta.key)
  }
  modelScopeMeta.value = scope
  modelScopeAliasIndex.value = aliasOwner
  modelCandidatesByRawModel.value = candidatesByRawModel
  reorderRevisionsByCanonical.value = revisionsByCanonical
  reorderRevisionsByRawModel.value = revisionsByRawModel
  // ★ 该 ref 只作「出错态」的真值标志（模板文案另走 t('requestJourneys.modelScopeError')），
  //   但值本身仍会被 CJK 门计数 ⇒ 这里也用语言包值，保持「用户看到的文本随 locale 变」。
  if (featured.status === 'rejected' && hot.status === 'rejected') modelScopeError.value = t('requestJourneys.modelScopeError')
  modelScopeLoading.value = false
}

// 2026-09-22 首开修复：挂载早于登录态/网络就绪时，首次 loadModelScope 的
// featured/top-models 请求可能整体失败（scope 为空且 loading 已复位），
// 面板此前只剩"切走再切回（重挂载）"这一条恢复路径。3s 后对空 scope 补
// 一次重试，消除对重挂载的依赖；scope 已有数据则零开销跳过。
// 2026-10-15 扩为有界多次重试：生产 top-models 在 MV REFRESH 争用下会
// 10s 打满 500（f1b027645 的 EXPLAIN：旧 JOIN 52s/0 行），单次 3s 重试仍
// 撞在同一争用窗口上，重挂载又成了唯一恢复路径。改为 3s/9s/20s 三次
// 递进（总窗口 ~32s，避开 10s 预算端点的失败节奏），次数有界，不对慢
// 端点形成循环压测。
const SCOPE_RETRY_DELAYS_MS = [3_000, 9_000, 20_000]
let scopeRetryIndex = 0
let scopeRetryTimer: ReturnType<typeof setTimeout> | null = null

function scheduleNextScopeRetry() {
  if (scopeRetryIndex >= SCOPE_RETRY_DELAYS_MS.length) return
  const delay = SCOPE_RETRY_DELAYS_MS[scopeRetryIndex]
  scopeRetryIndex += 1
  scopeRetryTimer = setTimeout(() => {
    scopeRetryTimer = null
    if (modelScopeMeta.value.size > 0) return
    if (!modelScopeLoading.value) void loadModelScope()
    scheduleNextScopeRetry()
  }, delay)
}

onMounted(() => {
  void loadModelScope()
  startStatsPoll()
  scheduleNextScopeRetry()
})
onUnmounted(() => {
  if (scopeRetryTimer) {
    clearTimeout(scopeRetryTimer)
    scopeRetryTimer = null
  }
  modelScopeAbort?.abort()
  stopStatsPoll()
})

function toggleModel(model: string) {
  const next = new Set(expandedModels.value)
  if (next.has(model)) next.delete(model)
  else next.add(model)
  expandedModels.value = next
  writeLiveStreamPreferences({ queue: { expandedModels: Array.from(next) } })
}

const modelGroups = computed<ModelGroup[]>(() => {
  const rawByScope = new Map<string, Set<string>>()
  for (const node of nodes.value) {
    if (!Array.isArray(node.raw_models)) continue
    for (const rawModel of node.raw_models) {
      const rawKey = modelKey(rawModel)
      const scopeKey = modelScopeAliasIndex.value.get(rawKey) ?? (modelScopeMeta.value.has(rawKey) ? rawKey : '')
      if (!scopeKey) continue
      const rawModels = rawByScope.get(scopeKey) ?? new Set<string>()
      rawModels.add(rawModel)
      rawByScope.set(scopeKey, rawModels)
    }
  }
  const groups: ModelGroup[] = []
  for (const [scopeKey, rawModels] of rawByScope) {
    const meta = modelScopeMeta.value.get(scopeKey)
    if (!meta) continue
    const credentialIds = new Set<number>()
    for (const rawModel of rawModels) {
      for (const node of getNodesForModel(rawModel)) credentialIds.add(node.credential_id)
    }
    const modelNodes = nodes.value.filter(node => credentialIds.has(node.credential_id))
    const aliases = [scopeKey, ...rawModels].map(modelKey)
    const rawModelList = [...rawModels]
    // Aggregate resolve candidates across every raw_model alias that shares
    // the canonical scope, deduping by credential_id. Each per-alias slice is
    // already sorted server-side (priority → manual_priority → tier); we
    // preserve that order within an alias and append newly-seen credentials
    // in alias order, so the combined list stays stable across renders.
    const candidatesByCredential = new Map<number, RoutingCandidate>()
    for (const rawModel of rawModelList) {
      for (const candidate of modelCandidatesByRawModel.value.get(modelKey(rawModel)) ?? []) {
        candidatesByCredential.set(candidate.credential_id, candidate)
      }
    }
    const candidates = sortRoutingCandidates([...candidatesByCredential.values()])
    const candidatesByCredentialSorted = new Map(candidates.map(candidate => [candidate.credential_id, candidate]))
    const canonicalIDs = new Set(
      candidates.map(candidate => candidate.canonical_id).filter((id): id is number => id != null && id > 0),
    )
    const canonicalID = canonicalIDs.size === 1 ? [...canonicalIDs][0] : undefined
    const candidateOrder = new Map(candidates.map((candidate, index) => [candidate.credential_id, index]))
    // Live nodes are often a subset of resolve candidates (offline / filtered-out
    // credentials still exist in the binding set). Require live ⊆ candidates so
    // we can order, label, size cards, and submit a full-set reorder safely.
    const liveCoveredByCandidates = canonicalID != null
      && candidates.length > 0
      && modelNodes.every(node => candidateOrder.has(node.credential_id))
    const orderedNodes = orderNodesByRoutingCandidates(modelNodes, candidatesByCredentialSorted)
    const requestIds = new Set<string>()
    for (const credentialId of credentialIds) {
      for (const request of getRequestsForCredential(credentialId)) {
        if (request.request_id && aliases.includes(modelKey(request.model || ''))) requestIds.add(request.request_id)
      }
    }
    groups.push({
      model: scopeKey,
      displayName: meta.displayName,
      nodes: orderedNodes,
      requestCount: requestIds.size,
      featured: meta.featured,
      hotRequests: meta.hotRequests,
      aliases,
      reorderCanonicalId: liveCoveredByCandidates && canonicalID != null ? canonicalID : undefined,
      reorderRawModel: liveCoveredByCandidates && canonicalID == null && rawModelList.length > 0
        ? rawModelList[0]
        : undefined,
      reorderRevision: liveCoveredByCandidates
        ? (canonicalID != null
          ? reorderRevisionsByCanonical.value.get(canonicalID)
          : (rawModelList[0] ? reorderRevisionsByRawModel.value.get(rawModelList[0]) : undefined))
        : undefined,
      rawModels: [...rawModelList],
    })
  }
  // Alphabetical by canonical displayName — operators scan top→bottom to find
  // a model, so the canonical label (not the lowercased scope key) is the
  // primary key. Featured/hot are deprioritized to ties so the user sees a
  // stable alphabetical order regardless of which one happens to be hot.
  return groups.sort((a, b) =>
    a.displayName.localeCompare(b.displayName, 'zh-CN', { sensitivity: 'base' })
    || Number(b.featured) - Number(a.featured)
    || b.hotRequests - a.hotRequests
    || a.model.localeCompare(b.model),
  )
})

/** 与「按模型」泳道同源：snapshot.dimensions.model */
const modelDimensionLanes = computed(() => snapshotRef.value?.dimensions?.model ?? [])

// ── 输入/输出双队列（2026-09-01） ─────────────────────────────────────────
// 输入 = 当前在途请求（in_progress tile）；输出 = 客户端最终结果
// （success/failure/rate_limited tile，后端 SetTerminal CAS 保证终态
// 每请求只写一次，重试成功 → 最终绿）。「经重试后成功」标记来自
// request_lifecycle 动作时间线（node_switch / retry 信号），动作回放
// 窗口之外缺省不标记，不做假阳性。
const rescuedMemo = new Map<string, { actionCount: number; verdict: boolean }>()

function isRescuedRequest(requestId: string, actions: ActionEvent[]): boolean {
  if (!requestId || actions.length === 0) return false
  // memo 按 actionCount 失效：同长度不同内容的替换（同 seq last-write-wins）
  // 极罕见，误标代价仅为一个装饰性角标，不值得每帧全量重扫。
  const memo = rescuedMemo.get(requestId)
  if (memo && memo.actionCount === actions.length) return memo.verdict
  const verdict = actions.some(action =>
    action.action === 'node_switch'
    || action.retry === true
    || (typeof action.retry_seq === 'number' && action.retry_seq > 1))
  rescuedMemo.set(requestId, { actionCount: actions.length, verdict })
  // 有界缓存：请求 id 无限增长，超限时按插入序淘汰最旧的一条。
  if (rescuedMemo.size > 4000) {
    const oldest = rescuedMemo.keys().next().value
    if (oldest !== undefined) rescuedMemo.delete(oldest)
  }
  return verdict
}

function ioForGroup(group: ModelGroup): {
  inflight: LiveStreamTile[]
  terminal: LiveStreamTile[]
  successRate: number | null
  failed: number
  rescuedIds: Set<string>
} {
  const io = recentIOForGroup(
    { model: group.model, displayName: group.displayName, aliases: group.aliases },
    modelDimensionLanes.value,
  )
  const rescuedIds = new Set<string>()
  for (const tile of io.terminal) {
    if (tile.status === 'success' && isRescuedRequest(tile.request_id, getRequestActions(tile.request_id))) {
      rescuedIds.add(tile.request_id)
    }
  }
  return { inflight: io.inflight, terminal: io.terminal, successRate: io.successRate, failed: io.failed, rescuedIds }
}

// ── 节点状态过滤（在用 / 降级 / 人工禁用 / 配额耗尽） ─────────────────────
// 每个节点只归属一个主状态桶：人工禁用 > 耗尽/暂停 > 降级 > 在用。
// 这样取消"耗尽"即可稳定排除耗尽节点，而不会被"在用"的 OR 条件重新匹配。
const statusFilter = ref<Record<QueueStatusBucket, boolean>>(savedQueuePreferences.statusFilter)

function toggleStatusFilter(bucket: QueueStatusBucket) {
  const next = { ...statusFilter.value, [bucket]: !statusFilter.value[bucket] }
  statusFilter.value = next
  writeLiveStreamPreferences({ queue: { statusFilter: next } })
}

function nodeStatusBucket(n: LiveNodeStatus): QueueStatusBucket {
  if (n.manual_disabled || n.disable_kind === 'manual') return 'manualDisabled'
  if ((n.quota_state ?? '').includes('exhausted') || n.availability_state === 'suspended') return 'exhausted'
  if (n.circuit_state === 'open' || n.circuit_state === 'half_open' || n.health_status === 'unreachable'
    || n.availability_state === 'cooling' || n.disable_kind === 'system' || n.fp_disabled) return 'degraded'
  return 'active'
}

function passesStatusFilter(n: LiveNodeStatus): boolean {
  return statusFilter.value[nodeStatusBucket(n)]
}

// ── 上层筛选条件应用（2026-08-28） ─────────────────────────────────────
// 将 LiveRequestStreamV2 的筛选条件（模型/供应商/原厂/客户端/状态）应用到模型分组。
// 空集合表示不筛选（显示所有）。

function passesUpperFilters(group: ModelGroup): boolean {
  // 模型筛选：匹配 rawModels 或 aliases（case-insensitive）
  if (props.modelFilter.size > 0) {
    const normalizedFilter = Array.from(props.modelFilter).map(m => modelKey(m))
    const matchesModel = group.rawModels.some(raw => normalizedFilter.includes(modelKey(raw)))
      || group.aliases.some(alias => normalizedFilter.includes(alias))
    if (!matchesModel) return false
  }

  // 供应商/原厂/客户端/状态筛选：从关联的请求中提取
  // 2026-08-29 修复：同时从节点元数据和请求中获取数据，避免无请求时筛选失败
  const credentialIds = new Set(group.nodes.map(n => n.credential_id))
  const groupRequests: LiveRequest[] = []
  for (const credId of credentialIds) {
    groupRequests.push(...getRequestsForCredential(credId))
  }

  // 供应商筛选：从节点的 provider_code 或请求中至少有一个匹配
  if (props.providerFilter.size > 0) {
    const hasMatchingProviderInNodes = group.nodes.some(n =>
      n.provider_code && props.providerFilter.has(n.provider_code)
    )
    const hasMatchingProviderInRequests = groupRequests.some(r => 
      r.provider_code && props.providerFilter.has(r.provider_code)
    )
    if (!hasMatchingProviderInNodes && !hasMatchingProviderInRequests) return false
  }

  // 原厂筛选：仅从请求中匹配（节点本身没有 model_category）
  // 但如果没有请求，则不应用此筛选条件（保留该分组）
  if (props.vendorFilter.size > 0 && groupRequests.length > 0) {
    const hasMatchingVendor = groupRequests.some(r =>
      r.model_category && props.vendorFilter.has(r.model_category)
    )
    if (!hasMatchingVendor) return false
  }

  // 客户端筛选：仅从请求中匹配（节点本身没有 agent_name）
  // 但如果没有请求，则不应用此筛选条件（保留该分组）
  if (props.agentFilter.size > 0 && groupRequests.length > 0) {
    const hasMatchingAgent = groupRequests.some(r => {
      const agent = (r.agent_name || '').trim().toLowerCase()
      return agent && props.agentFilter.has(agent)
    })
    if (!hasMatchingAgent) return false
  }

  // 状态筛选：仅从请求中匹配（节点本身没有请求状态）
  // 但如果没有请求，则不应用此筛选条件（保留该分组）
  if (props.statusFilter.size > 0 && groupRequests.length > 0) {
    const hasMatchingStatus = groupRequests.some(r => 
      r.status && props.statusFilter.has(r.status)
    )
    if (!hasMatchingStatus) return false
  }

  return true
}

// 仅展示当前过滤命中的节点；过滤全部命中数 + 命中节点
// 2026-08-28: 先应用上层筛选（模型/供应商/原厂/客户端/状态），再应用节点状态过滤
const filteredModelGroups = computed<ModelGroup[]>(() => {
  return modelGroups.value
    .filter(passesUpperFilters) // 上层筛选
    .map(group => ({ ...group, nodes: group.nodes.filter(passesStatusFilter) })) // 节点状态过滤
    .filter(group => group.nodes.length > 0)
})

const hasFilteredGroups = computed(() => filteredModelGroups.value.length > 0)

// ── 节点拖拽调整优先级（HTML5 dnd） ───────────────────────────────────────
// 单一 canonical scope + live ⊆ candidates + reorder_revision 即可重排
//（与状态过滤解耦）。可见子集上拖动时，把相对顺序写回完整候选
//列表再提交（后端要求完整集原子写）。
const dragScopeKey = ref<string | null>(null)
const dragSourceCredentialId = ref<number | null>(null)
const dragOverCredentialId = ref<number | null>(null)
const dragSaving = ref(false)
const dragError = ref('')

function canReorder(group: ModelGroup): boolean {
  return isSuperAdmin()
    && !dragSaving.value
    && (group.reorderCanonicalId != null || (group.reorderRawModel != null && group.reorderRawModel !== ''))
    && Boolean(group.reorderRevision)
}

function dragDisabledHint(group: ModelGroup): string {
  if (!isSuperAdmin()) return t('requestJourneys.queuePerspective.dragHintSuperAdminOnly')
  if (dragSaving.value) return t('requestJourneys.queuePerspective.dragHintSaving')
  if (group.reorderCanonicalId == null && (group.reorderRawModel == null || group.reorderRawModel === '')) {
    return t('requestJourneys.queuePerspective.dragHintAmbiguousGroup')
  }
  if (!group.reorderRevision) return t('requestJourneys.queuePerspective.dragHintNoRevision')
  return t('requestJourneys.queuePerspective.dragHintGuide')
}

/** Map a reordered visible subset back onto the full candidate list. */
function mergeVisibleOrderIntoFull(
  fullCredentialIds: number[],
  visibleOrderedIds: number[],
): number[] {
  const visibleSet = new Set(visibleOrderedIds)
  const nextVisible = [...visibleOrderedIds]
  return fullCredentialIds.map(id => (visibleSet.has(id) ? nextVisible.shift()! : id))
}

function onDragStart(event: DragEvent, group: ModelGroup, credentialId: number) {
  if (!canReorder(group)) {
    event.preventDefault()
    return
  }
  dragScopeKey.value = group.model
  dragSourceCredentialId.value = credentialId
  dragOverCredentialId.value = credentialId
  if (event.dataTransfer) {
    event.dataTransfer.effectAllowed = 'move'
    event.dataTransfer.setData('text/plain', `${group.model}:${credentialId}`)
  }
}

function onDragOver(event: DragEvent, group: ModelGroup, credentialId: number) {
  if (!canReorder(group) || dragScopeKey.value !== group.model) return
  event.preventDefault()
  if (event.dataTransfer) event.dataTransfer.dropEffect = 'move'
  dragOverCredentialId.value = credentialId
}

function onDragLeave(group: ModelGroup, credentialId: number) {
  if (dragScopeKey.value !== group.model) return
  if (dragOverCredentialId.value === credentialId) dragOverCredentialId.value = null
}

function isDragTarget(scopeKey: string, credentialId: number): boolean {
  return dragScopeKey.value === scopeKey && dragOverCredentialId.value === credentialId
}

function clearDragState() {
  dragScopeKey.value = null
  dragSourceCredentialId.value = null
  dragOverCredentialId.value = null
}

async function onDrop(event: DragEvent, group: ModelGroup, targetCredentialId: number) {
  const hasCanonical = group.reorderCanonicalId != null
  const hasRaw = group.reorderRawModel != null && group.reorderRawModel !== ''
  if (!canReorder(group) || dragScopeKey.value !== group.model || (!hasCanonical && !hasRaw) || !group.reorderRevision) return
  event.preventDefault()
  const ordered = [...group.nodes]
  const fromIndex = ordered.findIndex(n => n.credential_id === dragSourceCredentialId.value)
  const toIndex = ordered.findIndex(n => n.credential_id === targetCredentialId)
  if (fromIndex < 0 || toIndex < 0 || fromIndex === toIndex) {
    clearDragState()
    return
  }
  const [moved] = ordered.splice(fromIndex, 1)
  ordered.splice(toIndex, 0, moved)
  const canonicalId = hasCanonical ? (group.reorderCanonicalId as number) : undefined
  const rawModel = hasRaw ? (group.reorderRawModel as string) : undefined
  const expectedRevision = group.reorderRevision as string
  // Build the full candidate set for this canonical scope (dedup by credential_id),
  // using the union of resolve results across all raw aliases in the group.
  const fullCandidatesById = new Map<number, RoutingCandidate>()
  for (const rawModel of group.aliases) {
    for (const candidate of modelCandidatesByRawModel.value.get(modelKey(rawModel)) ?? []) {
      fullCandidatesById.set(candidate.credential_id, candidate)
    }
  }
  const fullIds = [...fullCandidatesById.keys()]
  // Prefer full candidate list; if somehow empty, fall back to visible order only.
  const mergedIds = fullIds.length > 0
    ? mergeVisibleOrderIntoFull(fullIds, ordered.map(n => n.credential_id))
    : ordered.map(n => n.credential_id)
  const priorities = (() => {
    try {
      return assignSpacedPriorities(mergedIds.length)
    } catch (error) {
      clearDragState()
      dragError.value = surfaceError(error, { key: 'routing.dashboard.resolve.reorderFailed' })
      return null
    }
  })()
  if (!priorities) return
  // Each item keeps its own raw alias (from the unioned candidates) so
  // backend validation sees every credential's actual provider_model binding.
  const items: CandidateBindingReorderItem[] = mergedIds.map((credentialId, index) => ({
    credential_id: credentialId,
    raw_model: fullCandidatesById.get(credentialId)?.model_name ?? group.reorderRawModel ?? '',
    manual_priority: priorities[index],
  }))
  clearDragState()
  dragSaving.value = true
  dragError.value = ''
  // Optimistic local order: update the per-raw-alias candidate map so the
  // next drag sees spaced priorities immediately. Iterate by raw alias to
  // match each candidate's own model_name.
  const optimisticByRaw = new Map<string, RoutingCandidate[]>()
  for (const rawModel of group.aliases) {
    optimisticByRaw.set(rawModel, [])
  }
  for (let i = 0; i < mergedIds.length; i++) {
    const credentialId = mergedIds[i]
    const candidate = fullCandidatesById.get(credentialId)
    if (!candidate) continue
    const optimistic = {
      ...candidate,
      manual_priority: priorities[i],
      rank: i + 1,
    }
    const list = optimisticByRaw.get(candidate.model_name)
    if (list) list.push(optimistic)
  }
  const prevByRaw = new Map<string, RoutingCandidate[]>()
  for (const rawModel of group.aliases) {
    prevByRaw.set(rawModel, modelCandidatesByRawModel.value.get(rawModel) ?? [])
  }
  for (const [rawModel, list] of optimisticByRaw.entries()) {
    modelCandidatesByRawModel.value = new Map(modelCandidatesByRawModel.value).set(rawModel, list)
  }
  try {
    await reorderCandidateBindings(items, {
      canonicalId: canonicalId ?? undefined,
      rawModel: rawModel ?? undefined,
      expectedRevision,
    })
  } catch (error) {
    for (const [rawModel, prev] of prevByRaw.entries()) {
      modelCandidatesByRawModel.value = new Map(modelCandidatesByRawModel.value).set(rawModel, prev)
    }
    const fallback = surfaceError(error, { key: 'common.feedback.priorityAdjustFailed' })
    // 409 stale / incomplete / transient ordering conflict — surface a
    // user-friendly hint and refetch so the UI catches up with the server.
    if (error instanceof ApiError && error.status === 409) {
      dragError.value = t('requestJourneys.queuePerspective.dragErrorStale')
      void loadModelScope()
    } else {
      dragError.value = fallback
    }
    dragSaving.value = false
    return
  }
  try {
    await loadModelScope()
  } catch (error) {
    // Server already accepted the new order — keep optimistic UI, do not roll back.
    dragError.value = error instanceof Error
      ? t('requestJourneys.queuePerspective.dragErrorSavedButRefreshFailed', { reason: error.message })
      : t('requestJourneys.queuePerspective.dragErrorSavedButRefreshFailedPlain')
  } finally {
    dragSaving.value = false
  }
}

const hasModelGroups = computed(() => modelGroups.value.length > 0)
const hasReportedRawModels = computed(() => nodes.value.some(node => Array.isArray(node.raw_models)))

// 2026-10-03：解释「筛选有节点的模型，却得到一个空区块」。
//
// modelGroups 对 scope 外的 raw_models 走 `if (!scopeKey) continue`（见下方
// modelGroups computed）。那个行为是 2026-09-29 审计有意保留的——范围外的模型
// 不显示，而不是挂到别的模型名下冒名（QueuePerspectivePanel.test.ts 有专测）。
// 问题不在行为，在可发现性：筛 glm-5.2 得到零分组且零提示，运维会读成
// 「这个模型没有节点 / 已下线」，而真实原因只是它不在「特色 ∪ 近 3 天热门」
// 范围内（top-models 接口 limit 上限 50，按请求数降序，见 admin/logs.go）。
//
// 这里只补一条解释性提示，**不改变过滤行为**；且只在「筛选的模型确实有节点」
// 时出现，避免把「压根没有节点」也归到范围问题上去。
const outOfScopeFilterModels = computed<string[]>(() => {
  if (props.modelFilter.size === 0) return []
  // 范围未就绪或加载失败时 scope 是「未知」而非「不在范围内」——此时提示
  // 会把加载窗口读成范围排除（modelFilter 持久化于 localStorage，挂载即
  // 非空，scope 解析需秒级），失败态还与「模型范围暂不可用」文案同屏矛盾。
  if (modelScopeLoading.value || modelScopeError.value) return []
  const withNodes = new Set<string>()
  for (const node of nodes.value) {
    if (!Array.isArray(node.raw_models)) continue
    for (const raw of node.raw_models) {
      const key = modelKey(raw)
      if (key) withNodes.add(key)
    }
  }
  const misses: string[] = []
  for (const selected of props.modelFilter) {
    const key = modelKey(selected)
    // 没有节点的模型不归这里管——那是另一种空，提示会误导。
    if (!key || !withNodes.has(key)) continue
    if (modelScopeAliasIndex.value.get(key)) continue
    if (modelScopeMeta.value.has(key)) continue
    misses.push(selected.trim())
  }
  return misses
})

function nodeStatusSummary(n: LiveNodeStatus): string {
  const parts: string[] = []
  // 「手工禁用 / 熔断 / 可用」复用 common.terms.nodeState（跨页单一真值源），
  // 其余状态是本面板独有的判定结果，落在 requestJourneys.queuePerspective.*。
  if (n.manual_disabled) parts.push(t('common.terms.nodeState.manualDisabled'))
  if (n.circuit_state === 'open') parts.push(t('common.terms.nodeState.circuitOpen'))
  else if (n.circuit_state === 'half_open') parts.push(t('requestJourneys.queuePerspective.nodeStateHalfOpen'))
  if (n.fp_disabled) parts.push(t('requestJourneys.queuePerspective.nodeStateFpDisabled'))
  if (n.disable_kind === 'system') parts.push(t('requestJourneys.queuePerspective.nodeStateSystemDegraded'))
  if ((n.quota_state ?? '').includes('exhausted')) parts.push(t('requestJourneys.queuePerspective.nodeStateQuotaExhausted'))
  if (n.availability_state === 'suspended') parts.push(t('requestJourneys.queuePerspective.nodeStateSuspended'))
  if (parts.length === 0) parts.push(t('common.terms.nodeState.available'))
  return parts.join(' / ')
}

function candidateForNode(group: ModelGroup, credentialId: number): RoutingCandidate | undefined {
  // Look up the candidate across all raw aliases in the group. Either
  // reorderRawModel (legacy 541 scope) or the canonical-id scope uses the
  // same unioned candidate map, so iterating group.aliases finds the row in
  // both cases. We previously keyed off reorderRawModel alone, which left
  // canonical-scoped groups with no candidate metadata (label, priority, etc).
  for (const raw of group.aliases) {
    const match = (modelCandidatesByRawModel.value.get(modelKey(raw)) ?? [])
      .find(c => c.credential_id === credentialId)
    if (match) return match
  }
  if (group.reorderRawModel) {
    return (modelCandidatesByRawModel.value.get(modelKey(group.reorderRawModel)) ?? [])
      .find(c => c.credential_id === credentialId)
  }
  return undefined
}

function providerLabel(n: LiveNodeStatus): string {
  return n.provider_code || (n.provider_id ? `P${n.provider_id}` : '—')
}

/** Node card title: `{provider}/{credentialLabel}` for the model-group view.
 *  Falls back to `{provider}/#{credentialId}` when no label is known — the
 *  `/` separator keeps the provider anchor readable while still disambiguating
 *  the credential. Centralized here so the request-list rows share the same
 *  format. */
function nodeCardTitle(n: LiveNodeStatus, group?: ModelGroup): string {
  void labelRevision.value
  const cachedLabel = credentialLabelForId(n.credential_id)
  const label = (n.credential_label || cachedLabel || '').trim()
  const provider = providerLabel(n)
  if (label) return `${provider}/${label}`
  return `${provider}/#${n.credential_id}`
}

function nodeTitle(n: LiveNodeStatus, group?: ModelGroup): string {
  void labelRevision.value
  const candidate = group ? candidateForNode(group, n.credential_id) : undefined
  const cachedLabel = credentialLabelForId(n.credential_id)
  return credentialDisplayName(
    candidate,
    providerLabel(n),
    n.credential_id,
    n.credential_label || cachedLabel,
  )
}

function isPriorityNode(group: ModelGroup, n: LiveNodeStatus): boolean {
  const candidate = candidateForNode(group, n.credential_id)
  if (!candidate?.priority) return false
  const quota = n.quota_state ?? candidate.quota_state
  return quotaAllowsPriority(quota)
}

function nodePriorityLabel(_group: ModelGroup, n: LiveNodeStatus, index: number): string {
  const candidate = candidateForNode(_group, n.credential_id)
  const priority = candidate?.manual_priority
  const rank = index + 1
  return typeof priority === 'number' ? `#${rank} · p${priority}` : `#${rank}`
}

function groupMaxCapacity(group: ModelGroup): number {
  let max = 1
  for (const node of group.nodes) {
    max = Math.max(max, nodeCapacity(candidateForNode(group, node.credential_id)))
  }
  return max
}

function nodeCardWidth(group: ModelGroup, n: LiveNodeStatus): number {
  return cardWidthFromCapacity(nodeCapacity(candidateForNode(group, n.credential_id)), groupMaxCapacity(group))
}

type WindowStatsLite = { success: number; failed: number; total: number }
const windowStatsByKey = ref<Map<string, WindowStatsLite>>(new Map())
const windowEntriesByKey = ref<Map<string, CallEntry[]>>(new Map())
let statsTimer: ReturnType<typeof setInterval> | null = null
let statsAbort: AbortController | null = null

function statsKey(credentialId: number, model: string): string {
  return `${credentialId}:${modelKey(model)}`
}

function windowStatsFor(group: ModelGroup, credentialId: number): WindowStatsLite | null {
  const model = group.reorderRawModel
    ?? (group.rawModels.length > 0 ? group.rawModels[0] : undefined)
  if (!model) return null
  return windowStatsByKey.value.get(statsKey(credentialId, model)) ?? null
}

function windowEntriesFor(group: ModelGroup, credentialId: number): CallEntry[] {
  const model = group.reorderRawModel
    ?? (group.rawModels.length > 0 ? group.rawModels[0] : undefined)
  if (!model) return []
  return windowEntriesByKey.value.get(statsKey(credentialId, model)) ?? []
}

async function refreshWindowStats() {
  // 2026-08-24: sliding-window is an admin-cookie endpoint. When the SPA
  // knows the visitor is unauthenticated (e.g. sitting on /?login=1), skip
  // the tick instead of firing guaranteed 401s every interval — this panel
  // was the largest source of the 96k/day /api 401 storm (batch + N-way
  // fallback per credential×model). Skipping (not stopping) lets polling
  // resume automatically after an inline re-login.
  if (!isAuthenticated()) return
  const targets: Array<{ credentialId: number; model: string }> = []
  const seen = new Set<string>()
  for (const group of filteredModelGroups.value) {
    // Pick a model key the sliding-window API can match against. Either
    // reorderRawModel (legacy 541 scope) or any raw_model under a canonical
    // scope works — the window store indexes by (credential_id, model).
    // We pull from rawModelsByGroup (built alongside aliases) so the name
    // matches what resolve returned, not the lowered alias key.
    const model = group.reorderRawModel
      ?? (group.rawModels.length > 0 ? group.rawModels[0] : undefined)
    if (!model) continue
    for (const node of group.nodes) {
      const key = statsKey(node.credential_id, model)
      if (seen.has(key)) continue
      seen.add(key)
      targets.push({ credentialId: node.credential_id, model })
    }
  }
  // 没有目标就别发请求：服务端对空 items 直接回 400「items required」，
  // 于是「页面上暂时没有可看的凭据」这种正常状态，会在 /dashboard 和 / 上
  // 各留下一条 400 + console 错误，然后白跑一次 legacy 回退轮询。
  // （R38 审计注记：守卫必须在这里——next/nextEntries 快照还没建、
  //   也没 abort 旧请求；函数下方曾有一份重复的空 targets 块，不可达，已删。）
  if (!targets.length) return
  statsAbort?.abort()
  const controller = new AbortController()
  statsAbort = controller
  const next = new Map(windowStatsByKey.value)
  const nextEntries = new Map(windowEntriesByKey.value)

  const applyStats = (credentialId: number, model: string, success: number, failed: number, total: number) => {
    next.set(statsKey(credentialId, model), { success, failed, total })
  }
  const applyEntries = (credentialId: number, model: string, entries: CallEntry[] | undefined) => {
    mergeCardWindowEntries(nextEntries, statsKey(credentialId, model), entries)
  }

  try {
    const batch = await getSlidingWindowBatch(
      targets.map(t => ({ credential_id: t.credentialId, model: t.model })),
      { minutes: WINDOW_MINUTES, includeEntries: true, entryLimit: CARD_ENTRY_LIMIT },
      { signal: controller.signal },
    )
    if (controller.signal.aborted) return
    for (const row of batch.results || []) {
      if (!row || row.error || !row.stats) continue
      applyStats(row.credential_id, row.model, row.stats.success ?? 0, row.stats.failed ?? 0, row.stats.total ?? 0)
      applyEntries(row.credential_id, row.model, row.entries)
    }
  } catch (e) {
    // 2026-08-24: a 401 means the session died — the central handler in
    // _core.ts already clears auth and bounces to the inline login. Do NOT
    // fall back to the legacy N-way GET polling here: that would amplify one
    // auth failure into one request per credential×model pair.
    if (e instanceof ApiError && e.status === 401) return
    // Whole-batch failure → fall back to legacy N-way GET polling.
    if (controller.signal.aborted) return
    const concurrency = 6
    for (let i = 0; i < targets.length; i += concurrency) {
      const slice = targets.slice(i, i + concurrency)
      await Promise.all(slice.map(async ({ credentialId, model }) => {
        try {
          const result = await getSlidingWindow(credentialId, model, WINDOW_MINUTES, { signal: controller.signal })
          if (controller.signal.aborted) return
          applyStats(credentialId, model, result.stats?.success ?? 0, result.stats?.failed ?? 0, result.stats?.total ?? 0)
          applyEntries(credentialId, model, result.entries)
        } catch {
          // keep previous / leave missing — card shows em dash
        }
      }))
    }
  }
  if (!controller.signal.aborted) {
    windowStatsByKey.value = next
    windowEntriesByKey.value = nextEntries
  }
}

function startStatsPoll() {
  stopStatsPoll()
  void refreshWindowStats()
  statsTimer = setInterval(() => { void refreshWindowStats() }, STATS_REFRESH_MS)
}
function stopStatsPoll() {
  if (statsTimer) { clearInterval(statsTimer); statsTimer = null }
  statsAbort?.abort()
  statsAbort = null
}

// Fingerprint only credential×model targets — ignore live node heartbeat churn.
const statsTargetFingerprint = computed(() => {
  const keys: string[] = []
  const seen = new Set<string>()
  for (const group of filteredModelGroups.value) {
    const model = group.reorderRawModel
      ?? (group.rawModels.length > 0 ? group.rawModels[0] : undefined)
    if (!model) continue
    for (const node of group.nodes) {
      const key = statsKey(node.credential_id, model)
      if (seen.has(key)) continue
      seen.add(key)
      keys.push(key)
    }
  }
  return keys.sort().join('|')
})

watch(statsTargetFingerprint, () => { void refreshWindowStats() })

// null = 字段未上报，按"未知"灰点展示（不冒充健康）。
function circuitOk(n: LiveNodeStatus): boolean | null {
  return n.circuit_state ? n.circuit_state === 'closed' : null
}
function availabilityOk(n: LiveNodeStatus): boolean | null {
  return n.availability_state
    ? n.availability_state === 'ready' || n.availability_state === 'active'
    : null
}
function quotaOk(n: LiveNodeStatus): boolean | null {
  return n.quota_state ? n.quota_state === 'ok' : null
}
function healthOk(n: LiveNodeStatus): boolean | null {
  return n.health_status ? n.health_status === 'healthy' : null
}

function dotClass(ok: boolean | null): string {
  if (ok === null) return 'qp-dot--unknown'
  return ok ? 'qp-dot--ok' : 'qp-dot--bad'
}

function nodeCardTone(n: LiveNodeStatus): string {
  if (n.manual_disabled || n.disable_kind === 'manual') return 'qp-node-card--disabled'
  if (n.circuit_state === 'open' || n.health_status === 'unreachable') return 'qp-node-card--danger'
  if (n.circuit_state === 'half_open' || n.availability_state === 'cooling' ||
      (n.quota_state ?? '').includes('exhausted')) return 'qp-node-card--warn'
  return 'qp-node-card--ok'
}

function requestsForNode(n: LiveNodeStatus, aliases?: string[]): LiveRequest[] {
  const requests = getRequestsForCredential(n.credential_id)
  if (!aliases?.length) return requests
  return requests.filter(request => aliases.includes(modelKey(request.model || '')))
}

function formatLatency(ms: number | null | undefined): string {
  if (ms == null) return '—'
  if (ms < 1000) return `${ms}ms`
  return `${(ms / 1000).toFixed(2)}s`
}

function formatTs(ts: string | undefined): string {
  return formatTimeOnly(ts, { empty: '' })
}

// ── 请求记录行可读性（2026-09-01）：行内展示请求 ID + 标题 ─────────────────
// 请求 ID 全长很长，行内固定显示前 12 位（与泳道 tile tooltip 同口径），
// 完整 ID 悬停可见。标题 = 子请求类型徽标 + 模型名 + 客户端（agent_name），
// 与 RequestTile 的 CHILD_TYPE_SHORT 缩写保持一致，让操作员不看详情页
// 也能分辨"是谁发的什么请求"。
//
// ★ 类型短标签走语言包（requestJourneys.queuePerspective.requestType.*），
//   而不是一个模块级常量表 —— 后者会把中文焊死在源码里。
// ★★ 判据用**静态 t('...') 字面量**而不是「查表 + t(key)」：
//   动态键（t(key)）对运行时无碍，但静态门（locale-value 的引用集、
//   hidden-key / shared-dead 的死键判定）解析不出 t(key) ⇒
//   这些键会被当成「没人用」而误报。⇒ 逐分支写字面量调用，让所有门都看得见。
function requestTypeLabel(requestType: string): string {
  switch (requestType) {
    case 'title': return t('requestJourneys.queuePerspective.requestTypeTitle')
    case 'summary': return t('requestJourneys.queuePerspective.requestTypeSummary')
    case 'sensitive_word': return t('requestJourneys.queuePerspective.requestTypeSensitiveWord')
    case 'probe': return t('requestJourneys.queuePerspective.requestTypeProbe')
    case 'chat': return t('requestJourneys.queuePerspective.requestTypeChat')
    case 'unknown': return t('requestJourneys.queuePerspective.requestTypeUnknown')
    default: return requestType
  }
}

function shortRequestId(requestId: string | undefined): string {
  const id = (requestId ?? '').trim()
  if (!id) return '—'
  return id.length > 12 ? `${id.slice(0, 12)}…` : id
}

function requestDisplayTitle(request: LiveRequest): string {
  const parts: string[] = []
  if (request.requestType) parts.push(requestTypeLabel(request.requestType))
  parts.push(request.model || '—')
  const agent = (request.agent_name ?? '').trim()
  if (agent) parts.push(`@${agent}`)
  return parts.join(' ')
}

function requestTitleTooltip(request: LiveRequest): string {
  const lines: string[] = [
    t('requestJourneys.queuePerspective.tooltipRequestId', { id: request.request_id || '—' }),
  ]
  if (request.requestType) {
    lines.push(t('requestJourneys.queuePerspective.tooltipType', { type: request.requestType }))
  }
  if (request.model) {
    lines.push(t('requestJourneys.queuePerspective.tooltipModel', { model: request.model }))
  }
  if (request.agent_name) {
    lines.push(t('requestJourneys.queuePerspective.tooltipClient', { client: request.agent_name }))
  }
  if (request.status) {
    lines.push(t('requestJourneys.queuePerspective.tooltipStatus', { status: request.status }))
  }
  return lines.join('\n')
}
</script>

<template>
  <div class="queue-perspective">
    <div class="qp-header">
      <span class="qp-title">{{ t('requestJourneys.queuePerspective.title') }}</span>
      <span v-if="congested" class="qp-badge qp-badge--warn">{{ congestionHint }}</span>
      <span v-else-if="hasData" class="qp-badge qp-badge--ok">{{ t('requestJourneys.queuePerspective.badgeOk') }}</span>
    </div>

    <!-- 空态：只声明队列链路未接入。下方模型分组/请求轨迹分区独立渲染，
         不再被 hasData 整体吞掉（2026-09-22 总览页首开无数据修复：
         dispatch 未接线时「按处理队列」视图此前整屏只剩这一行空态）。
         2026-10-15 r1032c：实时流尚未交付任何一帧时，这里显示加载标记而
         不是「未接入」——queue envelope 只是还没到，不是 dispatch 没接线。 -->
    <div v-if="!hasData" class="qp-empty">
      <span v-if="streamAwaitingData" class="qp-empty-text qp-empty-text--loading">
        <i class="qp-loading-dot" aria-hidden="true" />
        {{ t('requestJourneys.queueAwaitingStream') }}
      </span>
      <span v-else class="qp-empty-text">{{ t('requestJourneys.queuePerspective.emptyNotConnected') }}</span>
    </div>

    <!-- 紧凑指标条：调度链路（BE3 缺省隐藏对应项）+ 节点健康度 一行看完 -->
    <div class="qp-layers">
      <template v-if="hasData">
      <div class="qp-stats">
        <span v-if="pipeline" class="qp-stat">
          <span class="qp-stat-label">{{ t('requestJourneys.queuePerspective.statPipelineLabel') }}</span>
          <span class="qp-stat-value">{{ t('requestJourneys.queuePerspective.statPipelineValue', { depth: pipeline.depth, count: pipeline.inFlight }) }}<template v-if="typeof pipeline.waitingMsP50 === 'number'"> · {{ t('requestJourneys.queuePerspective.statP50', { ms: pipeline.waitingMsP50 }) }}</template><template v-if="typeof pipeline.waitingMsP95 === 'number'"> · {{ t('requestJourneys.queuePerspective.statP95', { ms: pipeline.waitingMsP95 }) }}</template><template v-if="pipeline.degraded"> · <em class="qp-stat-degraded">{{ t('requestJourneys.queuePerspective.statDegraded') }}</em></template></span>
        </span>
        <span class="qp-stat">
          <span class="qp-stat-label">{{ t('requestJourneys.queuePerspective.statNodesLabel') }}</span>
          <span class="qp-stat-value">{{ t('requestJourneys.queuePerspective.statNodesValue', { total: nodeStats.total, ready: nodeStats.ready }) }}<template v-if="nodeStats.suspended > 0"> · {{ t('requestJourneys.queuePerspective.statNodesSuspended', { count: nodeStats.suspended }) }}</template><template v-if="nodeStats.exhausted > 0"> · {{ t('requestJourneys.queuePerspective.statNodesExhausted', { count: nodeStats.exhausted }) }}</template></span>
        </span>
      </div>

      <div v-if="isIdle" class="qp-idle">
        {{ t('requestJourneys.queuePerspective.idleHint') }}
      </div>

      <!-- 队列深度（诊断信息，默认折叠；拥堵时自动展开） -->
      <div class="qp-layer">
        <button type="button" class="qp-layer-header qp-depth-toggle" :aria-expanded="queueDepthOpen" @click="toggleQueueDepth">
          <span class="qp-layer-name">{{ t('requestJourneys.queuePerspective.layerQueueDepth') }}</span>
          <span class="qp-depth-summary">
            <span class="qp-layer-depth" :class="{ 'qp-depth--high': totalDepth > CONGESTION_THRESHOLD * 3 }">{{ totalDepth }}</span>
            <span class="qp-layer-count">{{ t('requestJourneys.queuePerspective.layerCounts', { models: queue?.models.length || 0, nodes: queue?.credentials.length || 0 }) }}</span>
          </span>
          <span class="qp-model-group-caret" :class="{ 'qp-model-group-caret--open': queueDepthOpen }"><CaretRight /></span>
        </button>
        <div v-if="queueDepthOpen" class="qp-depth-body">
          <div class="qp-row">
            <span class="qp-row-label qp-row-label--total">{{ t('requestJourneys.queuePerspective.rowLabelTotalQueue') }}</span>
            <div class="qp-bar">
              <div
                class="qp-bar-fill qp-bar-fill--total"
                :style="{ transform: `scaleX(${Math.min(1, totalDepth / (CONGESTION_THRESHOLD * 6))})` }"
              />
            </div>
            <span class="qp-row-depth" :class="{ 'qp-depth--high': totalDepth > CONGESTION_THRESHOLD * 3 }">
              {{ totalDepth }}
            </span>
          </div>
          <div v-for="m in topModels" :key="m.model" class="qp-row">
            <span class="qp-row-label">{{ m.model }}</span>
            <div class="qp-bar qp-bar--sm">
              <div
                class="qp-bar-fill qp-bar-fill--model"
                :style="{ transform: `scaleX(${Math.min(1, (m.depth || 0) / (CONGESTION_THRESHOLD * 2))})` }"
              />
            </div>
            <span class="qp-row-depth" :class="{ 'qp-depth--high': (m.depth || 0) > CONGESTION_THRESHOLD }">
              {{ m.depth }}
            </span>
          </div>
          <div v-for="c in topCredentials" :key="c.credential" class="qp-row">
            <span class="qp-row-label">{{ credLabelById(c.credential) }}</span>
            <div class="qp-bar qp-bar--sm">
              <div
                class="qp-bar-fill qp-bar-fill--cred"
                :style="{ transform: `scaleX(${Math.min(1, (c.depth || 0) / (CONGESTION_THRESHOLD * 2))})` }"
              />
            </div>
            <span class="qp-row-depth" :class="{ 'qp-depth--high': (c.depth || 0) > CONGESTION_THRESHOLD }">
              {{ c.depth }}
            </span>
          </div>
        </div>
      </div>

      </template>

      <!-- Dashboard 只保留特色模型和近 3 天有实际流量的热门模型（top-models 接口
           limit 上限 50，见 admin/logs.go listTopModels）；实时 SSE 不提供
           raw_models 时保持整个分区隐藏，避免把未知误报为无绑定。范围外的模型
           走 modelGroups 里的 continue 被排除（有意为之：不冒名），因此下面额外
           用 outOfScopeFilterModels 把「筛了但被范围挡掉」这件事讲清楚。 -->
      <div v-if="hasReportedRawModels && (hasModelGroups || modelScopeLoading || modelScopeError || outOfScopeFilterModels.length)" class="qp-layer qp-layer--model-groups">
        <div class="qp-layer-header">
          <span class="qp-layer-name">{{ t('requestJourneys.modelGroupLayerTitle') }}</span>
          <span v-if="hasModelGroups" class="qp-layer-count">{{ t('requestJourneys.modelGroupCount', { count: filteredModelGroups.length }) }}<template v-if="modelGroups.length !== filteredModelGroups.length"> / {{ modelGroups.length }}</template></span>
          <button type="button" class="qp-retry" :disabled="modelScopeLoading || dragSaving" @click="loadModelScope">{{ dragSaving ? t('requestJourneys.modelScopeSaving') : (modelScopeLoading ? t('requestJourneys.modelScopeLoading') : `↻ ${t('requestJourneys.refreshScope')}`) }}</button>
        </div>

        <p v-if="outOfScopeFilterModels.length" class="qp-scope-miss">
          {{ t('requestJourneys.outOfScopeModels', { models: outOfScopeFilterModels.join('、') }) }}
        </p>

        <!-- 状态过滤多选框：在用 / 降级 / 人工禁用 / 配额耗尽 -->
        <div v-if="hasModelGroups" class="qp-status-filters" role="group" :aria-label="t('requestJourneys.statusFilterLabel')">
          <label class="qp-status-filter" :class="{ 'is-active': statusFilter.active }">
            <input type="checkbox" :checked="statusFilter.active" @change="toggleStatusFilter('active')" />
            <span class="qp-status-filter-dot qp-dot--ok" aria-hidden="true"></span>
            <span>{{ t('requestJourneys.statusFilterActive') }}</span>
          </label>
          <label class="qp-status-filter" :class="{ 'is-active': statusFilter.degraded }">
            <input type="checkbox" :checked="statusFilter.degraded" @change="toggleStatusFilter('degraded')" />
            <span class="qp-status-filter-dot qp-dot--bad" aria-hidden="true"></span>
            <span>{{ t('requestJourneys.statusFilterDegraded') }}</span>
          </label>
          <label class="qp-status-filter" :class="{ 'is-active': statusFilter.manualDisabled }">
            <input type="checkbox" :checked="statusFilter.manualDisabled" @change="toggleStatusFilter('manualDisabled')" />
            <span class="qp-status-filter-dot qp-status-filter-dot--muted" aria-hidden="true"></span>
            <span>{{ t('requestJourneys.statusFilterManualDisabled') }}</span>
          </label>
          <label class="qp-status-filter" :class="{ 'is-active': statusFilter.exhausted }">
            <input type="checkbox" :checked="statusFilter.exhausted" @change="toggleStatusFilter('exhausted')" />
            <span class="qp-status-filter-dot qp-dot--bad" aria-hidden="true"></span>
            <span>{{ t('requestJourneys.statusFilterExhausted') }}</span>
          </label>
          <span v-if="dragError" class="qp-status-filter-error">{{ dragError }}</span>
        </div>

        <div v-if="modelScopeLoading" class="qp-model-scope-state">{{ t('requestJourneys.modelScopeLoading') }}</div>
        <div v-else-if="modelScopeError" class="qp-model-scope-state qp-model-scope-state--error">{{ t('requestJourneys.modelScopeError') }}</div>
        <div v-else-if="!hasFilteredGroups && hasModelGroups" class="qp-model-scope-state">{{ t('requestJourneys.filterEmptyState') }}</div>
        <div v-else-if="!hasModelGroups" class="qp-model-scope-state">{{ t('requestJourneys.noModelNodes') }}</div>
        <div v-else v-for="group in filteredModelGroups" :key="group.model" class="qp-model-group">
          <div class="qp-model-compact">
            <button type="button" class="qp-model-group-toggle" :aria-expanded="expandedModels.has(group.model)" @click="toggleModel(group.model)">
              <span class="qp-model-group-caret" :class="{ 'qp-model-group-caret--open': expandedModels.has(group.model) }"><CaretRight /></span>
              <strong class="qp-model-group-name">{{ group.displayName }}</strong>
            </button>
            <span v-if="group.featured" class="qp-model-tag">{{ t('requestJourneys.featuredTag') }}</span>
            <span v-if="group.hotRequests" class="qp-model-tag qp-model-tag--hot">{{ t('requestJourneys.hotTag', { count: group.hotRequests }) }}</span>
            <span class="qp-pill">{{ t('requestJourneys.nodesCount', { count: group.nodes.length }) }}</span>
            <!-- 请求图标（缩微版）：右侧显示该模型当前正在处理的请求数；
                 默认折叠状态下仍能直接看到是否在跑流量，无需展开。 -->
            <span
              class="qp-model-rq-icon"
              :class="{ 'qp-model-rq-icon--active': group.requestCount > 0 }"
              :title="t('requestJourneys.currentRequestsTitle', { count: group.requestCount })"
              aria-hidden="true"
            >
              <svg viewBox="0 0 16 16" width="12" height="12" focusable="false">
                <rect x="2" y="3" width="12" height="2.4" rx="0.6" fill="currentColor" opacity="0.55" />
                <rect x="2" y="6.8" width="9" height="2.4" rx="0.6" fill="currentColor" :opacity="group.requestCount > 0 ? 0.95 : 0.35" />
                <rect x="2" y="10.6" width="11" height="2.4" rx="0.6" fill="currentColor" :opacity="group.requestCount > 0 ? 0.8 : 0.25" />
              </svg>
              <span class="qp-model-rq-count">{{ group.requestCount }}</span>
            </span>
            <span class="qp-pill qp-pill--hint" :title="dragDisabledHint(group)">{{ canReorder(group) ? t('requestJourneys.reorderEnabled') : t('requestJourneys.reorderDisabled') }}</span>
            <ModelIOStrips v-bind="ioForGroup(group)" />
          </div>
          <div v-if="expandedModels.has(group.model)" class="qp-model-group-body">
            <div class="qp-model-nodes">
              <div
                v-for="(node, nodeIndex) in group.nodes"
                :key="node.credential_id"
                class="qp-node-card-wrap"
                :class="{ 'is-drag-over': isDragTarget(group.model, node.credential_id) }"
                :style="{ width: `${nodeCardWidth(group, node)}px` }"
                @dragover="onDragOver($event, group, node.credential_id)"
                @dragleave="onDragLeave(group, node.credential_id)"
                @drop="onDrop($event, group, node.credential_id)"
              >
                <button
                  type="button"
                  class="qp-node-card"
                  :class="nodeCardTone(node)"
                  :title="`${nodeCardTitle(node, group)}：${nodeStatusSummary(node)}${node.last_error ? `；${node.last_error}` : ''}`"
                  @click="openNode(node, group.aliases)"
                >
                  <span
                    class="qp-node-card-drag-handle"
                    :class="{ 'is-enabled': canReorder(group) }"
                    :draggable="canReorder(group)"
                    aria-hidden="true"
                    @click.stop.prevent
                    @dragstart.stop="onDragStart($event, group, node.credential_id)"
                    @dragend.stop="clearDragState"
                  ><Rank /></span>
                  <span class="qp-node-card-title">
                    <span v-if="isPriorityNode(group, node)" class="qp-node-priority-flag" :title="t('requestJourneys.queuePerspective.nodePriorityTitle')"><StarFilled /></span>
                    {{ nodeCardTitle(node, group) }}
                  </span>
                  <span class="qp-node-card-dots" :title="t('requestJourneys.queuePerspective.nodeStateTitle', { circuit: node.circuit_state || t('requestJourneys.queuePerspective.unknownState'), availability: node.availability_state || t('requestJourneys.queuePerspective.unknownState'), quota: node.quota_state || t('requestJourneys.queuePerspective.unknownState'), health: node.health_status || t('requestJourneys.queuePerspective.unknownState') })">
                    <i class="qp-dot" :class="dotClass(circuitOk(node))" /><i class="qp-dot" :class="dotClass(availabilityOk(node))" /><i class="qp-dot" :class="dotClass(quotaOk(node))" /><i class="qp-dot" :class="dotClass(healthOk(node))" />
                    <span class="qp-node-rank">{{ nodePriorityLabel(group, node, nodeIndex) }}</span>
                  </span>
                  <span class="qp-node-card-meta">
                    <template v-if="windowStatsFor(group, node.credential_id)">
                      <span class="qp-stat-ok">✓{{ windowStatsFor(group, node.credential_id)!.success }}</span>
                      <span class="qp-stat-fail">✗{{ windowStatsFor(group, node.credential_id)!.failed }}</span>
                      <span class="qp-stat-window">· {{ WINDOW_MINUTES }}m</span>
                    </template>
                    <template v-else>
                      <span class="qp-stat-ok">✓—</span>
                      <span class="qp-stat-fail">✗—</span>
                      <span class="qp-stat-window">· {{ WINDOW_MINUTES }}m</span>
                    </template>
                    <template v-if="node.in_flight">{{ t('requestJourneys.queuePerspective.nodeInFlight', { count: node.in_flight }) }}</template>
                  </span>
                  <div
                    v-if="windowEntriesFor(group, node.credential_id).length"
                    class="qp-node-window"
                    aria-hidden="true"
                  >
                    <span
                      v-for="(entry, idx) in windowEntriesFor(group, node.credential_id)"
                      :key="`${entry.rid || 'e'}-${entry.ts}-${idx}`"
                      class="qp-node-window-cell"
                      :class="entry.ok ? 'ok' : 'bad'"
                    />
                  </div>
                </button>
              </div>
            </div>
            <p class="qp-model-detail-hint">{{ t('requestJourneys.nodeDetailHint') }}</p>
            <ul v-if="group.nodes.some(node => requestsForNode(node, group.aliases).length)" class="qp-model-group-requests">
              <template v-for="node in group.nodes" :key="node.credential_id">
                <li
                  v-for="request in requestsForNode(node, group.aliases)"
                  :key="request.request_id"
                  class="qp-model-group-request qp-model-group-request--clickable"
                  role="button"
                  tabindex="0"
                  :title="requestTitleTooltip(request)"
                  @click="openRequestFromQueue(request.request_id)"
                  @keydown.enter="openRequestFromQueue(request.request_id)"
                >
                  <span
                    v-if="request.request_id"
                    class="qp-rq-id"
                    :title="request.request_id"
                    @click.stop
                  >{{ shortRequestId(request.request_id) }}</span><span class="qp-rq-node">{{ nodeCardTitle(node, group) }}</span><span class="qp-rq-model">{{ requestDisplayTitle(request) }}</span><span class="qp-rq-status" :class="`qp-rq-status--${request.status}`">{{ request.status || '—' }}</span><span v-if="typeof request.latency_ms === 'number'" class="qp-rq-latency">{{ formatLatency(request.latency_ms) }}</span><span v-if="request.error_kind" class="qp-rq-err">{{ request.error_kind }}</span><span class="qp-rq-ts">{{ formatTs(request.ts) }}</span>
                </li>
              </template>
            </ul>
            <p v-else class="qp-model-detail-hint">{{ t('requestJourneys.noNodeRequests') }}</p>
          </div>
        </div>
      </div>

      <RequestProcessingTrail />
      <NodeDetailDrawer v-model="drawerVisible" :node="selectedNode" :model="selectedNodeModel" @applied="drawerVisible = true" />
    </div>
  </div>
</template>

<style scoped>
.queue-perspective {
  background: var(--kx-surface);
  border: 1px solid var(--kx-border);
  border-radius: var(--kx-radius-md, 8px);
  padding: 12px 16px;
  margin-bottom: 12px;
}
.qp-header {
  display: flex;
  align-items: center;
  gap: 8px;
  margin-bottom: 8px;
}
.qp-title {
  font-weight: 600;
  color: var(--kx-text);
}
.qp-badge {
  font-size: 12px;
  padding: 2px 8px;
  border-radius: 10px;
}
.qp-badge--ok {
  background: color-mix(in srgb, var(--kx-success) 12%, var(--kx-surface));
  color: var(--kx-success);
}
.qp-badge--warn {
  background: color-mix(in srgb, var(--kx-warning) 12%, var(--kx-surface));
  color: var(--kx-warning);
}
.qp-empty {
  padding: 16px;
  text-align: center;
}
/* r1032c：等待实时流交付的加载态——脉冲点 + 文案，动画只用 opacity。 */
.qp-empty-text--loading {
  display: inline-flex;
  align-items: center;
  gap: 8px;
}
.qp-loading-dot {
  width: 8px;
  height: 8px;
  border-radius: 50%;
  background: var(--kx-primary, var(--kx-accent, currentColor));
  animation: qp-loading-pulse 1.4s ease-in-out infinite;
}
@keyframes qp-loading-pulse {
  0%, 100% { opacity: 1; }
  50% { opacity: 0.35; }
}
@media (prefers-reduced-motion: reduce) {
  .qp-loading-dot { animation: none; }
}
.qp-empty-text {
  color: var(--kx-text-secondary);
  font-size: 13px;
}
.qp-layers {
  display: flex;
  flex-direction: column;
  gap: 12px;
}

/* 紧凑指标条：调度链路 + 节点健康度合并为一行 */
.qp-stats {
  display: flex;
  align-items: center;
  flex-wrap: wrap;
  gap: 4px 16px;
  padding: 8px 12px;
  background: var(--bg-subtle);
  border-radius: var(--kx-radius-sm, 6px);
}
.qp-stat {
  display: inline-flex;
  align-items: baseline;
  gap: 4px;
  min-width: 0;
}
.qp-stat-label {
  font-size: 11px;
  color: var(--kx-text-secondary);
  white-space: nowrap;
}
.qp-stat-value {
  font-size: 12px;
  font-weight: 600;
  color: var(--kx-text);
  font-variant-numeric: tabular-nums;
  overflow-wrap: anywhere;
}
.qp-stat-degraded {
  font-style: normal;
  font-size: 11px;
  padding: 1px 4px;
  border-radius: 10px;
  background: color-mix(in srgb, var(--kx-warning) 14%, var(--kx-surface));
  color: var(--kx-warning);
}

.qp-idle {
  color: var(--kx-text-secondary);
  font-size: 13px;
  padding: 8px 12px;
  background: color-mix(in srgb, var(--kx-success) 12%, var(--kx-surface));
  border-radius: var(--kx-radius-sm, 6px);
}

/* 队列深度折叠分区 */
.qp-depth-toggle {
  all: unset;
  display: flex;
  justify-content: space-between;
  align-items: center;
  gap: 8px;
  margin-bottom: 4px;
  cursor: pointer;
  box-sizing: border-box;
  width: 100%;
}
.qp-depth-toggle:focus-visible {
  outline: 2px solid var(--kx-primary);
  outline-offset: 2px;
}
.qp-depth-summary {
  display: inline-flex;
  align-items: baseline;
  gap: 8px;
  margin-left: auto;
}
.qp-depth-body {
  display: flex;
  flex-direction: column;
  gap: 2px;
  padding-top: 4px;
}
.qp-row-label--total {
  font-weight: 600;
  color: var(--kx-text);
}
.qp-layer-header {
  display: flex;
  justify-content: space-between;
  align-items: center;
  margin-bottom: 4px;
}
.qp-layer-name {
  font-size: 13px;
  font-weight: 500;
  color: var(--kx-text);
}
.qp-layer-count {
  font-size: 12px;
  color: var(--kx-text-secondary);
}
.qp-layer-depth {
  font-size: 14px;
  font-weight: 600;
  color: var(--kx-text);
}
.qp-depth--high {
  color: var(--kx-danger);
}
.qp-bar {
  height: 6px;
  background: var(--bg-subtle);
  border-radius: 3px;
  overflow: hidden;
}
.qp-bar--sm {
  height: 4px;
  flex: 1;
}
.qp-bar-fill {
  height: 100%;
  transform-origin: left;
  transition: transform 0.3s var(--kx-motion-ease-out);
}
.qp-bar-fill--total { background: var(--kx-primary); }
.qp-bar-fill--model { background: var(--kx-success); }
.qp-bar-fill--cred { background: var(--kx-warning); }
.qp-row {
  display: flex;
  align-items: center;
  gap: 8px;
  padding: 2px 0;
}
.qp-row-label {
  font-size: 12px;
  color: var(--kx-text-secondary);
  min-width: 120px;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
.qp-row-depth {
  font-size: 12px;
  font-weight: 600;
  color: var(--kx-text);
  min-width: 24px;
  text-align: right;
}

/* ── OBS-UI：按模型分组的可用节点（2026-08-17） ────────────────────────── */
.qp-layer--model-groups {
  /* 用主题已有的 surface-soft 别名（color-mix 微透明）做柔和下层；无主题覆盖时
     退到 --kx-bg 让区块与上层 --kx-surface 形成微弱对比。 */
  background: var(--surface-soft, var(--kx-bg, var(--kx-surface)));
  border-radius: var(--kx-radius-sm, 6px);
  padding: 8px 8px;
}
.qp-model-group {
  border-top: 1px solid var(--kx-border);
  padding: 4px 0;
}
/* 2026-10-03：筛选的模型有节点但被「特色/近 3 天热门」范围挡掉时的解释行。
   用弱提示而非报错——这不是故障，是显示范围，如实说明即可。 */
.qp-scope-miss {
  margin: 4px 0 2px;
  font-size: 12px;
  line-height: 1.5;
  color: var(--kx-text-muted, var(--kx-text-subtle, currentColor));
}
.qp-model-group:first-child {
  border-top: none;
}
.qp-model-group-toggle {
  all: unset;
  display: inline-flex;
  align-items: center;
  gap: 8px;
  cursor: pointer;
  padding: 4px 0;
  color: var(--kx-text);
}
.qp-model-compact { display:flex; align-items:center; gap:8px; flex-wrap:nowrap; padding:8px 8px; min-width:0; }
.qp-model-compact > .model-io-strips { flex: 1 1 auto; }
.qp-model-tag { font-size:11px; padding:2px 4px; border-radius:999px; color:var(--kx-accent); background:color-mix(in srgb, var(--kx-accent) 12%, transparent); }
.qp-model-tag--hot { color:var(--kx-warning); background:color-mix(in srgb, var(--kx-warning) 12%, transparent); }
.qp-model-nodes { display:flex; gap:4px; flex-wrap:wrap; flex:1 1 100%; padding-left:16px; }
.qp-node-card-wrap { border-radius:6px; transition: background 120ms var(--kx-motion-ease-out), outline-color 120ms var(--kx-motion-ease-out), width 160ms var(--kx-motion-ease-out); outline: 2px dashed transparent; outline-offset: 1px; flex: 0 0 auto; }
.qp-node-card-wrap.is-drag-over { background: color-mix(in srgb, var(--kx-accent) 14%, transparent); outline-color: var(--kx-accent); }
.qp-node-card { display:grid; gap:4px; text-align:left; width:100%; box-sizing:border-box; padding:8px 8px; border:1px solid var(--kx-border); border-radius:6px; background:var(--kx-surface); cursor:pointer; color:var(--kx-text); position:relative; }
.qp-node-rank { margin-left:4px; font-size:11px; color:var(--kx-muted); font-variant-numeric: tabular-nums; }
.qp-node-card-meta { display:flex; flex-wrap:wrap; gap:4px; align-items:baseline; font-size:11px; color:var(--kx-muted); overflow:hidden; }
.qp-stat-ok { color: var(--kx-success); font-variant-numeric: tabular-nums; }
.qp-stat-fail { color: var(--kx-danger); font-variant-numeric: tabular-nums; }
.qp-stat-window { color: var(--kx-muted); }
.qp-node-card:hover { border-color:var(--kx-accent); }
.qp-node-card-drag-handle { position:absolute; top:3px; right:5px; font-size:10px; color:var(--kx-text-secondary); opacity:.45; line-height:1; user-select:none; cursor:default; }
.qp-node-card-drag-handle.is-enabled { opacity:.85; cursor:grab; }
.qp-node-card-drag-handle.is-enabled:active { cursor:grabbing; }
.qp-node-window { display:flex; align-items:stretch; height:8px; gap:1px; overflow:hidden; margin-top:2px; }
.qp-node-window-cell { flex:0 0 3px; width:3px; min-width:2px; border-radius:1px; background:var(--kx-danger); }
.qp-node-window-cell.ok { background:var(--kx-success); }
.qp-node-window-cell.bad { background:var(--kx-danger); }
.qp-node-card-title { font-size:12px; font-weight:600; overflow:hidden; text-overflow:ellipsis; white-space:nowrap; padding-right:12px; display:inline-flex; align-items:center; gap:4px; max-width:100%; }
.qp-node-priority-flag { color:var(--kx-warning); font-size:11px; line-height:1; flex:0 0 auto; }
.qp-node-card-dots { display:inline-flex; gap:4px; align-items:center; }
.qp-dot { width:7px; height:7px; border-radius:50%; background:var(--kx-text-secondary); opacity:.5; }
.qp-dot--ok { background:var(--kx-success); opacity:1; }
.qp-dot--bad { background:var(--kx-danger); opacity:1; }
.qp-dot--unknown { background:var(--kx-text-secondary); opacity:.4; }
.qp-node-card--ok { border-color: var(--kx-success); }
.qp-node-card--warn { border-color: var(--kx-warning); }
.qp-node-card--danger { border-color: var(--kx-danger); }
.qp-node-card--disabled { border-color: var(--kx-text-secondary); opacity:.72; }
.qp-retry { margin-left:auto; border:0; background:transparent; color:var(--kx-text-secondary); cursor:pointer; font-size:11px; }
.qp-model-scope-state,.qp-model-detail-hint { color:var(--kx-text-secondary); font-size:11px; padding:8px 8px; margin:0; }
.qp-model-scope-state--error { color:var(--kx-danger); }
.qp-model-group-toggle:focus-visible {
  outline: 2px solid var(--kx-primary);
  outline-offset: 2px;
}
.qp-model-group-caret {
  display: inline-block;
  width: 12px;
  font-size: 12px;
  color: var(--kx-muted, var(--kx-text));
  transition: transform 120ms var(--kx-motion-ease-out);
}
.qp-model-group-caret--open {
  transform: rotate(90deg);
}
.qp-model-group-name {
  font-weight: 600;
  font-size: 13px;
  color: var(--kx-text);
}
.qp-model-group-counts {
  display: inline-flex;
  gap: 4px;
  margin-left: auto;
}
.qp-pill {
  display: inline-block;
  font-size: 11px;
  padding: 1px 8px;
  border-radius: 10px;
  /* 用 --kx-bg 比 surface 略深，做出"凹陷 pill" 视觉；无主题时退到
     --kx-surface 保持可见性。 */
  background: var(--kx-bg, var(--kx-surface));
  border: 1px solid var(--kx-border);
  color: var(--kx-muted, var(--kx-text));
}
.qp-pill--active {
  color: var(--kx-primary);
  border-color: var(--kx-primary);
}
.qp-model-group-body {
  padding: 4px 0 4px 16px;
  display: flex;
  flex-direction: column;
  gap: 8px;
}
.qp-model-group-node {
  border: 1px solid var(--kx-border);
  border-radius: var(--kx-radius-sm, 6px);
  padding: 4px 8px;
  background: var(--kx-surface);
  display: flex;
  flex-direction: column;
  gap: 4px;
}
.qp-model-group-node-meta {
  display: flex;
  flex-wrap: wrap;
  gap: 8px;
  font-size: 12px;
  color: var(--kx-muted, var(--kx-text));
}
.qp-status-text {
  color: var(--kx-text);
  font-weight: 500;
}
.qp-meta-text--err {
  color: var(--kx-danger);
}
.qp-model-group-requests {
  list-style: none;
  margin: 4px 0 0;
  padding: 0;
  display: flex;
  flex-direction: column;
  gap: 2px;
}
.qp-model-group-request {
  display: flex;
  flex-wrap: wrap;
  gap: 8px;
  font-size: 12px;
  padding: 2px 4px;
  border-top: 1px dashed var(--kx-border);
  color: var(--kx-text);
}
.qp-model-group-request--clickable {
  cursor: pointer;
  border-radius: 4px;
  margin: 0 -4px;
}
.qp-model-group-request--clickable:hover {
  background: color-mix(in srgb, var(--kx-primary) 8%, transparent);
}
.qp-model-group-request:first-child {
  border-top: none;
}
.qp-rq-id {
  font-family: ui-monospace, SFMono-Regular, Menlo, monospace;
  font-size: 11px;
  color: var(--kx-text-secondary, var(--kx-muted, var(--kx-text)));
  background: var(--kx-bg, var(--kx-surface));
  border: 1px solid var(--kx-border);
  border-radius: 4px;
  padding: 0 4px;
  white-space: nowrap;
  max-width: 150px;
  overflow: hidden;
  text-overflow: ellipsis;
}
.qp-rq-model {
  font-weight: 500;
  min-width: 120px;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
.qp-rq-status {
  font-size: 11px;
  padding: 0 4px;
  border-radius: 6px;
  background: var(--kx-bg, var(--kx-surface));
  color: var(--kx-muted, var(--kx-text));
  border: 1px solid var(--kx-border);
}
.qp-rq-status--success {
  color: var(--kx-success);
  border-color: var(--kx-success);
}
.qp-rq-status--failure {
  color: var(--kx-danger);
  border-color: var(--kx-danger);
}
.qp-rq-status--in_progress {
  color: var(--kx-primary);
  border-color: var(--kx-primary);
}
.qp-rq-status--rate_limited {
  color: var(--kx-warning);
  border-color: var(--kx-warning);
}
.qp-rq-latency {
  color: var(--kx-muted, var(--kx-text));
}
.qp-rq-err {
  color: var(--kx-danger);
}
.qp-rq-ts {
  margin-left: auto;
  color: var(--kx-muted, var(--kx-text));
  font-variant-numeric: tabular-nums;
}

/* ── FE-A5 (2026-08-19): 状态过滤多选框 + 拖拽样式 ──────────────────────── */
.qp-status-filters {
  display: flex;
  align-items: center;
  flex-wrap: wrap;
  gap: 8px 8px;
  padding: 4px 4px 8px;
  border-bottom: 1px dashed var(--kx-border);
  margin-bottom: 4px;
}
.qp-status-filter {
  display: inline-flex;
  align-items: center;
  gap: 4px;
  font-size: 12px;
  padding: 3px 8px;
  border-radius: 999px;
  border: 1px solid var(--kx-border);
  background: var(--kx-surface);
  color: var(--kx-text-secondary);
  cursor: pointer;
  user-select: none;
  transition: border-color 120ms var(--kx-motion-ease-out), color 120ms var(--kx-motion-ease-out), background 120ms var(--kx-motion-ease-out);
}
.qp-status-filter:hover { border-color: var(--kx-accent); color: var(--kx-text); }
.qp-status-filter.is-active { color: var(--kx-text); border-color: color-mix(in srgb, var(--kx-accent) 50%, var(--kx-border)); background: color-mix(in srgb, var(--kx-accent) 8%, var(--kx-surface)); }
.qp-status-filter input { display: none; }
.qp-status-filter-dot {
  width: 8px;
  height: 8px;
  border-radius: 50%;
  display: inline-block;
  background: var(--kx-text-secondary);
  opacity: .5;
}
.qp-status-filter-dot.qp-dot--ok { background: var(--kx-success); opacity: 1; }
.qp-status-filter-dot.qp-dot--bad { background: var(--kx-danger); opacity: 1; }
.qp-status-filter-dot--muted { background: var(--kx-text-secondary); opacity: .8; }
.qp-status-filter-error {
  margin-left: 4px;
  font-size: 11px;
  color: var(--kx-danger);
}
.qp-pill--hint {
  border-style: dashed;
  color: var(--kx-muted, var(--kx-text-secondary));
  cursor: help;
}

/* 模型标题右侧请求图标：默认折叠时也能一眼看到模型在跑流量。
   三层条形 = 模拟请求纸面，"active" 状态下加深以提示有在途请求。 */
.qp-model-rq-icon {
  display: inline-flex;
  align-items: center;
  gap: 3px;
  padding: 1px 4px;
  border-radius: 999px;
  font-size: 10px;
  color: var(--kx-muted, var(--kx-text-secondary));
  background: var(--kx-bg, var(--kx-surface));
  border: 1px solid var(--kx-border);
  font-variant-numeric: tabular-nums;
  line-height: 1;
}
.qp-model-rq-icon svg { display: block; }
.qp-model-rq-icon--active {
  color: var(--kx-primary);
  border-color: color-mix(in srgb, var(--kx-primary) 40%, var(--kx-border));
  background: color-mix(in srgb, var(--kx-primary) 8%, var(--kx-surface));
}
.qp-model-rq-count { font-weight: 600; }

/* ── 2026-10-27 第 17 增量（AI 痕迹门 V3）：图标尺寸 ──
   element-plus 图标是裸 <svg viewBox="0 0 1024 1024">，**不带 width/height**
   ⇒ 浏览器按包含块宽度渲染（会撑爆布局）⇒ 必须显式定尺寸。
   尺寸沿用原字形的 font-size 观感（字形墨迹 ≈ 0.7em）。 */
.qp-model-group-caret > svg { width: 11px; height: 11px; transition: transform 120ms var(--kx-motion-ease-out); }
.qp-node-card-drag-handle > svg { width: 10px; height: 10px; }
.qp-node-priority-flag > svg { width: 10px; height: 10px; }

/* 2026-10-27 第 26 增量：空间移动的 reduced-motion 路径（impeccable animate.md:77）。
   颜色 / 透明度反馈保留（那是「有意义的状态变化」），只把**空间移动**停下来。 */
@media (prefers-reduced-motion: reduce) {
  .qp-bar-fill { transition: none; }
  .qp-model-group-caret { transition: none; }
  .qp-model-group-caret > svg { transition: none; }
}
</style>
