import { GATEWAY_STATIONS, gatewayItinerary } from './gatewayTrace'
import type { Journey } from './liveFlow'

type JourneyPath = Pick<Journey, 'edges' | 'trace' | 'status'>

// A provider edge can merely mean a credential was reserved. Without
// dispatch evidence, only successful requests take the illustrative route.
export function externalEdges({ edges, trace, status }: JourneyPath): string[] {
  if (!trace?.stopped && (trace?.dispatched || (trace?.status ?? status) === 'success')) return edges
  return edges.slice(0, 1)
}

// The rails are physical connections, not proof that an intervening module ran.
// A switch can traverse a rail backwards before a new dispatch goes forwards.
export function throughGateway(journey: Journey, retryHops?: Set<number>): Journey {
  const edges = externalEdges(journey)
  if (!edges.length) return journey
  const retriesAt = new Set<number>()
  const visits = journey.trace || edges.length > 1 ? gatewayItinerary(journey.trace, retriesAt) : []
  if (edges.length > 1 && visits.at(-1) !== 'upstream') visits.push('upstream')
  const path = [edges[0]]
  let at = 0
  for (const [i, station] of visits.entries()) {
    const next = GATEWAY_STATIONS.indexOf(station)
    if (retriesAt.has(i)) {
      for (let j = 0; j < Math.abs(at - next); j++) retryHops?.add(path.length + j)
    }
    while (at < next) path.push('rail:' + at++)
    while (at > next) path.push('back:' + --at)
  }
  return { ...journey, status: journey.trace?.status ?? journey.status, edges: path.concat(edges.slice(1)) }
}
