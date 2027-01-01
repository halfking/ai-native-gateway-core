<script setup lang="ts">
// McpGatewayView.vue — 「MCP 接入与管理」菜单入口（/admin/mcp）。
//
// 页签：
//   · 接入   —— 数据面 / RFC 9728 元数据 / 客户端配置片段 / 凭证 / 服务目录
//   · 管理   —— 健康概览 / 适配器 / 工具 / 智能体 / 技能 / 审批 / registry 联邦
//   · 审计分析 —— 审计事件与统计 / 多维分析报告与风险项
//
// 所有请求走同源管理员会话代理 /api/admin/mcp/*（super_admin 闸门 +
// 服务端注入 MCP 管理令牌）；浏览器不持有 MCP_GATEWAY_ADMIN_TOKEN。

import { computed, onMounted, reactive, ref } from 'vue'
import { useRouter } from 'vue-router'
import { useI18n } from 'vue-i18n'
import McpUpstreams from '../components/McpUpstreams.vue'
import { isSuperAdmin } from '../store'
import { ApiError } from '../api/_core'
import { surfaceError } from '../i18n/errorSurface'
import {
  getMcpHealth,
  getMcpCatalog,
  getMcpKeys,
  createMcpKey,
  revokeMcpKey,
  rotateMcpKey,
  getMcpAdapters,
  getMcpAdapter,
  upstreamApi,
  createMcpAdapter,
  updateMcpAdapter,
  deleteMcpAdapter,
  healthCheckMcpAdapter,
  getMcpTools,
  createMcpTool,
  updateMcpTool,
  deleteMcpTool,
  getMcpAgents,
  createMcpAgent,
  deleteMcpAgent,
  getMcpSkills,
  createMcpSkill,
  deleteMcpSkill,
  getMcpApprovals,
  decideMcpApproval,
  getMcpAudit,
  getMcpAnalysis,
  getMcpRegistryStatus,
  getMcpRegistryServers,
  exportMcpAudit,
  type McpAdapter,
  type McpTool,
  type McpKey,
  type McpKeySecret,
  type McpAgent,
  type McpSkill,
  type McpApproval,
  type McpHealth,
  type McpCatalogService,
  type McpAuditEvent,
  type McpAuditFilter,
  type McpAuditStats,
  type McpAnalysisReport,
  type McpRegistryStatus,
} from '../api/mcp'

const { t } = useI18n()
const router = useRouter()

const activeTab = ref<'access' | 'manage' | 'upstream' | 'analytics'>('access')
const upstreamPanel = ref<InstanceType<typeof McpUpstreams>>()
const loading = ref(false)
const actionMsg = ref('')
const actionErr = ref('')

function notifyOk(key: string) {
  actionErr.value = ''
  actionMsg.value = t(key)
}

function notifyErr(err: unknown, key: string) {
  actionMsg.value = ''
  actionErr.value = surfaceError(err, { key })
}

function fmtTime(s?: string): string {
  if (!s) return '—'
  return s.replace('T', ' ').replace(/\.\d+Z$/, '').replace('Z', '')
}

function fmtPercent(v?: number): string {
  if (typeof v !== 'number' || Number.isNaN(v)) return '—'
  return `${(v * 100).toFixed(1)}%`
}

function fmtUptime(sec?: number): string {
  const n = Math.max(0, Math.floor(sec || 0))
  const h = Math.floor(n / 3600)
  const m = Math.floor((n % 3600) / 60)
  const s = n % 60
  return h > 0 ? `${h}h ${m}m` : m > 0 ? `${m}m ${s}s` : `${s}s`
}

// ── 接入：端点与客户端配置 ───────────────────────────────────────────────

const origin = computed(() => (typeof window !== 'undefined' ? window.location.origin : ''))
const dataPlaneUrl = computed(() => `${origin.value}/mcp`)
const metadataUrl = computed(() => `${origin.value}/.well-known/oauth-protected-resource`)

const clientConfig = computed(() =>
  JSON.stringify(
    {
      mcpServers: {
        'llm-gateway': {
          type: 'http',
          url: dataPlaneUrl.value,
          headers: { Authorization: 'Bearer <MCP_ACCESS_KEY>' },
        },
      },
    },
    null,
    2,
  ),
)

async function copyText(text: string, okKey: string) {
  try {
    if (typeof navigator !== 'undefined' && navigator.clipboard) {
      await navigator.clipboard.writeText(text)
    }
    notifyOk(okKey)
  } catch (err) {
    notifyErr(err, 'mcpGateway.errors.actionFailed')
  }
}

// ── 服务目录 ────────────────────────────────────────────────────────────

const services = ref<McpCatalogService[]>([])
const catalogFailed = ref(false)

async function loadCatalog() {
  try {
    const res = await getMcpCatalog()
    services.value = res.services || []
    catalogFailed.value = false
  } catch {
    catalogFailed.value = true
  }
}

// ── 凭证（本地 MCP 账本） ────────────────────────────────────────────────

const keys = ref<McpKey[]>([])
const keysSharedMode = ref(false)
const keysFailed = ref(false)
const showKeyDialog = ref(false)
const keyForm = reactive({
  name: '',
  scopes: ['mcp.read', 'mcp.execute'] as string[],
  agent_id: '',
  expires_at: '',
  allowedTools: '',
  deniedTools: '',
  allowedAdapters: '',
  toolAllowEnforce: false,
})
const scopeOptions = [
  'mcp.read',
  'mcp.execute',
  'mcp.register',
  'mcp.manage',
  'mcp.analyze',
  'mcp.topology',
  'mcp.admin',
]
const issuedSecret = ref<McpKeySecret | null>(null)

async function loadKeys() {
  try {
    const res = await getMcpKeys()
    keys.value = res.keys || []
    keysSharedMode.value = false
    keysFailed.value = false
  } catch (err) {
    if (err instanceof ApiError && err.status === 409) {
      keysSharedMode.value = true
      keysFailed.value = false
      keys.value = []
      return
    }
    keysFailed.value = true
  }
}

function parseList(raw: string): string[] {
  const seen = new Set<string>()
  for (const part of raw.split(/[\n,]/)) {
    const item = part.trim()
    if (item) seen.add(item)
  }
  return [...seen]
}

function toRfc3339(local: string): string | undefined {
  const raw = local.trim()
  if (!raw) return undefined
  const parsed = new Date(raw)
  return Number.isNaN(parsed.getTime()) ? undefined : parsed.toISOString()
}

function openKeyDialog() {
  keyForm.name = ''
  keyForm.scopes = ['mcp.read', 'mcp.execute']
  keyForm.agent_id = ''
  keyForm.expires_at = ''
  keyForm.allowedTools = ''
  keyForm.deniedTools = ''
  keyForm.allowedAdapters = ''
  keyForm.toolAllowEnforce = false
  showKeyDialog.value = true
}

function keyAclSummary(k: McpKey): string {
  const parts: string[] = []
  if (k.agent_id) parts.push(`${t('mcpGateway.keys.agentId')}: ${k.agent_id}`)
  if (k.allowed_tools?.length) parts.push(`${t('mcpGateway.keys.allowedTools')}: ${k.allowed_tools.join(', ')}`)
  if (k.denied_tools?.length) parts.push(`${t('mcpGateway.keys.deniedTools')}: ${k.denied_tools.join(', ')}`)
  if (k.allowed_adapters?.length) parts.push(`${t('mcpGateway.keys.allowedAdapters')}: ${k.allowed_adapters.join(', ')}`)
  if (k.tool_allow_enforce) parts.push(t('mcpGateway.keys.toolAllowEnforce'))
  return parts.join(' · ')
}

async function submitKey() {
  try {
    const allowedTools = parseList(keyForm.allowedTools)
    const deniedTools = parseList(keyForm.deniedTools)
    const allowedAdapters = parseList(keyForm.allowedAdapters)
    const agentId = keyForm.agent_id.trim()
    const expiresAt = toRfc3339(keyForm.expires_at)
    const res = await createMcpKey({
      name: keyForm.name || undefined,
      scopes: keyForm.scopes,
      agent_id: agentId || undefined,
      allowed_tools: allowedTools.length ? allowedTools : undefined,
      denied_tools: deniedTools.length ? deniedTools : undefined,
      allowed_adapters: allowedAdapters.length ? allowedAdapters : undefined,
      tool_allow_enforce: keyForm.toolAllowEnforce || undefined,
      expires_at: expiresAt,
    })
    issuedSecret.value = res
    showKeyDialog.value = false
    notifyOk('mcpGateway.keys.createdOk')
    await loadKeys()
  } catch (err) {
    notifyErr(err, 'mcpGateway.errors.saveFailed')
  }
}

async function revokeKey(k: McpKey) {
  if (!window.confirm(t('mcpGateway.keys.revokeConfirm'))) return
  try {
    await revokeMcpKey(k.id)
    notifyOk('mcpGateway.keys.revokedOk')
    await loadKeys()
  } catch (err) {
    notifyErr(err, 'mcpGateway.errors.actionFailed')
  }
}

async function rotateKey(k: McpKey) {
  if (!window.confirm(t('mcpGateway.keys.rotateConfirm'))) return
  try {
    const res = await rotateMcpKey(k.id)
    issuedSecret.value = res
    notifyOk('mcpGateway.keys.rotatedOk')
    await loadKeys()
  } catch (err) {
    notifyErr(err, 'mcpGateway.errors.actionFailed')
  }
}

// ── 健康与适配器 ─────────────────────────────────────────────────────────

const health = ref<McpHealth | null>(null)
const healthFailed = ref(false)

async function loadHealth() {
  try {
    health.value = await getMcpHealth()
    healthFailed.value = false
  } catch {
    healthFailed.value = true
    health.value = null
  }
}

const adapters = ref<McpAdapter[]>([])
const adaptersFailed = ref(false)
const probingAdapter = ref<string | null>(null)
const lastProbe = ref<{ name: string; ok: boolean; detail: string } | null>(null)
const adapterDetail = ref<McpAdapter | null>(null)
const adapterDetailLoading = ref(false)
const adapterDetailFailed = ref(false)
const showAdapterDialog = ref(false)
const editingAdapter = ref<string | null>(null)
const adapterForm = reactive({
  name: '',
  endpoint: '',
  display_name: '',
  description: '',
  capability: '',
  visibility: 'public',
  auth_mode: 'none',
  auth_secret: '',
  enabled: true,
  timeout_ms: 0,
  max_concurrent: 0,
  rate_limit_per_min: 0,
})

const managedNames = ref<Set<string> | null>(null)
async function loadAdapters() {
  try {
    const [res, connections] = await Promise.all([getMcpAdapters(), upstreamApi('connections').list().catch(() => null)])
    managedNames.value = connections && new Set(connections.filter(c => c.managed).map(c => c.name!))
    adapters.value = res.adapters || []
    adaptersFailed.value = false
  } catch {
    adaptersFailed.value = true
  }
}

function openAdapterCreate() {
  editingAdapter.value = null
  Object.assign(adapterForm, {
    name: '',
    endpoint: '',
    display_name: '',
    description: '',
    capability: '',
    visibility: 'public',
    auth_mode: 'none',
    auth_secret: '',
    enabled: true,
    timeout_ms: 0,
    max_concurrent: 0,
    rate_limit_per_min: 0,
  })
  showAdapterDialog.value = true
}

function openAdapterEdit(a: McpAdapter) {
  editingAdapter.value = a.name
  Object.assign(adapterForm, {
    name: a.name,
    endpoint: a.endpoint || '',
    display_name: a.display_name || '',
    description: a.description || '',
    capability: a.capability || '',
    visibility: a.visibility || 'public',
    auth_mode: a.auth_mode || 'none',
    auth_secret: '',
    enabled: a.enabled !== false,
    timeout_ms: a.timeout_ms || 0,
    max_concurrent: a.max_concurrent || 0,
    rate_limit_per_min: a.rate_limit_per_min || 0,
  })
  showAdapterDialog.value = true
}

async function submitAdapter() {
  const existing = editingAdapter.value ? adapters.value.find((a) => a.name === editingAdapter.value) : undefined
  const payload: McpAdapter = {
    ...(existing || {}),
    name: adapterForm.name.trim(),
    endpoint: adapterForm.endpoint.trim(),
    display_name: adapterForm.display_name,
    description: adapterForm.description,
    capability: adapterForm.capability,
    visibility: adapterForm.visibility,
    auth_mode: adapterForm.auth_mode,
    enabled: adapterForm.enabled,
  }
  if (adapterForm.auth_secret) payload.auth_secret = adapterForm.auth_secret
  if (adapterForm.timeout_ms > 0) payload.timeout_ms = Math.trunc(adapterForm.timeout_ms)
  else delete (payload as any).timeout_ms
  if (adapterForm.max_concurrent > 0) payload.max_concurrent = Math.trunc(adapterForm.max_concurrent)
  else delete (payload as any).max_concurrent
  if (adapterForm.rate_limit_per_min > 0) payload.rate_limit_per_min = Math.trunc(adapterForm.rate_limit_per_min)
  else delete (payload as any).rate_limit_per_min
  try {
    if (editingAdapter.value) await updateMcpAdapter(editingAdapter.value, payload)
    else await createMcpAdapter(payload)
    showAdapterDialog.value = false
    notifyOk('mcpGateway.manage.adapterSaved')
    await Promise.all([loadAdapters(), loadHealth()])
  } catch (err) {
    notifyErr(err, 'mcpGateway.errors.saveFailed')
  }
}

async function removeAdapter(a: McpAdapter) {
  if (!window.confirm(t('mcpGateway.manage.adapterDeleteConfirm'))) return
  try {
    await deleteMcpAdapter(a.name)
    notifyOk('mcpGateway.manage.adapterDeleted')
    await Promise.all([loadAdapters(), loadHealth()])
  } catch (err) {
    notifyErr(err, 'mcpGateway.errors.deleteFailed')
  }
}


async function probeAdapter(a: McpAdapter) {
  if (probingAdapter.value) return
  probingAdapter.value = a.name
  lastProbe.value = null
  try {
    const res = await healthCheckMcpAdapter(a.name)
    const detail = res.ok
      ? t('mcpGateway.manage.adapterProbeOk', { ms: res.latency_ms, code: res.status_code ?? '-' })
      : t('mcpGateway.manage.adapterProbeFail', {
          error: res.error || t('mcpGateway.errors.actionFailed'),
          ms: res.latency_ms,
        })
    lastProbe.value = { name: a.name, ok: !!res.ok, detail }
    if (res.ok) notifyOk('mcpGateway.manage.adapterProbeDone')
    else notifyErr(new Error(res.error || 'probe failed'), 'mcpGateway.manage.adapterProbeDone')
    await loadHealth()
  } catch (err) {
    notifyErr(err, 'mcpGateway.errors.actionFailed')
  } finally {
    probingAdapter.value = null
  }
}

async function openAdapterDetail(a: McpAdapter) {
  adapterDetail.value = a
  adapterDetailLoading.value = true
  adapterDetailFailed.value = false
  try {
    adapterDetail.value = await getMcpAdapter(a.name)
  } catch {
    adapterDetailFailed.value = true
  } finally {
    adapterDetailLoading.value = false
  }
}

// ── 工具 ────────────────────────────────────────────────────────────────

const tools = ref<McpTool[]>([])
const toolsFailed = ref(false)
const showToolDialog = ref(false)
const editingTool = ref<string | null>(null)
const toolForm = reactive({
  name: '',
  adapter: '',
  description: '',
  input_schema: '{}',
  visibility: 'public',
  sensitivity: 'read',
  class: 'read',
  require_approval: false,
  enabled: true,
  rate_limit_per_min: 0,
})

async function loadTools() {
  try {
    const res = await getMcpTools()
    tools.value = res.tools || []
    toolsFailed.value = false
  } catch {
    toolsFailed.value = true
  }
}

function openToolCreate() {
  editingTool.value = null
  Object.assign(toolForm, {
    name: '',
    adapter: adapters.value[0]?.name || '',
    description: '',
    input_schema: '{}',
    visibility: 'public',
    sensitivity: 'read',
    class: 'read',
    require_approval: false,
    enabled: true,
    rate_limit_per_min: 0,
  })
  showToolDialog.value = true
}

function openToolEdit(tool: McpTool) {
  editingTool.value = tool.name
  Object.assign(toolForm, {
    name: tool.name,
    adapter: tool.adapter,
    description: tool.description || '',
    input_schema: JSON.stringify(tool.input_schema ?? {}, null, 2),
    visibility: tool.visibility || 'public',
    sensitivity: tool.sensitivity || 'read',
    class: tool.class || 'read',
    require_approval: !!tool.require_approval,
    enabled: tool.enabled !== false,
    rate_limit_per_min: tool.rate_limit_per_min || 0,
  })
  showToolDialog.value = true
}

async function submitTool() {
  let parsedSchema: unknown = {}
  try {
    parsedSchema = toolForm.input_schema.trim() ? JSON.parse(toolForm.input_schema) : {}
  } catch {
    notifyErr(new Error('invalid json'), 'mcpGateway.errors.invalidJson')
    return
  }
  const existing = editingTool.value ? tools.value.find((x) => x.name === editingTool.value) : undefined
  const payload: McpTool = {
    ...(existing || {}),
    name: toolForm.name.trim(),
    adapter: toolForm.adapter.trim(),
    description: toolForm.description,
    input_schema: parsedSchema,
    visibility: toolForm.visibility,
    sensitivity: toolForm.sensitivity,
    class: toolForm.class,
    require_approval: toolForm.require_approval,
    enabled: toolForm.enabled,
  }
  try {
    if (!(toolForm.rate_limit_per_min > 0)) delete (payload as any).rate_limit_per_min
    else payload.rate_limit_per_min = Math.trunc(toolForm.rate_limit_per_min)
    if (editingTool.value) await updateMcpTool(editingTool.value, payload)
    else await createMcpTool(payload)
    showToolDialog.value = false
    notifyOk('mcpGateway.manage.toolSaved')
    await Promise.all([loadTools(), loadCatalog()])
  } catch (err) {
    notifyErr(err, 'mcpGateway.errors.saveFailed')
  }
}

async function removeTool(tool: McpTool) {
  if (!window.confirm(t('mcpGateway.manage.toolDeleteConfirm'))) return
  try {
    await deleteMcpTool(tool.name)
    notifyOk('mcpGateway.manage.toolDeleted')
    await Promise.all([loadTools(), loadCatalog()])
  } catch (err) {
    notifyErr(err, 'mcpGateway.errors.deleteFailed')
  }
}

// ── 智能体 / 技能 ────────────────────────────────────────────────────────

const agents = ref<McpAgent[]>([])
const newAgentName = ref('')

async function loadAgents() {
  try {
    const res = await getMcpAgents()
    agents.value = res.agents || []
  } catch {
    agents.value = []
  }
}

async function addAgent() {
  const name = newAgentName.value.trim()
  if (!name) return
  try {
    await createMcpAgent({ name })
    newAgentName.value = ''
    notifyOk('mcpGateway.manage.agentCreated')
    await loadAgents()
  } catch (err) {
    notifyErr(err, 'mcpGateway.errors.saveFailed')
  }
}

async function removeAgent(a: McpAgent) {
  if (!window.confirm(t('mcpGateway.manage.agentDeleteConfirm'))) return
  try {
    await deleteMcpAgent(a.id)
    notifyOk('mcpGateway.manage.agentDeleted')
    await loadAgents()
  } catch (err) {
    notifyErr(err, 'mcpGateway.errors.deleteFailed')
  }
}

const skills = ref<McpSkill[]>([])
const newSkillName = ref('')

async function loadSkills() {
  try {
    const res = await getMcpSkills()
    skills.value = res.skills || []
  } catch {
    skills.value = []
  }
}

async function addSkill() {
  const name = newSkillName.value.trim()
  if (!name) return
  try {
    await createMcpSkill({ name })
    newSkillName.value = ''
    notifyOk('mcpGateway.manage.skillCreated')
    await loadSkills()
  } catch (err) {
    notifyErr(err, 'mcpGateway.errors.saveFailed')
  }
}

async function removeSkill(s: McpSkill) {
  if (!window.confirm(t('mcpGateway.manage.skillDeleteConfirm'))) return
  try {
    await deleteMcpSkill(s.id)
    notifyOk('mcpGateway.manage.skillDeleted')
    await loadSkills()
  } catch (err) {
    notifyErr(err, 'mcpGateway.errors.deleteFailed')
  }
}

// ── 审批 ────────────────────────────────────────────────────────────────

const approvals = ref<McpApproval[]>([])

async function loadApprovals() {
  try {
    const res = await getMcpApprovals()
    approvals.value = res.approvals || []
  } catch {
    approvals.value = []
  }
}

async function decideApproval(a: McpApproval, decision: 'approved' | 'rejected') {
  try {
    await decideMcpApproval(a.id, decision)
    notifyOk('mcpGateway.manage.approvalDecided')
    await loadApprovals()
  } catch (err) {
    notifyErr(err, 'mcpGateway.errors.actionFailed')
  }
}

// ── registry 联邦 ────────────────────────────────────────────────────────

const registry = ref<McpRegistryStatus | null>(null)
const registryServers = ref<NonNullable<McpRegistryStatus['entries']>>([])

async function loadRegistry() {
  try {
    const [status, servers] = await Promise.all([
      getMcpRegistryStatus(),
      getMcpRegistryServers().catch(() => null),
    ])
    registry.value = status
    registryServers.value = servers?.servers || []
  } catch {
    registry.value = null
    registryServers.value = []
  }
}

const registryEntries = computed(() =>
  registry.value?.entries?.length ? registry.value.entries : registryServers.value,
)
const registryTotal = computed(() =>
  registry.value?.snapshot_count ?? registry.value?.entries?.length ?? registryServers.value.length,
)

// ── 审计 / 分析 ──────────────────────────────────────────────────────────

const auditEvents = ref<McpAuditEvent[]>([])
const auditStats = ref<McpAuditStats | null>(null)
const auditFailed = ref(false)
const auditError = ref('')
const auditFilter = reactive({
  limit: 100,
  outcome: '',
  kind: '',
  agent_id: '',
  user_id: '',
  org_id: '',
  department: '',
  key_id: '',
  tool: '',
  adapter: '',
  application_code: '',
  client_profile: '',
  workload_id: '',
  team: '',
  capability: '',
  work: '',
  sensitivity: '',
  since: '',
  until: '',
})
const showMoreAuditFilters = ref(false)
const exportingAudit = ref(false)
const analysis = ref<McpAnalysisReport | null>(null)
const analysisFailed = ref(false)
const selectedDimension = ref('')

const AUDIT_TEXT_FIELDS = [
  'outcome',
  'kind',
  'agent_id',
  'user_id',
  'org_id',
  'department',
  'key_id',
  'tool',
  'adapter',
  'application_code',
  'client_profile',
  'workload_id',
  'team',
  'capability',
  'work',
  'sensitivity',
] as const

function auditParams(includeLimit: boolean): McpAuditFilter {
  const params: McpAuditFilter = {}
  if (includeLimit && auditFilter.limit) params.limit = auditFilter.limit
  for (const field of AUDIT_TEXT_FIELDS) {
    const value = auditFilter[field].trim()
    if (value) params[field] = value
  }
  const since = toRfc3339(auditFilter.since)
  if (since) params.since = since
  const until = toRfc3339(auditFilter.until)
  if (until) params.until = until
  return params
}

async function loadAudit() {
  try {
    const res = await getMcpAudit(auditParams(true))
    auditEvents.value = res.events || []
    auditStats.value = res.stats || null
    auditFailed.value = false
    auditError.value = ''
  } catch (err) {
    auditFailed.value = true
    auditEvents.value = []
    auditStats.value = null
    auditError.value = surfaceError(err, { key: 'mcpGateway.errors.loadFailed' })
  }
}

async function exportAudit() {
  if (exportingAudit.value) return
  exportingAudit.value = true
  try {
    await exportMcpAudit(auditParams(false))
    notifyOk('mcpGateway.analytics.exportedOk')
  } catch (err) {
    notifyErr(err, 'mcpGateway.analytics.exportFailed')
  } finally {
    exportingAudit.value = false
  }
}

async function loadAnalysis() {
  try {
    analysis.value = await getMcpAnalysis()
    analysisFailed.value = false
    const dims = Object.keys(analysis.value?.dimensions || {})
    if (!selectedDimension.value || !dims.includes(selectedDimension.value)) {
      selectedDimension.value = dims[0] || ''
    }
  } catch {
    analysisFailed.value = true
    analysis.value = null
  }
}

const dimensionKeys = computed(() => Object.keys(analysis.value?.dimensions || {}))
const dimensionGroups = computed(() => {
  if (!analysis.value || !selectedDimension.value) return []
  return analysis.value.dimensions[selectedDimension.value] || []
})

function outcomeBadge(outcome: string): string {
  if (outcome === 'allowed') return 'badge-green'
  if (outcome === 'denied') return 'badge-yellow'
  if (outcome === 'error') return 'badge-red'
  return 'badge-gray'
}

// ── 总加载 ──────────────────────────────────────────────────────────────

async function loadAll() {
  loading.value = true
  await Promise.allSettled([
    upstreamPanel.value?.refresh(),
    loadHealth(),
    loadCatalog(),
    loadKeys(),
    loadAdapters(),
    loadTools(),
    loadAgents(),
    loadSkills(),
    loadApprovals(),
    loadRegistry(),
    loadAudit(),
    loadAnalysis(),
  ])
  loading.value = false
}

onMounted(() => { if (isSuperAdmin()) void loadAll() })

function goKeysPage() {
  router.push('/keys')
}
</script>

<template>
  <p v-if="!isSuperAdmin()" role="alert">{{ t('mcpGateway.upstream.forbidden') }}</p>
  <div v-else class="mcp-page">
    <div class="mcp-head">
      <div>
        <h2 class="mcp-title">{{ t('mcpGateway.title') }}</h2>
        <p class="mcp-sub">{{ t('mcpGateway.subtitle') }}</p>
      </div>
      <button class="btn btn-ghost btn-sm" :disabled="loading" @click="loadAll">
        {{ loading ? t('common.feedback.loading') : t('common.button.refresh') }}
      </button>
    </div>

    <div class="mcp-tabs" role="tablist">
      <button
        type="button"
        role="tab"
        class="mcp-tab"
        :class="{ active: activeTab === 'access' }"
        :aria-selected="activeTab === 'access'"
        @click="activeTab = 'access'"
      >
        {{ t('mcpGateway.tabAccess') }}
      </button>
      <button type="button" role="tab" class="mcp-tab"
        :class="{ active: activeTab === 'upstream' }" :aria-selected="activeTab === 'upstream'"
        @click="activeTab = 'upstream'">{{ t('mcpGateway.upstream.title') }}</button>
      <button
        type="button"
        role="tab"
        class="mcp-tab"
        :class="{ active: activeTab === 'manage' }"
        :aria-selected="activeTab === 'manage'"
        @click="activeTab = 'manage'"
      >
        {{ t('mcpGateway.tabManage') }}
      </button>
      <button
        type="button"
        role="tab"
        class="mcp-tab"
        :class="{ active: activeTab === 'analytics' }"
        :aria-selected="activeTab === 'analytics'"
        @click="activeTab = 'analytics'"
      >
        {{ t('mcpGateway.tabAnalytics') }}
      </button>
    </div>

    <p v-if="actionMsg" class="mcp-action ok" role="status">{{ actionMsg }}</p>
    <p v-if="actionErr" class="mcp-action err" role="alert">{{ actionErr }}</p>

    <McpUpstreams v-if="activeTab === 'upstream'" ref="upstreamPanel" @changed="loadAdapters" />

    <!-- ── 接入 ── -->
    <section v-if="activeTab === 'access'" class="mcp-panel">
      <div class="card mcp-card">
        <h3 class="mcp-section-title">{{ t('mcpGateway.access.endpointTitle') }}</h3>
        <div class="mcp-kv">
          <span class="mcp-k">{{ t('mcpGateway.access.dataPlane') }}</span>
          <code class="mcp-code">{{ dataPlaneUrl }}</code>
          <button class="btn btn-ghost btn-sm" @click="copyText(dataPlaneUrl, 'mcpGateway.access.copied')">
            {{ t('common.copy') }}
          </button>
        </div>
        <div class="mcp-kv">
          <span class="mcp-k">{{ t('mcpGateway.access.metadataUrl') }}</span>
          <code class="mcp-code">{{ metadataUrl }}</code>
          <button class="btn btn-ghost btn-sm" @click="copyText(metadataUrl, 'mcpGateway.access.copied')">
            {{ t('common.copy') }}
          </button>
        </div>
        <p class="mcp-hint">{{ t('mcpGateway.access.authNote') }}</p>
        <div class="mcp-config-head">
          <h4 class="mcp-section-sub">{{ t('mcpGateway.access.clientConfig') }}</h4>
          <button class="btn btn-ghost btn-sm" @click="copyText(clientConfig, 'mcpGateway.access.copied')">
            {{ t('common.copy') }}
          </button>
        </div>
        <pre class="mcp-pre">{{ clientConfig }}</pre>
        <h4 class="mcp-section-sub">{{ t('mcpGateway.access.stepsTitle') }}</h4>
        <ol class="mcp-steps">
          <li>{{ t('mcpGateway.access.stepCreateKey') }}</li>
          <li>{{ t('mcpGateway.access.stepConfigureClient') }}</li>
          <li>{{ t('mcpGateway.access.stepCallTool') }}</li>
        </ol>
      </div>

      <div class="card mcp-card">
        <div class="mcp-card-head">
          <h3 class="mcp-section-title">{{ t('mcpGateway.keys.title') }}</h3>
          <button
            v-if="!keysSharedMode"
            class="btn btn-primary btn-sm"
            @click="openKeyDialog"
          >
            {{ t('mcpGateway.keys.create') }}
          </button>
        </div>
        <p class="mcp-hint">{{ t('mcpGateway.keys.hint') }}</p>

        <div v-if="issuedSecret" class="mcp-secret" role="status">
          <p class="mcp-secret-title">{{ t('mcpGateway.keys.secretTitle') }}</p>
          <p class="mcp-hint">{{ t('mcpGateway.keys.secretHint') }}</p>
          <div class="mcp-kv">
            <code class="mcp-code">{{ issuedSecret.secret }}</code>
            <button class="btn btn-ghost btn-sm" @click="copyText(issuedSecret.secret, 'mcpGateway.access.copied')">
              {{ t('common.copy') }}
            </button>
          </div>
        </div>

        <div v-if="keysSharedMode" class="mcp-notice">
          <p>{{ t('mcpGateway.keys.sharedNotice') }}</p>
          <button class="btn btn-ghost btn-sm" @click="goKeysPage">
            {{ t('mcpGateway.keys.openKeysPage') }}
          </button>
        </div>
        <p v-else-if="keysFailed" class="mcp-hint err">{{ t('mcpGateway.errors.loadFailed') }}</p>
        <div v-else-if="!keys.length" class="mcp-empty">{{ t('mcpGateway.emptyKeys') }}</div>
        <div v-else class="table-wrap">
          <table class="mcp-table">
            <thead>
              <tr>
                <th>{{ t('mcpGateway.keys.name') }}</th>
                <th>{{ t('mcpGateway.keys.prefix') }}</th>
                <th>{{ t('mcpGateway.keys.scopes') }}</th>
                <th>{{ t('mcpGateway.keys.acl') }}</th>
                <th>{{ t('mcpGateway.keys.status') }}</th>
                <th>{{ t('mcpGateway.keys.expiresAt') }}</th>
                <th>{{ t('mcpGateway.keys.createdAt') }}</th>
                <th>{{ t('mcpGateway.keys.lastUsed') }}</th>
                <th>{{ t('common.actions') }}</th>
              </tr>
            </thead>
            <tbody>
              <tr v-for="k in keys" :key="k.id">
                <td>{{ k.name || k.id }}</td>
                <td><code class="mcp-code">{{ k.prefix || '—' }}</code></td>
                <td class="mcp-wrap">{{ (k.scopes || []).join(', ') || '—' }}</td>
                <td class="mcp-wrap">{{ keyAclSummary(k) || '—' }}</td>
                <td><span class="badge badge-gray">{{ k.status }}</span></td>
                <td>{{ fmtTime(k.expires_at) }}</td>
                <td>{{ fmtTime(k.created_at) }}</td>
                <td>{{ fmtTime(k.last_used_at) }}</td>
                <td class="mcp-actions">
                  <button v-if="k.status === 'active'" class="btn btn-ghost btn-sm" @click="rotateKey(k)">
                    {{ t('mcpGateway.keys.rotate') }}
                  </button>
                  <button v-if="k.status === 'active'" class="btn btn-danger btn-sm" @click="revokeKey(k)">
                    {{ t('mcpGateway.keys.revoke') }}
                  </button>
                </td>
              </tr>
            </tbody>
          </table>
        </div>
        <p v-if="keys.length" class="mcp-hint">{{ t('mcpGateway.keys.listMaskedHint') }}</p>
      </div>

      <div class="card mcp-card">
        <h3 class="mcp-section-title">{{ t('mcpGateway.access.catalogTitle') }}</h3>
        <p v-if="catalogFailed" class="mcp-hint err">{{ t('mcpGateway.errors.loadFailed') }}</p>
        <div v-else-if="!services.length" class="mcp-empty">{{ t('mcpGateway.emptyServices') }}</div>
        <div v-else class="table-wrap">
          <table class="mcp-table">
            <thead>
              <tr>
                <th>{{ t('mcpGateway.manage.adapterName') }}</th>
                <th>{{ t('mcpGateway.manage.adapterDisplayName') }}</th>
                <th>{{ t('mcpGateway.manage.adapterCapability') }}</th>
                <th>{{ t('mcpGateway.manage.healthStatus') }}</th>
                <th>{{ t('mcpGateway.analytics.tool') }}</th>
              </tr>
            </thead>
            <tbody>
              <tr v-for="svc in services" :key="svc.name">
                <td><code class="mcp-code">{{ svc.name }}</code></td>
                <td>{{ svc.display_name || '—' }}</td>
                <td>{{ svc.capability || '—' }}</td>
                <td>
                  <span class="badge" :class="svc.enabled ? 'badge-green' : 'badge-gray'">
                    {{ svc.enabled ? t('common.status.enabled') : t('common.status.disabled') }}
                  </span>
                </td>
                <td>{{ t('mcpGateway.access.catalogToolsCount', { n: svc.tools?.length || 0 }) }}</td>
              </tr>
            </tbody>
          </table>
        </div>
      </div>
    </section>

    <!-- ── 管理 ── -->
    <section v-if="activeTab === 'manage'" class="mcp-panel">
      <div class="card mcp-card">
        <h3 class="mcp-section-title">{{ t('mcpGateway.manage.healthTitle') }}</h3>
        <p v-if="healthFailed" class="mcp-hint err">{{ t('mcpGateway.errors.loadFailed') }}</p>
        <div v-else-if="health" class="mcp-metrics">
          <div class="mcp-metric">
            <span class="mcp-metric-label">{{ t('mcpGateway.manage.healthStatus') }}</span>
            <span class="mcp-metric-value">
              <span class="badge" :class="health.status === 'ok' ? 'badge-green' : 'badge-red'">{{ health.status }}</span>
            </span>
          </div>
          <div class="mcp-metric">
            <span class="mcp-metric-label">{{ t('mcpGateway.manage.healthVersion') }}</span>
            <span class="mcp-metric-value">{{ health.version }}</span>
          </div>
          <div class="mcp-metric">
            <span class="mcp-metric-label">{{ t('mcpGateway.manage.healthUptime') }}</span>
            <span class="mcp-metric-value">{{ fmtUptime(health.uptime_seconds) }}</span>
          </div>
          <div class="mcp-metric">
            <span class="mcp-metric-label">{{ t('mcpGateway.manage.healthAdapters') }}</span>
            <span class="mcp-metric-value">{{ health.adapters_healthy }} / {{ health.adapters_total }}</span>
          </div>
        </div>
      </div>

      <div class="card mcp-card">
        <div class="mcp-card-head">
          <h3 class="mcp-section-title">{{ t('mcpGateway.manage.adaptersTitle') }}</h3>
          <button class="btn btn-primary btn-sm" @click="openAdapterCreate">
            {{ t('mcpGateway.manage.adapterCreate') }}
          </button>
        </div>
        <p v-if="lastProbe" class="mcp-hint" :class="lastProbe.ok ? '' : 'err'">
          {{ t('mcpGateway.manage.adapterProbeResult', { name: lastProbe.name, detail: lastProbe.detail }) }}
        </p>
        <p v-if="adaptersFailed" class="mcp-hint err">{{ t('mcpGateway.errors.loadFailed') }}</p>
        <div v-else-if="!adapters.length" class="mcp-empty">{{ t('mcpGateway.emptyAdapters') }}</div>
        <div v-else class="table-wrap">
          <table class="mcp-table">
            <thead>
              <tr>
                <th>{{ t('mcpGateway.manage.adapterName') }}</th>
                <th>{{ t('mcpGateway.manage.adapterEndpoint') }}</th>
                <th>{{ t('mcpGateway.manage.adapterCapability') }}</th>
                <th>{{ t('mcpGateway.manage.adapterVisibility') }}</th>
                <th>{{ t('mcpGateway.manage.adapterAuthMode') }}</th>
                <th>{{ t('mcpGateway.manage.adapterEnabled') }}</th>
                <th>{{ t('common.actions') }}</th>
              </tr>
            </thead>
            <tbody>
              <tr v-for="a in adapters" :key="a.name">
                <td>
                  <code class="mcp-code">{{ a.name }}</code>
                  <div v-if="a.display_name" class="mcp-subline">{{ a.display_name }}</div>
                </td>
                <td class="mcp-wrap">{{ a.endpoint || '—' }}</td>
                <td>{{ a.capability || '—' }}</td>
                <td>{{ a.visibility || 'public' }}</td>
                <td>{{ a.auth_mode || 'none' }}</td>
                <td>
                  <span class="badge" :class="a.enabled ? 'badge-green' : 'badge-gray'">
                    {{ a.enabled ? t('common.status.enabled') : t('common.status.disabled') }}
                  </span>
                </td>
                <td v-if="!managedNames">{{ t('mcpGateway.errors.loadFailed') }}</td>
                <td v-else-if="managedNames.has(a.name)">
                  <button class="btn btn-ghost btn-sm" @click="activeTab = 'upstream'">{{ t('mcpGateway.upstream.title') }}</button>
                </td>
                <td v-else class="mcp-actions">
                  <button class="btn btn-ghost btn-sm" data-action="detail" @click="openAdapterDetail(a)">
                    {{ t('mcpGateway.manage.adapterDetail') }}
                  </button>
                  <button
                    class="btn btn-ghost btn-sm"
                    data-action="probe"
                    :disabled="probingAdapter === a.name"
                    @click="probeAdapter(a)"
                  >
                    {{ probingAdapter === a.name ? t('mcpGateway.manage.adapterProbing') : t('mcpGateway.manage.adapterProbe') }}
                  </button>
                  <button class="btn btn-ghost btn-sm" @click="openAdapterEdit(a)">
                    {{ t('common.button.edit') }}
                  </button>
                  <button class="btn btn-danger btn-sm" @click="removeAdapter(a)">
                    {{ t('common.button.delete') }}
                  </button>
                </td>
              </tr>
            </tbody>
          </table>
        </div>
      </div>

      <div class="card mcp-card">
        <div class="mcp-card-head">
          <h3 class="mcp-section-title">{{ t('mcpGateway.manage.toolsTitle') }}</h3>
          <button class="btn btn-primary btn-sm" @click="openToolCreate">
            {{ t('mcpGateway.manage.toolCreate') }}
          </button>
        </div>
        <p v-if="toolsFailed" class="mcp-hint err">{{ t('mcpGateway.errors.loadFailed') }}</p>
        <div v-else-if="!tools.length" class="mcp-empty">{{ t('mcpGateway.emptyTools') }}</div>
        <div v-else class="table-wrap">
          <table class="mcp-table">
            <thead>
              <tr>
                <th>{{ t('mcpGateway.manage.toolName') }}</th>
                <th>{{ t('mcpGateway.manage.toolAdapter') }}</th>
                <th>{{ t('mcpGateway.manage.toolVisibility') }}</th>
                <th>{{ t('mcpGateway.manage.toolSensitivity') }}</th>
                <th>{{ t('mcpGateway.manage.toolClass') }}</th>
                <th>{{ t('mcpGateway.manage.toolRequireApproval') }}</th>
                <th>{{ t('mcpGateway.manage.toolEnabled') }}</th>
                <th>{{ t('common.actions') }}</th>
              </tr>
            </thead>
            <tbody>
              <tr v-for="tool in tools" :key="tool.name">
                <td><code class="mcp-code">{{ tool.name }}</code></td>
                <td>{{ tool.adapter }}</td>
                <td>{{ tool.visibility || 'public' }}</td>
                <td>{{ tool.sensitivity || 'read' }}</td>
                <td>{{ tool.class || 'read' }}</td>
                <td>{{ tool.require_approval ? t('common.button.yes') : t('common.button.no') }}</td>
                <td>
                  <span class="badge" :class="tool.enabled ? 'badge-green' : 'badge-gray'">
                    {{ tool.enabled ? t('common.status.enabled') : t('common.status.disabled') }}
                  </span>
                </td>
                <td class="mcp-actions">
                  <button class="btn btn-ghost btn-sm" @click="openToolEdit(tool)">
                    {{ t('common.button.edit') }}
                  </button>
                  <button class="btn btn-danger btn-sm" @click="removeTool(tool)">
                    {{ t('common.button.delete') }}
                  </button>
                </td>
              </tr>
            </tbody>
          </table>
        </div>
      </div>

      <div class="mcp-two-col">
        <div class="card mcp-card">
          <h3 class="mcp-section-title">{{ t('mcpGateway.manage.agentsTitle') }}</h3>
          <div class="mcp-inline-form">
            <input v-model="newAgentName" type="text" :placeholder="t('mcpGateway.manage.agentNamePh')" />
            <button class="btn btn-primary btn-sm" @click="addAgent">{{ t('mcpGateway.manage.agentCreate') }}</button>
          </div>
          <div v-if="!agents.length" class="mcp-empty">{{ t('mcpGateway.emptyAgents') }}</div>
          <div v-else class="table-wrap">
            <table class="mcp-table">
              <thead>
                <tr>
                  <th>{{ t('mcpGateway.keys.name') }}</th>
                  <th>{{ t('common.actions') }}</th>
                </tr>
              </thead>
              <tbody>
                <tr v-for="ag in agents" :key="ag.id">
                  <td>{{ ag.name }}</td>
                  <td>
                    <button class="btn btn-danger btn-sm" @click="removeAgent(ag)">
                      {{ t('common.button.delete') }}
                    </button>
                  </td>
                </tr>
              </tbody>
            </table>
          </div>
        </div>

        <div class="card mcp-card">
          <h3 class="mcp-section-title">{{ t('mcpGateway.manage.skillsTitle') }}</h3>
          <div class="mcp-inline-form">
            <input v-model="newSkillName" type="text" :placeholder="t('mcpGateway.manage.skillNamePh')" />
            <button class="btn btn-primary btn-sm" @click="addSkill">{{ t('mcpGateway.manage.skillCreate') }}</button>
          </div>
          <div v-if="!skills.length" class="mcp-empty">{{ t('mcpGateway.emptySkills') }}</div>
          <div v-else class="table-wrap">
            <table class="mcp-table">
              <thead>
                <tr>
                  <th>{{ t('mcpGateway.keys.name') }}</th>
                  <th>{{ t('common.actions') }}</th>
                </tr>
              </thead>
              <tbody>
                <tr v-for="sk in skills" :key="sk.id">
                  <td>{{ sk.name }}</td>
                  <td>
                    <button class="btn btn-danger btn-sm" @click="removeSkill(sk)">
                      {{ t('common.button.delete') }}
                    </button>
                  </td>
                </tr>
              </tbody>
            </table>
          </div>
        </div>
      </div>

      <div class="card mcp-card">
        <h3 class="mcp-section-title">{{ t('mcpGateway.manage.approvalsTitle') }}</h3>
        <div v-if="!approvals.length" class="mcp-empty">{{ t('mcpGateway.emptyApprovals') }}</div>
        <div v-else class="table-wrap">
          <table class="mcp-table">
            <thead>
              <tr>
                <th>{{ t('mcpGateway.manage.approvalTool') }}</th>
                <th>{{ t('mcpGateway.manage.approvalRequester') }}</th>
                <th>{{ t('mcpGateway.manage.approvalReason') }}</th>
                <th>{{ t('mcpGateway.manage.approvalStatus') }}</th>
                <th>{{ t('mcpGateway.analytics.time') }}</th>
                <th>{{ t('common.actions') }}</th>
              </tr>
            </thead>
            <tbody>
              <tr v-for="ap in approvals" :key="ap.id">
                <td><code class="mcp-code">{{ ap.tool }}</code></td>
                <td>{{ ap.requester || '—' }}</td>
                <td class="mcp-wrap">{{ ap.reason || '—' }}</td>
                <td>
                  <span class="badge" :class="ap.status === 'approved' ? 'badge-green' : ap.status === 'rejected' ? 'badge-red' : 'badge-yellow'">
                    {{ ap.status }}
                  </span>
                </td>
                <td>{{ fmtTime(ap.created_at) }}</td>
                <td class="mcp-actions">
                  <template v-if="ap.status === 'pending'">
                    <button class="btn btn-ghost btn-sm" @click="decideApproval(ap, 'approved')">
                      {{ t('mcpGateway.manage.approvalApprove') }}
                    </button>
                    <button class="btn btn-danger btn-sm" @click="decideApproval(ap, 'rejected')">
                      {{ t('mcpGateway.manage.approvalReject') }}
                    </button>
                  </template>
                  <span v-else>—</span>
                </td>
              </tr>
            </tbody>
          </table>
        </div>
      </div>

      <div class="card mcp-card">
        <h3 class="mcp-section-title">{{ t('mcpGateway.manage.registryTitle') }}</h3>
        <p v-if="!registry || !registry.enabled" class="mcp-hint">{{ t('mcpGateway.manage.registryDisabled') }}</p>
        <template v-else>
          <div class="mcp-metrics">
            <div class="mcp-metric">
              <span class="mcp-metric-label">{{ t('mcpGateway.manage.registryEntries') }}</span>
              <span class="mcp-metric-value">{{ registryTotal }}</span>
            </div>
            <div class="mcp-metric">
              <span class="mcp-metric-label">{{ t('mcpGateway.manage.registryLastSync') }}</span>
              <span class="mcp-metric-value">{{ fmtTime(registry.last_sync) }}</span>
            </div>
          </div>
          <p v-if="registry.last_error" class="mcp-hint err">{{ registry.last_error }}</p>
          <div v-if="!registryEntries.length" class="mcp-empty">{{ t('mcpGateway.emptyRegistry') }}</div>
          <div v-else class="table-wrap">
            <table class="mcp-table">
              <thead>
                <tr>
                  <th>{{ t('mcpGateway.manage.adapterName') }}</th>
                  <th>{{ t('mcpGateway.manage.adapterEndpoint') }}</th>
                  <th>{{ t('mcpGateway.manage.registryOutcome') }}</th>
                  <th>{{ t('mcpGateway.manage.registrySkipped') }}</th>
                </tr>
              </thead>
              <tbody>
                <tr v-for="(entry, idx) in registryEntries" :key="entry.adapter_name || entry.id || idx">
                  <td><code class="mcp-code">{{ entry.adapter_name || entry.name || '—' }}</code></td>
                  <td class="mcp-wrap">{{ entry.endpoint || '—' }}</td>
                  <td>{{ entry.outcome || '—' }}</td>
                  <td class="mcp-wrap">{{ entry.skipped_reason || '—' }}</td>
                </tr>
              </tbody>
            </table>
          </div>
        </template>
      </div>
    </section>

    <!-- ── 审计分析 ── -->
    <section v-if="activeTab === 'analytics'" class="mcp-panel">
      <div class="card mcp-card">
        <div class="mcp-card-head">
          <h3 class="mcp-section-title">{{ t('mcpGateway.analytics.analysisTitle') }}</h3>
          <span v-if="analysis" class="mcp-hint">{{ t('mcpGateway.analytics.source') }}: {{ analysis.source }}</span>
        </div>
        <p v-if="analysisFailed" class="mcp-hint err">{{ t('mcpGateway.errors.loadFailed') }}</p>
        <div v-else-if="!analysis" class="mcp-empty">{{ t('mcpGateway.emptyAnalysis') }}</div>
        <template v-else>
          <div class="mcp-metrics">
            <div class="mcp-metric">
              <span class="mcp-metric-label">{{ t('mcpGateway.analytics.retained') }}</span>
              <span class="mcp-metric-value">{{ analysis.retained_events }}</span>
            </div>
            <div class="mcp-metric">
              <span class="mcp-metric-label">{{ t('mcpGateway.analytics.matched') }}</span>
              <span class="mcp-metric-value">{{ analysis.matched_events }}</span>
            </div>
            <div class="mcp-metric">
              <span class="mcp-metric-label">{{ t('mcpGateway.analytics.calls') }}</span>
              <span class="mcp-metric-value">{{ analysis.calls }}</span>
            </div>
            <div class="mcp-metric">
              <span class="mcp-metric-label">{{ t('mcpGateway.analytics.allowed') }}</span>
              <span class="mcp-metric-value">{{ analysis.allowed }}</span>
            </div>
            <div class="mcp-metric">
              <span class="mcp-metric-label">{{ t('mcpGateway.analytics.denied') }}</span>
              <span class="mcp-metric-value">{{ analysis.denied }}</span>
            </div>
            <div class="mcp-metric">
              <span class="mcp-metric-label">{{ t('mcpGateway.analytics.errors') }}</span>
              <span class="mcp-metric-value">{{ analysis.errors }}</span>
            </div>
            <div class="mcp-metric">
              <span class="mcp-metric-label">{{ t('mcpGateway.analytics.successRate') }}</span>
              <span class="mcp-metric-value">{{ fmtPercent(analysis.success_rate) }}</span>
            </div>
            <div class="mcp-metric">
              <span class="mcp-metric-label">{{ t('mcpGateway.analytics.p50') }}</span>
              <span class="mcp-metric-value">{{ analysis.p50_latency_ms }} ms</span>
            </div>
            <div class="mcp-metric">
              <span class="mcp-metric-label">{{ t('mcpGateway.analytics.p95') }}</span>
              <span class="mcp-metric-value">{{ analysis.p95_latency_ms }} ms</span>
            </div>
          </div>

          <h4 class="mcp-section-sub">{{ t('mcpGateway.analytics.risksTitle') }}</h4>
          <div v-if="!analysis.risks?.length" class="mcp-hint">{{ t('mcpGateway.analytics.noRisks') }}</div>
          <ul v-else class="mcp-risk-list">
            <li v-for="risk in analysis.risks" :key="risk.code">
              <span class="badge badge-yellow">{{ risk.severity }}</span>
              <code class="mcp-code">{{ risk.code }}</code>
              <span>{{ risk.message }}</span>
              <span class="mcp-hint">({{ risk.samples }}, {{ fmtPercent(risk.ratio) }})</span>
            </li>
          </ul>

          <div class="mcp-card-head">
            <h4 class="mcp-section-sub">{{ t('mcpGateway.analytics.dimensionsTitle') }}</h4>
            <select v-model="selectedDimension" class="mcp-select">
              <option v-for="dim in dimensionKeys" :key="dim" :value="dim">{{ dim }}</option>
            </select>
          </div>
          <div v-if="!dimensionGroups.length" class="mcp-empty">{{ t('mcpGateway.emptyAnalysis') }}</div>
          <div v-else class="table-wrap">
            <table class="mcp-table">
              <thead>
                <tr>
                  <th>{{ t('mcpGateway.analytics.dimensionKey') }}</th>
                  <th>{{ t('mcpGateway.analytics.calls') }}</th>
                  <th>{{ t('mcpGateway.analytics.allowed') }}</th>
                  <th>{{ t('mcpGateway.analytics.denied') }}</th>
                  <th>{{ t('mcpGateway.analytics.errors') }}</th>
                  <th>{{ t('mcpGateway.analytics.successRate') }}</th>
                  <th>{{ t('mcpGateway.analytics.p95') }}</th>
                  <th>{{ t('mcpGateway.analytics.topReasons') }}</th>
                </tr>
              </thead>
              <tbody>
                <tr v-for="g in dimensionGroups" :key="g.key">
                  <td><code class="mcp-code">{{ g.key }}</code></td>
                  <td>{{ g.calls }}</td>
                  <td>{{ g.allowed }}</td>
                  <td>{{ g.denied }}</td>
                  <td>{{ g.errors }}</td>
                  <td>{{ fmtPercent(g.success_rate) }}</td>
                  <td>{{ g.p95_latency_ms }} ms</td>
                  <td class="mcp-wrap">
                    {{ (g.top_reasons || []).map((r) => `${r.reason} (${r.count})`).join(', ') || '—' }}
                  </td>
                </tr>
              </tbody>
            </table>
          </div>
        </template>
      </div>

      <div class="card mcp-card">
        <div class="mcp-card-head">
          <h3 class="mcp-section-title">{{ t('mcpGateway.analytics.auditTitle') }}</h3>
          <div class="mcp-filters">
            <label class="mcp-filter">
              <span>{{ t('mcpGateway.analytics.outcome') }}</span>
              <select v-model="auditFilter.outcome" class="mcp-select" data-filter="outcome">
                <option value="">{{ t('mcpGateway.analytics.all') }}</option>
                <option value="allowed">allowed</option>
                <option value="denied">denied</option>
                <option value="error">error</option>
              </select>
            </label>
            <label class="mcp-filter">
              <span>{{ t('mcpGateway.analytics.kind') }}</span>
              <select v-model="auditFilter.kind" class="mcp-select" data-filter="kind">
                <option value="">{{ t('mcpGateway.analytics.all') }}</option>
                <option value="call">call</option>
                <option value="authz">authz</option>
                <option value="ratelimit">ratelimit</option>
                <option value="key">key</option>
                <option value="admin">admin</option>
                <option value="upstream">upstream</option>
                <option value="protocol">protocol</option>
                <option value="adapter.health_check">adapter.health_check</option>
              </select>
            </label>
            <label class="mcp-filter">
              <span>{{ t('mcpGateway.analytics.auditLimit') }}</span>
              <input v-model.number="auditFilter.limit" type="number" min="1" max="1000" class="mcp-number" />
            </label>
            <button class="btn btn-ghost btn-sm" data-action="refresh-audit" @click="loadAudit">{{ t('common.button.refresh') }}</button>
            <button class="btn btn-ghost btn-sm" data-action="export-audit" :disabled="exportingAudit" @click="exportAudit">
              {{ exportingAudit ? t('mcpGateway.analytics.exporting') : t('mcpGateway.analytics.export') }}
            </button>
            <button class="btn btn-ghost btn-sm" data-action="toggle-more-filters" @click="showMoreAuditFilters = !showMoreAuditFilters">
              {{ showMoreAuditFilters ? t('mcpGateway.analytics.lessFilters') : t('mcpGateway.analytics.moreFilters') }}
            </button>
          </div>
        </div>
        <div class="mcp-filters">
          <label class="mcp-filter">
            <span>{{ t('mcpGateway.analytics.agentId') }}</span>
            <input v-model="auditFilter.agent_id" type="text" class="mcp-input" data-filter="agent_id" />
          </label>
          <label class="mcp-filter">
            <span>{{ t('mcpGateway.analytics.userId') }}</span>
            <input v-model="auditFilter.user_id" type="text" class="mcp-input" data-filter="user_id" />
          </label>
          <label class="mcp-filter">
            <span>{{ t('mcpGateway.analytics.tool') }}</span>
            <input v-model="auditFilter.tool" type="text" class="mcp-input" data-filter="tool" />
          </label>
          <label class="mcp-filter">
            <span>{{ t('mcpGateway.analytics.keyId') }}</span>
            <input v-model="auditFilter.key_id" type="text" class="mcp-input" data-filter="key_id" />
          </label>
          <label class="mcp-filter">
            <span>{{ t('mcpGateway.analytics.sensitivity') }}</span>
            <select v-model="auditFilter.sensitivity" class="mcp-select" data-filter="sensitivity">
              <option value="">{{ t('mcpGateway.analytics.all') }}</option>
              <option value="read">read</option>
              <option value="write">write</option>
              <option value="high">high</option>
            </select>
          </label>
          <label class="mcp-filter">
            <span>{{ t('mcpGateway.analytics.since') }}</span>
            <input v-model="auditFilter.since" type="datetime-local" class="mcp-input" data-filter="since" />
          </label>
          <label class="mcp-filter">
            <span>{{ t('mcpGateway.analytics.until') }}</span>
            <input v-model="auditFilter.until" type="datetime-local" class="mcp-input" data-filter="until" />
          </label>
        </div>
        <div v-if="showMoreAuditFilters" class="mcp-filters">
          <label class="mcp-filter">
            <span>{{ t('mcpGateway.analytics.orgId') }}</span>
            <input v-model="auditFilter.org_id" type="text" class="mcp-input" data-filter="org_id" />
          </label>
          <label class="mcp-filter">
            <span>{{ t('mcpGateway.analytics.department') }}</span>
            <input v-model="auditFilter.department" type="text" class="mcp-input" data-filter="department" />
          </label>
          <label class="mcp-filter">
            <span>{{ t('mcpGateway.analytics.adapter') }}</span>
            <input v-model="auditFilter.adapter" type="text" class="mcp-input" data-filter="adapter" />
          </label>
          <label class="mcp-filter">
            <span>{{ t('mcpGateway.analytics.applicationCode') }}</span>
            <input v-model="auditFilter.application_code" type="text" class="mcp-input" data-filter="application_code" />
          </label>
          <label class="mcp-filter">
            <span>{{ t('mcpGateway.analytics.clientProfile') }}</span>
            <input v-model="auditFilter.client_profile" type="text" class="mcp-input" data-filter="client_profile" />
          </label>
          <label class="mcp-filter">
            <span>{{ t('mcpGateway.analytics.workloadId') }}</span>
            <input v-model="auditFilter.workload_id" type="text" class="mcp-input" data-filter="workload_id" />
          </label>
          <label class="mcp-filter">
            <span>{{ t('mcpGateway.analytics.team') }}</span>
            <input v-model="auditFilter.team" type="text" class="mcp-input" data-filter="team" />
          </label>
          <label class="mcp-filter">
            <span>{{ t('mcpGateway.analytics.capability') }}</span>
            <input v-model="auditFilter.capability" type="text" class="mcp-input" data-filter="capability" />
          </label>
          <label class="mcp-filter">
            <span>{{ t('mcpGateway.analytics.work') }}</span>
            <input v-model="auditFilter.work" type="text" class="mcp-input" data-filter="work" />
          </label>
        </div>
        <p class="mcp-hint">{{ t('mcpGateway.analytics.exportHint') }}</p>
        <p v-if="auditStats" class="mcp-hint">
          {{ t('mcpGateway.analytics.auditTotal') }}: {{ auditStats.total }}
          <template v-if="auditStats.by_outcome">
            ·
            <span v-for="(n, key) in auditStats.by_outcome" :key="key" class="mcp-outcome-chip">
              {{ key }} {{ n }}
            </span>
          </template>
        </p>
        <p v-if="auditFailed" class="mcp-hint err">{{ auditError || t('mcpGateway.errors.loadFailed') }}</p>
        <div v-else-if="!auditEvents.length" class="mcp-empty">{{ t('mcpGateway.emptyAudit') }}</div>
        <div v-else class="table-wrap">
          <table class="mcp-table">
            <thead>
              <tr>
                <th>{{ t('mcpGateway.analytics.time') }}</th>
                <th>{{ t('mcpGateway.analytics.kind') }}</th>
                <th>{{ t('mcpGateway.analytics.outcome') }}</th>
                <th>{{ t('mcpGateway.analytics.adapter') }}</th>
                <th>{{ t('mcpGateway.analytics.tool') }}</th>
                <th>{{ t('mcpGateway.analytics.keyId') }}</th>
                <th>{{ t('mcpGateway.analytics.latency') }}</th>
                <th>{{ t('mcpGateway.analytics.reason') }}</th>
              </tr>
            </thead>
            <tbody>
              <tr v-for="(ev, idx) in auditEvents" :key="`${ev.at}-${idx}`">
                <td>{{ fmtTime(ev.at) }}</td>
                <td>{{ ev.kind }}</td>
                <td><span class="badge" :class="outcomeBadge(ev.outcome)">{{ ev.outcome }}</span></td>
                <td>{{ ev.adapter || '—' }}</td>
                <td>{{ ev.tool || '—' }}</td>
                <td>{{ ev.key_id || '—' }}</td>
                <td>{{ ev.latency_ms ? `${ev.latency_ms} ms` : '—' }}</td>
                <td class="mcp-wrap">{{ ev.reason || '—' }}</td>
              </tr>
            </tbody>
          </table>
        </div>
      </div>
    </section>

    <!-- 凭证创建 -->
    <div v-if="showKeyDialog" class="modal-overlay" @click.self="showKeyDialog = false">
      <div class="modal-panel modal-panel-wide">
        <h3>{{ t('mcpGateway.keys.createTitle') }}</h3>
        <label class="mcp-field">
          <span>{{ t('mcpGateway.keys.name') }}</span>
          <input v-model="keyForm.name" type="text" data-key-field="name" :placeholder="t('mcpGateway.keys.namePlaceholder')" />
        </label>
        <div class="mcp-field-row">
          <label class="mcp-field">
            <span>{{ t('mcpGateway.keys.agentId') }}</span>
            <input v-model="keyForm.agent_id" type="text" data-key-field="agent_id" :placeholder="t('mcpGateway.keys.agentIdPlaceholder')" />
          </label>
          <label class="mcp-field">
            <span>{{ t('mcpGateway.keys.expiresAt') }}</span>
            <input v-model="keyForm.expires_at" type="datetime-local" data-key-field="expires_at" />
          </label>
        </div>
        <p class="mcp-hint">{{ t('mcpGateway.keys.expiresAtHint') }}</p>
        <div class="mcp-field">
          <span>{{ t('mcpGateway.keys.scopes') }}</span>
          <div class="mcp-scope-grid">
            <label v-for="scope in scopeOptions" :key="scope" class="mcp-check">
              <input v-model="keyForm.scopes" type="checkbox" :value="scope" />
              <span>{{ scope }}</span>
            </label>
          </div>
          <p class="mcp-hint">{{ t('mcpGateway.keys.scopesHint') }}</p>
        </div>
        <div class="mcp-field">
          <span>{{ t('mcpGateway.keys.acl') }}</span>
          <div class="mcp-field-row">
            <label class="mcp-field">
              <span>{{ t('mcpGateway.keys.allowedTools') }}</span>
              <input v-model="keyForm.allowedTools" type="text" data-key-field="allowed_tools" :placeholder="t('mcpGateway.keys.listPlaceholder')" />
            </label>
            <label class="mcp-field">
              <span>{{ t('mcpGateway.keys.deniedTools') }}</span>
              <input v-model="keyForm.deniedTools" type="text" data-key-field="denied_tools" :placeholder="t('mcpGateway.keys.listPlaceholder')" />
            </label>
            <label class="mcp-field">
              <span>{{ t('mcpGateway.keys.allowedAdapters') }}</span>
              <input v-model="keyForm.allowedAdapters" type="text" data-key-field="allowed_adapters" :placeholder="t('mcpGateway.keys.listPlaceholder')" />
            </label>
          </div>
          <label class="mcp-check">
            <input v-model="keyForm.toolAllowEnforce" type="checkbox" data-key-field="tool_allow_enforce" />
            <span>{{ t('mcpGateway.keys.toolAllowEnforce') }}</span>
          </label>
          <p class="mcp-hint">{{ t('mcpGateway.keys.aclHint') }}</p>
        </div>
        <div class="modal-actions">
          <button class="btn btn-ghost" @click="showKeyDialog = false">{{ t('common.button.cancel') }}</button>
          <button class="btn btn-primary" @click="submitKey">{{ t('common.button.save') }}</button>
        </div>
      </div>
    </div>

    <!-- 适配器详情 -->
    <div v-if="adapterDetail" class="modal-overlay" @click.self="adapterDetail = null">
      <div class="modal-panel modal-panel-wide">
        <div class="mcp-card-head">
          <h3>{{ t('mcpGateway.manage.adapterDetailTitle', { name: adapterDetail.name }) }}</h3>
          <button class="btn btn-ghost btn-sm" @click="adapterDetail = null">{{ t('common.button.close') }}</button>
        </div>
        <p v-if="adapterDetailLoading" class="mcp-hint">{{ t('common.loading') }}</p>
        <p v-if="adapterDetailFailed" class="mcp-hint err">{{ t('mcpGateway.errors.loadFailed') }}</p>
        <div class="mcp-kv">
          <span class="mcp-metric-label">{{ t('mcpGateway.manage.adapterEndpoint') }}</span>
          <code class="mcp-code mcp-wrap">{{ adapterDetail.endpoint || '—' }}</code>
        </div>
        <div class="mcp-kv">
          <span class="mcp-metric-label">{{ t('mcpGateway.manage.adapterDisplayName') }}</span>
          <span>{{ adapterDetail.display_name || '—' }}</span>
        </div>
        <div class="mcp-kv">
          <span class="mcp-metric-label">{{ t('mcpGateway.manage.adapterDescription') }}</span>
          <span class="mcp-wrap">{{ adapterDetail.description || '—' }}</span>
        </div>
        <div class="mcp-field-row">
          <div class="mcp-kv">
            <span class="mcp-metric-label">{{ t('mcpGateway.manage.adapterCapability') }}</span>
            <span>{{ adapterDetail.capability || '—' }}</span>
          </div>
          <div class="mcp-kv">
            <span class="mcp-metric-label">{{ t('mcpGateway.manage.adapterVisibility') }}</span>
            <span>{{ adapterDetail.visibility || 'public' }}</span>
          </div>
          <div class="mcp-kv">
            <span class="mcp-metric-label">{{ t('mcpGateway.manage.adapterAuthMode') }}</span>
            <span>{{ adapterDetail.auth_mode || 'none' }}</span>
          </div>
          <div class="mcp-kv">
            <span class="mcp-metric-label">{{ t('mcpGateway.manage.adapterEnabled') }}</span>
            <span>{{ adapterDetail.enabled ? t('common.status.enabled') : t('common.status.disabled') }}</span>
          </div>
        </div>
        <div class="mcp-field-row">
          <div class="mcp-kv">
            <span class="mcp-metric-label">{{ t('mcpGateway.manage.adapterTimeoutMs') }}</span>
            <span>{{ adapterDetail.timeout_ms ?? '—' }}</span>
          </div>
          <div class="mcp-kv">
            <span class="mcp-metric-label">{{ t('mcpGateway.manage.adapterMaxConcurrent') }}</span>
            <span>{{ adapterDetail.max_concurrent ?? '—' }}</span>
          </div>
          <div class="mcp-kv">
            <span class="mcp-metric-label">{{ t('mcpGateway.manage.adapterRateLimit') }}</span>
            <span>{{ adapterDetail.rate_limit_per_min ?? '—' }}</span>
          </div>
        </div>
        <div class="mcp-field-row">
          <div class="mcp-kv">
            <span class="mcp-metric-label">{{ t('mcpGateway.keys.createdAt') }}</span>
            <span>{{ fmtTime(adapterDetail.created_at) }}</span>
          </div>
          <div class="mcp-kv">
            <span class="mcp-metric-label">{{ t('mcpGateway.manage.adapterUpdatedAt') }}</span>
            <span>{{ fmtTime(adapterDetail.updated_at) }}</span>
          </div>
        </div>
      </div>
    </div>

    <!-- 适配器编辑 -->
    <div v-if="showAdapterDialog" class="modal-overlay" @click.self="showAdapterDialog = false">
      <div class="modal-panel modal-panel-wide">
        <h3>{{ editingAdapter ? t('mcpGateway.manage.adapterEdit') : t('mcpGateway.manage.adapterCreate') }}</h3>
        <label class="mcp-field">
          <span>{{ t('mcpGateway.manage.adapterName') }}</span>
          <input v-model="adapterForm.name" type="text" :disabled="!!editingAdapter" :placeholder="t('mcpGateway.manage.adapterNamePh')" />
        </label>
        <label class="mcp-field">
          <span>{{ t('mcpGateway.manage.adapterEndpoint') }}</span>
          <input v-model="adapterForm.endpoint" type="text" :placeholder="t('mcpGateway.manage.adapterEndpointPh')" />
        </label>
        <label class="mcp-field">
          <span>{{ t('mcpGateway.manage.adapterDisplayName') }}</span>
          <input v-model="adapterForm.display_name" type="text" />
        </label>
        <label class="mcp-field">
          <span>{{ t('mcpGateway.manage.adapterDescription') }}</span>
          <textarea v-model="adapterForm.description" rows="2"></textarea>
        </label>
        <label class="mcp-field">
          <span>{{ t('mcpGateway.manage.adapterCapability') }}</span>
          <input v-model="adapterForm.capability" type="text" />
        </label>
        <div class="mcp-field-row">
          <label class="mcp-field">
            <span>{{ t('mcpGateway.manage.adapterVisibility') }}</span>
            <select v-model="adapterForm.visibility" class="mcp-select">
              <option value="public">public</option>
              <option value="team">team</option>
              <option value="private">private</option>
            </select>
          </label>
          <label class="mcp-field">
            <span>{{ t('mcpGateway.manage.adapterAuthMode') }}</span>
            <select v-model="adapterForm.auth_mode" class="mcp-select">
              <option value="none">none</option>
              <option value="bearer">bearer</option>
              <option value="apikey">apikey</option>
              <option value="llm_gateway">llm_gateway</option>
            </select>
          </label>
        </div>
        <label class="mcp-field">
          <span>{{ t('mcpGateway.manage.adapterAuthSecret') }}</span>
          <input v-model="adapterForm.auth_secret" type="password" autocomplete="new-password" />
        </label>
        <label class="mcp-check">
          <input v-model="adapterForm.enabled" type="checkbox" />
          <span>{{ t('mcpGateway.manage.adapterEnabled') }}</span>
        </label>
                <div class="mcp-field-row">
          <label class="mcp-field">
            <span>{{ t('mcpGateway.manage.adapterTimeoutMs') }}</span>
            <input v-model.number="adapterForm.timeout_ms" type="number" min="0" step="1" />
          </label>
          <label class="mcp-field">
            <span>{{ t('mcpGateway.manage.adapterMaxConcurrent') }}</span>
            <input v-model.number="adapterForm.max_concurrent" type="number" min="0" step="1" />
          </label>
          <label class="mcp-field">
            <span>{{ t('mcpGateway.manage.adapterRateLimit') }}</span>
            <input v-model.number="adapterForm.rate_limit_per_min" type="number" min="0" step="1" />
          </label>
        </div>
        <p class="mcp-hint">{{ t('mcpGateway.manage.adapterLimitsHint') }}</p>
<div class="modal-actions">
          <button class="btn btn-ghost" @click="showAdapterDialog = false">{{ t('common.button.cancel') }}</button>
          <button class="btn btn-primary" @click="submitAdapter">{{ t('common.button.save') }}</button>
        </div>
      </div>
    </div>

    <!-- 工具编辑 -->
    <div v-if="showToolDialog" class="modal-overlay" @click.self="showToolDialog = false">
      <div class="modal-panel modal-panel-wide">
        <h3>{{ editingTool ? t('mcpGateway.manage.toolEdit') : t('mcpGateway.manage.toolCreate') }}</h3>
        <label class="mcp-field">
          <span>{{ t('mcpGateway.manage.toolName') }}</span>
          <input v-model="toolForm.name" type="text" :disabled="!!editingTool" :placeholder="t('mcpGateway.manage.toolNamePh')" />
        </label>
        <label class="mcp-field">
          <span>{{ t('mcpGateway.manage.toolAdapter') }}</span>
          <input v-model="toolForm.adapter" type="text" :disabled="!!editingTool" list="mcp-adapter-options" :placeholder="t('mcpGateway.manage.toolAdapterPh')" />
          <datalist id="mcp-adapter-options">
            <option v-for="a in adapters" :key="a.name" :value="a.name" />
          </datalist>
        </label>
        <label class="mcp-field">
          <span>{{ t('mcpGateway.manage.toolDescription') }}</span>
          <textarea v-model="toolForm.description" rows="2"></textarea>
        </label>
        <label class="mcp-field">
          <span>{{ t('mcpGateway.manage.toolSchema') }}</span>
          <textarea v-model="toolForm.input_schema" rows="5" :placeholder="t('mcpGateway.manage.toolSchemaPh')"></textarea>
        </label>
        <div class="mcp-field-row">
          <label class="mcp-field">
            <span>{{ t('mcpGateway.manage.toolVisibility') }}</span>
            <select v-model="toolForm.visibility" class="mcp-select">
              <option value="public">public</option>
              <option value="team">team</option>
              <option value="private">private</option>
            </select>
          </label>
          <label class="mcp-field">
            <span>{{ t('mcpGateway.manage.toolSensitivity') }}</span>
            <select v-model="toolForm.sensitivity" class="mcp-select">
              <option value="read">read</option>
              <option value="write">write</option>
              <option value="high">high</option>
            </select>
          </label>
          <label class="mcp-field">
            <span>{{ t('mcpGateway.manage.toolClass') }}</span>
            <select v-model="toolForm.class" class="mcp-select">
              <option value="read">read</option>
              <option value="write">write</option>
              <option value="llm">llm</option>
            </select>
          </label>
        </div>
        <div class="mcp-check-row">
          <label class="mcp-check">
            <input v-model="toolForm.require_approval" type="checkbox" />
            <span>{{ t('mcpGateway.manage.toolRequireApproval') }}</span>
          </label>
          <label class="mcp-check">
            <input v-model="toolForm.enabled" type="checkbox" />
            <span>{{ t('mcpGateway.manage.toolEnabled') }}</span>
          </label>
        </div>
                <label class="mcp-field">
          <span>{{ t('mcpGateway.manage.toolRateLimit') }}</span>
          <input v-model.number="toolForm.rate_limit_per_min" type="number" min="0" step="1" />
        </label>
        <p class="mcp-hint">{{ t('mcpGateway.manage.toolRateLimitHint') }}</p>
<div class="modal-actions">
          <button class="btn btn-ghost" @click="showToolDialog = false">{{ t('common.button.cancel') }}</button>
          <button class="btn btn-primary" @click="submitTool">{{ t('common.button.save') }}</button>
        </div>
      </div>
    </div>
  </div>
</template>

<style scoped>
.mcp-page {
  padding: var(--space-4, 16px);
  display: flex;
  flex-direction: column;
  gap: var(--space-4, 16px);
}

.mcp-head {
  display: flex;
  justify-content: space-between;
  align-items: flex-start;
  gap: 12px;
}

.mcp-title {
  margin: 0;
  font-size: var(--text-xl, 20px);
  font-weight: var(--font-semibold, 600);
}

.mcp-sub {
  margin: 4px 0 0;
  font-size: var(--text-sm, 13px);
  color: var(--text-secondary);
}

.mcp-tabs {
  flex-wrap: wrap;
  display: flex;
  gap: 4px;
  border-bottom: 1px solid var(--border);
}

.mcp-tab {
  border: 0;
  background: transparent;
  color: var(--text-secondary);
  padding: 8px 14px;
  cursor: pointer;
  border-bottom: 2px solid transparent;
  font-size: var(--text-sm, 13px);
}

.mcp-tab.active {
  color: var(--accent);
  border-bottom-color: var(--accent);
  font-weight: var(--font-semibold, 600);
}

.mcp-panel {
  display: flex;
  flex-direction: column;
  gap: var(--space-4, 16px);
}

.mcp-card {
  padding: var(--space-4, 16px);
  display: flex;
  flex-direction: column;
  gap: 10px;
}

.mcp-card-head {
  display: flex;
  justify-content: space-between;
  align-items: center;
  gap: 12px;
  flex-wrap: wrap;
}

.mcp-section-title {
  margin: 0;
  font-size: var(--text-lg, 16px);
  font-weight: var(--font-semibold, 600);
}

.mcp-section-sub {
  margin: 0;
  font-size: var(--text-md, 14px);
  font-weight: var(--font-semibold, 600);
}

.mcp-kv {
  display: flex;
  align-items: center;
  gap: 8px;
  flex-wrap: wrap;
}

.mcp-k {
  min-width: 120px;
  font-size: var(--text-sm, 13px);
  color: var(--text-secondary);
}

.mcp-code {
  font-family: var(--font-mono);
  font-size: var(--text-xs, 12px);
  word-break: break-all;
}

.mcp-hint {
  margin: 0;
  font-size: var(--text-xs, 12px);
  color: var(--muted);
}

.mcp-hint.err {
  color: var(--danger);
}

.mcp-pre {
  margin: 0;
  padding: 12px;
  background: var(--surface);
  border: 1px solid var(--border);
  border-radius: var(--radius, 8px);
  overflow-x: auto;
  font-family: var(--font-mono);
  font-size: var(--text-xs, 12px);
}

.mcp-steps {
  margin: 0;
  padding-left: 20px;
  font-size: var(--text-sm, 13px);
  color: var(--text-secondary);
  display: flex;
  flex-direction: column;
  gap: 4px;
}

.mcp-notice {
  display: flex;
  flex-direction: column;
  gap: 8px;
  padding: 12px;
  background: var(--warning-bg);
  border: 1px solid var(--warning-bd, var(--border));
  border-radius: var(--radius, 8px);
  font-size: var(--text-sm, 13px);
}

.mcp-secret {
  padding: 12px;
  background: var(--success-bg);
  border: 1px solid var(--success-bd, var(--border));
  border-radius: var(--radius, 8px);
  display: flex;
  flex-direction: column;
  gap: 6px;
}

.mcp-secret-title {
  margin: 0;
  font-size: var(--text-sm, 13px);
  font-weight: var(--font-semibold, 600);
}

.mcp-empty {
  padding: 16px;
  font-size: var(--text-sm, 13px);
  color: var(--muted);
  border: 1px dashed var(--border);
  border-radius: var(--radius, 8px);
}

.mcp-metrics {
  display: grid;
  grid-template-columns: repeat(auto-fit, minmax(160px, 1fr));
  gap: 12px;
}

.mcp-metric {
  padding: 12px;
  background: var(--surface);
  border: 1px solid var(--border-muted, var(--border));
  border-radius: var(--radius, 8px);
  display: flex;
  flex-direction: column;
  gap: 6px;
}

.mcp-metric-label {
  font-size: var(--text-xs, 12px);
  color: var(--muted);
}

.mcp-metric-value {
  font-size: var(--text-xl, 20px);
  font-weight: var(--font-semibold, 600);
}

.mcp-table {
  width: 100%;
  border-collapse: collapse;
  font-size: var(--text-sm, 13px);
}

.mcp-table th {
  text-align: left;
  padding: 8px 10px;
  font-size: var(--text-xs, 12px);
  color: var(--muted);
  border-bottom: 1px solid var(--border);
  white-space: nowrap;
}

.mcp-table td {
  padding: 8px 10px;
  border-bottom: 1px solid var(--border-muted, var(--border));
  vertical-align: top;
}

.mcp-wrap {
  word-break: break-all;
}

.mcp-actions {
  display: flex;
  gap: 6px;
  flex-wrap: wrap;
}

.mcp-subline {
  font-size: var(--text-xs, 12px);
  color: var(--muted);
}

.mcp-two-col {
  display: grid;
  grid-template-columns: repeat(auto-fit, minmax(320px, 1fr));
  gap: var(--space-4, 16px);
}

.mcp-inline-form {
  display: flex;
  gap: 8px;
}

.mcp-inline-form input {
  flex: 1;
  min-width: 0;
}

.mcp-field {
  display: flex;
  flex-direction: column;
  gap: 4px;
  font-size: var(--text-sm, 13px);
}

.mcp-field-row {
  display: flex;
  gap: 12px;
  flex-wrap: wrap;
}

.mcp-field-row .mcp-field {
  flex: 1;
  min-width: 140px;
}

.mcp-check {
  display: flex;
  align-items: center;
  gap: 6px;
  font-size: var(--text-sm, 13px);
}

.mcp-check-row {
  display: flex;
  gap: 16px;
  flex-wrap: wrap;
}

.mcp-scope-grid {
  display: grid;
  grid-template-columns: repeat(auto-fit, minmax(150px, 1fr));
  gap: 6px;
}

.mcp-select,
.mcp-number,
.mcp-input,
.mcp-field input,
.mcp-field textarea,
.mcp-inline-form input {
  padding: 6px 8px;
  border: 1px solid var(--border);
  border-radius: var(--radius, 8px);
  background: var(--bg-input, var(--surface));
  color: var(--text);
  font-size: var(--text-sm, 13px);
}

.mcp-field textarea {
  font-family: var(--font-mono);
  resize: vertical;
}

.mcp-filters {
  display: flex;
  gap: 10px;
  align-items: flex-end;
  flex-wrap: wrap;
}

.mcp-filter {
  display: flex;
  flex-direction: column;
  gap: 4px;
  font-size: var(--text-xs, 12px);
  color: var(--muted);
}

.mcp-number {
  width: 90px;
}

.mcp-action {
  margin: 0;
  padding: 8px 12px;
  border-radius: var(--radius, 8px);
  font-size: var(--text-sm, 13px);
}

.mcp-action.ok {
  background: var(--success-bg);
  color: var(--success);
}

.mcp-action.err {
  background: var(--danger-bg);
  color: var(--danger);
}

.mcp-outcome-chip {
  margin-right: 8px;
  font-family: var(--font-mono);
}

.mcp-risk-list {
  margin: 0;
  padding-left: 18px;
  display: flex;
  flex-direction: column;
  gap: 6px;
  font-size: var(--text-sm, 13px);
}
</style>
