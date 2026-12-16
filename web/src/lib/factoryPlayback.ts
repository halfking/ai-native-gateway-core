import { throughGateway } from './flowFlight'
import type { GatewayTrace } from './gatewayTrace'
import { sampleJourney, SEGMENT_MS, type Journey } from './liveFlow'

export function resultKey(trace: GatewayTrace) {
  if (trace.stopReason) return trace.stopReason
  if (trace.limitOrigin === 'gateway') return 'limitedHere'
  if (trace.limitOrigin === 'upstream') return 'limitedUpstream'
  if (trace.limitOrigin === 'unknown') return 'limitedUnknown'
  if (trace.stopped) return 'blockedHere'
  if (trace.status === 'failure') return 'returningError'
  if (trace.status === 'success') return 'delivered'
  return 'working'
}

export type Cue = { id: string; station: number; returning: boolean; stopped: boolean; retry: boolean }
export type Playback = ReturnType<typeof factoryPlayback>

export function factoryPlayback(source: Journey) {
  const retryHops = new Set<number>()
  const journey = throughGateway(source, retryHops)
  const returnPath: string[] = []
  // A switch can undo several internal rails. A response crosses those rails
  // only once, even if the outbound payload retried them several times.
  for (const edge of journey.edges) {
    if (edge.startsWith('back:')) returnPath.pop()
    else returnPath.push(edge)
  }
  return { ...journey, returnPath, retryHops }
}

export function factorySample(path: Playback, elapsed: number) {
  const time = elapsed / SEGMENT_MS
  const n = path.edges.length
  if (!n || time < 0) return null
  if (time < n) {
    return { ...sampleJourney(path, elapsed)!, stopped: false, retry: path.retryHops.has(Math.floor(time)) }
  }
  if (path.status === 'in_progress') return null
  const hold = path.trace?.stopped ? 1 : 0
  if (time < n + hold) return { id: path.edges[n - 1], returning: false, retry: false, t: 1, stopped: true }
  const offset = time - n - hold
  const hop = Math.floor(offset)
  const id = path.returnPath[path.returnPath.length - hop - 1]
  return id ? { id, returning: true, retry: false, stopped: false, t: 1 - (offset - hop) } : null
}

export function signalColor(path: Playback, returning: boolean, retry: boolean) {
  if (returning) {
    if (path.trace?.limitOrigin || (!path.trace && path.status === 'rate_limited')) return 0xffa532
    return path.status === 'failure' || path.trace?.stopped ? 0xff5354 : 0x48ffad
  }
  return retry ? 0xf3acff : 0x6af4ff
}


export interface Flight { source: Journey; journey: Playback; start: number; waiting?: boolean }

// Request snapshots and action patches can arrive in either order. Preserve
// time on the shared path, including a return already started by a reply.
export function reconcile(flight: Flight, source: Journey, now: number) {
  const old = flight.journey
  const next = factoryPlayback(source)
  flight.source = source
  flight.journey = next
  let n = 0
  while (n < old.edges.length && old.edges[n] === next.edges[n]) n++
  if (n === old.edges.length && n === next.edges.length && next.status === old.status &&
      old.trace?.stopped === next.trace?.stopped) return
  flight.start = Math.max(flight.start, now - n * SEGMENT_MS)
  flight.waiting = false
}

export function queueFlight(flights: Flight[], source: Journey, now: number, tracked: string,
  limit: number, replay = false, delay = 0) {
  const prev = flights.findIndex(f => f.source.id === source.id)
  if (prev >= 0 && !replay) return reconcile(flights[prev], source, now)
  if (prev >= 0) flights.splice(prev, 1)
  flights.push({ source, journey: factoryPlayback(source), start: now + delay })
  if (flights.length > limit) flights.splice(flights[0].source.id === tracked ? 1 : 0, 1)
}
