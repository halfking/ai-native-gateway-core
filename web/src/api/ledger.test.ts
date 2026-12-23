// ledger.test.ts — 台账 API 客户端必须带 /api 前缀（2026-12-23 真机渲染首跑发现漏前缀 ⇒ 请求落到 SPA 返回 HTML）。
import { beforeEach, describe, expect, it, vi } from 'vitest'

const { reqMock } = vi.hoisted(() => ({ reqMock: vi.fn(async () => ({})) }))
vi.mock('./_core', () => ({ req: reqMock }))

import { getLedgerReport } from './ledger'

beforeEach(() => reqMock.mockClear())

describe('getLedgerReport', () => {
  it('请求 /api/admin/ledger/report 并携带 tenant/org_id/from/to', async () => {
    await getLedgerReport({
      tenant: 'acme',
      orgId: 44,
      from: '2026-11-30T16:00:00.000Z',
      to: '2026-12-23T16:00:00.000Z',
    })
    expect(reqMock).toHaveBeenCalledTimes(1)
    const [method, path] = reqMock.mock.calls[0] as unknown as [string, string]
    expect(method).toBe('GET')
    expect(path.startsWith('/api/admin/ledger/report?')).toBe(true)
    expect(path).toContain('tenant=acme')
    expect(path).toContain('org_id=44')
    expect(path).toContain('from=2026-11-30T16%3A00%3A00.000Z')
    expect(path).toContain('to=2026-12-23T16%3A00%3A00.000Z')
  })

  it('user_id 与空值处理', async () => {
    await getLedgerReport({ tenant: 'acme', userId: 67, orgId: '' })
    const [, path] = reqMock.mock.calls[0] as unknown as [string, string]
    expect(path).toContain('user_id=67')
    expect(path).not.toContain('org_id=')
  })
})
