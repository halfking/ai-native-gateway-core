import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { req, resetAuthRedirectForTests } from './_core'
import {
  __setQueryCacheEnabledForTests,
  clearQueryCache,
  queryCachePolicy,
  queryCacheSize,
} from './queryCache'
import { clearAll, setUserInfo } from '../store'
import { getOrg, getOrgMembers, getOrgs, getTenant, getTenantUsers, getTenantWallet, getTenantsAdmin, getUserDetail, getUsers } from './admin'
import { getPeriodQuotas } from './periodQuota'
import { getScopeReport, getMcpAccess } from './scopeReports'
import { listSubjectModelPolicies } from './subject-model-policy'
import { listTenantModelPolicies, listTenantModelPoliciesAudit } from './tenant-model-policy'

const originalFetch = globalThis.fetch

function jsonResponse(body: unknown, status = 200, statusText = ''): Response {
  return new Response(JSON.stringify(body), {
    status,
    statusText,
    headers: { 'Content-Type': 'application/json' },
  })
}

beforeEach(() => {
  __setQueryCacheEnabledForTests(true)
  clearQueryCache()
})

afterEach(() => {
  globalThis.fetch = originalFetch
  __setQueryCacheEnabledForTests(false)
  clearAll()
  setUserInfo(null)
  resetAuthRedirectForTests()
  vi.restoreAllMocks()
})

describe('api/queryCache（桌面端统一只读缓存 + 单飞）', () => {
  it.each([
    ['租户列表', () => getTenantsAdmin('active')],
    ['租户详情', () => getTenant('acme')],
    ['租户钱包', () => getTenantWallet('acme')],
    ['租户成员', () => getTenantUsers('acme')],
    ['组织列表', () => getOrgs('acme')],
    ['组织详情', () => getOrg(8)],
    ['组织成员', () => getOrgMembers(8)],
    ['用户列表', () => getUsers()],
    ['用户详情', () => getUserDetail(12)],
    ['租户周期', () => getPeriodQuotas('tenant', 'acme')],
    ['组织周期', () => getPeriodQuotas('org', '8')],
    ['用户周期', () => getPeriodQuotas('user', '12')],
    ['交叉报表', () => getScopeReport({ scope: 'org', org_id: '8', table: 'models', start: '2026-12-01', end: '2026-12-20' })],
    ['MCP 权限', () => getMcpAccess({ scope: 'user', user_id: '12' })],
    ['租户模型策略', () => listTenantModelPolicies('acme')],
    ['租户模型审计', () => listTenantModelPoliciesAudit('acme')],
    ['组织模型策略', () => listSubjectModelPolicies('org', 8)],
    ['用户模型策略', () => listSubjectModelPolicies('user', 12, { includeDeleted: true })],
  ] as const)('%s 仅合并在途请求，外部发生消费或授权变更后刷新立即读新值', async (_, read) => {
    const fetchMock = vi.fn()
      .mockResolvedValueOnce(jsonResponse({ version: 1 }))
      .mockResolvedValueOnce(jsonResponse({ version: 2 }))
    globalThis.fetch = fetchMock
    expect(await Promise.all([read(), read()])).toEqual([{ version: 1 }, { version: 1 }])
    expect(fetchMock).toHaveBeenCalledTimes(1)
    expect(await read()).toEqual({ version: 2 })
    expect(fetchMock).toHaveBeenCalledTimes(2)
  })

  it('充值提交会切断早先在途的余额读取，迟到的旧余额不污染后续查询', async () => {
    let finish!: (response: Response) => void
    const before = new Promise<Response>(resolve => { finish = resolve })
    const balance = (value: number) => ({ wallet: { balance_credits: value } })
    const fetchMock = vi.fn().mockReturnValueOnce(before)
      .mockResolvedValueOnce(jsonResponse(balance(80)))
      .mockResolvedValueOnce(jsonResponse(balance(80)))
      .mockResolvedValueOnce(jsonResponse(balance(55)))
    globalThis.fetch = fetchMock
    const older = getTenantWallet('acme')
    await req('PATCH', '/api/admin/tenants/acme/wallet', { topup_credits: 30, idempotency_key: 'receipt-test-1' })
    await expect(getTenantWallet('acme')).resolves.toEqual(balance(80))
    finish(jsonResponse(balance(50)))
    await expect(older).resolves.toEqual(balance(50))
    await expect(getTenantWallet('acme')).resolves.toEqual(balance(55))
    expect(fetchMock).toHaveBeenCalledTimes(4)
  })

  it('GET 结果在 TTL 内命中缓存；写入成功后缓存失效', async () => {
    const fetchMock = vi.fn().mockImplementation(async () => jsonResponse({ items: [1, 2] }))
    globalThis.fetch = fetchMock as unknown as typeof fetch

    await expect(req('GET', '/api/models')).resolves.toEqual({ items: [1, 2] })
    await expect(req('GET', '/api/models')).resolves.toEqual({ items: [1, 2] })
    expect(fetchMock).toHaveBeenCalledTimes(1)
    expect(queryCacheSize()).toBeGreaterThan(0)

    await req('POST', '/api/models', { x: 1 })
    expect(queryCacheSize()).toBe(0)

    await req('GET', '/api/models')
    expect(fetchMock).toHaveBeenCalledTimes(3)
  })

  it('同键并发 GET 合并为一次网络请求（single-flight）', async () => {
    let release!: (r: Response) => void
    const gate = new Promise<Response>((resolve) => { release = resolve })
    const fetchMock = vi.fn().mockReturnValue(gate)
    globalThis.fetch = fetchMock as unknown as typeof fetch

    const p1 = req<{ v: number }>('GET', '/api/models')
    const p2 = req<{ v: number }>('GET', '/api/models')
    release(jsonResponse({ v: 7 }))
    const [a, b] = await Promise.all([p1, p2])
    expect(a).toEqual({ v: 7 })
    expect(b).toEqual({ v: 7 })
    expect(fetchMock).toHaveBeenCalledTimes(1)
  })

  it('失败响应不落缓存（下次请求重新发起）', async () => {
    const fetchMock = vi.fn().mockImplementation(async () =>
      new Response(JSON.stringify({ error: { message: 'boom' } }), { status: 500, statusText: 'Internal Server Error' }))
    globalThis.fetch = fetchMock as unknown as typeof fetch

    for (let i = 0; i < 2; i++) {
      await expect(req('GET', '/api/models')).rejects.toMatchObject({ status: 500 })
    }
    expect(fetchMock).toHaveBeenCalledTimes(2)
  })

  it('认证/会话类路径不进入缓存', async () => {
    const fetchMock = vi.fn().mockImplementation(async () => jsonResponse({ id: 1, username: 'a' }))
    globalThis.fetch = fetchMock as unknown as typeof fetch

    await req('GET', '/api/auth/me')
    await req('GET', '/api/auth/me')
    expect(fetchMock).toHaveBeenCalledTimes(2)
    expect(queryCachePolicy('GET', '/api/auth/me')).toEqual({ dedupe: false, ttlMs: 0 })
    expect(queryCachePolicy('GET', '/api/admin/settings/a/reveal').dedupe).toBe(false)
    expect(queryCachePolicy('GET', '/api/logs/req-1/detail').dedupe).toBe(false)
    expect(queryCachePolicy('POST', '/api/models').dedupe).toBe(false)
  })

  it('身份作用域（租户/用户/角色）变化时缓存失效，不跨租户复用', async () => {
    const fetchMock = vi.fn().mockImplementation(async () => jsonResponse({ ok: true }))
    globalThis.fetch = fetchMock as unknown as typeof fetch

    setUserInfo({ id: 1, tenant_id: 'default', username: 'a', display_name: 'A', email: '', role: 'super_admin', enabled: true })
    await req('GET', '/api/models')
    await req('GET', '/api/models')
    expect(fetchMock).toHaveBeenCalledTimes(1)

    setUserInfo({ id: 2, tenant_id: 'acme', username: 'b', display_name: 'B', email: '', role: 'tenant_admin', enabled: true })
    await req('GET', '/api/models')
    expect(fetchMock).toHaveBeenCalledTimes(2)
  })

  it('策略表覆盖主要统计与目录端点', () => {
    expect(queryCachePolicy('GET', '/api/routing/available-models').ttlMs).toBe(300_000)
    expect(queryCachePolicy('GET', '/api/admin/logs/body-cache-stats').ttlMs).toBe(15_000)
    expect(queryCachePolicy('GET', '/api/admin/settings').ttlMs).toBe(300_000)
    expect(queryCachePolicy('GET', '/api/keys').ttlMs).toBe(60_000)
    // 服务端已有 TTL 结果缓存（或桌面端已有本地缓存）的端点：客户端仅单飞，不叠加结果缓存。
    expect(queryCachePolicy('GET', '/api/admin/logs/stats')).toEqual({ dedupe: true, ttlMs: 0 })
    expect(queryCachePolicy('GET', '/api/admin/logs/files')).toEqual({ dedupe: true, ttlMs: 0 })
    expect(queryCachePolicy('GET', '/api/admin/billing/usage-stats?scope=tenant&tenant_id=acme')).toEqual({ dedupe: true, ttlMs: 0 })
    expect(queryCachePolicy('GET', '/api/admin/dashboard/v2/session-overview?days=7')).toEqual({ dedupe: true, ttlMs: 0 })
    expect(queryCachePolicy('GET', '/api/admin/tenants/v2/acme/stats?days=7')).toEqual({ dedupe: true, ttlMs: 0 })
    expect(queryCachePolicy('GET', '/api/credentials/monitor-summary?mode=core')).toEqual({ dedupe: true, ttlMs: 0 })
    expect(queryCachePolicy('GET', '/api/keys/42?include_revoked=true')).toEqual({ dedupe: true, ttlMs: 0 })
    // 未列入策略的普通 GET 仅去重（不跨时间缓存动态列表/详情）。
    expect(queryCachePolicy('GET', '/api/logs?limit=50')).toEqual({ dedupe: true, ttlMs: 0 })
  })
})
