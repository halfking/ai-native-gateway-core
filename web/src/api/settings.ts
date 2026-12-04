import { req } from './_core'

// settings.ts — v6.0 audit T12 (2026-06-22)
// Platform-wide Settings (settings_kv table) and tenant-level overrides
// (tenant_settings_kv). Settings are typed (enum / int / float / bool /
// string / url / duration) and the spec carries a danger_level so the
// admin UI can warn before applying a "level 3" change.
//
// All writes go through audit (settings_audit); the history endpoint
// surfaces the audit log per key.

export type SettingType = 'enum' | 'int' | 'float' | 'bool' | 'string' | 'url' | 'duration'
export type SettingScope = 'platform' | 'tenant'

export interface SettingSpec {
  key: string
  env_name: string
  type: SettingType
  scope: SettingScope
  category: string
  default: any
  options?: string[]
  min?: number
  max?: number
  description: string
  danger_level: 0 | 1 | 2 | 3
  hot_reload: boolean
  observability?: string
}

export interface SettingItem extends SettingSpec {
  value: any
  source: 'db' | 'env' | 'default' | ''
}

export interface SettingAuditEntry {
  id: number
  setting_key: string
  tenant_id?: string
  action: 'update' | 'rollback' | 'delete'
  old_value?: any
  new_value?: any
  operator_user: string
  operator_role: string
  client_ip?: string
  created_at: string
}

export function listSettings(params: { category?: string } = {}) {
  const qs = new URLSearchParams()
  if (params.category) qs.set('category', params.category)
  const s = qs.toString()
  return req<{ items: SettingItem[] }>('GET', `/api/admin/settings${s ? '?' + s : ''}`)
}

export function getSetting(key: string) {
  return req<{ spec: SettingSpec; value: any; source: string }>('GET', `/api/admin/settings/${key}`)
}

// updateSpecSetting：老 settings_kv spec 链的 PUT（/api/admin/settings/{key}）。
// ★ 2026-12-04 机械修并行车道 e71811530a 引入的「同文件双 export updateSetting」
// vue-tsc 硬红（TS2323，双树对照证实纯净 HEAD 同红）：两处语义不同端点不同
// （本函数 = settings_kv spec 链；274 行的 updateSetting = system-settings 新端点），
// 各有消费者 ⇒ 改名共存而不是删一处。唯一调用方 OutputComplianceView 已同步改名。
export function updateSpecSetting(key: string, body: { value: any }) {
  return req<{ status: string; old_value?: any; new_value: any; applied_at: string }>(
    'PUT', `/api/admin/settings/${key}`, body)
}

export function rollbackSetting(key: string) {
  return req<{ status: string; rolled_back_to: any }>('POST', `/api/admin/settings/${key}/rollback`)
}

export function getSettingHistory(key: string) {
  return req<{ items: SettingAuditEntry[] }>('GET', `/api/admin/settings/${key}/history`)
}

export function updateTenantSetting(tenantID: string, key: string, body: { value: any }) {
  return req<{ status: string; new_value: any }>(
    'PUT', `/api/admin/tenant-settings/${encodeURIComponent(tenantID)}/${key}`, body)
}

export function getTenantSetting(tenantID: string, key: string) {
  return req<{ spec: SettingSpec; value: any; source: string }>(
    'GET', `/api/admin/tenant-settings/${encodeURIComponent(tenantID)}/${key}`)
}

// ── 基础设置（2026-11-20 基础设置轮）──────────────────────────────────
// GET /api/admin/basic-config：系统级公共配置的分组聚合面。
// 写通道不另造：保存仍走 updateSetting（校验+审计+权限门+热应用都在那条路）。

export interface BasicSettingEntry {
  key: string
  group: 'identity' | 'storage' | 'schedules'
  type: string
  options?: string[]
  default: any
  editable: boolean
  value: any
  source: string
  hot_reload: boolean
  danger_level: number
  description: string
}

export interface BasicInfraFacts {
  instance_id: string
  redis: { configured: boolean; addr: string; db: string }
  database: { configured: boolean; source: string; host?: string; database?: string; user?: string }
  attachment_dir_env: string
  cache_dir_env: string
  reload_hint: string
}

export interface BasicConfigResp {
  groups: Array<{ id: string; items: BasicSettingEntry[] }>
  infra: BasicInfraFacts
}

export function getBasicConfig() {
  return req<BasicConfigResp>('GET', '/api/admin/basic-config')
}

// ── 环境变量展示（2026-12-03）──────────────────────────────────────────
// GET /api/admin/env-vars：展示所有环境变量配置，敏感值已脱敏。

export interface EnvVarItem {
  key: string
  value: string
  category: string
  description: string
  sensitive: boolean
  source: string
}

export interface EnvVarsResponse {
  items: EnvVarItem[]
  config_file_path: string
  config_file_exists: boolean
  collected_at: string
}

export function getEnvVars() {
  return req<EnvVarsResponse>('GET', '/api/admin/env-vars')
}

// ── 认证配置管理（2026-12-03）────────────────────────────────────────
// GET/PUT /api/admin/auth-config：认证体系配置（原生/Casdoor）。
// POST /api/admin/auth-config/test：测试 Casdoor 连接。
// POST /api/admin/auth-config/switch：切换认证模式。

export interface NativeAuthStatus {
  enabled: boolean
  user_count: number
}

export interface CasdoorAuthConfig {
  configured: boolean
  endpoint: string
  client_id: string
  organization: string
  application: string
  test_status: 'untested' | 'testing' | 'success' | 'failed'
  test_message: string
  test_time?: string
}

export interface AuthConfigResponse {
  mode: 'native' | 'casdoor'
  native: NativeAuthStatus
  casdoor: CasdoorAuthConfig
}

export interface CasdoorTestConfig {
  endpoint: string
  client_id: string
  client_secret: string
  organization: string
  application: string
}

export interface CasdoorTestResponse {
  success: boolean
  message: string
  details?: Record<string, any>
}

export function getAuthConfig() {
  return req<AuthConfigResponse>('GET', '/api/admin/auth-config')
}

export function updateAuthConfig(body: { casdoor: CasdoorTestConfig }) {
  return req<{ status: string; message: string }>('PUT', '/api/admin/auth-config', body)
}

export function testAuthConfig(body: { config: CasdoorTestConfig }) {
  return req<CasdoorTestResponse>('POST', '/api/admin/auth-config/test', body)
}

export function switchAuthMode(body: { mode: 'native' | 'casdoor'; confirm_token: string }) {
  return req<{
    success: boolean
    old_mode: string
    new_mode: string
    effective_at: string
    note: string
  }>('POST', '/api/admin/auth-config/switch', body)
}
