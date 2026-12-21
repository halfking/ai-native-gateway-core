import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest'
import {
  probeMaintainPageReachable,
  MAINTAIN_PAGE_BASE,
  MAINTAIN_API_BASE,
} from './edition'

/**
 * 2026-12-21（L451 轮 · 访客跳运维台红单根修）
 *
 * ★ 缺陷形状：★ 前端「运维台可用吗」的探测打的是 **API 面**
 *   （GET /maintain-api/healthz），而访客跳转的落点是**页面面**
 *   （/maintain/…）★ ⇒ ★ 两个面**可以一个通一个不通** ★
 *
 * ★ 211 生产实证（2026-12-21 只读核对）：
 *   · API 面：/maintain-api/healthz → **200**
 *     （{"service":"ai-native-maintain","status":"ok"}）；
 *   · 页面面：**直连网关容器端口**（8781/8783）的 /maintain/* → **503**
 *     （容器内没有 MAINTAIN_WEB_DIST ⇒ cmd/gateway/maintain_proxy.go
 *     的 serveMaintainUnavailablePage 兜底页）；
 *   · 经 nginx 的 /maintain/ → **200**（nginx 侧有 maintain SPA 的 alias）
 *     ⇒ ★ 边界在 **nginx**；而 Maestro 的 BASE_URL 是
 *     http://192.168.31.211:8781（**绕过 nginx**）★
 *     ⇒ ⇒ 页面面必须**单独**探测。
 *
 * 本测试钉住：页面探测**只看页面面**、**按状态码**判可用/不可用、
 * 且**不读 API 面的缓存**。
 */
describe('probeMaintainPageReachable', () => {
  const fetchMock = vi.fn()

  beforeEach(() => {
    vi.stubGlobal('fetch', fetchMock)
    fetchMock.mockReset()
    // reset module state between tests (the module keeps a cached TriState).
    vi.resetModules()
  })

  afterEach(() => {
    vi.unstubAllGlobals()
  })

  it('★ 页面面 200 ⇒ 可达', async () => {
    const { probeMaintainPageReachable: probe } = await import('./edition')
    fetchMock.mockResolvedValue({
      ok: true,
      status: 200,
      headers: new Headers({ 'content-type': 'text/html' }),
    })
    await expect(probe(true)).resolves.toBe(true)
    // ★ 探测必须打**页面面**，不是 API 面。
    const url = fetchMock.mock.calls[0][0] as string
    expect(url.startsWith(MAINTAIN_PAGE_BASE)).toBe(true)
    expect(url.startsWith(MAINTAIN_API_BASE)).toBe(false)
  })

  it('★ 页面面 503 ⇒ 不可达（哪怕 content-type 是 HTML）', async () => {
    const { probeMaintainPageReachable: probe } = await import('./edition')
    // ★ 503 兜底页**也是** text/html ⇒ 只看 content-type 会误判成可用。
    fetchMock.mockResolvedValue({
      ok: false,
      status: 503,
      headers: new Headers({ 'content-type': 'text/html; charset=utf-8' }),
    })
    await expect(probe(true)).resolves.toBe(false)
  })

  it('★ 页面面 3xx ⇒ 不可达（redirect: manual ⇒ 3xx 不算可用）', async () => {
    const { probeMaintainPageReachable: probe } = await import('./edition')
    fetchMock.mockResolvedValue({
      ok: false,
      status: 302,
      headers: new Headers({ 'content-type': 'text/html' }),
    })
    await expect(probe(true)).resolves.toBe(false)
  })

  it('★ 网络错误 ⇒ 不可达（不抛错，fail-closed）', async () => {
    const { probeMaintainPageReachable: probe } = await import('./edition')
    fetchMock.mockRejectedValue(new Error('network down'))
    await expect(probe(true)).resolves.toBe(false)
  })
})
