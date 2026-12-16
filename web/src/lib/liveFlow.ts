import type { GatewayTrace } from './gatewayTrace'
import { requestPath, type GraphRequestInput, type TopoGraph } from './liveTopologyGraph'
import { isIdleMarker } from './liveStreamIdle'
import { computeLayout } from './liveTopologyLayout'
import { GATEWAY_CORE_ID, TOPO_COLUMNS, type TopoNode, type TopoLayoutEdge, type GatewayModuleKey, type ModelSelectionStats, type TopoPluginChip } from '../types/liveTopology'

export interface Journey {
  trace?: GatewayTrace
  id: string
  edges: string[]
  status: string
  isProbe: boolean
}

// Playback is illustrative. The stream reports total latency, not timings for individual hops.
export const SEGMENT_MS = 540

export function newJourneys(
  requests: readonly GraphRequestInput[], seen: Map<string, string>,
  visible?: ReadonlyMap<string, GraphRequestInput>,
): Journey[] {
  const journeys: Journey[] = []
  // The stream replaces older requests in place. Only cap playback, never the search.
  for (const req of requests) {
    const id = req.request_id
    if (!id || isIdleMarker(req)) continue
    const path = requestPath(req)
    const status = req.status ?? 'in_progress'
    const signature = JSON.stringify([status, path])
    if (seen.get(id) === signature) continue
    seen.set(id, signature)
    if (seen.size > 512) seen.delete(seen.keys().next().value!)
    if (visible && !visible.has(id)) continue
    const edges = path.slice(1).map((to, i) => `${path[i]}->${to}`)
    journeys.push({ id, edges, status, isProbe: !!req.is_probe })
  }
  return journeys.slice(-24)
}

export function sampleJourney(journey: Journey, elapsed: number) {
  const time = elapsed / SEGMENT_MS
  const hop = Math.floor(time)
  const n = journey.edges.length
  const returning = hop >= n
  if (time < 0 || hop >= 2 * n || (returning && journey.status === 'in_progress')) return null
  const id = journey.edges[returning ? 2 * n - 1 - hop : hop]
  return { id, returning, t: returning ? 1 - (time - hop) : time - hop }
}

export interface FlowPoint extends TopoNode { x: number; y: number; width: number }
export interface FlowLayout { points: FlowPoint[]; links: TopoLayoutEdge[]; width: number; height: number }

// The logical graph retains the same folding and metrics in both views.
export function flowLayout(graph: TopoGraph, width: number, height: number): FlowLayout {
  const { nodes, edges } = computeLayout({ ...graph, width, height })
  const core = graph.nodes.find(n => n.id === GATEWAY_CORE_ID)
  const ordered = core ? [...nodes, core] : nodes
  const rows = { client: .13, gateway: .395, model: .66, provider: .91 }
  const points = TOPO_COLUMNS.flatMap(column => {
    const group = ordered.filter(n => n.column === column)
    const slot = (width - 12) / group.length
    return group.map((node, i) => ({
      ...node, x: 6 + (i + .5) * slot, y: height * rows[column],
      width: Math.min(slot - 4, column === 'gateway' ? 190 : 152),
    }))
  })
  const lookup = new Map(points.map(p => [p.id, p]))
  const links = edges.map(link => {
    const a = lookup.get(link.from)!
    const b = lookup.get(link.to)!
    const start = { x: a.x, y: a.y + (a.column === 'gateway' ? 26 : 16) }
    const end = { x: b.x, y: b.y - (b.column === 'gateway' ? 34 : 20) }
    const mid = (start.y + end.y) / 2
    return { ...link, path: [start, { x: a.x, y: mid }, { x: b.x, y: mid }, end] }
  })
  return { points, links, width, height }
}

export function pathD({ path: [a, b, c, d] }: TopoLayoutEdge) {
  return `M${a.x},${a.y} C${b.x},${b.y} ${c.x},${c.y} ${d.x},${d.y}`
}

export interface StageProps {
  showProbe?: boolean
  lookupTrace?: (id: string) => GatewayTrace | undefined
  trace?: GatewayTrace
  graph: TopoGraph
  live: boolean
  journeys: Journey[]
  highlightEdges: string[]
  selectedNodeId?: string
  selectedRequestId?: string
  latestRequestId?: string
  replayVersion?: number
  selectedModule?: GatewayModuleKey | null
  gatewayStats: Record<GatewayModuleKey, { count: number; errors: number }>
  plugins?: TopoPluginChip[]
  queueDepth?: number | null
  selection?: ModelSelectionStats | null
  directMeasured?: boolean
  localProviderCodes?: ReadonlySet<string>
}
