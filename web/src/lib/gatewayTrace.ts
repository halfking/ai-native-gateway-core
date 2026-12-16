import type { ActionEvent, LiveRequest } from '../composables/liveStreamStore'
import { actionDetail } from './liveStageTree'

export const GATEWAY_STATIONS = ['access', 'routing', 'queue', 'upstream'] as const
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
}

export interface GatewayTrace {
  steps: GatewayStep[]
  status?: string
  latencyMs?: number
  stopped: boolean
  dispatched: boolean
}

// The liveactions vocabulary and the legacy preview use different action names.
// Only project the fields visible in the flow, never raw action details.
const stations: Readonly<Record<string, GatewayStation>> = {
  arrive: 'access', approval_decided: 'access', injection_scored: 'access', sanitize_applied: 'access',
  route_resolved: 'routing', credential_selected: 'routing', node_selected: 'routing', no_route: 'routing',
  node_switch: 'routing', model_switch: 'routing', model_enqueued: 'queue', node_enqueued: 'queue',
  tools_restored: 'upstream', upstream_request: 'upstream', first_byte: 'upstream',
  auth: 'access', blocked: 'access', resolve: 'routing', fallback: 'routing', retry: 'routing',
  switch_credential: 'routing', switch_model: 'routing', enqueue: 'queue', dispatch: 'upstream', upstream: 'upstream',
}
const retries = new Set(['node_switch', 'model_switch', 'switch_credential', 'switch_model', 'retry', 'fallback'])

const dispatches = new Set(['upstream_request', 'first_byte', 'upstream', 'dispatch'])

function measured(raw?: number | string | null) {
  if (raw == null || (typeof raw === 'string' && !raw.trim())) return
  const n = Number(raw)
  return Number.isFinite(n) && n >= 0 ? n : undefined
}

export function gatewayTrace(
  request: Pick<LiveRequest, 'status' | 'latency_ms' | 'failure_stage'>, events: readonly ActionEvent[],
): GatewayTrace {
  const steps: GatewayStep[] = []
  let status = request.status
  let stopped = request.failure_stage === 'gateway'
  let noRoute = false
  let dispatched = request.failure_stage === 'upstream'
  let reachedUpstream = dispatched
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
    const blocked = action === 'no_route' || action === 'blocked' || d.decision === 'block'
    const failed = blocked || d.error_kind || d.status === 'failure' || d.status === 'rate_limited'
    const retry = event.retry || retries.has(action)
    if (action === 'no_route') noRoute = true
    else if (blocked) stopped = true
    if (retries.has(action) || station === 'queue') dispatched = false
    if (dispatches.has(action)) dispatched = reachedUpstream = true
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
    })
  }
  // A survival attempt can succeed after no_route. The emitter resets seq
  // on no_route, so dispatch evidence can sort before that provisional miss.
  stopped ||= noRoute && !reachedUpstream && status !== 'success'
  return { steps, stopped, dispatched, status, latencyMs: measured(request.latency_ms) }
}

// The physical gateway entrance is always the first anchor, even after older
// actions have expired. A fallback itinerary never adds events to the trace.
export function gatewayItinerary(trace?: GatewayTrace): GatewayStation[] {
  if (!trace?.steps.length && !trace?.stopped) return [...GATEWAY_STATIONS]
  const visits: GatewayStation[] = ['access']
  for (const step of trace.steps) {
    if (step.station !== visits.at(-1)) visits.push(step.station)
  }
  return visits
}
