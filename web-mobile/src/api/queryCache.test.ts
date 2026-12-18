import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import {
  bindAuthContext,
  bumpSessionEpoch,
  req,
  resetUnauthorizedForTests,
} from './client'
import {
  __setQueryCacheEnabledForTests,
  clearQueryCache,
  queryCachePolicy,
  queryCacheSize,
} from './queryCache'

const fetchMock = vi.fn()

function jsonResponse(body: unknown, status = 200): Response {
  return new Response(JSON.stringify(body), {
    status,
    headers: { 'Content-Type': 'application/json' },
  })
}

beforeEach(() => {
  fetchMock.mockReset()
  vi.stubGlobal('fetch', fetchMock)
  resetUnauthorizedForTests()
  bindAuthContext({ getUserInfo: () => null, getBearer: () => '', isAuthenticated: () => false })
  __setQueryCacheEnabledForTests(true)
  clearQueryCache()
})

afterEach(() => {
  __setQueryCacheEnabledForTests(false)
  resetUnauthorizedForTests()
  vi.unstubAllGlobals()
})

describe('api/queryCache（移动端统一只读缓存 + 单飞）', () => {
  it('GET 结果命中缓存；写入成功后缓存失效', async () => {
    fetchMock.mockImplementation(async () => jsonResponse({ items: [1] }))
    await expect(req('GET', '/api/admin/tenants')).resolves.toEqual({ items: [1] })
    await expect(req('GET', '/api/admin/tenants')).resolves.toEqual({ items: [1] })
    expect(fetchMock).toHaveBeenCalledTimes(1)
    expect(queryCacheSize()).toBeGreaterThan(0)

    await req('POST', '/api/keys', { name: 'k' })
    expect(queryCacheSize()).toBe(0)
    await req('GET', '/api/admin/tenants')
    expect(fetchMock).toHaveBeenCalledTimes(3)
  })

  it('同键并发 GET 合并为一次网络请求', async () => {
    let release!: (r: Response) => void
    const gate = new Promise<Response>((resolve) => { release = resolve })
    fetchMock.mockReturnValue(gate)
    const p1 = req<{ v: number }>('GET', '/api/models')
    const p2 = req<{ v: number }>('GET', '/api/models')
    release(jsonResponse({ v: 3 }))
    await expect(Promise.all([p1, p2])).resolves.toEqual([{ v: 3 }, { v: 3 }])
    expect(fetchMock).toHaveBeenCalledTimes(1)
  })

  it('sessionEpoch 变更（登录/登出/换号）清空缓存', async () => {
    fetchMock.mockImplementation(async () => jsonResponse({ ok: true }))
    await req('GET', '/api/models')
    await req('GET', '/api/models')
    expect(fetchMock).toHaveBeenCalledTimes(1)

    bumpSessionEpoch()
    expect(queryCacheSize()).toBe(0)
    await req('GET', '/api/models')
    expect(fetchMock).toHaveBeenCalledTimes(2)
  })

  it('失败响应不落缓存', async () => {
    fetchMock.mockImplementation(async () => new Response(JSON.stringify({ error: { message: 'boom' } }), { status: 500 }))
    for (let i = 0; i < 2; i++) {
      await expect(req('GET', '/api/models')).rejects.toMatchObject({ status: 500 })
    }
    expect(fetchMock).toHaveBeenCalledTimes(2)
  })

  it('认证/附件/日志详情路径不缓存', () => {
    expect(queryCachePolicy('GET', '/api/auth/me')).toEqual({ dedupe: false, ttlMs: 0 })
    expect(queryCachePolicy('GET', '/api/attachments/abc').dedupe).toBe(false)
    expect(queryCachePolicy('GET', '/api/logs/req-1').dedupe).toBe(false)
    expect(queryCachePolicy('POST', '/api/keys').dedupe).toBe(false)
    expect(queryCachePolicy('GET', '/api/keys').ttlMs).toBe(60_000)
    expect(queryCachePolicy('GET', '/api/admin/logs/body-cache-stats').ttlMs).toBe(15_000)
    // 服务端已有结果缓存的端点：客户端仅单飞去重，不再叠加结果缓存。
    expect(queryCachePolicy('GET', '/api/admin/logs/stats')).toEqual({ dedupe: true, ttlMs: 0 })
    expect(queryCachePolicy('GET', '/api/admin/logs/files')).toEqual({ dedupe: true, ttlMs: 0 })
    expect(queryCachePolicy('GET', '/api/admin/tenants/v2/acme/stats?days=30')).toEqual({ dedupe: true, ttlMs: 0 })
    expect(queryCachePolicy('GET', '/api/admin/billing/usage-stats')).toEqual({ dedupe: true, ttlMs: 0 })
    expect(queryCachePolicy('GET', '/api/admin/dashboard/v2/session-overview')).toEqual({ dedupe: true, ttlMs: 0 })
    expect(queryCachePolicy('GET', '/api/credentials/monitor-summary?mode=core')).toEqual({ dedupe: true, ttlMs: 0 })
  })

  it('超时按 TimeoutError 上抛（查询级超时）', async () => {
    fetchMock.mockImplementation((_url: unknown, init: RequestInit) =>
      new Promise<Response>((_resolve, reject) => {
        const abort = () => reject(new DOMException('The operation was aborted', 'AbortError'))
        if (init.signal?.aborted) { abort(); return }
        init.signal?.addEventListener('abort', abort)
      }))
    await expect(req('GET', '/api/slow', undefined, { timeoutMs: 20 })).rejects.toMatchObject({
      name: 'TimeoutError',
    })
  })
})
