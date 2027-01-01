import { flushPromises, mount } from '@vue/test-utils'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { testI18n } from '../test-utils/i18n'
import McpGatewayView from './McpGatewayView.vue'

const api = vi.hoisted(() => ({
  getMcpHealth: vi.fn(),
  getMcpCatalog: vi.fn(),
  getMcpKeys: vi.fn(),
  createMcpKey: vi.fn(),
  revokeMcpKey: vi.fn(),
  rotateMcpKey: vi.fn(),
  getMcpAdapters: vi.fn(),
  getMcpAdapter: vi.fn(),
  upstreamApi: vi.fn(),
  createMcpAdapter: vi.fn(),
  updateMcpAdapter: vi.fn(),
  deleteMcpAdapter: vi.fn(),
  healthCheckMcpAdapter: vi.fn(),
  getMcpTools: vi.fn(),
  createMcpTool: vi.fn(),
  updateMcpTool: vi.fn(),
  deleteMcpTool: vi.fn(),
  getMcpAgents: vi.fn(),
  createMcpAgent: vi.fn(),
  deleteMcpAgent: vi.fn(),
  getMcpSkills: vi.fn(),
  createMcpSkill: vi.fn(),
  deleteMcpSkill: vi.fn(),
  getMcpApprovals: vi.fn(),
  decideMcpApproval: vi.fn(),
  getMcpAudit: vi.fn(),
  getMcpAnalysis: vi.fn(),
  getMcpRegistryStatus: vi.fn(),
  getMcpRegistryServers: vi.fn(),
  exportMcpAudit: vi.fn(),
  upstreamBindings: vi.fn(),
}))

vi.mock('../api/mcp', () => api)
vi.mock('../store', async (importOriginal) => {
  const actual = await importOriginal<typeof import('../store')>()
  return { ...actual, isSuperAdmin: () => true }
})
vi.mock('vue-router', () => ({ useRouter: () => ({ push: vi.fn() }) }))

const KEYS = [
  {
    id: 'key-1',
    name: 'desktop',
    prefix: 'mcp_ab',
    status: 'active',
    scopes: ['mcp.read'],
    agent_id: 'agent-1',
    allowed_tools: ['tool-a'],
    denied_tools: ['tool-b'],
    allowed_adapters: ['adapter-a'],
    tool_allow_enforce: true,
    expires_at: '2027-02-01T00:00:00Z',
    created_at: '2027-01-01T00:00:00Z',
  },
]

beforeEach(() => {
  vi.clearAllMocks()
  api.getMcpHealth.mockResolvedValue({
    status: 'ok',
    version: 'test',
    uptime_seconds: 1,
    adapters_total: 0,
    adapters_healthy: 0,
    adapters: [],
  })
  api.getMcpCatalog.mockResolvedValue({ services: [], count: 0 })
  api.getMcpKeys.mockResolvedValue({ keys: KEYS })
  api.createMcpKey.mockResolvedValue({ key: { id: 'key-2', status: 'active' }, secret: 'mcp-secret' })
  api.getMcpAdapters.mockResolvedValue({ adapters: [] })
  api.upstreamApi.mockReturnValue({ list: vi.fn().mockResolvedValue([]) })
  api.getMcpTools.mockResolvedValue({ tools: [] })
  api.getMcpAgents.mockResolvedValue({ agents: [] })
  api.getMcpSkills.mockResolvedValue({ skills: [] })
  api.getMcpApprovals.mockResolvedValue({ approvals: [] })
  api.getMcpRegistryStatus.mockResolvedValue({ enabled: false })
  api.getMcpRegistryServers.mockResolvedValue({ enabled: false, count: 0, servers: [] })
  api.getMcpAudit.mockResolvedValue({ events: [], stats: { total: 0 } })
  api.getMcpAnalysis.mockResolvedValue({
    source: 'memory',
    retained_events: 0,
    matched_events: 0,
    calls: 0,
    allowed: 0,
    denied: 0,
    errors: 0,
    success_rate: 0,
    p50_latency_ms: 0,
    p95_latency_ms: 0,
    dimensions: {},
  })
  api.exportMcpAudit.mockResolvedValue('mcp_audit_20270101_000000.ndjson')
})

async function render() {
  const wrapper = mount(McpGatewayView, {
    global: { plugins: [testI18n], stubs: { McpUpstreams: true } },
  })
  await flushPromises()
  return wrapper
}

async function openAnalytics(wrapper: Awaited<ReturnType<typeof render>>) {
  const tab = wrapper.findAll('button[role="tab"]').find((b) => b.text().includes('审计分析'))
  expect(tab).toBeTruthy()
  await tab!.trigger('click')
}

describe('McpGatewayView key ACL and expiry', () => {
  it('shows agent, tool, adapter ACL and expiry in the credential list', async () => {
    const wrapper = await render()
    const text = wrapper.text()
    expect(text).toContain('智能体 ID: agent-1')
    expect(text).toContain('允许的工具: tool-a')
    expect(text).toContain('禁止的工具: tool-b')
    expect(text).toContain('允许的适配器: adapter-a')
    expect(text).toContain('强制按允许清单过滤工具')
    expect(text).toContain('2027-02-01 00:00:00')
  })

  it('sends agent_id, ACL lists, enforcement and expires_at when creating a key', async () => {
    const wrapper = await render()
    const createButton = wrapper.findAll('button').find((b) => b.text().includes('创建凭证'))
    expect(createButton).toBeTruthy()
    await createButton!.trigger('click')

    await wrapper.get('[data-key-field="name"]').setValue('desktop')
    await wrapper.get('[data-key-field="agent_id"]').setValue('agent-1')
    await wrapper.get('[data-key-field="expires_at"]').setValue('2027-02-01T10:00')
    await wrapper.get('[data-key-field="allowed_tools"]').setValue('tool-a, tool-b')
    await wrapper.get('[data-key-field="denied_tools"]').setValue('tool-c')
    await wrapper.get('[data-key-field="allowed_adapters"]').setValue('adapter-a, adapter-b')
    await wrapper.get('[data-key-field="tool_allow_enforce"]').setValue(true)
    await wrapper.get('.modal-actions .btn-primary').trigger('click')
    await flushPromises()

    expect(api.createMcpKey).toHaveBeenCalledWith({
      name: 'desktop',
      scopes: ['mcp.read', 'mcp.execute'],
      agent_id: 'agent-1',
      allowed_tools: ['tool-a', 'tool-b'],
      denied_tools: ['tool-c'],
      allowed_adapters: ['adapter-a', 'adapter-b'],
      tool_allow_enforce: true,
      expires_at: new Date('2027-02-01T10:00').toISOString(),
    })
  })
})

describe('McpGatewayView audit filters and export', () => {
  it('passes every filter to getMcpAudit and exports without limit', async () => {
    const wrapper = await render()
    await openAnalytics(wrapper)

    await wrapper.get('[data-filter="outcome"]').setValue('denied')
    await wrapper.get('[data-filter="kind"]').setValue('call')
    await wrapper.get('[data-filter="agent_id"]').setValue('agent-1')
    await wrapper.get('[data-filter="user_id"]').setValue('user-1')
    await wrapper.get('[data-filter="tool"]').setValue('tool-a')
    await wrapper.get('[data-filter="key_id"]').setValue('key-1')
    await wrapper.get('[data-filter="sensitivity"]').setValue('high')
    await wrapper.get('[data-filter="since"]').setValue('2027-01-01T00:00')
    await wrapper.get('[data-filter="until"]').setValue('2027-01-02T00:00')
    await wrapper.get('[data-action="toggle-more-filters"]').trigger('click')
    await wrapper.get('[data-filter="org_id"]').setValue('org-1')
    await wrapper.get('[data-filter="department"]').setValue('dept-1')
    await wrapper.get('[data-filter="adapter"]').setValue('adapter-a')
    await wrapper.get('[data-filter="application_code"]').setValue('app-1')
    await wrapper.get('[data-filter="client_profile"]').setValue('profile-1')
    await wrapper.get('[data-filter="workload_id"]').setValue('workload-1')
    await wrapper.get('[data-filter="team"]').setValue('team-1')
    await wrapper.get('[data-filter="capability"]').setValue('cap-1')
    await wrapper.get('[data-filter="work"]').setValue('work-1')

    api.getMcpAudit.mockClear()
    await wrapper.get('[data-action="refresh-audit"]').trigger('click')
    await flushPromises()

    const expected = {
      limit: 100,
      outcome: 'denied',
      kind: 'call',
      agent_id: 'agent-1',
      user_id: 'user-1',
      org_id: 'org-1',
      department: 'dept-1',
      key_id: 'key-1',
      tool: 'tool-a',
      adapter: 'adapter-a',
      application_code: 'app-1',
      client_profile: 'profile-1',
      workload_id: 'workload-1',
      team: 'team-1',
      capability: 'cap-1',
      work: 'work-1',
      sensitivity: 'high',
      since: new Date('2027-01-01T00:00').toISOString(),
      until: new Date('2027-01-02T00:00').toISOString(),
    }
    expect(api.getMcpAudit).toHaveBeenCalledWith(expected)

    api.exportMcpAudit.mockClear()
    await wrapper.get('[data-action="export-audit"]').trigger('click')
    await flushPromises()
    const exportExpected = Object.fromEntries(Object.entries(expected).filter(([key]) => key !== 'limit'))
    expect(api.exportMcpAudit).toHaveBeenCalledWith(exportExpected)
  })

  it('surfaces the backend validation reason when audit loading fails', async () => {
    const wrapper = await render()
    await openAnalytics(wrapper)

    api.getMcpAudit.mockRejectedValueOnce(new Error('invalid sensitivity "bogus"'))
    await wrapper.get('[data-action="refresh-audit"]').trigger('click')
    await flushPromises()

    const errors = wrapper.findAll('.mcp-hint.err').map((node) => node.text())
    expect(errors.length).toBeGreaterThan(0)
    expect(errors.join(' | ')).toContain('invalid sensitivity')
  })

  it('offers every audit kind emitted by the backend', async () => {
    const wrapper = await render()
    await openAnalytics(wrapper)

    const kindValues = wrapper
      .get('[data-filter="kind"]')
      .findAll('option')
      .map((option) => option.attributes('value') ?? '')
    expect(kindValues).toEqual(expect.arrayContaining(['protocol', 'adapter.health_check']))
  })

  it('clears stale audit stats when the next query fails', async () => {
    api.getMcpAudit.mockResolvedValueOnce({ events: [], stats: { total: 98765 } })
    const wrapper = await render()
    await openAnalytics(wrapper)
    expect(wrapper.text()).toContain('98765')

    api.getMcpAudit.mockRejectedValueOnce(new Error('until must not be before since'))
    await wrapper.get('[data-action="refresh-audit"]').trigger('click')
    await flushPromises()

    expect(wrapper.text()).not.toContain('98765')
    expect(wrapper.text()).toContain('until must not be before since')
  })
})
