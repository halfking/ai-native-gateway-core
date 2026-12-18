// bootstrapStatus.ts — /api/system/bootstrap/status 共享读取器（单飞 + 短 TTL）
//
// 背景：首屏该端点在两处被独立请求——路由守卫（激活门控）与导航 composable
// （菜单激活态）。两处各发一次 ⇒ 抢同源并发槽且结果重复解析。
// 这里收敛为「模块级单飞 + 15s 缓存」：同一时刻只有一个在途请求，失败也按
// 短 TTL 缓存（保持原 fail-open 语义，不放大故障面）。
import { throttledFetch } from '../api/_core'

export interface BootstrapStatusResult {
  /** 请求成功且响应体是对象。 */
  reachable: boolean
  /** 激活标志（仅 reachable 为 true 时有意义）。 */
  activated: boolean
}

const TTL_MS = 15_000
const PROBE_TIMEOUT_MS = 2_500

let cached: { at: number; value: BootstrapStatusResult } | null = null
let inflight: Promise<BootstrapStatusResult> | null = null

const UNREACHABLE: BootstrapStatusResult = { reachable: false, activated: false }

async function fetchOnce(): Promise<BootstrapStatusResult> {
  const controller = typeof AbortController !== 'undefined' ? new AbortController() : null
  const timer = controller ? window.setTimeout(() => controller.abort(), PROBE_TIMEOUT_MS) : 0
  try {
    const res = await throttledFetch('/api/system/bootstrap/status', {
      method: 'GET',
      credentials: 'same-origin',
      cache: 'no-store',
      signal: controller?.signal,
    })
    if (!res.ok) return UNREACHABLE
    const body = await res.json().catch(() => null)
    if (!body || typeof body !== 'object') return UNREACHABLE
    return { reachable: true, activated: (body as { activated?: unknown }).activated === true }
  } catch {
    return UNREACHABLE
  } finally {
    if (timer) window.clearTimeout(timer)
  }
}

/** 取 bootstrap 状态（15s 内复用同一结果；并发调用共享同一个在途请求）。 */
export function fetchBootstrapStatus(options?: { force?: boolean }): Promise<BootstrapStatusResult> {
  const now = Date.now()
  if (!options?.force && cached && now - cached.at < TTL_MS) {
    return Promise.resolve(cached.value)
  }
  if (inflight) return inflight
  inflight = fetchOnce()
    .then((value) => {
      cached = { at: Date.now(), value }
      return value
    })
    .finally(() => {
      inflight = null
    })
  return inflight
}

/** 仅供测试：复位缓存与在途状态。 */
export function _resetBootstrapStatusForTests(): void {
  cached = null
  inflight = null
}
