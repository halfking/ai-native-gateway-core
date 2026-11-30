import { req } from './_core'

// opsOverview.ts — 运维总览（`GET /api/admin/ops/overview`）的前端契约。
//
// ★★ 本文件在 2026-12-01 L211 轮**整体重写**（★ 旧版 12 路里 8 路与后端不符 ★）★★
//
// ★★ **旧版错在哪（★ 逐路实测对拍，★ 后果是「多段整段不渲染」 ★）★★
//
//	★ 后端 `admin/ops_overview.go` 的 `buildOpsOverviewPayload`（★ `:85-115` ★）
//	  并行跑 11 个 query helper ＋ `generated_at` ⇒ ★★ **12 个顶层键** ★★
//	★★ 旧版把它写成 8 种不同形状 ⇒ ⇒ 后果（★ 全部用户可见 ★）：
//	  ① `region_stats` —— 后端返回**数组**，旧版声明**对象** ⇒ 「区域分布」整段不渲染
//	  ② `data_plane_tables` —— 后端返回**对象**，旧版声明**数组** ⇒ 「数据面表规模」整段不渲染
//	  ③ `recent_faults` —— 后端返回 **`{events,total}`**，旧版声明**数组** ⇒ 恒显示「0 条」＋ 表格不渲染
//	  ④ `recent_upgrades` —— 后端返回 **`{items,total}`**，旧版声明**数组** ⇒ 整段不渲染
//	  ⑤ `fault_stats` —— 后端只有 **`open_events`** 一个键，旧版声明的 4 个键**全不存在** ⇒ 三值全「—」
//	  ⑥ `download_stats` —— 旧版的 `by_channel`/`last_24h` **后端不返回** ⇒ 「—」
//	  ⑦ `runtime_metrics_summary` —— 后端返回**数组**，旧版声明**对象** ⇒ 四值全「—」
//	  ⑧ `deployment_nodes` —— 后端主键是 `instance_id`，旧版写 `node_id` ⇒ 「节点 ID」列空白
//
// ★★ **本版的口径来源（★ 一条来源，不是抄多处 ★）★★
//
//	★ 后端 `admin/ops_overview.go` 是**唯一真源**（★ 11 个 helper 的返回形状 ★）
//	★ 本文件的形状与**移动端那份**（★ `web-mobile/src/api/opsOverview.ts` ★）逐字一致
//	  —— ★★ 因为移动端那份是**逐路核对过 Go 的**（★ 含 `unwrapOpsOverview` 的响应校验 ★）
//	★ ⇒ ★ 两端是**两个独立部署的前端**（★ 仓内无跨端共享位置 ★）⇒ ⇒ **只能各写一份**
//	  ⇒ ⇒ ★★ **一致性由 Go 侧门 `internal/frontendcontractguard` 对拍保证**
//	  （★ C6 双端 payload 键集一致 ＋ C7 双端数据面表键集一致 ＋ C8 双端统计子结构键集一致 ★★）
//
// ★★ **本文件不含响应校验（★ 与移动端 `unwrapOpsOverview` 的差别 ★）★★
//
//	★ 移动端那份**校验响应**（★ 必检键 ＋ 类型检查 ★）⇒ ★ 桌面端**尚未**接入该层
//	  ⇒ ⇒ ★ **诚实登记**：★ 桌面端的响应形状**只靠 TS 声明 + Go 侧门对拍**约束
//	  ⇒ ⇒ ★ 「接入响应校验」登记为桌面端后续项（★ 不在本轮改动面 ★）。

/** ★ 数据面表的键集（★ 后端 `queryOpsDataPlaneTables` 的 6 个表名，★ admin/ops_overview.go:271-296 ★）。 */
export const OPS_DATA_PLANE_KEYS = [
  'gateway_instances',
  'instance_heartbeats',
  'download_events',
  'offline_activation_requests',
  'license_devices',
  'licenses',
] as const

export interface OpsCenterStats {
  total_instances: number
  online_instances: number
  offline_instances: number
  degraded_instances: number
}

/** `region_stats` 的一行（★ 后端返回的是**数组** ★）。 */
export interface OpsRegionStat {
  region: string
  total_instances: number
  online_instances: number
  offline_instances: number
  degraded_instances: number
  /** ★ 键缺失 ⇔ 该 region 无心跳记录（★ 后端有 `!= nil` 守卫 ★）。 */
  last_heartbeat?: string
  /** ★ 只在「库里有记录但当前查不到」的占位行上出现。 */
  missing?: true
}

export interface OpsDeploymentNode {
  instance_id: string
  hostname: string
  ip_address: string
  region: string
  version: string
  build_seq: number
  status: string
  started_at: string
  last_heartbeat: string
}

/** `data_plane_tables` 的值（★ 某个表查询失败时该值为 **-1**（★ 失败哨兵 ★）★）。 */
export type OpsDataPlaneCount = Record<(typeof OPS_DATA_PLANE_KEYS)[number], number>

export interface OpsOfflineRequest {
  license_key: string
  hardware_hash: string
  instance_id: string
  device_name: string
  request_id: string
  timestamp: string
  created_at: string
  status: string
  approved_at?: string
  activation_code?: string
}

/** `fault_stats` —— 后端**只有** `open_events` 一个键。 */
export interface OpsFaultStats {
  open_events: number
}

export interface OpsRecentFault {
  id: number
  rule_id: number
  rule_name: string
  severity: string
  status: string
  title: string
  description: string
  source: string
  detected_at: string
}

/** ★ 容器键是 `events`（★ 不是 `items` ★）。 */
export interface OpsRecentFaultsSection {
  events: OpsRecentFault[]
  total: number
}

export interface OpsRecentUpgrade {
  instance_id: string
  status: string
  version: string
  started_at: string
  completed_at?: string
}

/** ★ 容器键是 `items`（★ 不是 `events` ★）。 */
export interface OpsRecentUpgradesSection {
  items: OpsRecentUpgrade[]
  total: number
}

export interface OpsDownloadStats {
  today_downloads: number
  week_downloads: number
  total_downloads: number
  supporter_count: number
}

/** `runtime_metrics_summary` 的一行（★ 后端返回的是**数组** ★）。 */
export interface OpsRuntimeMetric {
  instance_id: string
  hostname: string
  region: string
  version: string
  status: string
  avg_cpu_pct: number
  avg_mem_pct: number
  avg_tps: number
  max_p99_ms: number
  /** ★ 可能是**裸 `null`**（★ 后端没做判空守卫 ★）。 */
  last_update: string | null
}

/**
 * 运维总览的响应：**开放形状**。
 *
 * ★★ 只有 `generated_at` 恒在；十一个子查询键各自可能出现或缺失 ★★
 *（★ 后端某个 helper 出错时该键**整体缺失**、★ 其余键照常返回 ★）。
 */
export interface OpsOverviewResponse {
  generated_at: string
  center_stats?: OpsCenterStats
  region_stats?: OpsRegionStat[]
  deployment_nodes?: OpsDeploymentNode[]
  data_plane_tables?: OpsDataPlaneCount
  license_total?: number
  offline_requests?: OpsOfflineRequest[]
  fault_stats?: OpsFaultStats
  recent_faults?: OpsRecentFaultsSection
  recent_upgrades?: OpsRecentUpgradesSection
  download_stats?: OpsDownloadStats
  runtime_metrics_summary?: OpsRuntimeMetric[]
}

/**
 * 拉取运维总览 12 路综合 payload。
 *
 * ★ 端点：`GET /api/admin/ops/overview`（★ 后端 15s 缓存 ★）。
 * ★ `refreshedAt` 是**客户端合成**的本地时间（★ 后端不返回该键 ★）。
 */
export async function getOpsOverview(): Promise<OpsOverviewResponse & { refreshedAt: string }> {
  const data = await req<OpsOverviewResponse>('GET', '/api/admin/ops/overview')
  return { ...data, refreshedAt: new Date().toISOString() }
}
