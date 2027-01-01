// mcp.ts — MCP 接入与管理 API 绑定（会话代理 /api/admin/mcp/*）。
//
// ★ 浏览器不持有 MCP_GATEWAY_ADMIN_TOKEN：所有请求走同源管理员会话，
//   由后端 super_admin 中间件校验后转发到 MCP 控制面并注入服务端令牌。
//   因此本模块与其它 admin API 一样复用 `_core.ts` 的 req()。

import { req, headers, throttledFetch } from './_core'
import { downloadSameOriginFile, exportFile } from '../utils/exportFile'

const BASE = '/api/admin/mcp'

// ── 公共类型 ─────────────────────────────────────────────────────────────

export interface McpAdapter {
  name: string
  tenant_id?: string
  display_name?: string
  description?: string
  instructions?: string
  endpoint: string
  protocol_version?: string
  auth_mode?: string
  auth_secret?: string
  capability?: string
  visibility?: string
  sensitivity?: string
  enabled: boolean
  timeout_ms?: number
  max_concurrent?: number
  rate_limit_per_min?: number
  created_at?: string
  updated_at?: string
}

export interface McpTool {
  name: string
  raw_name?: string
  adapter: string
  tenant_id?: string
  description?: string
  input_schema?: unknown
  visibility?: string
  sensitivity?: string
  class?: string
  allowed_params?: string[]
  require_approval?: boolean
  agent_id?: string
  enabled: boolean
  group?: string
  rate_limit_per_min?: number
  created_at?: string
  updated_at?: string
}

export interface McpKey {
  id: string
  tenant_id?: string
  org_id?: string
  user_id?: string
  name?: string
  prefix?: string
  status: string
  scopes?: string[]
  allowed_tools?: string[]
  denied_tools?: string[]
  allowed_adapters?: string[]
  bindings?: Record<string, boolean>
  tool_allow_enforce?: boolean
  agent_id?: string
  expires_at?: string
  created_at?: string
  last_used_at?: string
  revoked_at?: string
}

export interface McpKeySecret {
  key: McpKey
  secret: string
  note?: string
}

export interface McpAgent {
  id: string
  tenant_id?: string
  name: string
  description?: string
  model?: string
  allowed_tools?: string[]
  key_ids?: string[]
  enabled: boolean
  created_at?: string
  updated_at?: string
}

export interface McpSkill {
  id: string
  tenant_id?: string
  name: string
  description?: string
  tools?: string[]
  entry?: string
  enabled: boolean
  created_at?: string
  updated_at?: string
}

export interface McpApproval {
  id: string
  tenant_id?: string
  tool: string
  requester?: string
  reason?: string
  status: string
  decided_at?: string
  decided_by?: string
  expires_at?: string
  created_at?: string
}

export interface McpHealth {
  status: string
  version: string
  uptime_seconds: number
  adapters_total: number
  adapters_healthy: number
  adapters: {
    name: string
    endpoint?: string
    enabled: boolean
    healthy: boolean
    circuit?: string
    capability?: string
  }[]
}

export interface McpCatalogTool {
  name: string
  raw_name?: string
  description?: string
  sensitivity?: string
  class?: string
  group?: string
  require_approval?: boolean
}

export interface McpCatalogService {
  name: string
  display_name?: string
  description?: string
  capability?: string
  sensitivity?: string
  enabled: boolean
  tools?: McpCatalogTool[]
}

export interface McpAuditEvent {
  at: string
  kind: string
  outcome: string
  tenant_id?: string
  org_id?: string
  user_id?: string
  key_id?: string
  adapter?: string
  tool?: string
  reason?: string
  latency_ms?: number
  request_id?: string
}

export interface McpAuditStats {
  total: number
  by_outcome?: Record<string, number>
  by_kind?: Record<string, number>
  by_tool?: Record<string, number>
}

export interface McpAnalysisGroup {
  key: string
  calls: number
  allowed: number
  denied: number
  errors: number
  success_rate: number
  p50_latency_ms: number
  p95_latency_ms: number
  top_reasons?: { reason: string; count: number }[]
}

export interface McpAnalysisReport {
  source: string
  retained_events: number
  matched_events: number
  window?: { start?: string; end?: string }
  calls: number
  allowed: number
  denied: number
  errors: number
  success_rate: number
  p50_latency_ms: number
  p95_latency_ms: number
  dimensions: Record<string, McpAnalysisGroup[]>
  risks?: { code: string; severity: string; message: string; samples: number; ratio: number }[]
}

export interface McpRegistryStatus {
  enabled: boolean
  snapshot_count?: number
  /** Backend field is last_sync (RFC3339), not last_sync_at. */
  last_sync?: string
  last_error?: string
  next_retry_after?: string
  entries?: {
    id?: string
    name?: string
    transport?: string
    auth_mode?: string
    endpoint?: string
    enabled?: boolean
    outcome?: string
    adapter_name?: string
    tenant_id?: string
    project_id?: string
    skipped_reason?: string
    credential_resolved?: boolean
  }[]
}

// ── 健康 / 目录 ──────────────────────────────────────────────────────────

export function getMcpHealth() {
  return req<McpHealth>('GET', `${BASE}/health`)
}

export function getMcpCatalog() {
  return req<{ services: McpCatalogService[]; count: number }>('GET', `${BASE}/catalog`)
}

// ── 凭证 ────────────────────────────────────────────────────────────────

export function getMcpKeys() {
  return req<{ keys: McpKey[] }>('GET', `${BASE}/keys`)
}

export function createMcpKey(body: {
  name?: string
  scopes?: string[]
  tenant_id?: string
  expires_at?: string
  agent_id?: string
  allowed_tools?: string[]
  denied_tools?: string[]
  allowed_adapters?: string[]
  bindings?: Record<string, boolean>
  tool_allow_enforce?: boolean
}) {
  return req<McpKeySecret>('POST', `${BASE}/keys`, body)
}

export function revokeMcpKey(id: string) {
  return req<{ status: string }>('POST', `${BASE}/keys/${encodeURIComponent(id)}/revoke`)
}

export function rotateMcpKey(id: string) {
  return req<McpKeySecret>('POST', `${BASE}/keys/${encodeURIComponent(id)}/rotate`)
}

// ── 适配器 ──────────────────────────────────────────────────────────────

export function getMcpAdapters() {
  return req<{ adapters: McpAdapter[] }>('GET', `${BASE}/adapters`)
}

export function getMcpAdapter(name: string) {
  return req<McpAdapter>('GET', `${BASE}/adapters/${encodeURIComponent(name)}`)
}

export function createMcpAdapter(body: McpAdapter) {
  return req<McpAdapter>('POST', `${BASE}/adapters`, body)
}

export function updateMcpAdapter(name: string, body: McpAdapter) {
  return req<McpAdapter>('PUT', `${BASE}/adapters/${encodeURIComponent(name)}`, body)
}

export function deleteMcpAdapter(name: string) {
  return req<void>('DELETE', `${BASE}/adapters/${encodeURIComponent(name)}`)
}

export interface McpAdapterHealthCheck {
  name: string
  ok: boolean
  status_code?: number
  latency_ms: number
  endpoint?: string
  circuit?: string
  error?: string
}

/** Probe one registered adapter by name. Never send a bare URL. */
export function healthCheckMcpAdapter(name: string) {
  return req<McpAdapterHealthCheck>(
    'POST',
    `${BASE}/adapters/${encodeURIComponent(name)}/health-check`,
  )
}

// ── 工具 ────────────────────────────────────────────────────────────────

export function getMcpTools() {
  return req<{ tools: McpTool[] }>('GET', `${BASE}/tools`)
}

export function createMcpTool(body: McpTool) {
  return req<McpTool>('POST', `${BASE}/tools`, body)
}

export function updateMcpTool(name: string, body: McpTool) {
  return req<McpTool>('PUT', `${BASE}/tools/${encodeURIComponent(name)}`, body)
}

export function deleteMcpTool(name: string) {
  return req<void>('DELETE', `${BASE}/tools/${encodeURIComponent(name)}`)
}

// ── 智能体 / 技能 ────────────────────────────────────────────────────────

export function getMcpAgents() {
  return req<{ agents: McpAgent[] }>('GET', `${BASE}/agents`)
}

export function createMcpAgent(body: { name: string; description?: string }) {
  return req<McpAgent>('POST', `${BASE}/agents`, { ...body, enabled: true })
}

export function deleteMcpAgent(id: string) {
  return req<void>('DELETE', `${BASE}/agents/${encodeURIComponent(id)}`)
}

export function getMcpSkills() {
  return req<{ skills: McpSkill[] }>('GET', `${BASE}/skills`)
}

export function createMcpSkill(body: { name: string; description?: string }) {
  return req<McpSkill>('POST', `${BASE}/skills`, { ...body, enabled: true })
}

export function deleteMcpSkill(id: string) {
  return req<void>('DELETE', `${BASE}/skills/${encodeURIComponent(id)}`)
}

// ── 审批 ────────────────────────────────────────────────────────────────

export function getMcpApprovals() {
  return req<{ approvals: McpApproval[] }>('GET', `${BASE}/approvals`)
}

export function decideMcpApproval(id: string, decision: 'approved' | 'rejected', decidedBy?: string) {
  return req<McpApproval>('POST', `${BASE}/approvals/${encodeURIComponent(id)}`, {
    decision,
    decided_by: decidedBy,
  })
}

// ── 审计 / 分析 / 注册表 ─────────────────────────────────────────────────

/**
 * Filters accepted by GET /audit, /analysis and /audit/export.
 * Parameter names mirror mcp/control.go analysisFilterFromRequest verbatim.
 * `since` / `until` must be RFC3339 timestamps; sensitivity is read|write|high.
 */
export interface McpAuditFilter {
  limit?: number
  outcome?: string
  kind?: string
  agent_id?: string
  user_id?: string
  org_id?: string
  department?: string
  key_id?: string
  tool?: string
  adapter?: string
  application_code?: string
  client_profile?: string
  workload_id?: string
  team?: string
  capability?: string
  work?: string
  sensitivity?: string
  since?: string
  until?: string
}

const AUDIT_FILTER_KEYS = [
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
  'since',
  'until',
] as const

function auditQuery(params: McpAuditFilter, includeLimit: boolean): string {
  const q = new URLSearchParams()
  if (includeLimit && params.limit) q.set('limit', String(params.limit))
  for (const key of AUDIT_FILTER_KEYS) {
    const value = (params[key] || '').trim()
    if (value) q.set(key, value)
  }
  return q.toString()
}

export function getMcpAudit(params: McpAuditFilter = {}) {
  const qs = auditQuery(params, true)
  return req<{ events: McpAuditEvent[]; stats: McpAuditStats }>('GET', `${BASE}/audit${qs ? `?${qs}` : ''}`)
}

export function getMcpAnalysis(params: { outcome?: string; kind?: string } = {}) {
  const q = new URLSearchParams()
  if (params.outcome) q.set('outcome', params.outcome)
  if (params.kind) q.set('kind', params.kind)
  const qs = q.toString()
  return req<McpAnalysisReport>('GET', `${BASE}/analysis${qs ? `?${qs}` : ''}`)
}

export function getMcpRegistryStatus() {
  return req<McpRegistryStatus>('GET', `${BASE}/registry/status`)
}

export interface McpRegistryServersResponse {
  enabled: boolean
  count: number
  servers: NonNullable<McpRegistryStatus['entries']>
}

export function getMcpRegistryServers() {
  return req<McpRegistryServersResponse>('GET', `${BASE}/registry/servers`)
}

/** Timestamped NDJSON filename for audit exports. */
export function auditExportFilename(now = new Date()): string {
  const p = (n: number) => String(n).padStart(2, '0')
  const stamp =
    `${now.getUTCFullYear()}${p(now.getUTCMonth() + 1)}${p(now.getUTCDate())}` +
    `_${p(now.getUTCHours())}${p(now.getUTCMinutes())}${p(now.getUTCSeconds())}`
  return `mcp_audit_${stamp}.ndjson`
}

/**
 * Download the filtered NDJSON audit export (GET /audit/export).
 * Same filters as /audit (limit is ignored: the export is always unbounded).
 * Cookie sessions reuse the same-origin attachment download; bearer sessions
 * fetch the attachment and hand it to the shared exportFile fallback chain.
 */
export async function exportMcpAudit(params: McpAuditFilter = {}): Promise<string> {
  const qs = auditQuery(params, false)
  const url = `${BASE}/audit/export${qs ? `?${qs}` : ''}`
  const filename = auditExportFilename()
  const auth = headers('GET')
  if (!auth.Authorization) {
    const ready = await throttledFetch(url, {
      method: 'HEAD',
      credentials: 'same-origin',
      headers: auth,
    })
    if (ready.status === 200 || ready.status === 204) {
      downloadSameOriginFile(url, filename)
      return filename
    }
    if (ready.status !== 405) throw new Error(`audit export failed: HTTP ${ready.status}`)
  }
  const res = await throttledFetch(url, {
    method: 'GET',
    credentials: 'same-origin',
    headers: auth,
  })
  if (!res.ok) throw new Error(`audit export failed: HTTP ${res.status}`)
  await exportFile({ filename, blob: await res.blob() })
  return filename
}

// Managed upstream credentials are outbound only. Secret fields are write-only.
export type UpstreamKind = 'providers' | 'connections' | 'credentials'
export interface McpUpstream {
  id: string
  tenant_id: string
  managed?: boolean
  name?: string
  description?: string
  provider_id?: string
  credential_id?: string
  endpoint?: string
  enabled?: boolean
  auth_mode?: string
  connection_id?: string
  connection_ids?: string[]
  connection_count?: number
}
export type UpstreamWrite = Partial<Pick<McpUpstream,
  'name' | 'description' | 'provider_id' | 'credential_id' | 'endpoint' | 'enabled' | 'auth_mode'
>> & { auth_secret?: string }

export function upstreamApi(kind: UpstreamKind, tenant = '') {
  const url = (id?: string) => BASE + '/' + kind + (id ? '/' + encodeURIComponent(id) : '')
    + (tenant ? '?tenant=' + encodeURIComponent(tenant) : '')
  return {
    async list() {
      const result = await req<Record<UpstreamKind, McpUpstream[]>>('GET', url(), undefined, { cacheTtlMs: 0 })
      return result[kind]
    },
    detail: (id: string) => req<McpUpstream>('GET', url(id), undefined, { cacheTtlMs: 0 }),
    create: (body: UpstreamWrite) => req<McpUpstream>('POST', url(), body),
    update: (id: string, body: UpstreamWrite) => req<McpUpstream>('PUT', url(id), body),
    remove: (id: string) => req<void>('DELETE', url(id)),
  }
}

// Resolve the associations reported by this resource, even if the connection
// list was loaded just before another administrator changed a binding.
export function upstreamBindings(row: McpUpstream, connections: McpUpstream[]) {
  if (row.connection_count !== undefined) {
    const names = connections.filter(c => c.provider_id === row.id).map(c => c.name)
    return row.connection_count === names.length ? names.join(', ') : String(row.connection_count)
  }
  const ids = row.connection_ids || (row.connection_id ? [row.connection_id] : [])
  return ids.map(id => connections.find(c => c.id === id)?.name || id).join(', ')
}
