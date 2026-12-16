import { GATEWAY_STATIONS, gatewayItinerary } from './gatewayTrace'
import type { Journey } from './liveFlow'

type JourneyPath = Pick<Journey, 'edges' | 'trace' | 'status'>

// A credential can be reserved while the request is still queued. Without
// lifecycle observations the graph remains an explicitly illustrative route.
export function externalEdges({ edges, trace, status }: JourneyPath): string[] {
  if (trace?.stopped) return edges.slice(0, 1)
  if (!trace?.steps.length || trace.dispatched) return edges
  if ((trace.status ?? status) !== 'in_progress' && edges.length >= 3) return edges
  return edges.slice(0, 1)
}

// The rails are physical connections, not proof that an intervening module ran.
// A switch can traverse a rail backwards before a new dispatch goes forwards.
export function throughGateway(journey: Journey): Journey {
  const edges = externalEdges(journey)
  if (!edges.length) return journey
  const visits = gatewayItinerary(journey.trace)
  if (edges.length > 1 && visits.at(-1) !== 'upstream') visits.push('upstream')
  const path = [edges[0]]
  let at = 0
  for (const station of visits) {
    const next = GATEWAY_STATIONS.indexOf(station)
    while (at < next) path.push('rail:' + at++)
    while (at > next) path.push('back:' + --at)
  }
  return { ...journey, status: journey.trace?.status ?? journey.status, edges: path.concat(edges.slice(1)) }
}
