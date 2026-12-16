// liveTopologyGraph.test.ts — 构图判据（2026-10-16）
//
// 覆盖三条真问题：身份键推导、健康态区分（unknown ≠ healthy）、列截断聚合。
// 每条都做过变异验证（改坏逻辑必须变红）。

import { describe, expect, it } from 'vitest'
import { liveStreamState } from '../composables/liveStreamStore'
import { useLiveTopology } from '../composables/useLiveTopology'
import { buildTopology, clientDisplayName, clientKeyOf, healthOfNode, invalidNodeKeys, modelKeyOf, providerNodeKeyOf, requestPath } from '../lib/liveTopologyGraph'
import { computeLayout } from '../lib/liveTopologyLayout'
import { TOPO_COLUMN_LIMITS } from '../types/liveTopology'

const NOW = Date.parse('2026-10-16T12:00:00Z')
const MIN = 60_000

function req(over: Partial<Parameters<typeof buildTopology>[0]['requests'][number]> = {}) {
  return {
    ts: new Date(NOW - 5_000).toISOString(),
    request_id: 'r1',
    status: 'success',
    total_tokens: 100,
    agent_name: 'claude-code',
    provider_code: 'deepseek',
    canonical_name: 'glm-4.5',
    ...over,
  }
}

describe('clientDisplayName（owner 2026-10-18 更易懂）', () => {
  it('maps known agent brands to their display spelling', () => {
    expect(clientDisplayName('claude-code')).toBe('Claude Code')
    expect(clientDisplayName('zcode')).toBe('ZCode')
    expect(clientDisplayName('codex')).toBe('Codex')
    expect(clientDisplayName('gemini-cli')).toBe('Gemini CLI')
  })

  it('★ title-cases other kebab/snake identity keys (agent-name-123 → Agent Name 123)', () => {
    expect(clientDisplayName('my-custom-agent')).toBe('My Custom Agent')
    expect(clientDisplayName('web_dev_tool')).toBe('Web Dev Tool')
  })

  it('★ never mangles hex identity prefixes (uppercase would corrupt the hash)', () => {
    expect(clientDisplayName('abcdef01')).toBe('abcdef01')
    expect(clientDisplayName('1a2b3c4d')).toBe('1a2b3c4d')
  })

  it('passes through non-identifier text as-is', () => {
    expect(clientDisplayName('curl用户')).toBe('curl用户')
    expect(clientDisplayName('Agent X')).toBe('Agent X')
  })
})

describe('liveTopologyGraph identity keys', () => {
  it('client key prefers agent_name, then profile, then protocol, then identity prefix', () => {
    expect(clientKeyOf(req({ agent_name: 'codex', client_profile: 'curl' }))).toBe('codex')
    expect(clientKeyOf({ client_profile: 'curl' })).toBe('curl')
    expect(clientKeyOf({ client_protocol: 'openai' })).toBe('openai')
    expect(clientKeyOf({ identity_hash: 'abcdef0123456789' })).toBe('abcdef01')
    expect(clientKeyOf({})).toBe('unknown')
  })

  it('provider node is credential-level, falling back to provider code', () => {
    expect(providerNodeKeyOf(req({ credential_id: 7 }))).toBe('cred:7')
    expect(providerNodeKeyOf({ provider_code: 'moonshot' })).toBe('pcode:moonshot')
    expect(providerNodeKeyOf({})).toBe('')
  })

  it('model key prefers canonical name over raw model name', () => {
    expect(modelKeyOf(req({ canonical_name: 'glm-4.5', model: 'deepseek-chat' }))).toBe('glm-4.5')
    expect(modelKeyOf({ model: 'deepseek-chat' })).toBe('deepseek-chat')
    expect(modelKeyOf({})).toBe('unknown')
  })
})

describe('liveTopologyGraph health', () => {
  it('never reports healthy for a node the backend did not report on', () => {
    // 「没上报」必须是 unknown：画成绿灯就是假绿（判据纪律第 3 条的同类）。
    expect(healthOfNode(undefined)).toBe('unknown')
    expect(healthOfNode({ credential_id: 1 })).toBe('unknown')
  })

  it('maps circuit/availability/quota/health to the right state', () => {
    expect(healthOfNode({ credential_id: 1, circuit_state: 'open' })).toBe('down')
    expect(healthOfNode({ credential_id: 1, availability_state: 'unavailable' })).toBe('down')
    expect(healthOfNode({ credential_id: 1, health_status: 'unreachable' })).toBe('down')
    expect(healthOfNode({ credential_id: 1, quota_state: 'quota_exhausted' })).toBe('warning')
    expect(healthOfNode({ credential_id: 1, fp_disabled: true })).toBe('warning')
    expect(healthOfNode({ credential_id: 1, health_status: 'healthy' })).toBe('healthy')
  })

  it('★ treats manual_disabled as down (2026-10-18 无效节点口径)', () => {
    expect(healthOfNode({ credential_id: 1, manual_disabled: true })).toBe('down')
    // 手动停用 + 健康上报并存时也以「不可服务」为准
    expect(healthOfNode({ credential_id: 1, manual_disabled: true, health_status: 'healthy' })).toBe('down')
  })

  it('★ invalidNodeKeys covers down nodes only — warning stays visible', () => {
    // warning（配额耗尽/降级）仍在服务，只是变差；藏掉它会让「半死」的
    // 供应商从视野里消失。无效口径 = down（熔断打开/不可达/手动停用）。
    const keys = invalidNodeKeys([
      { credential_id: 1, circuit_state: 'open' },
      { credential_id: 2, manual_disabled: true },
      { credential_id: 3, health_status: 'unreachable' },
      { credential_id: 4, quota_state: 'quota_exhausted' },
      { credential_id: 5, health_status: 'healthy' },
      { credential_id: 6 },
    ])
    expect([...keys].sort()).toEqual(['cred:1', 'cred:2', 'cred:3'])
  })
})

describe('buildTopology', () => {
  it.each([
    { provider: { credential_id: 7, provider_code: 'p' }, tail: ['cred:7'] },
    { provider: { provider_code: 'p' }, tail: ['pcode:p'] },
    { provider: {}, tail: [] },
  ])('matches panel selection and animation to the directed graph for $provider', ({ provider, tail }) => {
    const frame = { ts: new Date(NOW).toISOString(), request_id: 'r', agent_name: 'cli', model: 'm', ...provider }
    const previous = liveStreamState.requests
    try {
      liveStreamState.requests = [frame]
      const topo = useLiveTopology({ now: () => NOW })
      const ids = ['client:cli', 'gateway:core', 'model:m', ...tail]
      expect(topo.edgePathFor('r')).toEqual(topo.graph.value.edges.map(e => e.id))
      expect(topo.nodeIdsFor('r')).toEqual(ids)
      expect(requestPath(frame)).toEqual(ids)
      topo.filters.value.clients = ['other']
      expect(topo.edgePathFor('r')).toEqual([])
      expect(topo.nodeIdsFor('r')).toEqual([])
    } finally {
      liveStreamState.requests = previous
    }
  })

  it('keeps filtered idle strips on both panels without inventing traffic or a filter miss', () => {
    const previous = liveStreamState.requests
    try {
      liveStreamState.requests = [{ ts: new Date(NOW).toISOString(), request_id: 'idle-p', agent_name: 'cli', provider_code: 'p' }]
      const topo = useLiveTopology({ now: () => NOW })
      expect(topo.filteredRequests.value).toEqual([])
      expect(topo.filteredOut.value).toBe(false)
      expect(topo.graph.value.edges).toEqual([])
      expect(topo.gatewayStats.value.route.count).toBe(0)
      expect(topo.edgePathFor('idle-p')).toEqual([])
      expect(topo.clientRequests.value.map(r => r.requestId)).toEqual(['idle-p'])
      expect(topo.providerResponses.value.map(r => r.requestId)).toEqual(['idle-p'])
      topo.filters.value.clients = ['other']
      expect(topo.clientRequests.value).toEqual([])
      expect(topo.providerResponses.value).toEqual([])
    } finally {
      liveStreamState.requests = previous
    }
  })

  it('builds the four-column chain and counts window metrics', () => {
    const graph = buildTopology({
      requests: [req({ credential_id: 7, latency_ms: 900 })],
      nodes: [{ credential_id: 7, provider_code: 'deepseek', health_status: 'healthy', in_flight: 2 }],
      now: NOW,
      windowMs: 5 * MIN,
    })
    const byId = new Map(graph.nodes.map((n) => [n.id, n]))
    expect([...byId.keys()].sort()).toEqual(
      ['client:claude-code', 'gateway:core', 'cred:7', 'model:glm-4.5'].sort(),
    )
    expect(byId.get('cred:7')?.health).toBe('healthy')
    expect(byId.get('cred:7')?.metric.inFlight).toBe(2)
    expect(byId.get('gateway:core')?.metric.success).toBe(1)
    expect(graph.edges.map((e) => e.id).sort()).toEqual(
      // ★ 2026-11-23：连线方向按上游 `6d18b6e88`「修复拓扑图连线方向」改为
      //   **客户端 → 网关核心 → 模型 → 供应商**（★ 此前是「供应商 → 模型」）。
      //   ★ 上游改了实现但**没同步这条期望** ⇒ ⇒ 该门在 origin/main 上即红
      //   ⇒ ⇒ 本轮机械对齐上游已声明的意图（★ 不改实现）。
      ['client:claude-code->gateway:core', 'gateway:core->model:glm-4.5', 'model:glm-4.5->cred:7'].sort(),
    )
  })

  it('drops window-out requests and reports the count (empty graph must be explainable)', () => {
    const graph = buildTopology({
      requests: [req({ ts: new Date(NOW - 30 * MIN).toISOString() })],
      nodes: [],
      now: NOW,
      windowMs: 5 * MIN,
    })
    expect(graph.droppedByWindow).toBe(1)
    expect(graph.nodes.every((n) => n.metric.requests === 0)).toBe(true)
  })

  it('counts in_progress as in-flight but neither success nor failure', () => {
    const graph = buildTopology({
      requests: [req({ status: 'in_progress' })],
      nodes: [],
      now: NOW,
      windowMs: 5 * MIN,
    })
    const core = graph.nodes.find((n) => n.column === 'gateway')!
    expect(core.metric.requests).toBe(1)
    expect(core.metric.inFlight).toBe(1)
    expect(core.metric.success).toBe(0)
    expect(core.metric.failure).toBe(0)
  })

  it('keeps a provider node that has health but no traffic yet (neutral, not green)', () => {
    const graph = buildTopology({
      requests: [],
      nodes: [{ credential_id: 99, credential_label: 'ds-key-2', provider_code: 'deepseek', health_status: 'healthy' }],
      now: NOW,
      windowMs: 5 * MIN,
    })
    const node = graph.nodes.find((n) => n.id === 'cred:99')
    expect(node?.live).toBe(true)
    expect(node?.metric.requests).toBe(0)
  })

  it('collapses overflow per column into one aggregate node', () => {
    const requests = Array.from({ length: TOPO_COLUMN_LIMITS.model + 4 }, (_, i) =>
      req({ request_id: `r${i}`, model: `m${i}`, canonical_name: '' }),
    )
    const graph = buildTopology({ requests, nodes: [], now: NOW, windowMs: 5 * MIN })
    const models = graph.nodes.filter((n) => n.column === 'model')
    expect(models.length).toBe(TOPO_COLUMN_LIMITS.model + 1)
    const aggregate = models[models.length - 1]
    expect(aggregate.isAggregate).toBe(true)
    expect(aggregate.label).toBe('+4')
    expect(aggregate.metric.requests).toBe(4)
  })

  it('retains each original edge once through both column and viewport folding', () => {
    const requests = Array.from({ length: 12 }, (_, i) => req({
      request_id: `r${i}`, agent_name: `c${i}`, canonical_name: `m${i}`, credential_id: i + 1,
      client_protocol: 'openai', status: i % 2 ? 'success' : 'failure',
    }))
    requests.push({ ...requests[0], request_id: 'repeat' })
    const graph = buildTopology({ requests, nodes: [], now: NOW, windowMs: MIN })
    const nodeIds = new Set(graph.nodes.map(n => n.id))
    expect(graph.edges.every(e => nodeIds.has(e.from) && nodeIds.has(e.to))).toBe(true)
    const originals = new Set(requests.flatMap(r => [
      `client:${r.agent_name}->gateway:core`,
      `gateway:core->model:${r.canonical_name}`,
      `model:${r.canonical_name}->cred:${r.credential_id}`,
    ]))
    expect(graph.edges.map(e => e.id).sort()).toEqual([...originals].sort())
    for (const width of [1440, 456, 320]) {
      const layout = computeLayout({ ...graph, width, height: 820 })
      expect(layout.nodes.filter(n => n.isAggregate)).toHaveLength(3)
      expect(layout.edges.flatMap(e => e.sourceIds).sort()).toEqual([...originals].sort())
      expect(layout.edges.reduce((s, e) => s + e.requests, 0)).toBe(3 * requests.length)
      expect(layout.edges.reduce((s, e) => s + e.failure, 0)).toBe(3 * 7)
      expect(layout.edges.reduce((s, e) => s + (e.protocolCounts?.openai ?? 0), 0)).toBe(requests.length)
    }
  })

  it('★ aggregates client_protocol counts on client→gateway edges only', () => {
    // owner 2026-10-18：连线要能看出协议。协议分布只挂在 client→gateway 边上；
    // 其他边（gateway→model / model→provider）没有 client_protocol 语义。
    const graph = buildTopology({
      requests: [
        req({ request_id: 'r1', credential_id: 7, client_protocol: 'openai' }),
        req({ request_id: 'r2', credential_id: 7, client_protocol: 'openai' }),
        req({ request_id: 'r3', credential_id: 7, client_protocol: 'anthropic', agent_name: 'codex' }),
      ],
      nodes: [],
      now: NOW,
      windowMs: 5 * MIN,
    })
    const edge = graph.edges.find((e) => e.id === 'client:claude-code->gateway:core')
    expect(edge?.protocolCounts).toEqual({ openai: 2 })
    const codexEdge = graph.edges.find((e) => e.id === 'client:codex->gateway:core')
    expect(codexEdge?.protocolCounts).toEqual({ anthropic: 1 })
    // 非 client→gateway 边不得带 protocolCounts（宁缺毋假）
    const providerEdge = graph.edges.find((e) => e.id === 'model:glm-4.5->cred:7')
    expect(providerEdge).toBeDefined()
    expect(providerEdge?.protocolCounts).toBeUndefined()
  })

  it('★ hiddenNodes removes those provider nodes and their edges entirely', () => {
    // 默认隐藏无效节点：node_update 不建节点；若上游漏过滤、请求已建出节点
    // 与边，这里也要一并移除（防御性收敛，防「节点没了残边还在」）。
    const hidden = new Set(['cred:9'])
    const graph = buildTopology({
      requests: [req({ request_id: 'r1', credential_id: 9 })],
      nodes: [{ credential_id: 9, provider_code: 'deepseek', circuit_state: 'open' }],
      now: NOW,
      windowMs: 5 * MIN,
      hiddenNodes: hidden,
    })
    expect(graph.nodes.some((n) => n.id === 'cred:9')).toBe(false)
    expect(graph.edges.some((e) => e.to === 'cred:9')).toBe(false)
    // 前提在场：不传 hiddenNodes 时它正常出现（同输入别处隐藏 ≠ 构图坏了）
    const visible = buildTopology({
      requests: [req({ request_id: 'r1', credential_id: 9 })],
      nodes: [{ credential_id: 9, provider_code: 'deepseek', circuit_state: 'open' }],
      now: NOW,
      windowMs: 5 * MIN,
    })
    expect(visible.nodes.some((n) => n.id === 'cred:9')).toBe(true)
  })

  it('hiddenNodes does not touch healthy nodes sharing the provider', () => {
    // 隐藏无效凭据 9 不得连带藏掉同供应商的健康凭据 7。
    const graph = buildTopology({
      requests: [req({ request_id: 'r1', credential_id: 7 })],
      nodes: [
        { credential_id: 7, provider_code: 'deepseek', health_status: 'healthy' },
        { credential_id: 9, provider_code: 'deepseek', circuit_state: 'open' },
      ],
      now: NOW,
      windowMs: 5 * MIN,
      hiddenNodes: new Set(['cred:9']),
    })
    expect(graph.nodes.some((n) => n.id === 'cred:7')).toBe(true)
    expect(graph.nodes.some((n) => n.id === 'cred:9')).toBe(false)
  })
})

it('keeps a rejected request on the client side even if a credential was reserved', () => {
  const previous = liveStreamState.requests
  const frame = { ts: new Date(NOW).toISOString(), request_id: 'r1', agent_name: 'claude-code',
    credential_id: 7, model: 'm', status: 'rate_limited' as const, failure_stage: 'gateway' }
  try {
    liveStreamState.requests = [frame]
    const topo = useLiveTopology({ now: () => NOW })
    expect(topo.clientRequests.value.length).toBe(1)
    expect(topo.providerResponses.value).toHaveLength(0)
    expect(topo.graph.value.edges.map(e => e.id)).toEqual(['client:claude-code->gateway:core'])
    expect(topo.edgePathFor('r1')).toEqual(['client:claude-code->gateway:core'])
    liveStreamState.requests = [{ ...frame, failure_stage: 'upstream' }]
    expect(topo.providerResponses.value).toHaveLength(1)
    expect(topo.graph.value.edges).toHaveLength(3)
  } finally {
    liveStreamState.requests = previous
  }
})

it('honors late no_route evidence on both the graph and the response list without rewriting SSE', () => {
  const { requests, actions } = liveStreamState
  const frame = { ts: new Date(NOW).toISOString(), request_id: 'route-miss', agent_name: 'codex', model: 'm',
    credential_id: 7, status: 'failure' as const, failure_stage: 'upstream', error_kind: 'concurrent' }
  try {
    liveStreamState.requests = [frame]
    liveStreamState.actions = new Map()
    const topo = useLiveTopology({ now: () => NOW })
    expect(topo.providerResponses.value).toHaveLength(1)
    liveStreamState.actions.set(frame.request_id, [{ action: 'no_route', seq: 1 }])
    expect(topo.providerResponses.value).toHaveLength(0)
    expect(topo.edgePathFor(frame.request_id)).toEqual(['client:codex->gateway:core'])
    expect(topo.graph.value.edges).toHaveLength(1)
    expect(frame.failure_stage).toBe('upstream')
    liveStreamState.actions.set(frame.request_id, [{ action: 'no_route', seq: 1 }, { action: 'upstream_request', seq: 2 }])
    expect(topo.providerResponses.value).toHaveLength(1)
  } finally {
    liveStreamState.requests = requests
    liveStreamState.actions = actions
  }
})

it('projects a terminal action before filtering and before the request snapshot catches up', () => {
  const { requests, actions, nodes } = liveStreamState
  const frame = { ts: new Date(NOW).toISOString(), request_id: 'early-miss', agent_name: 'codex',
    status: 'in_progress' as const, provider_code: 'sample', credential_id: 7, model: 'm' }
  try {
    liveStreamState.requests = [frame]
    liveStreamState.nodes = [{ credential_id: 7, manual_disabled: false, circuit_state: 'open' }]
    liveStreamState.actions = new Map([[frame.request_id, [
      { action: 'no_route', seq: 1 }, { action: 'reply', status: 'failure', error_kind: 'concurrent', seq: 2 },
    ]]])
    const topo = useLiveTopology({ now: () => NOW })
    expect(topo.hiddenInvalidCount.value).toBe(0)
    expect(topo.clientRequests.value).toHaveLength(1)
    expect(topo.panelEntryFor(frame.request_id)).toMatchObject({ status: 'failure', failureStage: 'gateway', provider: '—', nodeId: '' })
    topo.filters.value.showInvalidNodes = true
    expect(topo.graph.value.edges).toHaveLength(1)
    expect(topo.providerResponses.value).toHaveLength(0)
    for (const filter of ['cred:7', 'sample']) {
      topo.filters.value.providers = [filter]
      expect(topo.clientRequests.value).toHaveLength(0)
    }
    expect(frame.status).toBe('in_progress')
    expect(frame.credential_id).toBe(7)
  } finally {
    Object.assign(liveStreamState, { requests, actions, nodes })
  }
})
