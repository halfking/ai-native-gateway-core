import { describe, expect, it } from 'vitest'
import { buildTopology } from './liveTopologyGraph'
import { flowLayout, newJourneys, sampleJourney, SEGMENT_MS } from './liveFlow'

const frame = { request_id: 'a', agent_name: 'cli', model: 'm', credential_id: 8, status: 'in_progress' }
const graph = buildTopology({ requests: [frame], now: 1, windowMs: 1000, nodes: [] })

describe('request journeys', () => {
  it('follows directed edges in sequence, then returns only after a terminal event', () => {
    const seen = new Map<string, string>()
    const [start] = newJourneys([frame], seen)
    expect(start.edges).toEqual(graph.edges.map(e => e.id))
    expect(sampleJourney(start, SEGMENT_MS * 1.3)?.id).toBe('gateway:core->model:m')
    expect(sampleJourney(start, SEGMENT_MS * 3.2)).toBeNull()
    expect(newJourneys([frame], seen)).toEqual([])
    const [end] = newJourneys([{ ...frame, status: 'success' }], seen)
    expect(sampleJourney(end, SEGMENT_MS * 3.2)).toMatchObject({ id: 'model:m->cred:8', returning: true })
    expect(sampleJourney(end, SEGMENT_MS * 6)).toBeNull()
  })
  it('sees in-place completions behind 24 newer requests without replaying snapshots', () => {
    const seen = new Map<string, string>()
    const tail = Array.from({ length: 30 }, (_, i) => ({ ...frame, request_id: String(i) }))
    const all = [frame, ...tail]
    expect(newJourneys(all, seen).length).toBeLessThanOrEqual(24)
    expect(newJourneys(all, seen)).toEqual([])
    const completed = newJourneys([{ ...frame, status: 'success' }, ...tail], seen)
    expect(completed.map(j => j.id)).toEqual(['a'])
  })
  it('never invents a supplier hop for a rejected request', () => {
    const [blocked] = newJourneys([{ ...frame, credential_id: undefined, status: 'failure' }], new Map())
    expect(blocked.edges).toHaveLength(2)
    expect(blocked.edges.join()).not.toContain('cred:')
  })
  it.each([286, 360, 800, 1260])('keeps touch targets and complete paths on a %ipx stage', width => {
    const data = buildTopology({ requests: Array.from({ length: 14 }, (_, i) => ({
      ...frame, agent_name: 'c' + i, model: 'm' + i, credential_id: i + 1,
    })), now: 1, windowMs: 1000, nodes: [] })
    const { points, links } = flowLayout(data, width, 580)
    expect(points.some(n => n.id === 'gateway:core')).toBe(true)
    for (const point of points) {
      expect(point.width).toBeGreaterThanOrEqual(44)
      expect(point.x - point.width / 2).toBeGreaterThanOrEqual(0)
      expect(point.x + point.width / 2).toBeLessThanOrEqual(width)
    }
    expect(links.length).toBeGreaterThanOrEqual(3)
    for (const link of links) {
      expect(link.path[3].y).toBeGreaterThan(link.path[0].y)
      expect(points.some(p => p.id === link.from)).toBe(true)
      expect(points.some(p => p.id === link.to)).toBe(true)
    }
  })
})
