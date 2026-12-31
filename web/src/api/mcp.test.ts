import { afterEach, describe, expect, it, vi } from 'vitest'
import { auditExportFilename, createMcpKey, exportMcpAudit, getMcpAudit } from './mcp'

const { headers, throttledFetch, req, downloadSameOriginFile, exportFile } = vi.hoisted(() => ({
  headers: vi.fn(),
  throttledFetch: vi.fn(),
  req: vi.fn(),
  downloadSameOriginFile: vi.fn(),
  exportFile: vi.fn(),
}))

vi.mock('./_core', () => ({ headers, throttledFetch, req }))
vi.mock('../utils/exportFile', () => ({ downloadSameOriginFile, exportFile }))

afterEach(() => {
  vi.resetAllMocks()
})

describe('MCP audit filters', () => {
  it('passes every filter name verbatim to GET /audit', async () => {
    req.mockResolvedValue({ events: [], stats: { total: 0 } })
    await getMcpAudit({
      limit: 50,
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
      since: '2027-01-01T00:00:00.000Z',
      until: '2027-01-02T00:00:00.000Z',
    })
    const [method, path] = req.mock.calls[0] as [string, string]
    expect(method).toBe('GET')
    const url = new URL(path, 'https://example.invalid')
    expect(url.pathname).toBe('/api/admin/mcp/audit')
    expect(Object.fromEntries(url.searchParams)).toEqual({
      limit: '50',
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
      since: '2027-01-01T00:00:00.000Z',
      until: '2027-01-02T00:00:00.000Z',
    })
  })

  it('omits blank filters', async () => {
    req.mockResolvedValue({ events: [], stats: { total: 0 } })
    await getMcpAudit({ outcome: 'allowed', tool: '   ', since: '' })
    const [, path] = req.mock.calls[0] as [string, string]
    const params = new URL(path, 'https://example.invalid').searchParams
    expect(Object.fromEntries(params)).toEqual({ outcome: 'allowed' })
  })
})

describe('MCP audit export', () => {
  it('downloads through the same-origin attachment when the session uses a cookie', async () => {
    headers.mockReturnValue({ 'Accept-Language': 'zh-CN' })
    throttledFetch.mockResolvedValue({ status: 200 })
    const filename = await exportMcpAudit({ outcome: 'denied', agent_id: 'agent-1', sensitivity: 'read' })
    expect(throttledFetch).toHaveBeenCalledTimes(1)
    const [url, init] = throttledFetch.mock.calls[0] as [string, RequestInit]
    expect(init).toMatchObject({ method: 'HEAD', credentials: 'same-origin' })
    const parsed = new URL(url, 'https://example.invalid')
    expect(parsed.pathname).toBe('/api/admin/mcp/audit/export')
    expect(parsed.searchParams.get('outcome')).toBe('denied')
    expect(parsed.searchParams.get('agent_id')).toBe('agent-1')
    expect(parsed.searchParams.get('sensitivity')).toBe('read')
    expect(parsed.searchParams.has('limit')).toBe(false)
    expect(filename).toMatch(/^mcp_audit_\d{8}_\d{6}\.ndjson$/)
    expect(downloadSameOriginFile).toHaveBeenCalledWith(url, filename)
    expect(exportFile).not.toHaveBeenCalled()
  })

  it('never sends limit and rejects a dead session before navigating', async () => {
    headers.mockReturnValue({})
    throttledFetch.mockResolvedValue({ status: 401 })
    await expect(exportMcpAudit({ limit: 20, kind: 'call' })).rejects.toThrow('401')
    const [url] = throttledFetch.mock.calls[0] as [string]
    const params = new URL(url, 'https://example.invalid').searchParams
    expect(params.get('kind')).toBe('call')
    expect(params.has('limit')).toBe(false)
    expect(downloadSameOriginFile).not.toHaveBeenCalled()
  })

  it('fetches the attachment for bearer sessions and uses exportFile', async () => {
    headers.mockReturnValue({ Authorization: 'Bearer test-token' })
    const blob = { text: async () => '{"at":"t"}\n' } as unknown as Blob
    throttledFetch.mockResolvedValue({ ok: true, status: 200, blob: async () => blob })
    exportFile.mockResolvedValue('downloaded')
    const filename = await exportMcpAudit({ tool: 'tool-a' })
    expect(throttledFetch).toHaveBeenCalledTimes(1)
    const [, init] = throttledFetch.mock.calls[0] as [string, RequestInit]
    expect(init).toMatchObject({ method: 'GET', credentials: 'same-origin' })
    expect(downloadSameOriginFile).not.toHaveBeenCalled()
    expect(exportFile).toHaveBeenCalledWith({ filename, blob })
  })

  it('formats the NDJSON filename from a UTC timestamp', () => {
    expect(auditExportFilename(new Date('2027-01-02T03:04:05Z'))).toBe('mcp_audit_20270102_030405.ndjson')
  })
})

describe('createMcpKey payload', () => {
  it('forwards the KeySpec ACL and expiry fields verbatim', async () => {
    req.mockResolvedValue({ key: { id: 'key-1', status: 'active' }, secret: 'mcp-secret' })
    const body = {
      name: 'desktop',
      scopes: ['mcp.read', 'mcp.execute'],
      agent_id: 'agent-1',
      allowed_tools: ['tool-a'],
      denied_tools: ['tool-b'],
      allowed_adapters: ['adapter-a'],
      expires_at: '2027-02-01T00:00:00.000Z',
    }
    await createMcpKey(body)
    expect(req).toHaveBeenCalledWith('POST', '/api/admin/mcp/keys', body)
  })
})
