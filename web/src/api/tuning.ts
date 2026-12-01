import { req } from './_core'

// tuning.ts — v6.0 audit T12 (2026-06-22)
// Auto-route analytics + admin tuning surfaces. The auto-router
// evaluates different routing strategies (Phase 5) and A/B-tests them
// against a baseline; the endpoints here surface the verdict, per-
// strategy correlation breakdowns, and admin overrides (pin/ban
// a model for a given task_type × profile combo).
//
// Data Lifecycle endpoints (hot/warm/cold/expired data + cleanup
// preview) live at the bottom of this file because they share the
// "admin observability" theme.

export interface StrategySummaryRow {
  strategy: string
  total: number
  avg_quality: number
  avg_success: number
  avg_latency: number
  avg_cost: number
  drift_rate: number
}

export interface StrategyBreakdownRow {
  strategy: string
  task_type: string
  total: number
  avg_quality: number
  avg_success: number
}

export interface StrategyResponse {
  window_days: number
  summary: StrategySummaryRow[]
  breakdown: StrategyBreakdownRow[]
  ab_verdict: 'pattern_layered_wins' | 'baseline_heuristic_wins' | 'no_significant_difference' | 'insufficient_samples' | 'ab_test_disabled'
  ab_enabled: boolean
  ab_baseline_pct: number
  generated_at: string
}

export function getTuningStrategies(days = 7) {
  return req<StrategyResponse>('GET',
    `/api/admin/auto-route/tuning/strategies?days=${days}`)
}

export interface CorrelationRow {
  label: string
  samples: number
  success_rate: number
  avg_latency_ms: number
  avg_cost_usd: number
  avg_quality?: number
}

export interface CorrelationRowMT {
  model: string
  task_type: string
  samples: number
  success_rate: number
  avg_latency_ms: number
  avg_cost_usd: number
}

export interface CorrelationVerdict {
  task_type: string
  model: string
  success_rate: number
  avg_latency_ms: number
  rank: number
}

export interface AutoRouteCorrelationsResponse {
  window_days: number
  by_model: CorrelationRow[]
  by_strategy: CorrelationRow[]
  by_task_type: CorrelationRow[]
  by_model_task: CorrelationRowMT[]
  verdict: CorrelationVerdict[]
  generated_at: string
}

export function getAutoRouteCorrelations(params: {
  days?: number
  start_date?: string
  end_date?: string
  min_samples?: number
} = {}) {
  const q = new URLSearchParams()
  if (params.days) q.set('days', String(params.days))
  if (params.start_date) q.set('start_date', params.start_date)
  if (params.end_date) q.set('end_date', params.end_date)
  if (params.min_samples) q.set('min_samples', String(params.min_samples))
  const path = '/api/admin/auto-route/correlations' + (q.toString() ? '?' + q : '')
  return req<AutoRouteCorrelationsResponse>('GET', path)
}

export interface RoutingOverride {
  id: number
  task_type: string
  profile: string
  mode: 'pin' | 'ban'
  model_chosen?: string
  reason: string
  created_by?: string
  expires_at?: string
  created_at: string
  updated_at: string
}

export interface RoutingOverridesResponse {
  overrides: RoutingOverride[]
  count: number
  filter: { task_type: string; profile: string; active: string }
}

export interface RoutingOverrideCreate {
  task_type: string
  profile?: string
  mode: 'pin' | 'ban'
  model_chosen?: string
  reason: string
  expires_at?: string
}

export function getRoutingOverrides(params: {
  active?: boolean
  task_type?: string
  profile?: string
} = {}) {
  const q = new URLSearchParams()
  if (params.active) q.set('active', 'true')
  if (params.task_type) q.set('task_type', params.task_type)
  if (params.profile) q.set('profile', params.profile)
  const path = '/api/admin/routing/overrides' + (q.toString() ? '?' + q : '')
  return req<RoutingOverridesResponse>('GET', path)
}

export function createRoutingOverride(body: RoutingOverrideCreate) {
  return req<{ id: number; status: string; message: string }>('POST',
    '/api/admin/routing/overrides', body)
}

export function deleteRoutingOverride(id: number) {
  return req<{ id: number; status: string; note: string }>('DELETE',
    `/api/admin/routing/overrides/${id}`)
}

export function extendRoutingOverride(id: number, expires_at: string | null) {
  return req<{ id: number; status: string }>('PATCH',
    `/api/admin/routing/overrides/${id}/extend`, { expires_at })
}

// ── task_default_routing (explicit default routing) ──────────────

export interface RoutingDefault {
  id: number
  task_type: string
  profile: string
  tier: 'primary' | 'secondary' | 'fallback'
  canonical_model: string
  tenant_id?: string | null
  priority: number
  reason: string
  created_by?: string
  expires_at?: string
  created_at: string
  updated_at: string
}

export interface RoutingDefaultsResponse {
  defaults: RoutingDefault[]
  count: number
  filter: { task_type: string; profile: string; active: string }
}

export interface RoutingDefaultCreate {
  task_type: string
  profile?: string
  tier?: 'primary' | 'secondary' | 'fallback'
  canonical_model: string
  tenant_id?: string | null
  priority?: number
  reason?: string
  expires_at?: string
}

export interface RoutingDefaultUpdate {
  tier?: 'primary' | 'secondary' | 'fallback'
  priority?: number
  reason?: string
  profile?: string
  canonical_model?: string
  tenant_id?: string | null
  clear_tenant?: boolean
  expires_at?: string | null
  clear_expires?: boolean
}

export function getRoutingDefaults(params: { active?: boolean; task_type?: string; profile?: string } = {}) {
  const q = new URLSearchParams()
  if (params.active) q.set('active', 'true')
  if (params.task_type) q.set('task_type', params.task_type)
  if (params.profile) q.set('profile', params.profile)
  const path = '/api/admin/auto-route/defaults' + (q.toString() ? '?' + q : '')
  return req<RoutingDefaultsResponse>('GET', path)
}

export function createRoutingDefault(body: RoutingDefaultCreate) {
  return req<{ id: number; status: string; message: string }>('POST', '/api/admin/auto-route/defaults', body)
}

export function updateRoutingDefault(id: number, body: RoutingDefaultUpdate) {
  return req<{ id: number; status: string }>('PATCH', `/api/admin/auto-route/defaults/${id}`, body)
}

export function deleteRoutingDefault(id: number) {
  return req<{ id: number; status: string }>('DELETE', `/api/admin/auto-route/defaults/${id}`)
}

export interface RoutingDefaultAuditRow {
  id: number
  ts: string
  action: 'insert' | 'update' | 'delete'
  routing_id?: number
  task_type?: string
  profile?: string
  tier?: string
  canonical_model?: string
  tenant_id?: string | null
  priority?: number
  reason?: string
  expires_at?: string
  actor?: string
}

export function getRoutingDefaultsAudit() {
  return req<{ audit: RoutingDefaultAuditRow[]; count: number }>('GET', '/api/admin/auto-route/defaults/audit')
}


export interface QualityCorrelationRow {
  bucket: string
  samples: number
  success_rate: number
  avg_latency_ms: number
  avg_quality: number
  avg_cost_usd: number
}

export interface QualityCorrelationInsight {
  predictor: 'prompt_length' | 'tools' | 'images' | 'code_block'
  buckets: number
  samples: number
  correlation: number
  abs_r: number
  interpretation: string
}

export interface QualityCorrelationResponse {
  window_days: number
  by: string
  breakdown: QualityCorrelationRow[]
  insights: QualityCorrelationInsight[]
  generated_at: string
}

export function getQualityCorrelations(params: {
  days?: number
  start_date?: string
  end_date?: string
  by?: 'prompt_length' | 'tools' | 'images' | 'code_block'
} = {}) {
  const q = new URLSearchParams()
  if (params.days) q.set('days', String(params.days))
  if (params.start_date) q.set('start_date', params.start_date)
  if (params.end_date) q.set('end_date', params.end_date)
  if (params.by) q.set('by', params.by)
  const path = '/api/admin/auto-route/quality-correlations' + (q.toString() ? '?' + q : '')
  return req<QualityCorrelationResponse>('GET', path)
}

export interface RoutingAuditEntry {
  id: number
  ts: string
  action: 'insert' | 'update' | 'delete'
  override_id?: number
  task_type?: string
  profile?: string
  mode?: string
  model_chosen?: string
  reason?: string
  expires_at?: string
  old_expires_at?: string
  actor?: string
}

export interface RoutingAuditResponse {
  entries: RoutingAuditEntry[]
  count: number
  filter: { action: string; actor: string; override_id: string; days: string }
}

export function getRoutingAudit(params: {
  action?: 'insert' | 'update' | 'delete' | ''
  actor?: string
  override_id?: number
  days?: number
  start_date?: string
  end_date?: string
  limit?: number
} = {}) {
  const q = new URLSearchParams()
  if (params.action) q.set('action', params.action)
  if (params.actor) q.set('actor', params.actor)
  if (params.override_id) q.set('override_id', String(params.override_id))
  if (params.days) q.set('days', String(params.days))
  if (params.start_date) q.set('start_date', params.start_date)
  if (params.end_date) q.set('end_date', params.end_date)
  if (params.limit) q.set('limit', String(params.limit))
  const path = '/api/admin/routing/overrides/audit' + (q.toString() ? '?' + q : '')
  return req<RoutingAuditResponse>('GET', path)
}

// ── Data Lifecycle Management API ─────────────────────────────────────────

export interface DataSegment {
  rows: number
  size_bytes: number
  size_human: string
  days: number
  percent_of_total: number
}

export interface TenantDataStats {
  tenant_id: string
  rows: number
  size_bytes: number
  size_human: string
}

export interface DailyGrowth {
  date: string
  requests: number
  compressed: number
  compression_rate: number
}

export interface DataLifecycleStatsResponse {
  total_rows: number
  total_size_bytes: number
  total_size_human: string
  hot_data: DataSegment | null
  warm_data: DataSegment | null
  cold_data: DataSegment | null
  expired_data: DataSegment | null
  by_tenant: TenantDataStats[]
  growth_trend: DailyGrowth[]
}

export function dataLifecycleStats() {
  return req<DataLifecycleStatsResponse>('GET', '/api/admin/data-lifecycle/stats')
}

export interface CleanupPreviewResponse {
  affected_rows: number
  estimated_freed_bytes: number
  estimated_freed_human: string
  warning_message?: string
}

export function dataLifecycleCleanupPreview(
  action: string,
  from: string,
  to: string
) {
  return req<CleanupPreviewResponse>('POST', '/api/admin/data-lifecycle/cleanup/preview', {
    action,
    from,
    to
  })
}

export interface DataLifecycleMetricsResponse {
  total_rows: number
  total_size_bytes: number
  hot_data_rows: number
  hot_data_size_bytes: number
  warm_data_rows: number
  warm_data_size_bytes: number
  cold_data_rows: number
  cold_data_size_bytes: number
  expired_data_rows: number
  expired_data_size_bytes: number
  last_cleanup_at?: string
  last_archive_at?: string
}

export function dataLifecycleMetrics() {
  return req<DataLifecycleMetricsResponse>('GET', '/api/admin/data-lifecycle/metrics')
}

// ── Storage overview (2026-07-01) ──────────────────────────────────
//
// DB vs 本机磁盘对比 + 表级 Top-N 占用 + 本机日志目录大小。
// 用于 /admin/data-lifecycle 第一屏。

export interface DatabaseStorageInfo {
  database_bytes: number
  database_human: string
  total_bytes: number
  total_human: string
  tables_bytes: number
  indexes_bytes: number
  toast_bytes: number
  server_version?: string
}

export interface ColumnarStorageInfo {
  available: boolean
  table_count: number
  total_columns: number
  total_bytes: number
  total_human: string
  note?: string
}

export interface FilesystemInfo {
  path: string
  total_bytes: number
  total_human: string
  used_bytes: number
  used_human: string
  free_bytes: number
  free_human: string
  used_percent: number
}

export interface LocalDirInfo {
  path: string
  exists: boolean
  files: number
  size_bytes: number
  size_human: string
  oldest_mtime: number
  newest_mtime: number
}

export interface StorageOverview {
  database: DatabaseStorageInfo
  columnar: ColumnarStorageInfo
  filesystem: FilesystemInfo
  local_logs?: LocalDirInfo
  warnings: string[]
  collected_at: string
}

export function dataLifecycleStorage() {
  return req<StorageOverview>('GET', '/api/admin/data-lifecycle/storage')
}

export interface TableSizeInfo {
  table: string
  schema: string
  rows: number
  total_bytes: number
  total_human: string
  index_bytes: number
  toast_bytes: number
  percent_of_db: number
  is_partitioned: boolean
}

export interface TableSizesResponse {
  tables: TableSizeInfo[]
  total_bytes: number
  total_human: string
  collected_at: string
}

export function dataLifecycleTableSizes(limit = 20) {
  return req<TableSizesResponse>('GET', `/api/admin/data-lifecycle/storage/tables?limit=${limit}`)
}

// ── 表级维护操作 (2026-07-08) ────────────────────────────────────────
//
// 解决诉求：data-lifecycle 页面"数据库表 Top 20"卡片只有只读展示。
// 加上 VACUUM / VACUUM FULL / REINDEX 三个操作按钮，让运维能在 UI 上
// 触发表级回收（清理 dead tuples、回收磁盘、重建索引）。
//
// 安全等级：
//   - VACUUM (ANALYZE)：🟢 低，不锁表，立即 mark free space 给本表复用
//   - VACUUM FULL：🟡 中，ACCESS EXCLUSIVE 锁表，把磁盘还给 OS
//   - REINDEX：🟡 中，锁表但短，回收索引 bloat
//
// 后端约束：路由都加 superAdmin 校验 + 拒绝系统表 + 自动 lock_timeout。

export interface TableMaintenanceRequest {
  schema: string  // 默认为 'public'
  table: string   // 必填
}

/**
 * `POST /api/admin/data-lifecycle/storage/tables/{reindex,vacuum,vacuum-full}[-async]` 的回执。
 *
 * ★ **一条声明服务六个端点**（★ 三个操作 × 同步/异步两族路由 ★）★
 * ⇒ ★ 因为 Go 侧**同步路由与异步路由指向同一个 handler**（★ `admin/handler.go` ★
 *   ★ `/tables/vacuum` 与 `/tables/vacuum-async` 都注册 `handleDataLifecycleTableVacuum` ★）★
 *   ★ ⇒ ★ 两者返回**同一个** `tableMaintenanceResponse` ★ ⇒ ★ 前端**不该有两份声明** ★
 *   ★ ⇒ ★ L227 轮把原来的两份（★ `TableMaintenanceResponse` ＋ `TableMaintenanceAsyncResponse` ★）★
 *   ★   ★ **合并成这一份**（★ Single Source of Truth ★）★★
 *
 * `run_id`／`async`／`polling_url` 三个键在 Go 侧带 `omitempty` ⇒ ★ 运行时**可能缺席** ⇒ ★ 声明成可选 ★。
 */
export interface TableMaintenanceResponse {
  schema: string
  table: string
  operation: 'VACUUM' | 'VACUUM FULL' | 'REINDEX'
  success: boolean
  message: string
  duration_ms: number
  size_before_bytes: number
  size_after_bytes: number
  size_saved_bytes: number
  reclaimed_pct: number
  started_at: string
  finished_at: string
  run_id?: string
  async?: boolean
  polling_url?: string
}

export function dataLifecycleTableVacuum(body: TableMaintenanceRequest) {
  return req<TableMaintenanceResponse>('POST', '/api/admin/data-lifecycle/storage/tables/vacuum', body)
}

export function dataLifecycleTableVacuumFull(body: TableMaintenanceRequest) {
  return req<TableMaintenanceResponse>('POST', '/api/admin/data-lifecycle/storage/tables/vacuum-full', body)
}

export function dataLifecycleTableReindex(body: TableMaintenanceRequest) {
  return req<TableMaintenanceResponse>('POST', '/api/admin/data-lifecycle/storage/tables/reindex', body)
}

// ── Async maintenance job types (2026-07-13) ──────────────────────

// ★ L227 轮拆分：★ 原来**一份** `AsyncJobResponse` 被**四个**端点共用 ★
//   （★ `/partitions/drop-async` ＋ 三条 `/tables/*-async` ★）★
// ⇒ ★ 但它们**返回的形状不同**：★ drop-async 返回 {run_id,status,async,polling_url,message} ★
//   ★ 而三条 tables-async 返回 `tableMaintenanceResponse`（★ Go 侧 `admin/data_lifecycle_storage.go` ★）★
//   ★   ★ **它没有 `status` 字段** ⇒ ★ 共用一份声明 ⇒ ★ `status` 对 tables-async **恒 undefined** ★
// ⇒ ⇒ ★ 一族端点一份声明（★ Canonical ★）⇒ ★ **拆成两份** ★

/** `POST /api/admin/data-lifecycle/partitions/drop-async` 的回执。 */
export interface AsyncJobResponse {
  run_id: string
  status: string
  async: boolean
  polling_url: string
  message?: string
}

export interface JobListResponse {
  running: JobRun[]
  history: JobRun[]
}

export function dataLifecycleDropPartitionAsync(body: { partition_name: string; confirm: boolean }) {
  return req<AsyncJobResponse>('POST', '/api/admin/data-lifecycle/partitions/drop-async', body)
}

export function dataLifecycleVacuumAsync(body: TableMaintenanceRequest) {
  return req<TableMaintenanceResponse>('POST', '/api/admin/data-lifecycle/storage/tables/vacuum-async', body)
}

export function dataLifecycleVacuumFullAsync(body: TableMaintenanceRequest) {
  return req<TableMaintenanceResponse>('POST', '/api/admin/data-lifecycle/storage/tables/vacuum-full-async', body)
}

export function dataLifecycleReindexAsync(body: TableMaintenanceRequest) {
  return req<TableMaintenanceResponse>('POST', '/api/admin/data-lifecycle/storage/tables/reindex-async', body)
}

export function dataLifecycleJob(jobId: string) {
  return req<JobRun>('GET', `/api/admin/data-lifecycle/jobs/${jobId}`)
}

export function dataLifecycleJobs() {
  return req<JobListResponse>('GET', '/api/admin/data-lifecycle/jobs')
}

// ── Blob 管理 (2026-07-01) ─────────────────────────────────────────
//
// request_logs.request_body / outbound_body 当作"附件"管：按大小/年龄
// 列出 Top-N 大字段，预览/执行清理（置 NULL，保留元数据）。

export interface BlobRow {
  request_id: string
  session_key: string
  tenant_id: string
  occurred_at: string
  request_body_bytes: number
  outbound_body_bytes: number
  total_bytes: number
  total_human: string
  model?: string
}

export interface BlobTopResponse {
  rows: BlobRow[]
  total_bytes: number
  total_human: string
  collected_at: string
}

export function dataLifecycleBlobTop(limit = 20) {
  return req<BlobTopResponse>('GET', `/api/admin/data-lifecycle/blobs/top?limit=${limit}`)
}

export interface BlobCleanupRequest {
  older_than_days?: number
  larger_than_kb?: number
  scope?: 'all' | 'current'
}

export interface BlobCleanupResponse {
  affected_rows: number
  request_body_affected: number
  outbound_affected: number
  estimated_freed_bytes: number
  estimated_freed_human: string
  executed: boolean
  warning_message?: string
  started_at: string
  finished_at?: string
}

export function dataLifecycleBlobCleanupPreview(body: BlobCleanupRequest) {
  return req<BlobCleanupResponse>('POST', '/api/admin/data-lifecycle/blobs/cleanup/preview', body)
}

export function dataLifecycleBlobCleanupExecute(body: BlobCleanupRequest) {
  return req<BlobCleanupResponse>('POST', '/api/admin/data-lifecycle/blobs/cleanup/execute', body)
}

// ── 附件管理 (2026-07-01) ──────────────────────────────────────────
//
// request_logs.attachments (JSONB 列) 的列表 / 统计 / 策略 / 清理预览 / 清理执行。
// 本端点只清理 JSONB 元数据（置 NULL），不删除文件系统实体文件。

export interface AttachmentListItem {
  request_id: string
  ts: string
  tenant_id: string
  client_model: string
  success: boolean
  attachments: any[] // JSONB 数组
}

export interface AttachmentListResponse {
  items: AttachmentListItem[]
  limit: number
  offset: number
  count: number
}

export function attachmentList(params: { since?: string; until?: string; limit?: number; offset?: number } = {}) {
  const q = new URLSearchParams()
  if (params.since) q.set('since', params.since)
  if (params.until) q.set('until', params.until)
  if (params.limit) q.set('limit', String(params.limit))
  if (params.offset) q.set('offset', String(params.offset))
  const qs = q.toString()
  return req<AttachmentListResponse>('GET', `/api/admin/attachments${qs ? '?' + qs : ''}`)
}

export interface AttachmentStatBucket {
  type: string
  content_type: string
  count: number
  total_bytes: number
}

export interface AttachmentStatsResponse {
  breakdown: AttachmentStatBucket[]
  total_count: number
  total_bytes: number
}

export function attachmentStats() {
  return req<AttachmentStatsResponse>('GET', '/api/admin/attachments/stats')
}

export interface AttachmentPolicyInfo {
  retention_days: number
  max_size_bytes: number
  auto_cleanup: boolean
  delete_filesystem: boolean
  description: string
}

export interface AttachmentPolicyResponse {
  policy: AttachmentPolicyInfo
  note: string
}

export function attachmentPolicyGet() {
  return req<AttachmentPolicyResponse>('GET', '/api/admin/attachments/policy')
}

export interface AttachmentCleanupRequest {
  older_than_days: number
}

export interface AttachmentCleanupPreviewResponse {
  older_than_days: number
  affected_records: number
  total_bytes: number
  dry_run: true
  action: string
}

export interface AttachmentCleanupExecuteResponse {
  older_than_days: number
  rows_affected: number
  action: string
  filesystem_files: string
}

export function attachmentCleanupPreview(body: AttachmentCleanupRequest) {
  return req<AttachmentCleanupPreviewResponse>('POST', '/api/admin/attachments/cleanup/preview', body)
}

export function attachmentCleanupExecute(body: AttachmentCleanupRequest) {
  return req<AttachmentCleanupExecuteResponse>('POST', '/api/admin/attachments/cleanup/execute', body)
}

export function attachmentItem(requestID: string) {
  return req<{
    request_id: string
    ts: string
    tenant_id: string
    client_model: string
    success: boolean
    attachments: any[]
  }>('GET', `/api/admin/attachments/${requestID}`)
}

// ── Attachment Filesystem Management (2026-07-01) ──────────────────────
// 管理附件文件系统：目录大小、磁盘空间、按时间清理文件

export interface AttachmentFilesystemStats {
  attachment_dir: string
  total_files: number
  total_size_bytes: number
  total_size_human: string
  oldest_file_time: string | null
  disk_total_bytes: number
  disk_used_bytes: number
  disk_avail_bytes: number
  disk_usage_percent: number
  disk_warning_level: 'safe' | 'warning' | 'danger'
}

export interface AttachmentFilesystemCleanupRequest {
  older_than_days: number
  dry_run: boolean
  reason: string
}

export interface AttachmentFilesystemCleanupResponse {
  dry_run: boolean
  files_deleted: number
  bytes_freed: number
  bytes_freed_human: string
  deleted_paths?: string[]
  error?: string
}

export function attachmentFilesystemStats() {
  return req<AttachmentFilesystemStats>('GET', '/api/admin/attachments/filesystem/stats')
}

export function attachmentFilesystemCleanup(body: AttachmentFilesystemCleanupRequest) {
  return req<AttachmentFilesystemCleanupResponse>('POST', '/api/admin/attachments/filesystem/cleanup', body)
}

// ── Storage Config (2026-07-02) ───────────────────────────────────────
// 附件存储配置：目录/保留策略/水位/自动清理

export interface StorageConfig {
  attachment_dir_override: string
  ttl_days: number
  max_file_size_mb: number
  disk_quota_percent: number
  auto_cleanup_enabled: boolean
  auto_cleanup_threshold: number
  effective_dir: string
  attachment_dir_env: string
  needs_restart: boolean
  current_disk_usage: number
  config_source: string
  // 2026-07-02: 下载 URL 前缀（固定 /api/attachments/），供 attachmentURL() 复用。
  download_url_prefix: string
  // 2026-07-02: 当本次 PUT 触发了目录迁移时返回的 run_id（前端据此轮询进度）。
  // 普通读取时为空字符串。
  migration_run_id?: string
}

export interface StorageConfigUpdate {
  attachment_dir_override?: string
  ttl_days?: number
  max_file_size_mb?: number
  disk_quota_percent?: number
  auto_cleanup_enabled?: boolean
  auto_cleanup_threshold?: number
}

export interface StorageTestPathResult {
  path: string
  abs_path: string
  exists: boolean
  can_create: boolean
  writable: boolean
  disk_total_bytes: number
  disk_free_bytes: number
  disk_usage_pct: number
  ok: boolean
  message: string
}

export function storageConfigGet() {
  return req<StorageConfig>('GET', '/api/admin/storage/config')
}

export function storageConfigUpdate(body: StorageConfigUpdate) {
  return req<StorageConfig>('PUT', '/api/admin/storage/config', body)
}

export function storageConfigTestPath(path: string) {
  return req<StorageTestPathResult>('POST', '/api/admin/storage/config/test-path', { path })
}

// ── Storage Migration (2026-07-02) ────────────────────────────────────
// 目录迁移异步进度：修改附件目录后，文件从旧目录复制到新目录，完成后
// 删除旧目录。前端轮询 GET /api/admin/storage/migration-state 展示进度。

export type MigrationStatus = 'idle' | 'running' | 'succeeded' | 'failed'

export interface MigrationRun {
  run_id: string
  status: MigrationStatus
  from_dir: string
  to_dir: string
  started_at: string
  finished_at?: string
  heartbeat_at?: string
  files_total: number
  files_copied: number
  bytes_total: number
  bytes_copied: number
  files_deleted: number
  old_dir_purged: boolean
  errors?: string[]
  message?: string
}

export interface MigrationStateResponse {
  running: MigrationRun | null
  latest: MigrationRun | null
}

export function getStorageMigrationState() {
  return req<MigrationStateResponse>('GET', '/api/admin/storage/migration-state')
}

// ── Log Management (2026-07-02) ───────────────────────────────────────
// 日志文件统一管理：轮转配置热加载/文件列表/归档/删除

export interface LogConfig {
  max_size_mb: number
  max_backups: number
  max_age_days: number
  compress: boolean
  archive_days: number
  delete_days: number
  // 2026-07-07: 文件日志控制（DB 覆盖 + env 回退）
  file_path: string             // 解析后生效的日志文件路径（DB 覆盖 > env）
  file_path_override: string    // DB 覆盖值（空=未设置）
  file_path_env: string         // 环境变量 LLM_GATEWAY_LOG_FILE
  enabled: boolean              // 文件日志是否启用
  enabled_source: string        // "db" | "env"
  // 运行时状态
  log_file: string
  log_dir: string
  hot_reloadable: boolean
  config_source: string
}

export interface LogConfigUpdate {
  max_size_mb?: number
  max_backups?: number
  max_age_days?: number
  compress?: boolean
  archive_days?: number
  archive_delete_days?: number
  // 2026-07-07: 文件日志控制（修改后通过 ReInit 热加载）
  file_path?: string  // 设置后启用文件日志；空串=清空 DB 覆盖
  enabled?: boolean   // 显式启用/禁用
}

export interface LogFile {
  name: string
  size_bytes: number
  mod_time: string
  is_current: boolean
  is_compressed: boolean
  is_archived: boolean
  size_human: string
}

export interface LogFilesList {
  files: LogFile[]
  total: number
  dir: string
}

export interface LogStats {
  log_dir: string
  exists: boolean
  total_files: number
  total_size_bytes: number
  total_size_human: string
  archive_files: number
  archive_size: number
  oldest_mtime: string | null
  newest_mtime: string | null
  disk_usage_pct: number
}

export interface LogOpRequest {
  older_than_days?: number
  dry_run?: boolean
  scope?: string
}

export interface LogOpResult {
  dry_run: boolean
  files_affected: number
  bytes_freed: number
  bytes_freed_human: string
  affected_paths?: string[]
  archive_file?: string
  error?: string
}

export interface LogArchiveItem {
  name: string
  size_bytes: number
  size_human: string
  mod_time: string
}

export function logConfigGet() {
  return req<LogConfig>('GET', '/api/admin/logs/config')
}

export function logConfigUpdate(body: LogConfigUpdate) {
  return req<LogConfig>('PUT', '/api/admin/logs/config', body)
}

export function logFilesList() {
  return req<LogFilesList>('GET', '/api/admin/logs/files')
}

export function logStats() {
  return req<LogStats>('GET', '/api/admin/logs/stats')
}

export function logArchive(body: LogOpRequest) {
  return req<LogOpResult>('POST', '/api/admin/logs/archive', body)
}

export function logCleanup(body: LogOpRequest) {
  return req<LogOpResult>('POST', '/api/admin/logs/cleanup', body)
}

export function logArchiveList() {
  return req<{ archives: LogArchiveItem[]; total: number; dir: string; exists: boolean }>('GET', '/api/admin/logs/archive/list')
}

// ── Tuning proposals + accuracy (Phase 5) ──────────────────────────────
//
// Endpoints mounted by admin/auto_route_tuning.go:
//
//   GET  /api/admin/auto-route/tuning/proposals?status=&category=&limit=
//   POST /api/admin/auto-route/tuning/proposals/generate?days=   (v2 闭环 P1:
//        corrections-driven drafts + inline backtest, inserted as pending)
//   POST /api/admin/auto-route/tuning/proposals/:id/approve
//   POST /api/admin/auto-route/tuning/proposals/:id/reject  (body: {reason}?)
//   GET  /api/admin/auto-route/tuning/accuracy?days=
//   POST /api/admin/auto-route/tuning/analyze   (on-demand signals-analyzer run)

export type TuningProposalCategory = 'keyword_add' | 'weight_adjust' | 'threshold_change'
export type TuningProposalStatus = 'pending' | 'approved' | 'rejected' | 'applied'

export interface TuningProposal {
  id: number
  ts: string
  category: TuningProposalCategory
  task_type: string | null
  proposal: Record<string, unknown>
  evidence: ProposalEvidence
  status: TuningProposalStatus
  reviewed_by: string | null
  reviewed_at: string | null
  applied_at: string | null
  review_note: string | null
}

// The analyzer writes a different evidence shape per category
// (see bg/feedback_analyzer.go and taskprofile/analyzer.go). The
// frontend only renders a few fields in evidenceSummary so we keep
// the optional+typed model: present fields per category, others
// undefined.
export interface ProposalEvidence {
  sample_count?: number
  window_days?: number
  quality_threshold?: number
  actual_success?: number
  predicted_match?: number
  avg_quality?: number
  rationale?: string
  confidence?: number
  // corrections-driven drafts (taskprofile/analyzer.go, v2 闭环 P1)
  source?: string
  corrected_total?: number
  corrected?: number
  auto_task_type?: string
  human_task_type?: string
  domain_hint?: string
  hint_share?: number
  has_code_share?: number
  rate_max?: number
  conf_bands?: Record<string, number>
  qualifying_pairs?: Array<{ auto: string; human: string; corrected: number }>
  // inline backtest quantification (per category)
  backtest?: {
    would_fix_proxy?: number
    would_touch?: number
    matched?: number
    matched_corrected?: number
  }
}

export interface TuningProposalsResponse {
  proposals: TuningProposal[]
  count: number
  filter: { status: string; category: string }
}

export function getTuningProposals(params: {
  status?: TuningProposalStatus | ''
  category?: TuningProposalCategory | ''
  limit?: number
} = {}) {
  const q = new URLSearchParams()
  if (params.status) q.set('status', params.status)
  if (params.category) q.set('category', params.category)
  if (params.limit != null) q.set('limit', String(params.limit))
  const s = q.toString()
  return req<TuningProposalsResponse>('GET', `/api/admin/auto-route/tuning/proposals${s ? '?' + s : ''}`)
}

export function approveTuningProposal(id: number) {
  return req<{ id: number; status: string; message: string }>(
    'POST', `/api/admin/auto-route/tuning/proposals/${id}/approve`
  )
}

export function rejectTuningProposal(id: number, reason?: string) {
  return req<{ id: number; status: string; message: string }>(
    'POST', `/api/admin/auto-route/tuning/proposals/${id}/reject`,
    { reason: reason ?? null }
  )
}

export interface AccuracyBreakdownRow {
  task_type: string
  classifier: string
  total: number
  avg_quality: number
  avg_success: number
  avg_latency: number
  avg_cost: number
  drift_rate: number
}

export interface TuningAccuracyResponse {
  window_days: number
  breakdown: AccuracyBreakdownRow[]
  generated_at: string
}

export function getTuningAccuracy(days = 7) {
  return req<TuningAccuracyResponse>('GET', `/api/admin/auto-route/tuning/accuracy?days=${days}`)
}

export interface TriggerTuningAnalyzeResponse {
  completed_at: string
  triggered_by: string
}

export function triggerTuningAnalyze() {
  // Backend endpoint POST /api/admin/auto-route/tuning/analyze landed in
  // the v2 closed-loop P1 round (admin/auto_route_tuning.go handleAnalyze).
  return req<TriggerTuningAnalyzeResponse>('POST', '/api/admin/auto-route/tuning/analyze')
}

// Corrections-driven proposal generation (v2 闭环 P1, taskprofile/analyzer.go
// via admin handleProposalsGenerate): drafts threshold/keyword proposals from
// human corrections, quantifies each inline, inserts as status='pending'.
// The drafts in the response are PRE-insertion values (taskprofile.ProposalDraft,
// admin/auto_route_tuning.go handleProposalsGenerate): category/task_type/
// proposal/evidence only — no id/ts/status/review columns yet. Category is
// a free string on the wire but the analyzer only emits the three kinds.
export interface ProposalDraftSummary {
  category: TuningProposalCategory
  task_type?: string // omitempty on the wire; "" = global (threshold_change)
  proposal: Record<string, unknown>
  evidence: ProposalEvidence
}

export interface GenerateProposalsResponse {
  generated: number
  days: number
  proposals: ProposalDraftSummary[]
}

export function generateCorrectionProposals(days = 30) {
  return req<GenerateProposalsResponse>(
    'POST', `/api/admin/auto-route/tuning/proposals/generate?days=${days}`
  )
}
// ── Data Lifecycle Async Jobs (2026-07-13) ──────────────────────────
// 长耗时操作统一走 async job registry：POST 后返回 run_id，立即可关浏览器，
// 前端通过轮询 `/jobs/:run_id` 拿到实时进度与 ETA。
// 涵盖：hot/promote、vacuum、reindex、drop partition。

export type JobType =
  | 'promote_hot'
  | 'drop_partition'
  | 'vacuum'
  | 'vacuum_full'
  | 'reindex'
  | 'blob_cleanup'
  | 'attachment_cleanup'

export type JobStatus =
  | 'queued'
  | 'running'
  | 'succeeded'
  | 'failed'
  | 'cancelled'

export interface JobProgress {
  done: number
  total: number
  percent: number
  batches: number
  bytes_done?: number
  bytes_total?: number
  message?: string
}

export interface JobRun {
  run_id: string
  op: JobType
  status: JobStatus
  params?: Record<string, any>
  progress?: JobProgress
  result?: Record<string, any>
  error?: string
  message?: string
  started_at?: string
  heartbeat_at?: string
  finished_at?: string
  duration_ms: number
  operator?: string
}

export interface PromoteHotResponse {
  run_id: string
  table_name: string
  status: string
  async: boolean
  polling_url: string
  started_at: string
  message: string
}

export interface DropPartitionResponse {
  run_id: string
  status: string
  async: boolean
  polling_url: string
  message: string
}

export function promoteHotTable(body: {
  table_name: string
  retention_hours?: number
  batch_size?: number
  max_batches?: number
}) {
  return req<PromoteHotResponse>('POST', '/api/admin/data-lifecycle/hot/promote', body)
}

export function dropPartition(body: { partition_name: string; confirm: boolean }) {
  return req<DropPartitionResponse>('POST', '/api/admin/data-lifecycle/partitions/drop', body)
}

export function listLifecycleJobs(limit = 20) {
  return req<JobListResponse>('GET', `/api/admin/data-lifecycle/jobs?limit=${limit}`)
}

export function getLifecycleJob(runId: string) {
  return req<JobRun>('GET', `/api/admin/data-lifecycle/jobs/${runId}`)
}

export function tableVacuum(table: string, schema = 'public') {
  return req<{ run_id: string; async: boolean; polling_url: string }>(
    'POST', '/api/admin/data-lifecycle/storage/tables/vacuum', { schema, table }
  )
}

export function tableVacuumFull(table: string, schema = 'public') {
  return req<{ run_id: string; async: boolean; polling_url: string }>(
    'POST', '/api/admin/data-lifecycle/storage/tables/vacuum-full', { schema, table }
  )
}

export function tableReindex(table: string, schema = 'public') {
  return req<{ run_id: string; async: boolean; polling_url: string }>(
    'POST', '/api/admin/data-lifecycle/storage/tables/reindex', { schema, table }
  )
}
