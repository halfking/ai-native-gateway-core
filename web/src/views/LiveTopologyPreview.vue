<script setup lang="ts">
// LiveTopologyPreview.vue —— **仅 DEV** 的实时拓扑夹具预览页（2026-10-16）
//
// 为什么要它：拓扑页的第一验收标准是「够炫够直观」，这条判据没法用
// 单测表达；而 `/live` 需要登录态 + 真实 SSE 才能看到数据。仓库里已有同款
// 做法（views/DispatchWaterfallPreview.vue，路由只在 import.meta.env.DEV 注册），
// 这里照抄：直接把夹具写进 liveStreamStore 的单例状态，组件照常跑
// 过滤/布局/动画/降级全链路，不加任何生产代码分支。
//
// 生产构建里这个文件不会被路由引用（vite 按路由 chunk 收集），也不注册菜单。

import { onMounted, onUnmounted } from 'vue'
import LiveTopologyView from './LiveTopologyView.vue'
import { liveStreamState } from '../composables/liveStreamStore'
import type { ActionEvent, LiveNodeStatus, LiveRequest } from '../composables/liveStreamStore'

const T0 = Date.now()

function iso(offsetMs: number): string {
  return new Date(T0 - offsetMs).toISOString()
}

const NODES: LiveNodeStatus[] = [
  { credential_id: 7, manual_disabled: false, credential_label: 'ds-key-a', provider_code: 'deepseek', health_status: 'healthy', circuit_state: 'closed', availability_state: 'available', quota_state: 'ok', in_flight: 3, last_latency_ms: 820, raw_models: ['deepseek-chat'] },
  { credential_id: 8, manual_disabled: false, credential_label: 'mm-key-b', provider_code: 'moonshot', health_status: 'healthy', circuit_state: 'closed', availability_state: 'available', quota_state: 'ok', in_flight: 1, last_latency_ms: 640 },
  { credential_id: 9, manual_disabled: false, credential_label: 'qz-key-c', provider_code: 'qianwen', health_status: 'warning', circuit_state: 'half_open', availability_state: 'available', quota_state: 'quota_low', in_flight: 0, last_latency_ms: 2400 },
  { credential_id: 10, manual_disabled: false, credential_label: 'zs-key-d', provider_code: 'zhipu', health_status: 'unreachable', circuit_state: 'open', availability_state: 'unavailable', quota_state: 'ok', in_flight: 0, last_error: 'upstream_timeout' },
  { credential_id: 11, manual_disabled: false, credential_label: 'ds-key-e', provider_code: 'deepseek', health_status: 'healthy', circuit_state: 'closed', availability_state: 'available', quota_state: 'ok', in_flight: 0 },
  // 内部直连节点（2026-10-28 选路层轮）：本地托管供应商，供直连徽标/分桶验收。
  { credential_id: 21, manual_disabled: false, credential_label: 'local-no-key', provider_code: 'local-ollama', health_status: 'healthy', circuit_state: 'closed', availability_state: 'available', quota_state: 'ok', in_flight: 1, last_latency_ms: 950 },
]

const CLIENTS = [
  { agent_name: 'claude-code', client_protocol: 'anthropic', n: 34 },
  { agent_name: 'codex', client_protocol: 'openai', n: 21 },
  { agent_name: 'curl', client_protocol: 'openai', n: 12 },
  { agent_name: 'zcode', client_protocol: 'anthropic', n: 7 },
]

const CHAINS = [
  { provider_code: 'deepseek', credential_id: 7, credential_label: 'ds-key-a', canonical_name: 'deepseek-chat', n: 30, health: 'healthy' },
  { provider_code: 'moonshot', credential_id: 8, credential_label: 'mm-key-b', canonical_name: 'moonshot-v1-128k', n: 22, health: 'healthy' },
  { provider_code: 'qianwen', credential_id: 9, credential_label: 'qz-key-c', canonical_name: 'qwen-max', n: 13, health: 'healthy' },
  { provider_code: 'zhipu', credential_id: 10, credential_label: 'zs-key-d', canonical_name: 'glm-4.5', n: 9, health: 'failure' },
]

function buildRequests(): LiveRequest[] {
  const out: LiveRequest[] = []
  let i = 0
  for (const client of CLIENTS) {
    for (let k = 0; k < client.n; k += 1) {
      const chain = CHAINS[(i * 7 + k * 3) % CHAINS.length]
      const isFail = chain.health === 'failure' && k % 4 !== 0
      const ts = iso(1000 + i * 900 + k * 320)
      out.push({
        type: 'request',
        request_id: `preview-${i}-${k}`,
        ts,
        model: chain.canonical_name,
        canonical_name: chain.canonical_name,
        model_category: 'domestic',
        provider_code: chain.provider_code,
        credential_id: chain.credential_id,
        credential_label: chain.credential_label,
        status: isFail ? 'failure' : 'success',
        latency_ms: isFail ? 5000 + k * 40 : 420 + ((k * 137) % 1800),
        prompt_tokens: 600 + ((k * 91) % 3200),
        completion_tokens: 120 + ((k * 37) % 900),
        total_tokens: 720 + ((k * 128) % 4100),
        cost_usd: 0.0021 * (k + 1),
        error_kind: isFail ? 'upstream_timeout' : null,
        failure_stage: isFail ? 'upstream' : null,
        agent_name: client.agent_name,
        agent_type: 'cli',
        client_protocol: client.client_protocol,
        is_probe: k % 11 === 0,
        ...(k % 11 === 0 ? { probe_origin: 'scheduled' as const, probe_attempt: 1 } : {}),
        // 2026-10-28 选路层轮：让选路扇出带与压缩格有非零读数可验收。
        // 每 7 条里 1 条 auto（带任务类型分布）；压缩按环回口径标
        // compressed（2026-10-28 遗留②：压缩格计数判据从 token_band 档位
        // 换成「压缩层实际改写出站体」——每 6 条里 1 条实际压缩）。
        ...(k % 7 === 3
          ? { is_auto_request: true, task_type: (['code', 'chat', 'reasoning'] as const)[k % 3], client_model: chain.canonical_name }
          : {}),
        ...(k % 6 === 2
          ? { compressed: true, token_band: k % 12 === 2 ? ('below' as const) : ('forced' as const) }
          : {}),
      } satisfies LiveRequest)
      i += 1
    }
  }
  // 内部直连链（2026-10-28 选路层轮）：本地托管供应商（kind='local'）的
  // 请求 + 对应 node_update —— 验收「直连」扇出分桶与供应端节点直连徽标。
  // ★ 直连判定靠 providers.kind，DEV 夹具页没有后端可查 —— 由本页在挂载时
  //   向 useLiveTopology 注入一个 dev-only 集合（见下方 loadLocalProviders 桩）。
  for (let k = 0; k < 5; k += 1) {
    out.push({
      type: 'request', request_id: `preview-local-${k}`, ts: iso(800 + k * 640),
      model: k % 2 ? 'qwen3:30b-a3b' : 'qwen3.8:27b-mlx',
      canonical_name: k % 2 ? 'qwen3:30b-a3b' : 'qwen3.8:27b-mlx',
      provider_code: 'local-ollama', credential_id: 21, credential_label: 'local-no-key',
      status: 'success', latency_ms: 900 + k * 120,
      prompt_tokens: 400, completion_tokens: 180, total_tokens: 580,
      agent_name: 'zcode', client_protocol: 'openai',
    } satisfies LiveRequest)
  }
  // 两条在途请求：让「进行中」状态与在途环有东西可画
  out.push({
    type: 'request', request_id: 'preview-inflight-1', ts: iso(200), model: 'deepseek-chat',
    canonical_name: 'deepseek-chat', provider_code: 'deepseek', credential_id: 7,
    credential_label: 'ds-key-a', status: 'in_progress', latency_ms: null,
    total_tokens: 1500, agent_name: 'claude-code', client_protocol: 'anthropic',
  } satisfies LiveRequest)
  out.push({
    type: 'request', request_id: 'preview-inflight-2', ts: iso(120), model: 'qwen-max',
    canonical_name: 'qwen-max', provider_code: 'qianwen', credential_id: 9,
    credential_label: 'qz-key-c', status: 'in_progress', latency_ms: null,
    total_tokens: 2400, agent_name: 'codex', client_protocol: 'openai',
  } satisfies LiveRequest)
  const route = { model: 'deepseek-chat', provider_code: 'deepseek', credential_id: 7, agent_name: 'codex' }
  out.push(
    { ...route, ts: iso(115), request_id: 'preview-budget', status: 'rate_limited',
      error_kind: 'tenant_budget_exceeded', failure_stage: 'upstream', latency_ms: 3 },
    { ...route, ts: iso(113), request_id: 'preview-retry', status: 'success', latency_ms: 1389 },
    { ...route, ts: iso(111), request_id: 'preview-upstream-limit', status: 'rate_limited',
      failure_stage: 'upstream', error_kind: 'upstream_rate_limited', latency_ms: 172 },
    { ...route, ts: iso(105), request_id: 'preview-timeout', status: 'failure',
      failure_stage: 'upstream', error_kind: 'upstream_timeout', latency_ms: 5021 },
    { ts: iso(100), request_id: 'preview-gateway-limit', agent_name: 'curl', model: 'deepseek-chat',
      status: 'rate_limited', failure_stage: 'gateway', error_kind: 'rate_limit_exceeded', latency_ms: 4 },
    { ...route, ts: iso(80), request_id: 'preview-delivered', status: 'success',
      gw_session_id: 'preview-only', is_auto_request: true, task_type: 'code',
      latency_ms: 862, prompt_tokens: 1168, completion_tokens: 286, total_tokens: 1454 },
  )
  return out
}

function buildActions(): Map<string, ActionEvent[]> {
  const map = new Map<string, ActionEvent[]>()
  const pipeline: ActionEvent[] = [
    { seq: 1, action: 'arrive' },
    { seq: 2, action: 'approval_decided', detail: { decision: 'pass', dur_ms: '3' } },
    { seq: 3, action: 'injection_scored', detail: { decision: 'pass', dur_ms: '2' } },
    { seq: 4, action: 'route_resolved', detail: { candidates: '4' } },
    { seq: 5, action: 'credential_selected', detail: { weight: '0.75' } },
    { seq: 6, action: 'node_enqueued', detail: { queue_depth: '2' } },
    { seq: 7, action: 'upstream_request', detail: { attempt: '1' } },
  ]
  for (let k = 0; k < 5; k++) {
    map.set(`preview-local-${k}`, [
      { seq: 1, action: 'arrive', detail: { local_inference: 'true' } },
      ...pipeline.slice(3),
    ])
  }
  const classified = pipeline.map(event => event.action === 'route_resolved'
    ? { ...event, detail: { ...event.detail, auto: 'true', auto_task_type: 'code', auto_confidence: '0.94' } } : event)
  map.set('preview-delivered', [...classified, { seq: 8, action: 'first_byte', detail: { ttfb_ms: '173' } },
    { seq: 9, action: 'reply', detail: { status: 'success', latency_ms: '862' } }])
  map.set('preview-retry', [...pipeline,
    { seq: 8, action: 'node_switch', retry: true },
    { seq: 9, action: 'upstream_request', detail: { attempt: '2' } },
    { seq: 10, action: 'first_byte', detail: { ttfb_ms: '571' } },
    { seq: 11, action: 'reply', detail: { status: 'success', latency_ms: '1389' } }])
  map.set('preview-timeout', [...pipeline, { seq: 8, action: 'reply', detail: { status: 'failure' } }])
  map.set('preview-upstream-limit', [...pipeline, { seq: 8, action: 'reply', detail: { status: 'rate_limited' } }])
  map.set('preview-gateway-limit', [{ seq: 1, action: 'arrive' },
    { seq: 2, action: 'reply', detail: { status: 'rate_limited', latency_ms: '4' } }])
  // DEV-only example of ordered, partial telemetry for the in-flight request.
  map.set('preview-inflight-1', [
    { seq: 1, action: 'arrive', stage_category: 'routing' },
    { seq: 2, action: 'route_resolved', stage_category: 'routing' },
    { seq: 3, action: 'model_enqueued', stage_category: 'routing', queue_depth: 2 },
    { seq: 4, action: 'node_selected', stage_category: 'routing' },
    { seq: 5, action: 'upstream_request', stage_category: 'llm' },
  ])
  const target = liveStreamState.requests.find((r) => r.credential_id === 10)?.request_id
  if (!target) return map
  map.set(target, [
    { seq: 1, action: 'auth', stage_category: 'routing', status: 'ok', ts: iso(3000) },
    { seq: 2, action: 'enqueue', stage_category: 'routing', queue_depth: 3, status: 'ok' },
    { seq: 3, action: 'resolve', stage_category: 'routing', auto_decision: 'weight', credential_id: 10, credential_label: 'zs-key-d', blocked_reasons: ['quota_cap_near'] },
    { seq: 4, action: 'upstream', stage_category: 'llm', credential_id: 10, ttfb_ms: 2100, error_kind: 'upstream_timeout' },
    { seq: 5, action: 'fallback', stage_category: 'retrying', from_credential_id: 10, to_credential_id: 7, credential_label: 'ds-key-a', reason: 'circuit_open' },
    { seq: 6, action: 'terminal', stage_category: 'terminal', status: 'failure', error_kind: 'upstream_timeout' },
  ])
  return map
}

let restore: (() => void) | null = null

/** DEV 夹具页没有后端可查 provider kinds（kind='local' 判定直连分桶）与统计
 *  端点（/live 的统计条件与两侧明细卡片）。只拦这几个端点、回夹具 JSON；
 *  卸载时还原 —— 不在生产代码加 dev 分支。
 *  ★ 在 **setup 顶层**装（不是 onMounted）：LiveTopologyView 是子组件，
 *    它的 onMounted（loadLocalProviders / useLiveStats 发 fetch）先于本页
 *    onMounted 执行，装晚了拦截就是死的（请求已飞）。 */
const unpatchKinds = patchProviderKindsFetch()

type PreviewRow = {
  code: string
  name: string
  providerId: number
  requests: number
  success: number
  failure: number
  rate_limited: number
  prompt_tokens: number
  completion_tokens: number
  cache_read_tokens: number
  cache_write_tokens: number
}

const PREVIEW_PROVIDERS: PreviewRow[] = [
  { code: 'deepseek', name: 'DeepSeek', providerId: 12, requests: 642, success: 620, failure: 18, rate_limited: 4, prompt_tokens: 420_000, completion_tokens: 128_000, cache_read_tokens: 82_000, cache_write_tokens: 6_000 },
  { code: 'moonshot', name: 'Moonshot', providerId: 13, requests: 468, success: 452, failure: 12, rate_limited: 4, prompt_tokens: 310_000, completion_tokens: 96_000, cache_read_tokens: 58_000, cache_write_tokens: 4_000 },
  { code: 'qianwen', name: 'Qianwen', providerId: 14, requests: 364, success: 348, failure: 12, rate_limited: 4, prompt_tokens: 240_000, completion_tokens: 74_000, cache_read_tokens: 44_000, cache_write_tokens: 2_000 },
  { code: 'zhipu', name: 'Zhipu', providerId: 15, requests: 188, success: 172, failure: 12, rate_limited: 4, prompt_tokens: 130_000, completion_tokens: 38_000, cache_read_tokens: 20_000, cache_write_tokens: 1_000 },
  { code: 'local-ollama', name: 'Local Ollama', providerId: 21, requests: 142, success: 140, failure: 2, rate_limited: 0, prompt_tokens: 70_000, completion_tokens: 22_000, cache_read_tokens: 12_000, cache_write_tokens: 1_000 },
]

const PREVIEW_MODELS: PreviewRow[] = [
  { code: 'deepseek-chat', name: 'deepseek-chat', providerId: 0, requests: 546, success: 530, failure: 12, rate_limited: 4, prompt_tokens: 360_000, completion_tokens: 110_000, cache_read_tokens: 72_000, cache_write_tokens: 5_000 },
  { code: 'moonshot-v1-128k', name: 'moonshot-v1-128k', providerId: 0, requests: 392, success: 380, failure: 8, rate_limited: 4, prompt_tokens: 270_000, completion_tokens: 84_000, cache_read_tokens: 50_000, cache_write_tokens: 3_000 },
  { code: 'qwen-max', name: 'qwen-max', providerId: 0, requests: 318, success: 304, failure: 10, rate_limited: 4, prompt_tokens: 210_000, completion_tokens: 66_000, cache_read_tokens: 38_000, cache_write_tokens: 2_000 },
  { code: 'glm-4.5', name: 'glm-4.5', providerId: 0, requests: 264, success: 246, failure: 14, rate_limited: 4, prompt_tokens: 180_000, completion_tokens: 54_000, cache_read_tokens: 32_000, cache_write_tokens: 2_000 },
  { code: 'qwen3:30b-a3b', name: 'qwen3:30b-a3b', providerId: 0, requests: 146, success: 144, failure: 2, rate_limited: 0, prompt_tokens: 72_000, completion_tokens: 22_000, cache_read_tokens: 12_000, cache_write_tokens: 1_000 },
  { code: 'qwen3.8:27b-mlx', name: 'qwen3.8:27b-mlx', providerId: 0, requests: 138, success: 136, failure: 2, rate_limited: 0, prompt_tokens: 68_000, completion_tokens: 22_000, cache_read_tokens: 12_000, cache_write_tokens: 1_000 },
]

const PREVIEW_CLIENTS: PreviewRow[] = [
  { code: 'claude-code', name: 'claude-code', providerId: 0, requests: 802, success: 776, failure: 20, rate_limited: 6, prompt_tokens: 470_000, completion_tokens: 140_000, cache_read_tokens: 96_000, cache_write_tokens: 7_000 },
  { code: 'codex', name: 'codex', providerId: 0, requests: 512, success: 494, failure: 14, rate_limited: 4, prompt_tokens: 340_000, completion_tokens: 104_000, cache_read_tokens: 68_000, cache_write_tokens: 4_000 },
  { code: 'zcode', name: 'zcode', providerId: 0, requests: 286, success: 276, failure: 6, rate_limited: 4, prompt_tokens: 190_000, completion_tokens: 58_000, cache_read_tokens: 38_000, cache_write_tokens: 2_000 },
  { code: 'curl', name: 'curl', providerId: 0, requests: 204, success: 196, failure: 6, rate_limited: 2, prompt_tokens: 120_000, completion_tokens: 34_000, cache_read_tokens: 10_000, cache_write_tokens: 1_000 },
]

function scaleRow(row: PreviewRow, factor: number): PreviewRow {
  const n = (v: number) => (factor === 1 ? v : Math.max(row.requests > 0 ? 0 : 0, Math.round(v * factor)))
  return {
    ...row,
    requests: n(row.requests),
    success: n(row.success),
    failure: n(row.failure),
    rate_limited: n(row.rate_limited),
    prompt_tokens: n(row.prompt_tokens),
    completion_tokens: n(row.completion_tokens),
    cache_read_tokens: n(row.cache_read_tokens),
    cache_write_tokens: n(row.cache_write_tokens),
  }
}

function previewStatsBody(path: string, search: URLSearchParams): unknown | null {
  const win = search.get('window')
  const factor = win === '5m' ? 0.03 : win === '1h' ? 0.18 : 1
  const scaled = (rows: PreviewRow[]) => rows.map((row) => scaleRow(row, factor))
  const envelope = win ? { window: win } : { day_utc: '2026-12-21', source_high_watermark: '2026-12-21T05:00:00Z' }

  if (path.endsWith('/api/admin/topology/providers-today')) {
    const rows = scaled(PREVIEW_PROVIDERS)
    const total = rows.reduce((acc, r) => ({
      requests: acc.requests + r.requests,
      success: acc.success + r.success,
      failure: acc.failure + r.failure,
      rate_limited: acc.rate_limited + r.rate_limited,
      prompt_tokens: acc.prompt_tokens + r.prompt_tokens,
      completion_tokens: acc.completion_tokens + r.completion_tokens,
      cache_read_tokens: acc.cache_read_tokens + r.cache_read_tokens,
      cache_write_tokens: acc.cache_write_tokens + r.cache_write_tokens,
      total_tokens: acc.total_tokens + r.prompt_tokens + r.completion_tokens,
      credits_charged: acc.credits_charged + r.requests,
      cost_usd: acc.cost_usd + r.requests * 0.007,
    }), { requests: 0, success: 0, failure: 0, rate_limited: 0, prompt_tokens: 0, completion_tokens: 0, cache_read_tokens: 0, cache_write_tokens: 0, total_tokens: 0, credits_charged: 0, cost_usd: 0 })
    const items = rows.map((r) => ({
      provider_id: r.providerId,
      catalog_code: r.code,
      display_name: r.name,
      enabled: true,
      known: true,
      requests: r.requests,
      success: r.success,
      failure: r.failure,
      rate_limited: r.rate_limited,
      prompt_tokens: r.prompt_tokens,
      completion_tokens: r.completion_tokens,
      cache_read_tokens: r.cache_read_tokens,
      cache_write_tokens: r.cache_write_tokens,
      total_tokens: r.prompt_tokens + r.completion_tokens,
      credits_charged: r.requests,
      cost_usd: Math.round(r.requests * 0.007 * 1000) / 1000,
      share: total.requests ? r.requests / total.requests : 0,
    }))
    return { ...envelope, totals: total, items }
  }

  if (path.endsWith('/api/admin/topology/clients-today')) {
    const rows = scaled(PREVIEW_CLIENTS)
    const totalRequests = rows.reduce((sum, r) => sum + r.requests, 0)
    return {
      ...envelope,
      total_requests: totalRequests,
      items: rows.map((r) => ({
        client_key: r.code,
        requests: r.requests,
        success: r.success,
        failure: r.failure,
        rate_limited: r.rate_limited,
        prompt_tokens: r.prompt_tokens,
        completion_tokens: r.completion_tokens,
        cache_read_tokens: r.cache_read_tokens,
        cache_write_tokens: r.cache_write_tokens,
        total_tokens: r.prompt_tokens + r.completion_tokens,
        credits_charged: r.requests,
        cost_usd: Math.round(r.requests * 0.007 * 1000) / 1000,
        share: totalRequests ? r.requests / totalRequests : 0,
      })),
    }
  }

  if (path.endsWith('/api/admin/topology/models-today')) {
    const rows = scaled(PREVIEW_MODELS)
    const totalRequests = rows.reduce((sum, r) => sum + r.requests, 0)
    const byProvider = search.get('by') === 'provider'
    const modelProviders: Record<string, PreviewRow[]> = {
      'deepseek-chat': PREVIEW_PROVIDERS.filter((p) => p.code === 'deepseek' || p.code === 'local-ollama'),
      'moonshot-v1-128k': PREVIEW_PROVIDERS.filter((p) => p.code === 'moonshot'),
      'qwen-max': PREVIEW_PROVIDERS.filter((p) => p.code === 'qianwen' || p.code === 'zhipu'),
      'glm-4.5': PREVIEW_PROVIDERS.filter((p) => p.code === 'zhipu' || p.code === 'qianwen'),
      'qwen3:30b-a3b': PREVIEW_PROVIDERS.filter((p) => p.code === 'local-ollama'),
      'qwen3.8:27b-mlx': PREVIEW_PROVIDERS.filter((p) => p.code === 'local-ollama'),
    }
    return {
      ...envelope,
      total_requests: totalRequests,
      items: rows.map((r, index) => {
        const subs = byProvider ? (modelProviders[r.code] ?? []) : []
        const subTotal = subs.reduce((sum, s) => sum + s.requests, 0) || 1
        return {
          canonical_id: index + 1,
          canonical_name: r.code,
          raw_model_name: r.code,
          requests: r.requests,
          success: r.success,
          failure: r.failure,
          rate_limited: r.rate_limited,
          prompt_tokens: r.prompt_tokens,
          completion_tokens: r.completion_tokens,
          cache_read_tokens: r.cache_read_tokens,
          cache_write_tokens: r.cache_write_tokens,
          total_tokens: r.prompt_tokens + r.completion_tokens,
          credits_charged: r.requests,
          cost_usd: Math.round(r.requests * 0.007 * 1000) / 1000,
          share: totalRequests ? r.requests / totalRequests : 0,
          ...(byProvider ? {
            providers: subs.map((s) => ({
              provider_id: s.providerId,
              catalog_code: s.code,
              display_name: s.name,
              known: true,
              requests: s.requests,
              success: s.success,
              failure: s.failure,
              rate_limited: s.rate_limited,
              prompt_tokens: s.prompt_tokens,
              completion_tokens: s.completion_tokens,
              cache_read_tokens: s.cache_read_tokens,
              cache_write_tokens: s.cache_write_tokens,
              total_tokens: s.prompt_tokens + s.completion_tokens,
              credits_charged: s.requests,
              cost_usd: Math.round(s.requests * 0.007 * 1000) / 1000,
              share: s.requests / subTotal,
            })),
          } : {}),
        }
      }),
    }
  }

  return null
}

function patchProviderKindsFetch(): () => void {
  const raw = window.fetch.bind(window)
  window.fetch = ((input: RequestInfo | URL, init?: RequestInit) => {
    const url = typeof input === 'string' ? input : input instanceof URL ? input.href : input.url
    if (url.includes('/api/admin/topology/provider-kinds')) {
      return Promise.resolve(
        new Response(
          JSON.stringify({ items: [{ code: 'local-ollama', kind: 'local' }, { code: 'local-mlx-lm', kind: 'local' }] }),
          { status: 200, headers: { 'content-type': 'application/json' } },
        ),
      )
    }
    if (url.includes('/api/admin/topology/')) {
      const parsed = new URL(url, window.location.origin)
      const body = previewStatsBody(parsed.pathname, parsed.searchParams)
      if (body) {
        return Promise.resolve(
          new Response(JSON.stringify(body), { status: 200, headers: { 'content-type': 'application/json' } }),
        )
      }
    }
    return raw(input, init)
  }) as typeof window.fetch
  return () => { window.fetch = raw }
}

onMounted(() => {
  const snapshot = {
    requests: [...liveStreamState.requests],
    nodes: [...liveStreamState.nodes],
    actions: new Map(liveStreamState.actions),
    connection: liveStreamState.connection,
    initialDataReceived: liveStreamState.initialDataReceived,
    lastEventAt: liveStreamState.lastEventAt,
  }
  liveStreamState.requests = buildRequests() as never
  liveStreamState.nodes = NODES as never
  liveStreamState.actions = buildActions() as never
  liveStreamState.connection = 'open'
  liveStreamState.initialDataReceived = true
  restore = () => {
    liveStreamState.requests = snapshot.requests as never
    liveStreamState.nodes = snapshot.nodes as never
    liveStreamState.actions = snapshot.actions as never
    liveStreamState.connection = snapshot.connection
    liveStreamState.initialDataReceived = snapshot.initialDataReceived
    liveStreamState.lastEventAt = snapshot.lastEventAt
    unpatchKinds()
  }
})

onUnmounted(() => restore?.())
</script>

<template>
  <LiveTopologyView preview />
</template>
