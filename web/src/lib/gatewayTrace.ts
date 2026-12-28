import type { ActionEvent, LiveRequest } from '../composables/liveStreamStore'
import { actionDetail } from './liveStageTree'

export const GATEWAY_STATIONS = ['access', 'throttle', 'security', 'routing', 'queue', 'upstream'] as const
export type GatewayStation = typeof GATEWAY_STATIONS[number]

export interface GatewayStep {
  action: string
  station: GatewayStation
  seq?: number
  tone: 'event' | 'retry' | 'success' | 'failure'
  durationMs?: number
  ttfbMs?: number
  latencyMs?: number
  queueDepth?: number
  candidates?: number
  attempt?: number
  weight?: number
}

export interface GatewayTrace {
  // Only request-level evidence. A session ID cannot attest to a memory write.
  services?: {
    associated?: boolean
    audit?: 'pass' | 'blocked' | 'pending'
    sanitized?: boolean
    task?: string
    confidence?: number
    probe?: { origin?: LiveRequest['probe_origin']; attempt?: number }
    source?: 'gateway' | 'upstream'
    kind?: string
  }
  localBypass?: boolean
  steps: GatewayStep[]
  status?: string
  latencyMs?: number
  stopped: boolean
  stopStation?: GatewayStation
  stopReason?: 'budgetBlocked' | 'ingressFull' | 'loopBlocked'
  limitOrigin?: 'gateway' | 'upstream' | 'unknown'
  dispatched: boolean
}

// The liveactions vocabulary and the legacy preview use different action names.
// Only project the fields visible in the flow, never raw action details.
const stations: Readonly<Record<string, GatewayStation>> = {
  arrive: 'access', approval_decided: 'security', injection_scored: 'security', sanitize_applied: 'security',
  route_resolved: 'routing', credential_selected: 'routing', node_selected: 'routing', no_route: 'routing',
  node_switch: 'routing', model_switch: 'routing', model_enqueued: 'queue', node_enqueued: 'queue',
  tools_restored: 'upstream', upstream_request: 'upstream', first_byte: 'upstream',
  auth: 'access', blocked: 'access', resolve: 'routing', fallback: 'routing', retry: 'routing',
  switch_credential: 'routing', switch_model: 'routing', enqueue: 'queue', dispatch: 'upstream', upstream: 'upstream',
}
const retries = new Set(['node_switch', 'model_switch', 'switch_credential', 'switch_model', 'retry', 'fallback'])

const dispatches = new Set(['upstream_request', 'first_byte', 'upstream', 'dispatch'])
const upstreamLimits = new Set(['upstream_rate_limit', 'upstream_rate_limited', 'rate_limit', 'concurrent'])
const upstreamFailures = new Set([
  ...upstreamLimits, 'upstream_timeout', 'upstream_error', 'upstream_5xx', 'upstream_status_5xx',
  'upstream_connection_error', 'upstream_model_missing', 'upstream_quota_periodic', 'upstream_quota_permanent',
  'upstream_credential_invalid', 'upstream_credential_revoked', 'eof_without_done',
])

// HTTP 429 also covers monthly budgets, ingress capacity and loop protection.
// These gateway exits may be classified as upstream by the backend fallback.
const budgetCodes = new Set(['budget_exhausted', 'budget_unavailable', 'insufficient_credits',
  'tenant_budget_exceeded', 'team_budget_exceeded', 'billing_insufficient_balance'])

export function admissionReason(kind: string): GatewayTrace['stopReason'] {
  if (budgetCodes.has(kind)) return 'budgetBlocked'
  if (kind === 'ingress_capacity_exceeded') return 'ingressFull'
  if (['loop_guard_backoff', 'loop_guard_repeat', 'loop_guard_terminated'].includes(kind)) return 'loopBlocked'
}

function localStop(kind: string): GatewayStation | undefined {
  const reason = admissionReason(kind)
  if (reason) return reason === 'ingressFull' ? 'access' : 'throttle'
  switch (kind) {
    case 'session_forbidden': case 'session_unavailable': case 'session_error':
    case 'body_too_large': case 'body_read_error': case 'json_parse_error': case 'missing_model':
    case 'invalid_key': case 'missing_key': case 'auth_unavailable': case 'auth_rejected':
      return 'access'
    case 'rate_limit_exceeded': case 'key_throttled': case 'key_concurrent_limit':
    case 'concurrent_limit_exceeded': case 'tpm_limit_exceeded': case 'gateway_concurrency_limit':
      return 'throttle'
    case 'policy_violation': case 'model_forbidden': case 'model_forbidden_after_auto':
    case 'session_audit_block': case 'session_audit_pending_approval': case 'approval_required':
    case 'prompt_injection_blocked': case 'sanitize_error':
      return 'security'
    case 'no_candidate': case 'no_route': case 'model_not_routable': case 'auto_route_decider_failed':
      return 'routing'
  }
}

export function rejectedAtGateway(request: { status?: string; failure_stage?: string | null; error_kind?: string | null }) {
  if (request.status === 'success' || request.status === 'in_progress') return false
  return request.failure_stage === 'gateway' || !!localStop(request.error_kind ?? '')
}

function measured(raw?: number | string | null) {
  if (raw == null || (typeof raw === 'string' && !raw.trim())) return
  const n = Number(raw)
  return Number.isFinite(n) && n >= 0 ? n : undefined
}

export function gatewayTrace(
  request: Pick<LiveRequest, 'status' | 'latency_ms' | 'failure_stage' | 'error_kind' | 'gw_session_id' |
    'is_auto_request' | 'task_type' | 'is_probe' | 'probe_origin' | 'probe_attempt'>, events: readonly ActionEvent[],
): GatewayTrace {
  const steps: GatewayStep[] = []
  const services: NonNullable<GatewayTrace['services']> = {}
  if (request.gw_session_id?.trim()) services.associated = true
  if (request.is_probe) services.probe = { origin: request.probe_origin, attempt: measured(request.probe_attempt) }
  const task = request.is_auto_request ? request.task_type?.trim() : undefined
  services.task = task || undefined
  let status = request.status
  let kind = request.error_kind ?? ''
  let blockedAt: GatewayStation | undefined
  let dispatched = false
  let pinnedLocal = false
  const ordered = [...events].sort((a, b) => (a.seq ?? 0) - (b.seq ?? 0))
  for (const [index, event] of ordered.entries()) {
    // SSE replay replaces an existing sequence; unnumbered events stay distinct.
    if (event.seq != null && event.seq === ordered[index + 1]?.seq) continue
    const action = event.action
    if (!action) continue
    const terminal = action === 'reply' || action === 'terminal'
    if (!terminal && !Object.hasOwn(stations, action)) continue
    // A reply can also follow a rejection. It closes the last observed station.
    const station = terminal ? steps.at(-1)?.station ?? 'access' : stations[action]
    const d = actionDetail(event)
    if (action === 'arrive' && d.local_inference === 'true') pinnedLocal = true
    if (action === 'approval_decided') {
      services.audit = d.decision === 'block' ? 'blocked' : d.decision === 'pass' ? 'pass'
        : d.decision === 'need_approval' ? 'pending' : undefined
    }
    if (action === 'sanitize_applied' && Number(d.mutations) > 0) services.sanitized = true
    if (action === 'route_resolved') {
      services.task = d.auto_task_type?.trim() || task || undefined
      const confidence = measured(d.auto_confidence)
      services.confidence = services.task && confidence != null && confidence <= 1 ? confidence : undefined
    }
    const blocked = action === 'no_route' || action === 'blocked' || d.decision === 'block' ||
      (action === 'approval_decided' && d.decision === 'need_approval')
    const failed = blocked || d.error_kind || d.status === 'failure' || d.status === 'rate_limited'
    const retry = event.retry || retries.has(action)
    // The injection scorer can run in observe-only mode.
    if (blocked && action !== 'injection_scored') blockedAt = station
    if (retries.has(action) || station === 'queue' || action === 'credential_selected' || action === 'node_selected') dispatched = false
    if (dispatches.has(action)) dispatched = true
    if (terminal && !request.error_kind) kind = d.error_kind ?? ''
    if (terminal && (!status || status === 'in_progress')) {
      if (d.status === 'success' || d.status === 'ok') status = 'success'
      if (d.status === 'failure' || d.status === 'rate_limited') status = d.status
    }
    steps.push({
      action, station, seq: event.seq,
      tone: failed ? 'failure' : retry ? 'retry' : d.status === 'success' || d.status === 'ok' ? 'success' : 'event',
      durationMs: measured(d.dur_ms),
      ttfbMs: measured(d.ttfb_ms),
      latencyMs: measured(d.latency_ms),
      queueDepth: measured(d.queue_depth),
      candidates: measured(d.candidates ?? d.candidates_count),
      attempt: measured(d.attempt),
      weight: measured(d.weight),
    })
  }
  // Survival can recover a no_route with a restarted seq. A previous
  // attempt's failure metadata must not dispatch an in-progress retry.
  const terminalFailure = status !== 'success' && status !== 'in_progress'
  const gateway = terminalFailure && request.failure_stage === 'gateway'
  const local = terminalFailure ? localStop(kind) : undefined
  const stopReason = terminalFailure ? admissionReason(kind) : undefined
  // Dispatch maps a missing route to concurrent too. Preserve the observed
  // stop unless an actual upstream event or a successful reply supersedes it.
  const observedStop = !dispatched && status !== 'success' ? blockedAt : undefined
  const limited = !observedStop && !stopReason && (status === 'rate_limited' || local === 'throttle' ||
    kind === 'rate_limited' || upstreamLimits.has(kind))
  dispatched ||= !observedStop && terminalFailure && (request.failure_stage === 'upstream' || upstreamFailures.has(kind))
  const limitOrigin = !limited || !terminalFailure ? undefined
    : gateway || local === 'throttle' ? 'gateway' : dispatched ? 'upstream' : 'unknown'
  const stopStation = status === 'success' ? undefined : limitOrigin === 'gateway' ? 'throttle'
    : local ?? observedStop
  const stopped = !!stopStation || gateway
  if (status === 'failure' || status === 'rate_limited' || stopped) {
    services.kind = kind || undefined
    services.source = stopped ? 'gateway' : request.failure_stage === 'upstream' || upstreamFailures.has(kind) ? 'upstream' : undefined
  }
  const last = steps.at(-1)
  if (last && (last.action === 'reply' || last.action === 'terminal')) last.station = stopStation ?? (dispatched ? 'upstream' : last.station)
  return {
    // A local provider alone cannot prove a local-only pool at admission.
    localBypass: pinnedLocal && stopStation !== 'security' && !steps.some(s => s.station === 'security'),
    steps, services, stopped, stopStation, stopReason, limitOrigin,
    dispatched: dispatched && !stopped, status, latencyMs: measured(request.latency_ms),
  }
}

// The physical gateway entrance is always the first anchor, even after older
// actions have expired. A fallback itinerary never adds events to the trace.
export function gatewayItinerary(trace?: GatewayTrace, retriesAt?: Set<number>): GatewayStation[] {
  if (!trace || (!trace.steps.length && (trace.dispatched || trace.status === 'success'))) return [...GATEWAY_STATIONS]
  const visits: GatewayStation[] = ['access']
  for (const step of trace.steps) {
    if (step.station !== visits.at(-1)) {
      if (step.tone === 'retry') retriesAt?.add(visits.length)
      visits.push(step.station)
    }
  }
  if (trace.stopStation && trace.stopStation !== visits.at(-1)) visits.push(trace.stopStation)
  return visits
}
