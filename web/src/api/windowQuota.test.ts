// windowQuota.test.ts — 窗口额度写路径 API 客户端判据（2026-12-16 复审修复）。
//
// 钉住「新租户尚无 billing_configs 行（GET 404）」的可创建路径：
//  - GET 404 ⇒ 用默认 token_plan 底稿 PUT upsert，而不是把 404 抛给页面；
//  - GET 非 404 错误 ⇒ 仍上抛（不把真故障静默当成新建去覆盖）；
//  - 已有配置 ⇒ 保留既有 mode/priority/ttl/preload_hint 与 engine_config 其它键。
import { describe, it, expect, vi, beforeEach } from 'vitest'
import { ApiError } from './_core'

const reqMock = vi.fn()

vi.mock('./_core', async () => {
  const actual = await vi.importActual<typeof import('./_core')>('./_core')
  return {
    ...actual,
    req: (...args: unknown[]) => reqMock(...args),
  }
})

import {
  updateWindowQuotasConfig,
  isBillingConfigNotFound,
  newDefaultBillingConfig,
} from './windowQuota'

describe('windowQuota API 写路径', () => {
  beforeEach(() => {
    reqMock.mockReset()
  })

  it('GET 404（无配置行）⇒ 以默认 token_plan 底稿 PUT 创建', async () => {
    reqMock.mockImplementationOnce(() =>
      Promise.reject(new ApiError(404, 'billing config not found')),
    )
    reqMock.mockResolvedValueOnce(undefined)

    await updateWindowQuotasConfig('t_new', {
      five_hour: { limit_credits: 10, overage_policy: 'warn' },
    })

    expect(reqMock).toHaveBeenCalledTimes(2)
    expect(reqMock.mock.calls[0]![0]).toBe('GET')
    expect(reqMock.mock.calls[1]![0]).toBe('PUT')
    expect(reqMock.mock.calls[1]![1]).toBe('/api/admin/billing/configs/t_new')
    const body = reqMock.mock.calls[1]![2]
    expect(body).toMatchObject({
      billing_mode: 'token_plan',
      cache_priority: 5,
      cache_ttl_seconds: 300,
      preload_hint: false,
    })
    expect(body.engine_config.window_quotas.five_hour.limit_credits).toBe(10)
  })

  it('GET 500 等非 404 错误仍上抛', async () => {
    reqMock.mockImplementationOnce(() => Promise.reject(new ApiError(500, 'boom')))
    await expect(updateWindowQuotasConfig('t', {})).rejects.toThrow('boom')
    expect(reqMock).toHaveBeenCalledTimes(1)
  })

  it('已有配置 ⇒ 保留既有 mode/priority/ttl/preload 与 engine_config 其它键', async () => {
    reqMock.mockImplementationOnce(() =>
      Promise.resolve({
        tenant_id: 't',
        billing_mode: 'token_plan',
        engine_config: { base_price: 12 },
        cache_priority: 7,
        cache_ttl_seconds: 600,
        preload_hint: true,
      }),
    )
    reqMock.mockResolvedValueOnce(undefined)

    await updateWindowQuotasConfig('t', {})

    const body = reqMock.mock.calls[1]![2]
    expect(body.billing_mode).toBe('token_plan')
    expect(body.cache_priority).toBe(7)
    expect(body.cache_ttl_seconds).toBe(600)
    expect(body.preload_hint).toBe(true)
    expect(body.engine_config.base_price).toBe(12)
  })

  it('isBillingConfigNotFound / newDefaultBillingConfig 形态', () => {
    expect(isBillingConfigNotFound(new ApiError(404, 'x'))).toBe(true)
    expect(isBillingConfigNotFound(new ApiError(500, 'x'))).toBe(false)
    expect(isBillingConfigNotFound(new Error('x'))).toBe(false)
    expect(newDefaultBillingConfig('a')).toMatchObject({
      tenant_id: 'a',
      billing_mode: 'token_plan',
      cache_priority: 5,
      cache_ttl_seconds: 300,
      preload_hint: false,
    })
  })
})
