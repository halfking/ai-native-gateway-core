import { req } from './_core'
import type { ProbeResult } from './routing'

// logs.ts — v6.0 audit T12 (2026-06-22)
// /api/logs/* endpoints: paged request log list, log detail, top-models
// summary, LLM-driven session summary, and the Memora writer bridge.
// The session summary endpoints were added on 2026-06-20 (see
// admin/logs_summary.go in the Go backend) and only fire when the
// caller has a gw_session_id filter on the request-logs view.

export interface RequestLogRow {
  ts: string
  request_id: string
  api_key_id: number | null
  end_user_id: string | null
  client_model: string | null
  outbound_model: string | null
  credential_id: number | null
  credential_label: string | null
  provider_id: number | null
  provider_name: string | null
  provider_code: string | null
  client_profile: string | null
  request_mode: string | null
  prompt_tokens: number | null
  completion_tokens: number | null
  cache_read_tokens: number | null
  cache_write_tokens: number | null
  total_tokens: number | null
  cost_usd: number | string | null
  cost_display: number | string | null
  cost_currency: string | null
  latency_ms: number | null
  // 2026-11-25：历史残缺行的 success 在库里是 NULL（211 实测 53 行，同一时刻的一批）。
  // 此前这种行会让整个列表 / 详情接口 503（扫描 NULL 进非空 bool 失败）⇒ 现如实返回 null；
  // 状态以 request_status 为准（这类行是 in_progress）。各处都是真值判断，null 与 false 同义。
  success: boolean | null
  request_status: 'in_progress' | 'success' | 'failure' | 'rate_limited'
  error_kind: string | null
  search_text: string | null
  identity_hash: string | null
  virtual_client_id: string | null
  virtual_ip: string | null
  virtual_mac: string | null
  affinity_hit: boolean | null
  stream_first_chunk_ms: number | null
  stream_chunk_count: number | null
  stream_interrupted: boolean | null
  stream_done_sent: boolean | null
  usage_source: 'llm' | 'estimated' | null
  gw_session_id: string | null
  gw_task_id: string | null
  api_key_prefix: string | null
  api_key_owner_user: string | null
  application_code: string | null
  canonical_name: string | null
  // 2026-07-27: 标准模型名 (migration 458) + 客户端感知
  canonical_model: string | null
  agent_name: string | null
  agent_type: string | null
  client_protocol: string | null
  provider_model: string | null
  trace_seq: number | null
  credits_charged: number | null

  // Round 47 compression v7: parent-child chain tracking.
  // Populated when a request was rewritten by the compressor (either
  // pre-request mode=1 auto_threshold or post-error mode=2 on_4xx).
  // parent_request_id points to the pre-compression request_id;
  // compression_* describe the strategy + payload.
  parent_request_id: string | null
  compression_reason: 'mode_1_auto_threshold' | 'mode_2_on_4xx' | null
  compression_strategy:
    | 'mechanical_trim'
    | 'memora_l1_inject'
    | 'llm_summary'
    | 'noop'
    // v3 (2026-06-19) session-level strategies.
    | 'delta_append'
    | 'sliding_window_token'
    | 'sliding_window_count'
    | 'sliding_window_idle'
    | null
  compression_meta: any | null
  // v3 (2026-06-19) session-level outbound body. NULL when v3 did not
  // rewrite the body (outbound == client request_body).
  outbound_body: any | null
  outbound_msg_count: number | null
  outbound_token_est: number | null
  outbound_msg_hashes: any | null

  // 2026-06-19 T-NEW-7: split the semantic overload of failure_detail_code.
  // `upstream_finish_reason` is the SOLE home for the upstream finish_reason
  // (stop, tool_calls, length, end_turn, function_call, max_tokens, …). It is
  // populated for BOTH success and failure rows and should NOT be displayed
  // as a "失败详情" / failure label. `failure_detail_code` and
  // `failure_stage` are now reserved for actual failure / interruption codes.
  upstream_finish_reason: string | null
  failure_detail_code: string | null
  failure_stage: string | null

  // 2026-07-01 (migration 325): 附件数量。列表接口返回，0/undefined 表示无附件。
  // 前端据此在"状态"列后渲染附件角标 (📎 N)。详情接口额外返回完整 attachments 数组。
  attachment_count?: number

  // 2026-08-06: session_titles.title joined on (gw_task_id, gw_session_id).
  // Present when an LLM-generated or manually-edited title exists for the
  // row's task; undefined when no title has been recorded.
  session_title?: string | null

  // 2026-08-24: 列表接口下发的请求/响应首段预览（admin/logs.go 扫描
  // rl.request_preview / rl.response_preview）。会话总结抽屉等处以
  // 截断文本形式展示；null = 后端未存预览。
  request_preview?: string | null
  response_preview?: string | null
}

// AttachmentInfo 描述单个附件的元数据 (migration 325, request_logs.attachments 元素)。
// 附件实体文件由网关落盘，前端通过 GET /api/attachments/{path} 下载/预览。
export interface AttachmentInfo {
  type: 'image' | 'file'            // 附件类型：图片 / 其他文件
  content_type: string              // MIME 类型，如 image/png
  size: number                      // 解码后字节数
  path: string                      // 文件系统相对路径 (相对存储根目录)，如 2026/07/req_xxx/abc.png
  hash: string                      // 内容 SHA256（用于去重/完整性校验）
  original_url?: string             // 原始引用 (data URI 截断至200字符；HTTP URL 原样)
  message_index?: number            // 所在 message 的索引
  block_index?: number              // 在该 message content 数组中的块索引
  created_at?: string               // 保存时间
}

export interface RequestLogDetail extends RequestLogRow {
	// 2026-08-28: request_logs 的 request_body/response_body 列已迁移到
	// request_logs_bodies；详情接口（/api/logs/:id）在 metadata SELECT 之后
	// 单独走 admin/logs.go 的 fetchRequestBodies / fetchRequestOutboundBody
	// 二阶段读取（hot heap → columnar 月分区），最终落到下面三个字段。
	// 2026-09-05: 后端识别 ?omit_body=1（admin/logs.go 跳过 body 二阶段抓取，
	// 含 outbound 正文），此时 request_body/response_body 为 null、outbound_body
	// 字段整体省略（omitempty）；抽屉首包用 omitBody 拉轻量 metadata，对话/压缩/
	// 原始 JSON tab 再由 ensureBodies 不带参数补拉完整正文。
	request_body: any | null
	response_body: any | null
  // 2026-07-01: 完整附件元数据数组。仅详情接口返回；为空/undefined 表示无附件。
  attachments?: AttachmentInfo[] | null
  // 2026-07-13: 错误触发的主动探测元数据
  task_type?: string
  auto_decision?: Record<string, unknown> | null
	quality_flags?: string[]
	routing_attempts?: { attempts?: RoutingAttempt[] } | null
	routing_summary?: string | null
}

export interface RoutingAttempt {
	seq: number
	provider_id: number
	provider_name?: string
	credential_id: number
	raw_model: string
	upstream_url: string
	result: string
	latency_ms: number
	http_status?: number
	error_message?: string
	/** 2026-09-05 审计闭环2：结构化错误维度（后端 omitempty，旧数据缺省）。 */
	error_kind?: string
	stage?: string
	retryable?: boolean
}

// RequestLogsAggregate carries totals over the rows matching the listLogs
// filter set, independent of pagination. The /request-logs page renders
// these as top-of-page summary cards. Sums are computed in PostgreSQL
// via COALESCE(..., 0); null on the wire means the aggregate query
// failed and the backend short-circuited to a zero-valued payload so
// the list endpoint still succeeds with items + count.
export interface RequestLogsAggregate {
  total_requests: number
  prompt_tokens: number | null
  completion_tokens: number | null
  cache_read_tokens: number | null
  cache_write_tokens: number | null
  total_tokens: number | null
  cost_usd: number | null
  credits_charged: number | null
  // 2026-08-09: 按模型分组的统计（当未指定具体模型筛选时）
  by_model?: ModelAggregate[]
}

// 2026-08-09: 按单个模型的统计数据
export interface ModelAggregate {
  model: string
  requests: number
  prompt_tokens: number
  completion_tokens: number
  total_tokens: number
  cost_usd: number
}

export interface RequestLogsResponse {
  items: RequestLogRow[]
  count: number
  aggregate?: RequestLogsAggregate
  /**
   * U4：`lane=probe|probe_history` 时服务端回 `source=history` ——
   * 读的是业务表上隔离开启前的历史探测行，不是探测车道当前流水。
   */
  source?: 'history'
  /** 与 source=history 同发；显式别名，避免把 lane=probe 误读成「当前」。 */
  lane?: 'probe_history'
  /**
   * 2026-11-21 统计口径对齐轮：当前行的探测口径显式回传。
   * `business`=不含探测（默认，== 内部对账）；`all`=包含探测（业务 ∪
   * 探测臂，== usage_facts 全量 == 供应商对账）；`probe_history`=历史探测。
   * 前端徽标披露与跨面对拍都认这个字段。
   */
  traffic_lane?: 'business' | 'all' | 'probe_history'
}

export interface SessionSummaryMeta {
  session_id: string
  log_count: number
  data_from: string
  data_to: string
  generated_at: string
  api_key_id: number
  model: string
}

export interface SessionSummaryResponse {
  summary: string
  key_points: string[]
  meta: SessionSummaryMeta
}

export interface MemoraWriteResult {
  written: number
  user_id: string
  project_id: string
  status: string
  error?: string
}

export interface SessionSummaryToMemoraResponse {
  summary: string
  key_points: string[]
  meta: SessionSummaryMeta
  memora: MemoraWriteResult
}

export interface TopRequestModel {
  canonical_id: number | null
  canonical_name: string
  display_name: string
  request_count: number
}

export function getRequestLogs(params: {
  api_key_id?: number
  provider_id?: number
  credential_id?: number
  identity_hash?: string
  from?: string
  to?: string
  q?: string
  model?: string
  error_kind?: string
  request_status?: 'in_progress' | 'success' | 'failure' | 'rate_limited'
  success?: boolean
  canonical_id?: number
  usage_source?: 'llm' | 'estimated'
  gw_session_id?: string
  gw_task_id?: string
  owner_user?: string
  /**
   * 2026-11-23：用量趋势页的六张排行卡片「点击 → 请求日志」深链参数。
   *
   * ★ 这五个参数此前**页面上根本没有转发** ⇒ 深链落到 `/request-logs` 后
   *   URL 里的维度值被丢掉 ⇒ 用户看到的是**未筛选的全量请求**
   *   ⇒ 「点击进去可以看到该维度的请求」此前**一次都没成立过**。
   *   （后端当时也只有 model 一维真正实现了过滤 ⇒ 两头都缺。）
   *
   * ★ 语义与后端一致（admin/logs.go 的 buildRankingDimensionFilterClauses）：
   *   · client_name / application_code / task_type：按**身份表达式**等值匹配
   *     （空串/NULL 归 'unknown' ⇒ 排行侧显示 'unknown'，这里也能按 'unknown' 命中）；
   *   · end_user_id：原值精确命中 **或** 按 JSON 里的 device_id 命中；
   *   · api_key_prefix：**前缀**匹配（库里存的是掩码值，等值匹配不上）。
   *
   * ★★ `client_name` vs `client_model`（2026-12-02 轮新增 `client_name`）：
   *   · `client_name`  = **客户端身份**（zcode / go-client / pi / …）
   *     ⇒ 「Top 5 客户端」卡片按它分组 ⇒ 点进来看到的是**该客户端**的请求。
   *   · `client_model` = 客户端请求的**模型名**（claude-sonnet-5-5 / …）
   *     ⇒ 这是**模型**维度的一个来源，不是客户端身份。
   *   ⇒ 两个都保留：老链接（?client_model=…）继续按模型过滤。
   */
  client_name?: string
  client_model?: string
  end_user_id?: string
  api_key_prefix?: string
  application_code?: string
  task_type?: string
  chrono?: boolean
  page?: number
  page_size?: number
  /**
   * 默认业务面（服务端排除探测）。
   * · `probe` / `probe_history`：业务表历史探测行（响应带 source=history）
   * · 当前探测流水请用 `/api/admin/probe/lane/requests`（见 probe-lane.ts）
   */
  lane?: 'business' | 'probe' | 'probe_history' | 'all'
  include_probe?: boolean
} = {}, opts: {
  // 2026-11-25：可选的中止信号。连续切换时间范围时，调用方用它中止**已被新的
  // 选择取代**的旧请求——服务端随之取消查询（r.Context() 取消），不再白占
  // 数据库资源；被中止的请求在调用方按序号丢弃，不进错误面。
  signal?: AbortSignal
} = {}) {
  const qs = new URLSearchParams()
  if (params.api_key_id != null) qs.set('api_key_id', String(params.api_key_id))
  if (params.provider_id != null) qs.set('provider_id', String(params.provider_id))
  if (params.credential_id != null) qs.set('credential_id', String(params.credential_id))
  if (params.identity_hash) qs.set('identity_hash', params.identity_hash)
  if (params.from) qs.set('from', params.from)
  if (params.to) qs.set('to', params.to)
  if (params.q) qs.set('q', params.q)
  if (params.model) qs.set('model', params.model)
  if (params.error_kind) qs.set('error_kind', params.error_kind)
  if (params.request_status) qs.set('request_status', params.request_status)
  if (params.success != null) qs.set('success', String(params.success))
  if (params.canonical_id != null) qs.set('canonical_id', String(params.canonical_id))
  if (params.usage_source) qs.set('usage_source', params.usage_source)
  if (params.gw_session_id) qs.set('gw_session_id', params.gw_session_id)
  if (params.gw_task_id) qs.set('gw_task_id', params.gw_task_id)
  if (params.owner_user) qs.set('owner_user', params.owner_user)
  // ★ 排行六维深链参数（见上方注释）：**不能漏**——漏了就是「点了卡片却看到全量」。
  if (params.client_name) qs.set('client_name', params.client_name)
  if (params.client_model) qs.set('client_model', params.client_model)
  if (params.end_user_id) qs.set('end_user_id', params.end_user_id)
  if (params.api_key_prefix) qs.set('api_key_prefix', params.api_key_prefix)
  if (params.application_code) qs.set('application_code', params.application_code)
  if (params.task_type) qs.set('task_type', params.task_type)
  if (params.chrono) qs.set('chrono', '1')
  if (params.page != null) qs.set('page', String(params.page))
  if (params.page_size != null) qs.set('page_size', String(params.page_size))
  if (params.lane) qs.set('lane', params.lane)
  if (params.include_probe) qs.set('include_probe', '1')
  const s = qs.toString()
  return req<RequestLogsResponse>('GET', `/api/logs${s ? '?' + s : ''}`, undefined, { signal: opts?.signal })
}

/** 请求详情。omitBody=true 时跳过后端 body 抓取，用于抽屉分阶段首包。 */
export function getRequestLogDetail(requestId: string, opts?: { omitBody?: boolean }) {
  const qs = opts?.omitBody ? '?omit_body=1' : ''
  return req<RequestLogDetail>('GET', `/api/logs/${encodeURIComponent(requestId)}${qs}`)
}

// 2026-08-17: getRequestLogDetail 的 body 抓取（fetchRequestBodies）走进程内
// LRU × TTL(5min) 缓存，本端点返回其可观测快照。鉴权为 admin 级（与
// compression/data-lifecycle stats 同级，计数器不含租户数据）；UI 仅在
// super admin 视图展示。用于判断列存冷路径重复点击是否被缓存缓解。
// GET /api/admin/logs/body-cache-stats → {"size":9,"hits":2,"misses":9,"evictions":0,"hit_rate":0.18,"cap":1024}
export interface BodyCacheStats {
  size: number
  hits: number
  misses: number
  evictions: number
  hit_rate: number
  /** LRU 容量上限。2026-08-17 audit 起后端返回；旧后端缺失时不显示分母。 */
  cap?: number
}

export function getBodyCacheStats() {
  return req<BodyCacheStats>('GET', '/api/admin/logs/body-cache-stats')
}

// 2026-07-01 (migration 325): 附件相关辅助。
//
// 附件实体文件由网关落盘 (LLM_GATEWAY_ATTACHMENT_DIR)，通过
// GET /api/attachments/{path...} 访问。path 是相对存储根目录的路径
// (如 2026/07/req_xxx/abc.png)，即 AttachmentInfo.path。
// 该端点经 admin 鉴权，浏览器 <img>/fetch 需带同源 cookie (credentials:same-origin)。
//
// 2026-07-02: 下载前缀可通过 setAttachmentURLPrefix() 注入（来自存储配置
// download_url_prefix），默认固定 /api/attachments/。

// attachmentURLPrefix 附件下载 URL 前缀，默认 /api/attachments/。
// 由 StorageConfig.download_url_prefix 设置（当前固定值，预留可配置）。
let attachmentURLPrefix = '/api/attachments/'

// setAttachmentURLPrefix 设置附件下载 URL 前缀。空值恢复默认。
// 在 StorageConfig 加载后调用，确保 prefix 与后端路由一致。
export function setAttachmentURLPrefix(prefix: string) {
  attachmentURLPrefix = prefix || '/api/attachments/'
}

// attachmentURL 返回附件的下载/预览 URL。注意 path 已是相对路径，无需再 encode
// 其内的 /；只对最末段做编码以兼容特殊字符。这里整体 encode 后将 %2F 还原为 /，
// 保证目录层级不被破坏。
export function attachmentURL(path: string): string {
  if (!path) return ''
  // 整体编码后还原分隔符，保留目录结构
  return attachmentURLPrefix + encodeURIComponent(path).replace(/%2F/gi, '/')
}

// getRequestAttachments 列出某请求的附件元数据。
// GET /api/logs/{request_id}/attachments → { request_id, attachments[], count }
export function getRequestAttachments(requestId: string) {
  return req<{ request_id: string; attachments: AttachmentInfo[]; count: number }>(
    'GET',
    `/api/logs/${encodeURIComponent(requestId)}/attachments`,
  )
}

export function getRequestLogTopModels(params: { from?: string; to?: string; limit?: number } = {}) {
  const qs = new URLSearchParams()
  if (params.from) qs.set('from', params.from)
  if (params.to) qs.set('to', params.to)
  if (params.limit != null) qs.set('limit', String(params.limit))
  const s = qs.toString()
  return req<{ items: TopRequestModel[] }>('GET', `/api/logs/top-models${s ? '?' + s : ''}`)
}

export function getSessionSummary(gwSessionId: string) {
  return req<SessionSummaryResponse>('POST', '/api/logs/session-summary', {
    gw_session_id: gwSessionId,
  })
}

export function sessionSummaryToMemora(gwSessionId: string) {
  return req<SessionSummaryToMemoraResponse>('POST', '/api/logs/session-summary-to-memora', {
    gw_session_id: gwSessionId,
  })
}

export function probeModel(model: string, messages?: Array<{role: string; content: string}>, maxTokens = 20, clientProfile = 'roocode') {
  return req<ProbeResult>('POST', '/api/routing/probe', {
    model,
    messages: messages ?? [{ role: 'user', content: 'Hello, please reply with one word: OK' }],
    max_tokens: maxTokens,
    client_profile: clientProfile,
    request_mode: 'chat',
  })
}
