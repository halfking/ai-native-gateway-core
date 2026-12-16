import { req, ApiError } from './_core'

// windowQuota.ts — Window Quota Management API (2026-12-06)
// 
// 窗口配额管理：为 token_plan 计费模式的租户提供 5 小时/周/月窗口限额的
// 配置、读数与策略管理。
//
// Backend: admin/billing_handlers.go#handleBillingQuotasGet (?window= 形态)
//          maas/billing/admin_api.go#GetWindowQuotaUsage
//          maas/billing/window_quota_config_lister.go

// ============================================================================
// 类型定义
// ============================================================================

/**
 * 窗口类型（三选一，与后端 WindowKind 枚举对齐）
 */
export type WindowKind = 'five_hour' | 'weekly' | 'monthly'

/**
 * 超额策略（三选一，与后端 OveragePolicy 枚举对齐）
 */
export type OveragePolicy = 'bill' | 'warn' | 'block'

/**
 * 窗口配额单项配置
 */
export interface WindowQuotaSpec {
  limit_credits: number // 积分限额；0 = 不限
  overage_policy: OveragePolicy // 超额后的处理策略
}

/**
 * 窗口配额完整配置（写入 billing_configs.engine_config.window_quotas）
 */
export interface WindowQuotasConfig {
  five_hour?: WindowQuotaSpec
  weekly?: WindowQuotaSpec
  monthly?: WindowQuotaSpec
}

/**
 * 单窗口使用读数（来自 GET /api/admin/billing/quotas/:tenant_id?window=...）
 */
export interface WindowQuotaUsage {
  tenant_id: string
  window: WindowKind
  limit: number // 0 = 不限
  used: number // 已使用积分
  remaining: number // 剩余积分；-1 = 不限（limit=0 时的哨兵）
  utilization: number // 使用率（百分比，0-100）；limit=0 时恒 0
  overage_policy: OveragePolicy
  period_start: string // RFC3339 格式时间戳
  period_end: string // RFC3339 格式时间戳
}

/**
 * 三窗口聚合读数（前端聚合，非后端返回）
 */
export interface WindowQuotaUsageSummary {
  tenant_id: string
  five_hour?: WindowQuotaUsage
  weekly?: WindowQuotaUsage
  monthly?: WindowQuotaUsage
  fetched_at: string // 本地获取时间戳
}

// ============================================================================
// API 客户端函数
// ============================================================================

/**
 * 获取指定窗口的使用情况
 * 
 * @param tenantId 租户 ID
 * @param window 窗口类型
 * @returns 单窗口使用读数
 * 
 * @example
 * const usage = await getWindowQuotaUsage('tenant-123', 'five_hour')
 * console.log(`Used: ${usage.used}, Remaining: ${usage.remaining}`)
 */
export async function getWindowQuotaUsage(
  tenantId: string,
  window: WindowKind
): Promise<WindowQuotaUsage> {
  return req<WindowQuotaUsage>(
    'GET',
    `/api/admin/billing/quotas/${encodeURIComponent(tenantId)}?window=${window}`
  )
}

/**
 * 获取三个窗口的聚合读数（并行发起三个请求）
 * 
 * @param tenantId 租户 ID
 * @returns 三窗口聚合读数
 * 
 * @example
 * const summary = await getWindowQuotaUsageSummary('tenant-123')
 * if (summary.five_hour && summary.five_hour.utilization > 80) {
 *   console.warn('5小时窗口使用率超 80%')
 * }
 */
export async function getWindowQuotaUsageSummary(
  tenantId: string
): Promise<WindowQuotaUsageSummary> {
  const windows: WindowKind[] = ['five_hour', 'weekly', 'monthly']
  
  // 并行请求三个窗口（失败不阻塞其他窗口）
  const results = await Promise.allSettled(
    windows.map(w => getWindowQuotaUsage(tenantId, w))
  )
  
  const summary: WindowQuotaUsageSummary = {
    tenant_id: tenantId,
    fetched_at: new Date().toISOString()
  }
  
  results.forEach((result, idx) => {
    const window = windows[idx]
    if (result.status === 'fulfilled') {
      summary[window] = result.value
    }
    // rejected 时该窗口字段为 undefined（前端可选渲染）
  })
  
  return summary
}

/**
 * 计费配置响应（后端 GET /api/admin/billing/configs/:tenant_id 的扁平
 * snake_case 形状；2026-12-16 修复：后端原返回 Go 字段名且包 {"config":…}，
 * 前端按顶层 snake_case 读恒 undefined）。
 */
export interface BillingConfigResponse {
  tenant_id: string
  billing_mode: string
  plan_id?: number
  engine_config: Record<string, any>
  cache_priority?: number
  cache_ttl_seconds?: number
  preload_hint?: boolean
}

/**
 * 窗口配额 7 天真实用量趋势点（来自 usage_facts 按 UTC 日聚合）
 */
export interface WindowQuotaTrendPoint {
  date: string // YYYY-MM-DD
  requests: number
  tokens: number
  credits: number
}

export interface WindowQuotaTrendResponse {
  tenant_id: string
  days: number
  points: WindowQuotaTrendPoint[]
}

/**
 * 获取租户的计费配置（含窗口配额配置）
 * 
 * 注意：此函数复用已有的 /api/admin/billing/configs/:tenant_id 端点，
 * 窗口配额配置在 engine_config.window_quotas 字段中。
 * 
 * @param tenantId 租户 ID
 * @returns 计费配置对象（需从 engine_config 中提取 window_quotas）
 */
export async function getBillingConfig(tenantId: string): Promise<BillingConfigResponse> {
  return req<BillingConfigResponse>(
    'GET',
    `/api/admin/billing/configs/${encodeURIComponent(tenantId)}`
  )
}

export function isBillingConfigNotFound(e: unknown): boolean {
  return e instanceof ApiError && e.status === 404
}

/** GET /api/admin/billing/configs/:tenant 404 时的新建底稿（token_plan + 空引擎配置）。 */
export function newDefaultBillingConfig(tenantId: string): BillingConfigResponse {
  return {
    tenant_id: tenantId,
    billing_mode: 'token_plan',
    engine_config: {},
    cache_priority: 5,
    cache_ttl_seconds: 300,
    preload_hint: false
  }
}

/**
 * 更新租户的窗口配额配置
 *
 * 2026-12-16 写路径修复（4 处断链中的 #1/#2/#3）：
 *   - 方法改为后端已注册的 PUT（原 PATCH 在现网返回 405）；
 *   - 载荷携带 billing_mode / plan_id / cache_priority / cache_ttl_seconds
 *    （原只发 engine_config ⇒ 后端 400 invalid billing_mode 或 CHECK 违约）；
 *   - 先读取既有配置再合并 engine_config（保留其它引擎字段）。
 *   - 2026-12-16 复审修复：GET 404（尚无 billing_configs 行）回退默认底稿，
 *     由 PUT upsert 创建配置行，新租户配置页可用。
 *
 * @param tenantId 租户 ID
 * @param windowQuotas 窗口配额配置
 */
export async function updateWindowQuotasConfig(
  tenantId: string,
  windowQuotas: WindowQuotasConfig
): Promise<void> {
  // 1. 读取现有配置；404（该租户尚无 billing_configs 行，现网全部租户如此）
  //    ⇒ 用默认 token_plan 底稿，后端 PUT 的 upsert 负责创建配置行。
  let config: BillingConfigResponse
  try {
    config = await getBillingConfig(tenantId)
  } catch (e) {
    if (!isBillingConfigNotFound(e)) throw e
    config = newDefaultBillingConfig(tenantId)
  }

  // 2. 合并 window_quotas 到 engine_config
  const updatedEngineConfig = {
    ...(config.engine_config || {}),
    window_quotas: windowQuotas
  }

  // 3. 提交完整配置（PUT；缺省字段同时带上既有值，后端也会按安全默认补齐）
  await req<void>(
    'PUT',
    `/api/admin/billing/configs/${encodeURIComponent(tenantId)}`,
    {
      billing_mode: config.billing_mode,
      ...(config.plan_id != null ? { plan_id: config.plan_id } : {}),
      engine_config: updatedEngineConfig,
      cache_priority: config.cache_priority ?? 5,
      cache_ttl_seconds: config.cache_ttl_seconds ?? 300,
      preload_hint: config.preload_hint ?? false
    }
  )
}

/**
 * 获取租户最近 N 天真实用量趋势（usage_facts 按 UTC 日聚合）。
 *
 * 2026-12-16 监控面修复：替换原前端 Math.random() 假趋势。
 */
export async function getWindowQuotaTrend(
  tenantId: string,
  days = 7
): Promise<WindowQuotaTrendResponse> {
  return req<WindowQuotaTrendResponse>(
    'GET',
    `/api/admin/billing/quotas/${encodeURIComponent(tenantId)}/window-trend?days=${days}`
  )
}

// ============================================================================
// 工具函数
// ============================================================================

/**
 * 判断窗口是否已配置限额
 */
export function hasWindowLimit(usage: WindowQuotaUsage): boolean {
  return usage.limit > 0
}

/**
 * 判断窗口是否已超限
 */
export function isWindowOverLimit(usage: WindowQuotaUsage): boolean {
  return hasWindowLimit(usage) && usage.used > usage.limit
}

/**
 * 判断窗口是否接近超限（默认阈值 80%）
 */
export function isWindowNearLimit(
  usage: WindowQuotaUsage,
  threshold = 80
): boolean {
  return hasWindowLimit(usage) && usage.utilization >= threshold
}

/**
 * 格式化窗口名称（用于 UI 显示）
 *
 * ★ 2026-12-06（L378 轮审计 · D5）修正：
 *   本函数请求的 `windowQuota.window.{fiveHour,weekly,monthly}` 三键
 *   **在 8 个语言包里一个都不存在** ⇒ vue-i18n 取不到值时**原样返回键路径**
 *   ⇒ 界面上直接显示 "windowQuota.window.fiveHour" 这种裸键名。
 *   ⇒ 三键已于本轮补进 8 个语言包（`web/src/locales/<loc>/windowQuota.ts`）。
 *   ★ 这类「动态键 ⇒ 键缺失」缺陷逃过了 keys_referenced 门：
 *     该门只查**字面量**引用，而这里的键是 `keyMap[window]` 拼出来的。
 */
export function formatWindowName(window: WindowKind, t: (key: string) => string): string {
  const keyMap: Record<WindowKind, string> = {
    five_hour: 'windowQuota.window.fiveHour',
    weekly: 'windowQuota.window.weekly',
    monthly: 'windowQuota.window.monthly'
  }
  return t(keyMap[window])
}

/**
 * 格式化超额策略（用于 UI 显示）
 *
 * ★ 2026-12-06（L378 轮审计 · D6）修正：
 *   旧形态请求 `windowQuota.policy.{bill,warn,block}`，而 8 个语言包里这三个键
 *   的值是**对象**（`{ label: '…' }`）⇒ vue-i18n 对对象值不取消息、
 *   **原样返回键路径** ⇒ 界面上显示 "windowQuota.policy.bill" 这种裸键名。
 *   ⇒ 改为请求叶子键 `….label`（与 WindowQuotaConfigView.vue 里直连的写法一致）。
 */
export function formatOveragePolicy(
  policy: OveragePolicy,
  t: (key: string) => string
): string {
  const keyMap: Record<OveragePolicy, string> = {
    bill: 'windowQuota.policy.bill.label',
    warn: 'windowQuota.policy.warn.label',
    block: 'windowQuota.policy.block.label'
  }
  return t(keyMap[policy])
}

// ============================================================================
// 三级配额 API（租户、组织、用户）
// ============================================================================

/**
 * 组织级别配额信息
 */
export interface OrgQuotaInfo {
  org_id: number
  org_name: string
  balance_credits: number
  limit_credits?: number
  utilization?: number
}

/**
 * 用户级别配额信息
 */
export interface UserQuotaInfo {
  user_id: number
  username: string
  balance_credits: number
  limit_credits?: number
  utilization?: number
}

/**
 * 三级配额聚合视图
 */
export interface ThreeTierQuotaSummary {
  tenant_id: string
  tenant_balance: number
  tenant_limit?: number
  organizations: OrgQuotaInfo[]
  users: UserQuotaInfo[]
  timestamp: string
}

/**
 * 获取单个组织的配额信息（org 钱包读数）
 *
 * ★ 路径口径（2026-12-06 契约对拍轮 D6 实测订正）：
 *   后端注册的是 `/api/admin/orgs/{id}/quotas`（admin/handler.go:1257 注册
 *   `/api/admin/orgs/` 前缀，admin/orgs.go#handleOrgs 按 sub 分流到
 *   handleOrgQuotasList），**不是** `/api/admin/billing/orgs/...`。
 *   原前端路径 `/api/admin/billing/orgs/{id}/quotas` 实测在真实 mux 上
 *   匹配到的 registered-pattern 为空 ⇒ 404 ⇒ 接口恒失败。
 *
 * @param orgId 组织 ID（后端按 organizations.id 查，不是租户码）
 * @returns 组织配额列表（后端返回单元素数组）
 */
export async function getOrgQuotas(orgId: number): Promise<OrgQuotaInfo[]> {
  return req<OrgQuotaInfo[]>(
    'GET',
    `/api/admin/orgs/${orgId}/quotas`
  )
}

/**
 * 获取指定组织的所有用户配额信息
 *
 * ★ 路径口径（同上）：`/api/admin/orgs/{id}/users/quotas`。
 *
 * @param orgId 组织 ID
 * @returns 用户配额列表
 */
export async function getUserQuotasByOrg(orgId: number): Promise<UserQuotaInfo[]> {
  return req<UserQuotaInfo[]>(
    'GET',
    `/api/admin/orgs/${orgId}/users/quotas`
  )
}

/**
 * 获取租户的三级配额聚合视图
 *
 * ★ 路径口径（2026-12-06 契约对拍轮 D6 实测订正）：
 *   三级聚合在后端是 `/api/admin/billing/quotas/{tenant}/summary`
 *   （admin/billing_handlers.go#handleBillingQuota 按两段 split 分流到
 *   handleBillingThreeTierSummary）。原前端路径
 *   `/api/admin/billing/quotas/{tenant}?tier=all` 只有**一段** ⇒ 走
 *   billingAPI.GetQuotaUsage 分支 ⇒ 返回的是「配额使用」形状，
 *   **不含 organizations/users** ⇒ 调用点读到 undefined ⇒ 界面静默为空
 *   （不报错，最难发现的一类）。
 *
 * @param tenantId 租户码（tenant code）
 * @returns 三级配额聚合信息
 */
export async function getThreeTierQuotaSummary(
  tenantId: string
): Promise<ThreeTierQuotaSummary> {
  return req<ThreeTierQuotaSummary>(
    'GET',
    `/api/admin/billing/quotas/${encodeURIComponent(tenantId)}/summary`
  )
}

/**
 * 获取剩余配额（考虑三级优先级：租户 > 组织 > 用户）
 * 
 * @param tenantBalance 租户剩余配额
 * @param orgBalance 组织剩余配额
 * @param userBalance 用户剩余配额
 * @returns 实际可用配额（三级中的最小值）
 */
export function getRemainingQuota(
  tenantBalance: number,
  orgBalance: number,
  userBalance: number
): number {
  // 返回三级中的最小值（瓶颈原则）
  return Math.min(tenantBalance, orgBalance, userBalance)
}

/**
 * 判断是否超过任何级别限额
 */
export function isOverLimitAnyTier(
  tenantBalance: number,
  orgBalance: number,
  userBalance: number
): boolean {
  return tenantBalance < 0 || orgBalance < 0 || userBalance < 0
}
