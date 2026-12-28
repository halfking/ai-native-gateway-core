import { req } from './_core'

// providers.ts — v6.0 audit T12 (2026-06-22)
// Provider CRUD + the GET/POST dual-mode helper + BackgroundTask polling
// + ProviderDetail + per-provider model-list refresh + credential
// long-running operations.
//
// Most "long-running" operations (refresh-models, diagnose, credential
// check) follow a 2-step pattern: POST returns { task_id }, the caller
// polls /api/tasks/{id} until status != 'running'. The pollTask helper
// does that loop with a 2s tick + 120s cap.

export interface Provider {
  id: number
  /**
   * 供应商的**规范 code**（providers.code 列；后端 /api/providers 列表接口返回）。
   *
   * ★ 为什么它与 `catalog_code` 不是一回事：自建/接入型供应商常把 catalog_code
   *   留空、display_name 另起名字（211 真库实测：code=速云U站 /
   *   catalog_code='' / display_name=suyun）⇒ 会话分析的「Top5 供应商」排行
   *   （源 model_usage_aggregates.provider = providers.code）传过来的就是 `code`
   *   ⇒ 深链解析必须认这一列。
   */
  code?: string
  catalog_code: string
  display_name: string
  enabled: boolean
  // 2026-07-03: surfaced in /api/providers so the list view can render a
  // "manual disabled" badge and filter manually-disabled rows out of the
  // default "healthy" chip.
  manual_disabled?: boolean
  base_url: string | null
  header_profile_code?: string | null
  notes: string | null
  active_credential_count: number
  healthy_credential_count?: number
  warning_credential_count?: number
  unreachable_credential_count?: number
  free_model_count?: number
  health_status?: 'unknown' | 'healthy' | 'warning' | 'unreachable' | 'manual_disabled'
  health_checked_at?: string | null
  created_at: string
  // Optional fields populated by /api/providers/.../{id} (ProviderDetail)
  // but not by the /api/providers list endpoint. The provider list
  // view falls back to N/A when these are missing.
  protocol?: string | null
  category?: string | null
  // providers.kind — 'cloud' | 'local'. Backend /api/providers list already
  // returns it; the channel badge must distinguish local-model providers
  // (kind=local / category=self_host) from cloud relays.
  kind?: string | null
  vendor_name?: string | null
  // 2026-07-03 v738: routability is the orthogonal dimension to
  // health_status. A provider can have healthy credentials but still
  // be unavailable (all credentials in quota_exhausted state, or all
  // models filtered out by plan_type/billing_mode), or no models at
  // all (catalog_provider with no model_offer rows yet). The /providers
  // page's "可用 / 不可用 / 无模型 / 已禁用" chips filter on this field.
  routability?: 'available' | 'unavailable' | 'no_models' | 'manual_disabled'
  // routable_binding_count and total_binding_count back the routability
  // computation on the server side. The view
  // v_routable_credential_models.is_routable drives these. The frontend
  // can use them to render the per-provider badge breakdown if needed.
  routable_binding_count?: number
  total_binding_count?: number
}

export interface CredentialCheckResult {
  credential_id: number
  provider_id: number
  health_status: string
  health_source: string | null
  health_warning_code: string | null
  health_error: string | null
  health_latency_ms: number | null
  health_probe_model: string | null
  models_ok: boolean
  probe_ok: boolean
  classification_reason: string
  models_failure_reason: string | null
  models_http_status: number | null
  probe_http_status: number | null
  models_latency_ms: number | null
  probe_latency_ms: number | null
  models_error: string | null
  probe_error: string | null
  returned_models?: string[]
  // v0.81 diagnostic capture (admin UI inspect)
  request_url: string | null
  request_method: string
  request_headers_sanitized: Record<string, string>
  request_body_preview: string
  response_status: number | null
  response_headers: Record<string, string>
  response_body_preview: string
  attempt_index: number
  effective_source: 'api' | 'manifest' | 'manifest_only' | 'none' | string
  models_endpoint_resolved: string | null
  models_endpoint_template: string | null
  discovery_strategy: string | null
  // 2026-09-02: typed models-error kind + redacted preview. When the
  // upstream returns HTML on /v1/models, this is "non_json_body" and the
  // UI renders a tailored hint instead of leaking raw "<html>…" into
  // the credential detail drawer.
  models_error_kind?: string | null
  models_error_preview?: string | null
}

export interface DiagnoseProviderResponse {
  provider_id: number
  credential_count: number
  results: CredentialCheckResult[]
}

export function getProviders(params?: {
  search?: string
  health_status?: string
  // 2026-07-03 v738: routability filter for the "可用/不可用/无模型/已禁用"
  // chip on the /providers page. Maps 1:1 to the routability field on
  // the Provider interface.
  routability?: 'available' | 'unavailable' | 'no_models' | 'manual_disabled' | 'all'
  has_free_model?: boolean
  // Four-state (2026-07-03 v738): "all" / "false" / "true" / "only".
  // `boolean` is kept for backward-compat with the existing 0.7 frontend
  // but new code should pass the four-state string to avoid the
  // ambiguous true=only/false=include/missing=exclude case.
  manual_disabled?: boolean | 'all' | 'true' | 'false' | 'only'
}) {
  const query = new URLSearchParams()
  if (params?.search) query.set('search', params.search)
  if (params?.health_status && params.health_status !== 'all') query.set('health_status', params.health_status)
  if (params?.routability && params.routability !== 'all') query.set('routability', params.routability)
  if (params?.has_free_model != null) query.set('has_free_model', String(params.has_free_model))
  if (params?.manual_disabled != null) {
    const v = params.manual_disabled
    // Translate boolean to the four-state string so the wire contract
    // stays explicit. false → "false" (exclude), true → "true" (only).
    if (typeof v === 'boolean') query.set('manual_disabled', v ? 'true' : 'false')
    else query.set('manual_disabled', v)
  }
  const qs = query.toString()
  return req<Provider[]>('GET', `/api/providers${qs ? '?' + qs : ''}`)
}

export function createProvider(data: { catalog_code: string; code?: string; display_name?: string; base_url?: string; notes?: string; protocol?: string }) {
  return req<{ id: number; message: string }>('POST', '/api/providers', data)
}

export function updateProvider(id: number, data: {
  display_name?: string
  name?: string
  base_url?: string
  protocol?: string
  kind?: string
  category?: string
  discount_rate?: number
  egress_profile?: string
  notes?: string
  enabled?: boolean
}) {
  return req<{ message: string }>('PATCH', `/api/providers/${id}`, data)
}

export function toggleProvider(id: number) {
  return req<{ id: number; enabled: boolean }>('PATCH', `/api/providers/${id}/toggle`)
}

// 2026-08-31: 软删除供应商（DELETE /api/providers/{id}）。
// 服务端级联将该供应商下所有未删除的凭据置为 status='deleted'，并在
// providers.deleted_at 上打时间戳。行保留在表里供审计 / FK 完整。
// 软删除后该供应商不会出现在任何列表与路由中。
export function deleteProvider(id: number) {
  return req<{
    message: string
    provider_id: number
    deleted_at: string
    cascaded_credential_cnt: number
  }>('DELETE', `/api/providers/${id}`)
}

export function checkProvider(id: number) {
  return req<{ accepted: boolean; reason: string; run?: { id: number; status: string } }>('POST', `/api/providers/${id}/check`)
}

export interface ProbeURLResult {
  reachable: boolean
  protocol?: string
  http_status?: number
  models_count?: number
  sample_models?: string[]
  auth_ok?: boolean
  error?: string
}

export function probeURL(data: { base_url: string; api_key?: string }) {
  return req<ProbeURLResult>('POST', '/api/providers/probe-url', data)
}

export function probeProviderURL(providerId: number) {
  return req<ProbeURLResult>('POST', `/api/providers/${providerId}/probe-url`)
}

// 2026-08-31: 增加 'deleted' 终态（migration 627）。前端列表按 status
// 过滤时不再展示 'deleted' 凭据（服务端 listCredentials 已自动过滤）。
export type CredentialStatus = 'active' | 'cooling' | 'degraded' | 'quarantine' | 'quota_expired' | 'disabled' | 'deleted'

export interface CredentialQuota {
  id: number
  quota_name: string
  window_type: string
  cap_total_tokens: number | null
  cap_input_tokens: number | null
  cap_output_tokens: number | null
  cap_requests: number | null
  cap_cost_usd: number | string | null
  used_total_tokens: number
  used_input_tokens: number
  used_output_tokens: number
  used_requests: number
  used_cost_usd: number | string
  quota_exhausted: boolean | null
}

export interface CredentialQuotaSummary {
  total_cap_usd: number
  total_used_usd: number
  remaining_usd: number | null
  has_active_quotas: boolean
  any_exhausted: boolean
}

export const CREDENTIAL_LIFECYCLE_STATUSES = ['active', 'disabled', 'suspended', 'retired'] as const

export type CredentialLifecycleStatus = typeof CREDENTIAL_LIFECYCLE_STATUSES[number]

export interface ProviderCredential {
  id: number
  provider_id: number
  label: string
  // Optional display name (ModelsTab falls back to cred.name when
  // cred.label is empty). Backend may or may not populate it.
  name?: string | null
  key_masked?: string | null
  key_mask_error?: string | null
  status: CredentialStatus
  // 900-series: 3-layer state machine fields
  lifecycle_status?: CredentialLifecycleStatus | null
  availability_state?: 'ready' | 'cooling' | 'rate_limited' | 'auth_failed' | 'unreachable' | 'suspended' | null
  quota_state?: 'ok' | 'cooling' | 'periodic_exhausted' | 'balance_exhausted' | 'permanently_exhausted' | null
  manual_disabled?: boolean
  state_reason_code?: string | null
  state_reason_detail?: string | null
  // 900-series: default probe model (spec §4)
  default_probe_model?: string | null
  // Sources: admin pin (manual), shared picker (bg/shared_pick.go),
  // refresh-time auto-fill (modelcatalog.AutoFillDefaultProbeModel), or
  // explicitly cleared. Keep in sync with the Go-side writers.
  default_probe_model_source?: 'manual' | 'auto:request_log' | 'auto:domestic_featured' | 'auto:domestic_random' | 'auto:refresh_latest' | 'cleared' | null
  default_probe_model_picked_at?: string | null
  health_status?: 'unknown' | 'healthy' | 'warning' | 'unreachable'
  health_checked_at?: string | null
  health_source?: 'models' | 'probe' | 'mixed' | 'none' | null
  health_warning_code?: string | null
  health_error?: string | null
  // 2026-09-02: typed health-error kind. Populated only by the live
  // /check-health response (CredentialCheckResult) and not by the static
  // listCredentials payload — operators must click "立即检测" once after a
  // credential edit for the typed kind to appear next to health_error.
  health_error_kind?: string | null
  health_latency_ms?: number | null
  health_probe_model?: string | null
  // v0.81: API model-list verification status (null = not yet probed)
  api_models_ok?: boolean | null
  api_models_last_checked_at?: string | null
  api_models_error?: string | null
  trust_level: string
  concurrency_limit: number | null
  effective_fp_slot_limit?: number | null
  fp_slot_limit?: number | null
  fp_slots_used?: number | null
  fp_slots_free?: number | null
  // 2026-12-28: pacing mode and its companion limits. The backend list
  // endpoint returns concurrency_mode (COALESCEd to 'concurrency') plus
  // rpm_limit / tpm_limit / max_queue_depth / max_queue_wait_ms.
  concurrency_mode?: string | null
  rpm_limit?: number | null
  tpm_limit?: number | null
  max_queue_depth?: number | null
  max_queue_wait_ms?: number | null
  effective_at: string | null
  expires_at: string | null
  tags: string[]
  notes: string | null
  created_at: string
  updated_at: string
  total_requests: number
  total_cost_usd: number | string
  total_prompt_tokens: number
  total_completion_tokens: number
  // Per-credential USD balance (from /api/providers/{id}/credentials
  // detail endpoint). Optional because some legacy list paths omit it.
  balance_usd?: number | string | null
  // Migration 721 (2026-09-18): balance provenance metadata surfaced by
  // listCredentials. balance_source='manual' rows are protected from
  // automatic probe overwrites for 24h.
  balance_currency?: string | null
  balance_last_checked_at?: string | null
  balance_source?: 'manual' | 'api' | null
  balance_error?: string | null
  quotas: CredentialQuota[]
  quota_summary: CredentialQuotaSummary | null
  // v735: route-side plan type. Drives v_routable_credential_models
  // rule 8 (plan_type ↔ cmb.billing_mode parity). Editable via the
  // /providers/{id} → creds drawer. NULL/empty means "no plan, behaves
  // like 'token'" for routing purposes.
  plan_type?: string | null
  // 845: media/chat routing domain. media_only credentials are excluded
  // from standard chat/text/embedding candidate selection.
  routing_scope?: 'all' | 'chat_only' | 'media_only' | string | null
  // migration 701: per-credential balance floors (NULL = disabled; PATCH 0 =
  // clear). bg/balance_floor_guard pulls a credential below any configured
  // floor and auto-restores it past the hysteresis band.
  balance_floor_usd?: number | null
  quota_floor_tokens?: number | null
  quota_floor_percent?: number | null
  // Plan-probe readout written by balance_floor_guard (zhipu/minimax only).
  plan_quota_kind?: string | null
  plan_quota_windows?: unknown
  plan_quota_remaining_tokens?: number | null
  plan_quota_used_percent?: number | null
  plan_quota_checked_at?: string | null
}

export interface CredentialUsage {
  credential_id: number
  label: string
  status: CredentialStatus
  provider_name: string
  days: number
  request_count: number
  prompt_tokens: number
  completion_tokens: number
  cost_usd: number | string
  avg_latency_ms: number | string
  success_rate: number | string
}

export function getProviderCredentials(providerId: number) {
  return req<ProviderCredential[]>('GET', `/api/providers/${providerId}/credentials`)
}

export function addCredential(
  providerId: number,
  data: {
    api_key: string
    label?: string
    concurrency_limit?: number | null
    fp_slot_limit?: number | null
  },
) {
  return req<{ id: number }>('POST', `/api/providers/${providerId}/credentials`, data)
}

export function deleteCredential(providerId: number, credId: number) {
  // 2026-08-31: 软删除凭据 → 服务端把 status 翻转为 'deleted'。
  // 该终态凭据在 listCredentials、listProviders、路由表等所有列表
  // 中均不出现；model_offers / credential_keys 等子表保留行。
  return req<{ message: string; credential_id: number; new_status: string }>(
    'DELETE', `/api/providers/${providerId}/credentials/${credId}`
  )
}

export function updateCredential(providerId: number, credId: number, data: Partial<{
  label: string
  status: CredentialStatus
  concurrency_limit: number | null
  fp_slot_limit: number | null
  effective_at: string | null
  expires_at: string | null
  balance_usd: number | null
  // v735: route-side plan. Empty string clears (DB NULL).
  plan_type: string | null
  // 845: all | chat_only | media_only
  routing_scope: string | null
  tags: string[]
  notes: string
  // migration 701: balance-floor guard floors. Omit = no change, 0 = clear.
  balance_floor_usd: number | null
  quota_floor_tokens: number | null
  quota_floor_percent: number | null
  // 2026-12-28: pacing mode. concurrency | rpm | tpm | rpm_and_concurrent | disabled.
  // 'rpm_and_concurrent' requires BOTH rpm_limit > 0 and concurrency_limit > 0
  // (rejected server-side otherwise) and the Redis enforce backend for
  // cross-instance coordination.
  concurrency_mode: string | null
  // Requests per minute. Semantics depend on concurrency_mode:
  //   'rpm'                -> token bucket, average rate == rpm_limit
  //   'rpm_and_concurrent' -> strict sliding window: any 60 consecutive
  //                            seconds contains at most rpm_limit admitted
  //                            requests, cluster-wide.
  rpm_limit: number | null
  // Tokens per minute (token-bucket pacing).
  tpm_limit: number | null
  // Per-credential queue capacity. 0 = use the global dispatch default.
  max_queue_depth: number | null
  // Per-credential queue wait budget in ms. 0 = use the global default
  // (0 there means "wait until a slot frees or the client cancels").
  max_queue_wait_ms: number | null
}>) {
  return req<{ message: string }>('PATCH', `/api/providers/${providerId}/credentials/${credId}`, data)
}

export function getCredentialUsage(providerId: number, credId: number, days = 7) {
  return req<CredentialUsage>('GET', `/api/providers/${providerId}/credentials/${credId}/usage?days=${days}`)
}

export function revealCredentialKey(providerId: number, credId: number) {
  return req<{ credential_id: number; api_key: string }>('POST', `/api/providers/${providerId}/credentials/${credId}/reveal`)
}

// Migration 721 (2026-09-18): on-demand vendor balance probe behind the
// credential drawer's "刷新余额" button. GET-only vendor balance API, never
// consumes tokens. success=false keeps the previous balance_usd and carries
// the probe error for inline rendering; a 400 means the vendor has no
// balance endpoint at all (plan vendors report via plan_quota_* instead).
export interface RefreshBalanceResponse {
  success: boolean
  balance_usd?: number
  balance_currency?: string
  balance_source?: 'api'
  balance_checked_at?: string
  error?: string
}

export function refreshCredentialBalance(providerId: number, credId: number) {
  return req<RefreshBalanceResponse>(
    'POST', `/api/providers/${providerId}/credentials/${credId}/refresh-balance`
  )
}

export function revealUnifiedCredentialKey(credId: number) {
  return req<{ credential_id: number; api_key: string }>('POST', `/api/credentials/${credId}/reveal`)
}

export interface SetUnifiedCredentialKeyRequest {
  api_key: string
}

export function setUnifiedCredentialKey(credId: number, body: SetUnifiedCredentialKeyRequest) {
  return req<RotateCredentialPrimaryKeyResponse>(
    'POST',
    `/api/credentials/${credId}/set-key`,
    body,
  )
}

// 2026-09-02: rotate a credential's primary secret without changing its
// identity or model bindings. The backend (admin/provider_credential.go
// rotateCredentialPrimaryKey) requires raw_model_name so it can validate
// the binding before the swap and queue a probe afterwards.
//
// Probe status mirrors the queueCredentialRotationProbe return value:
//   - "queued"             probe was queued for manual model probing
//   - "queue_unavailable"  probe queue refused (warned to slog, surfaced to 0)
//   - "not_configured"     modelProbe pipeline not configured
// probe_queued is a strict boolean derived from probe_status === "queued".
export interface RotateCredentialPrimaryKeyRequest {
  api_key: string
  raw_model_name: string
}

export interface RotateCredentialPrimaryKeyResponse {
  message: string
  probe_status: string
  probe_queued: boolean
}

export function rotateCredentialPrimaryKey(
  providerId: number,
  credId: number,
  body: RotateCredentialPrimaryKeyRequest,
) {
  return req<RotateCredentialPrimaryKeyResponse>(
    'POST',
    `/api/providers/${providerId}/credentials/${credId}/rotate-primary-key`,
    body,
  )
}

// ── GET helper (was: GET with POST fallback) ─────────────────────────────
// 2026-08-23: the prior GET-then-POST fallback masked 500s as POST requests
// (e.g. /api/providers/14/models when migration 361 was missing — GET 500
// surfaced as "POST /api/providers/14/models 500" in the browser and tools).
// Both methods ran the same SELECT path, so the fallback never recovered.
// Drop the fallback; callers wanting POST behaviour should call `req('POST', …)`
// directly. The unused `postBody` parameter is preserved on the signature
// so existing call sites (`getOrPost(path, getParams, body)`) keep compiling
// while we route everyone to the GET-only contract.
export async function getOrPost<T>(
  path: string,
  getParams?: Record<string, string>,
  _postBody?: any
): Promise<T> {
  const qs = getParams && Object.keys(getParams).length > 0 ? '?' + new URLSearchParams(getParams).toString() : ''
  return req<T>('GET', path + qs)
}

// ── Background task API ───────────────────────────────────────────────────

export interface BackgroundTask {
  id: number
  task_type: string
  status: 'running' | 'succeeded' | 'failed'
  provider_id?: number
  credential_id?: number
  request?: any
  result?: any
  error?: string
  started_at: string
  finished_at?: string
  id_inconsistency?: {
    top_provider_id?: number | null
    top_credential_id?: number | null
    request_provider_id?: number | null
    request_credential_id?: number | null
  }
}

export function getTask(taskId: number) {
  return req<BackgroundTask>('GET', `/api/tasks/${taskId}`)
}

export async function pollTask(taskId: number, maxWaitMs = 120000, intervalMs = 2000): Promise<BackgroundTask> {
  const deadline = Date.now() + maxWaitMs
  while (Date.now() < deadline) {
    const task = await getTask(taskId)
    if (task.status !== 'running') return task
    await new Promise(r => setTimeout(r, intervalMs))
  }
  throw new Error('Task polling timeout')
}

// ── Provider Detail ──────────────────────────────────────────────────────

export interface ProviderDetail {
  id: number
  code: string
  display_name: string
  name?: string | null
  catalog_code: string | null
  kind: string
  category: string
  protocol: string
  base_url: string
  egress_profile: string | null
  domestic: boolean
  discount_rate: number
  enabled: boolean
  manual_disabled?: boolean
  header_profile_code?: string | null
  notes: string | null
  vendor_name: string | null
  active_cred_count: number
  healthy_cred_count: number
  warning_cred_count: number
  cooling_cred_count: number
  unreachable_cred_count: number
  available_model_count: number
  unavailable_model_count: number
  error_rate_24h: number
  created_at: string | null
}

export interface ModelOffer {
  id: number
  credential_id: number
  credential_label: string
  raw_model_name: string
  standardized_name: string | null
  canonical_id: number | null
  display_name: string
  available: boolean
  unavailable_reason: string | null
  unavailable_at: string | null
  p95_latency_ms: number | null
  success_rate: number | null
  input_price: number | null
  output_price: number | null
  unit_price_in_per_1m?: number | null
  unit_price_out_per_1m?: number | null
  cache_read_price_per_1m?: number | null
  cache_write_price_per_1m?: number | null
  billing_mode?: string | null
  last_seen_at: string | null
  routing_tier: string
  availability_source: string
  modality?: string
  multimodal_caps?: string[]
  reasoning_caps?: Record<string, unknown> | null
  canonical_status?: string
  admin_protected?: boolean
  source?: string
  /**
   * Upstream-side model identifier — for providers like Volcano Ark this is
   * the deployment endpoint ID (e.g. "ep-20241227XXXX") that must be sent
   * in the request body instead of raw_model_name.  null when unset.
   */
  outbound_model_name?: string | null
  /** 2026-08-11: model IQ fields (standard IQ from benchmarks + per-node measured IQ). */
  canonical_standard_iq?: number | null
  canonical_name?: string
  node_iq?: number | null
  node_iq_avg?: number | null
  node_iq_sample_count?: number
  node_iq_tested_at?: string | null
  /**
   * 2026-08-17: effective context window for this credential×model binding
   * (`COALESCE(cmb.context_window_override, mc.context_window_override, mc.context_window)`).
   * null when neither the binding nor the canonical model advertise a window.
   */
  context_window?: number | null
  /** Raw binding-level override.  null when the canonical value is in effect. */
  context_window_override?: number | null
}

export interface QueryModelsResponse {
  items: ModelOffer[]
  total: number
  page: number
  page_size: number
}

export function getProviderDetail(id: number) {
  return req<ProviderDetail>('GET', `/api/providers/${id}`)
}

export function getProviderModels(providerId: number) {
  return getOrPost<ModelOffer[]>(
    `/api/providers/${providerId}/models`,
    {},
    {}
  )
}

// ── Per-provider model-list refresh (force fetch from vendor API) ────────
// POST  /api/providers/{id}/refresh-models → 202 + { run }
// GET   /api/providers/{id}/refresh-models → { running, latest }
//
// Distinct from getProviderModels which only re-reads the database; this
// actually calls the vendor's /v1/models endpoint and upserts new rows
// into model_offers.  Already-existing rows are kept untouched (we only
// touch availability/last_seen_at on conflict), new model names are
// added.
export interface ProviderRefreshRun {
  run_id: string
  provider_id: number
  status: 'running' | 'succeeded' | 'failed' | 'idle'
  started_at: string
  finished_at: string | null
  heartbeat_at: string | null
  credentials_scanned: number
  models_upserted: number
  credentials_failed: number
  errors: string[]
  message: string
}

export interface ProviderRefreshStartResponse {
  accepted: boolean
  reason: 'started' | 'already_running' | string
  run: ProviderRefreshRun
}

export interface ProviderRefreshStatusResponse {
  running: ProviderRefreshRun | null
  latest: ProviderRefreshRun | null
}

export function refreshProviderModels(providerId: number) {
  return req<ProviderRefreshStartResponse>(
    'POST', `/api/providers/${providerId}/refresh-models`, {}
  )
}

export function getProviderRefreshStatus(providerId: number) {
  return req<ProviderRefreshStatusResponse>(
    'GET', `/api/providers/${providerId}/refresh-models`
  )
}

export function clearProviderModels(providerId: number) {
  return req<{ message: string; deleted: number }>(
    'DELETE', `/api/providers/${providerId}/models`
  )
}

export interface CredentialModelCreateBody {
  raw_model_name: string
  standardized_name?: string | null
  canonical_id?: number | null
  outbound_model_name?: string | null
  available?: boolean
  context_window?: number | null
  modality?: string
  multimodal_caps?: string[]
  reasoning_caps?: Record<string, unknown> | null
  canonical_status?: string
}

export interface CredentialRefreshResult {
  message: string
  models_upserted: number
  models_failed: number
  skipped_protected: number
  protected_bindings: number
  credential_id: number
  provider_id: number
}

export function getCredentialModels(providerId: number, credentialId: number) {
  return req<ModelOffer[]>('GET', `/api/providers/${providerId}/credentials/${credentialId}/models`)
}

export function createCredentialModel(providerId: number, credentialId: number, body: CredentialModelCreateBody) {
  return req<{ id: number; credential_id: number; raw_model_name: string; canonical_id: number }>(
    'POST', `/api/providers/${providerId}/credentials/${credentialId}/models`, body
  )
}

export function clearCredentialModels(providerId: number, credentialId: number, includeProtected = false) {
  const q = includeProtected ? '?include_protected=1' : '?include_protected=0'
  return req<{ message: string; deleted: number; include_protected: boolean; protected_kept?: number }>(
    'DELETE', `/api/providers/${providerId}/credentials/${credentialId}/models${q}`
  )
}

export function refreshCredentialModels(providerId: number, credentialId: number) {
  return req<CredentialRefreshResult>(
    'POST', `/api/providers/${providerId}/credentials/${credentialId}/refresh-models`, {}
  )
}

export function toggleModelOfferState(providerId: number, offerId: number, body: { available: boolean }) {
  return req<{ message: string; available: boolean }>('PATCH', `/api/providers/${providerId}/models/${offerId}/state`, body)
}

export interface ModelOfferSuggestion {
  offer_id: number
  raw_model_name: string
  rule_based: string
  // 2026-09-10: backend matches the raw name against the standard-model
  // catalog (vendor-prefix re-join + bounded typo tolerance, e.g.
  // "cluade/opus-5" → "claude-opus-5", "grok/4.6" → "grok-4.6").
  // suggested_canonical_id is 0 when no match clears the confidence
  // threshold.
  suggested_canonical_id: number
  matches: Array<{
    id: number
    canonical_name: string
    display_name: string | null
    family: string | null
    score: number
  }>
  canonical_options: Array<{
    id: number
    canonical_name: string
    display_name: string | null
    family: string | null
  }>
}

export function getModelOfferSuggestions(providerId: number, offerId: number) {
  return req<ModelOfferSuggestion>('GET', `/api/providers/${providerId}/models/${offerId}/suggestions`)
}

export function updateModelOffer(
  providerId: number,
  offerId: number,
  body: {
    standardized_name?: string | null
    canonical_id?: number | null
    // 2026-09-10: explicit unlink of the standard model. Needed because
    // "canonical_id": null is indistinguishable from an omitted field and
    // the model_offers view trigger masks NULL writes with COALESCE.
    clear_canonical?: boolean
    // outbound_model_name is the upstream-side model identifier (e.g. a
    // Volcano Ark endpoint ID like "ep-20241227XXXX").  Pass an empty
    // string to clear it (revert to raw_model_name).
    outbound_model_name?: string | null
    // 2026-08-17: context_window override at the credential-model binding
    // level.  Positive value = save as override; null / 0 / negative =
    // clear the override so the canonical model value takes effect.
    // The backend writes directly to credential_model_bindings
    // (skipping the model_offers view INSTEAD OF UPDATE trigger).
    context_window?: number | null
    unit_price_in_per_1m?: number | null
    unit_price_out_per_1m?: number | null
    cache_read_price_per_1m?: number | null
    cache_write_price_per_1m?: number | null
    billing_mode?: string | null
  }
) {
  return req<{
    id: number
    raw_model_name: string
    standardized_name: string | null
    canonical_id: number | null
    canonical_name: string | null
    display_name: string | null
    outbound_model_name: string | null
    context_window: number | null
    context_window_override: number | null
    unit_price_in_per_1m: number | null
    unit_price_out_per_1m: number | null
    cache_read_price_per_1m: number | null
    cache_write_price_per_1m: number | null
    billing_mode: string | null
  }>('PATCH', `/api/providers/${providerId}/models/${offerId}`, body)
}

export function startCredentialCheck(providerId: number, credId: number, model?: string) {
  const query = model ? `?model=${encodeURIComponent(model)}` : ''
  return req<{ task_id: number; status: string }>('POST', `/api/providers/${providerId}/credentials/${credId}/check${query}`)
}

export async function checkCredential(providerId: number, credId: number, model?: string) {
  const { task_id } = await startCredentialCheck(providerId, credId, model)
  const task = await pollTask(task_id)
  assertTaskMatches(task, providerId, credId)
  if (task.status === 'failed') {
    throw new Error(task.error || 'credential check failed')
  }
  return (task.result ?? {}) as CredentialCheckResult
}

export async function checkCredentialHealth(providerId: number, credId: number) {
  const { task_id } = await startCredentialCheck(providerId, credId)
  const task = await pollTask(task_id)
  assertTaskMatches(task, providerId, credId)
  return task
}

/**
 * Defensive guard: the polled task row must refer to the same
 * (providerId, credId) we just triggered. If the server's row has different
 * IDs we are looking at someone else's task (DB drift, a stale insert path,
 * or a UI race). Surface that explicitly instead of silently swallowing it.
 */
function assertTaskMatches(task: BackgroundTask, providerId: number, credId: number) {
  const tp = task.provider_id
  const tc = task.credential_id
  if (tp == null || tc == null) return
  if (tp === providerId && tc === credId) return
  const msg =
    `[check] task ${task.id} refers to provider=${tp} credential=${tc} ` +
    `but caller requested provider=${providerId} credential=${credId}; ` +
    `treating as a stale/foreign task`
  console.error(msg, task)
  throw new Error(msg)
}

export function batchRecoverCredentials(providerId: number) {
  return req<{ recovered: number; message: string }>('POST', `/api/providers/${providerId}/batch-recover`)
}

export function resetCredentialAvailability(providerId: number, credId: number) {
  return req<{ message: string }>('POST', `/api/providers/${providerId}/credentials/${credId}/reset-availability`)
}

export function resetCredentialQuota(providerId: number, credId: number) {
  return req<{ message: string }>('POST', `/api/providers/${providerId}/credentials/${credId}/reset-quota`)
}

export function resetCredentialFpSlots(providerId: number, credId: number) {
  return req<{ message: string; deleted_slots: number; deleted_pins: number }>(
    'POST', `/api/providers/${providerId}/credentials/${credId}/reset-fp-slots`
  )
}

export function releaseCredentialFpSlot(providerId: number, credId: number, slotIndex: number) {
  return req<{ message: string; released: boolean; slot_index: number }>(
    'POST', `/api/providers/${providerId}/credentials/${credId}/release-fp-slot`, { slot_index: slotIndex }
  )
}

export interface FpSlotDetail {
  index: number
  holder: string
  ttl_seconds: number
  expired: boolean
  memory_mode?: boolean
  session_title?: string
  session_id?: string
}

export interface FpSlotStats {
  credential_id: number
  slot_limit?: number
  healthy_slots: number
  occupied_slots: number
  free_slots?: number
  holders?: string[]
  details?: FpSlotDetail[]
  unlimited?: boolean
  message?: string
}

export function getCredentialFpSlotStats(providerId: number, credId: number) {
  return req<FpSlotStats>(
    'GET', `/api/providers/${providerId}/credentials/${credId}/fp-slot-stats`
  )
}

// V3.1 (2026-06-26): per-slot fingerprint + inflight details for the
// credential-detail "双层槽位信息" panel. Backed by
// admin/credential_slot_info.go handler /api/credentials/{id}/slots.
export interface SlotInfoV3 {
  index: number
  holder: string
  ttl_seconds: number
  expired: boolean
  inflight: number
  pin_holder: string
  pin_ttl_seconds: number
  memory_mode: boolean
}

export interface SlotInfoResponse {
  credential_id: number
  enabled: boolean
  fp_slot_limit: number | null
  total_slots: number
  active_slots: number
  total_inflight: number
  slots: SlotInfoV3[]
}

export function getCredentialSlots(credId: number) {
  return req<SlotInfoResponse>('GET', `/api/credentials/${credId}/slots`)
}

export function forceRecoverCredential(credId: number) {
  return req<{ triggered: boolean; credential_id: number }>(
    'POST', `/api/providers/credentials/${credId}/force-recover`
  )
}

export function updateCredentialLifecycle(providerId: number, credId: number, lifecycle_status: CredentialLifecycleStatus) {
  return req<{ message: string }>(
    'PATCH', `/api/providers/${providerId}/credentials/${credId}/lifecycle`, { lifecycle_status }
  )
}

export function startDiagnose(providerId: number, opts: { force?: boolean } = {}) {
  return req<{ task_id: number; status: string }>('POST', `/api/providers/${providerId}/diagnose`, opts)
}

export function getDiagnoseResult(providerId: number) {
  return req<any>('GET', `/api/providers/${providerId}/diagnose`)
}

export async function diagnoseProvider(providerId: number, opts: { force?: boolean } = {}) {
  const { task_id } = await startDiagnose(providerId, opts)
  const task = await pollTask(task_id)
  assertProviderMatches(task, providerId)
  return task
}

/**
 * Same defensive guard as assertTaskMatches but for provider-only tasks
 * (diagnose). If the polled task row belongs to a different provider, fail
 * loudly instead of silently reporting wrong-provider results.
 */
function assertProviderMatches(task: BackgroundTask, providerId: number) {
  const tp = task.provider_id
  if (tp == null) return
  if (tp === providerId) return
  const msg =
    `[diagnose] task ${task.id} refers to provider=${tp} ` +
    `but caller requested provider=${providerId}; ` +
    `treating as a stale/foreign task`
  console.error(msg, task)
  throw new Error(msg)
}

export function queryProviderModels(providerId: number, body: {
  q?: string
  available?: boolean
  unavailable_reason?: string
  credential_id?: number
  min_success_rate?: number
  max_p95_latency?: number
  page?: number
  page_size?: number
}) {
  const getParams: Record<string, string> = {}
  if (body.q) getParams.q = body.q
  if (body.available !== undefined) getParams.available = String(body.available)
  if (body.unavailable_reason) getParams.unavailable_reason = body.unavailable_reason
  if (body.credential_id) getParams.credential_id = String(body.credential_id)
  if (body.min_success_rate) getParams.min_success_rate = String(body.min_success_rate)
  if (body.max_p95_latency) getParams.max_p95_latency = String(body.max_p95_latency)
  if (body.page) getParams.page = String(body.page)
  if (body.page_size) getParams.page_size = String(body.page_size)
  return getOrPost<QueryModelsResponse>(`/api/providers/${providerId}/query`, getParams, body)
}

// ── Provider logs (one entry per request log row, scoped to a provider) ──

export interface ProviderLogEntry {
  ts: string | null
  request_id: string | null
  credential_id: number | null
  credential_label?: string | null
  client_model: string | null
  outbound_model: string | null
  canonical_name?: string | null
  canonical_model?: string | null
  provider_model?: string | null
  success: boolean
  error_kind: string | null
  prompt_tokens: number | null
  completion_tokens: number | null
  total_tokens: number | null
  /**
   * 本次请求的成本（美元）。
   *
   * ★ null = **未计价**（没有可用价格 / 上游没报），**不是 0**。
   *   0 是「算出来是 0」。两者在页面上必须显示成不同的东西：
   *   把「未计价」渲染成 $0.0000 ⇒ 一条**没有价格**的供应商会被读成
   *   「这一周成本是 $0」⇒ 一盏永远亮着的绿灯。
   */
  cost_usd: number | null
  latency_ms: number | null
  stream: boolean | null
  /** 缓存读取 token（provider 侧的缓存命中量）。 */
  cache_read_tokens: number | null
  /** 缓存写入 token（provider 侧的缓存写入量）。 */
  cache_write_tokens: number | null
  /** 内部积分扣减（积分面启用时才有值；未启用 ⇒ null）。 */
  credits_charged: number | null
  /** 原生币种计价（非 USD 供应商用它与 cost_usd 并存）。 */
  cost_display: number | null
  cost_currency: string | null
  /** 用量来源：llm（上游真实上报）/ estimated（估算）/ 其他。 */
  usage_source: string | null
}

/**
 * 请求列表的成本/积分统计（与列表**同一 where 口径**）。
 *
 * ★ avg / p95 只对**已计价**的行有意义（NULL 不参与聚合）⇒
 *   必须与 priced_requests 一起看：否则「平均 $0.00」会被读成
 *   「这些请求不花钱」，而真相可能是「这些请求根本没计价」。
 *
 * ★★ 「已计价」= cost_usd > 0（**不是** IS NOT NULL）：
 *   历史行（旧版写路径）把「算不出来」落成 0.00000000 ⇒ 用 IS NOT NULL
 *   会把几千行历史未计价行算成「已计价」⇒ p95=0 ⇒ Top5% 退化成不过滤。
 *   ⇒ 零值行单列在 zero_cost_requests，不混进均值分母、也不隐藏。
 */
export interface ProviderLogsStats {
  requests: number
  priced_requests: number
  /** cost_usd = 0 的行数（历史「未计价落 0」的形态）。 */
  zero_cost_requests: number
  /** cost_usd IS NULL 的行数（未计价：新语义下的形态）。 */
  unpriced_requests: number
  total_cost_usd: number
  avg_cost_usd: number | null
  p50_cost_usd: number | null
  p95_cost_usd: number | null
  max_cost_usd: number | null
  credited_requests: number
  total_credits: number
  avg_credits: number | null
  cache_read_tokens: number
  cache_write_tokens: number
}

export interface ProviderLogsResponse {
  items: ProviderLogEntry[]
  total: number
  page: number
  page_size: number
  stats: ProviderLogsStats
  /** 生效的「只看成本最高的 N%」比例（0 = 未启用）。 */
  cost_top_pct: number
  /** 该过滤的**门槛**（= 同口径下的 p95）；未启用时为 null。 */
  cost_threshold_usd: number | null
}

export function getProviderLogs(providerId: number, body: {
  credential_id?: number
  model?: string
  from_ts?: string
  to_ts?: string
  success?: boolean
  error_kind?: string
  /** 只保留成本最高的 N%（如 5 = 最高的 5%）；0/不给 = 不过滤。 */
  cost_top_pct?: number
  page?: number
  page_size?: number
} = {}) {
  const getParams: Record<string, string> = {}
  if (body.credential_id) getParams.credential_id = String(body.credential_id)
  if (body.model) getParams.model = body.model
  if (body.from_ts) getParams.from_ts = body.from_ts
  if (body.to_ts) getParams.to_ts = body.to_ts
  if (body.success !== undefined) getParams.success = String(body.success)
  if (body.error_kind) getParams.error_kind = body.error_kind
  if (body.cost_top_pct) getParams.cost_top_pct = String(body.cost_top_pct)
  if (body.page) getParams.page = String(body.page)
  if (body.page_size) getParams.page_size = String(body.page_size)
  return getOrPost<ProviderLogsResponse>(`/api/providers/${providerId}/logs`, getParams, body)
}

// ── Diagnose response shape (full snapshot from /diagnose endpoint) ──────

export interface DiagnoseModelsProbe {
  status_code: number
  latency_ms: number
  error: string
  models_count: number
  sample_models: string[]
}

export interface DiagnoseChatProbe {
  status_code: number
  latency_ms: number
  error: string
  model_in_response: string
}

export interface DiagnoseCredResult {
  credential_id: number
  label: string
  status: string
  circuit_state: string
  availability_state: string
  health_status: string
  consecutive_failures: number
  models_probe: DiagnoseModelsProbe
  chat_probe: DiagnoseChatProbe
}

export interface DiagnoseErrorClassification {
  auth_errors: number
  rate_limit_errors: number
  timeout_errors: number
  model_not_found_errors: number
  other_errors: number
}

export interface DiagnoseHealthScore {
  credential_id: number
  score: number
}

export interface DiagnoseSummary {
  total_credentials: number
  healthy: number
  degraded: number
  unreachable: number
  cooling: number
  disabled: number
  models_coverage_pct: number
  avg_latency_ms: number
}

export interface FullDiagnoseResponse {
  provider_id: number
  provider_code: string
  enabled: boolean
  base_url: string
  protocol: string
  timestamp: string
  credentials: DiagnoseCredResult[]
  summary: DiagnoseSummary
  error_classification: DiagnoseErrorClassification
  health_scores: DiagnoseHealthScore[]
}
