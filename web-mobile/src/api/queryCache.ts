// queryCache.ts — 统一只读查询缓存（移动端）
//
// 策略表与桌面端 web/src/api/queryCache.ts 保持逐条同名/同 TTL：
//   · 仅 GET 参与；写入方法永不缓存，2xx 成功后清空只读缓存；
//   · 同键在途请求合并为一次（single-flight）；失败不写入缓存；
//   · 缓存键 = 身份作用域（sessionEpoch / 租户 / 用户 / 角色）+ 方法 + 完整路径；
//   · 敏感/导出/流式/认证类端点跳过缓存与去重；
//   · 服务端已有结果缓存的端点（admin/read_cache.go）只做在途去重（ttlMs=0），
//     不叠加第二层客户端结果缓存；
//   · 容器使用 BoundedCache（容量 + TTL 双上界）。
import { BoundedCache } from '@/lib/boundedCache'

const MAX_CACHE_ENTRIES = 400
const MAX_TTL_MS = 5 * 60_000
const MAX_INFLIGHT_ENTRIES = 200
const INFLIGHT_TTL_MS = 120_000

interface CachedEntry {
  value: unknown
  expiresAt: number
}

const resultCache = new BoundedCache<string, CachedEntry>({
  maxEntries: MAX_CACHE_ENTRIES,
  ttlMs: MAX_TTL_MS,
})

const inflightCache = new BoundedCache<string, Promise<unknown>>({
  maxEntries: MAX_INFLIGHT_ENTRIES,
  ttlMs: INFLIGHT_TTL_MS,
})

// 测试默认关闭缓存，避免既有单测之间互相命中；新缓存用例显式打开并复位。
let cacheEnabled = true
try {
  if (typeof import.meta !== 'undefined' && (import.meta as { env?: { MODE?: string } }).env?.MODE === 'test') {
    cacheEnabled = false
  }
} catch {
  /* 非 Vite 运行时：保持默认开启 */
}

export function isQueryCacheEnabled(): boolean {
  return cacheEnabled
}

/** @internal test helper */
export function __setQueryCacheEnabledForTests(enabled: boolean): void {
  cacheEnabled = enabled
  if (!enabled) clearQueryCache()
}

export interface QueryPolicy {
  dedupe: boolean
  ttlMs: number
}

function pathnameOf(path: string): string {
  const i = path.indexOf('?')
  return i < 0 ? path : path.slice(0, i)
}

const NO_CACHE_PATH_RES = [
  /^\/api\/auth(\/|$)/,
  /^\/api\/attachments(\/|$)/,
  /\/reveal(\/|$)/,
  /\/(export|download)(\/|$)/,
  /\/(live-stream|probe\/stream|free-pool\/stream)(\/|$)/,
  /^\/api\/logs\/[^/]+(\/|$)/,
]

const LOG_ADMIN_STATS_RE = /^\/api\/admin\/logs\/(files|stats|body-cache-stats)(\/|$)/
const STATS_PATH_RE = /\/(dashboard|usage|analytics|stats|monitor-summary|heatmap|sliding-window|routing-log|decisions|model-history|report-rollup|billing|overview|trend|summary|cost)(\/|$)/
// 服务端已有结果缓存的端点：客户端仅做在途单飞去重，不再叠加结果缓存。
const SERVER_CACHED_PATH_RES = [
  /^\/api\/admin\/billing\/usage-stats(\/|$)/,
  /^\/api\/admin\/tenants\/v2\/[^/]+\/stats(\/|$)/,
  /^\/api\/admin\/dashboard\/(v2\/)?(session-overview|session-trend|session-health|session-active|module-stats|errors|performance)(\/|$)/,
  /^\/api\/admin\/logs\/(files|stats)(\/|$)/,
  /^\/api\/credentials\/monitor-summary(\/|$)/,
  /^\/api\/keys\/[^/]+(\/|$)/,
]

const TTL_RULES: Array<{ re: RegExp; ttlMs: number }> = [
  { re: /^\/api\/routing\/(available-models|featured-models|featured|model-tree|policy|scoring-weights)(\/|$)/, ttlMs: 300_000 },
  { re: /^\/api\/models(\/|$)/, ttlMs: 300_000 },
  { re: /^\/api\/tags(\/|$)/, ttlMs: 300_000 },
  { re: /^\/api\/self-check\/(settings|models)(\/|$)/, ttlMs: 300_000 },
  { re: /^\/api\/admin\/settings(\/|$)/, ttlMs: 300_000 },
  { re: /^\/api\/admin\/(sanitize-rules|basic-config)(\/|$)/, ttlMs: 300_000 },
  { re: /^\/api\/providers(\/|$)/, ttlMs: 120_000 },
  { re: /^\/api\/keys(\/|$)/, ttlMs: 60_000 },
  { re: /^\/api\/admin\/capabilities(\/|$)/, ttlMs: 60_000 },
  { re: /^\/api\/admin\/(tenants|orgs)(\/|$)/, ttlMs: 120_000 },
  { re: /^\/api\/users(\/|$)/, ttlMs: 120_000 },
  { re: /^\/api\/admin\/(maas\/(settings|plans|topup-packages)|tiers)(\/|$)/, ttlMs: 120_000 },
]

export function queryCachePolicy(method: string, path: string): QueryPolicy {
  if (method.toUpperCase() !== 'GET') return { dedupe: false, ttlMs: 0 }
  if (!path.startsWith('/api/')) return { dedupe: false, ttlMs: 0 }
  const p = pathnameOf(path)
  if (NO_CACHE_PATH_RES.some((re) => re.test(p))) return { dedupe: false, ttlMs: 0 }
  if (SERVER_CACHED_PATH_RES.some((re) => re.test(p))) return { dedupe: true, ttlMs: 0 }

  if (LOG_ADMIN_STATS_RE.test(p)) return { dedupe: true, ttlMs: 15_000 }
  // 统计聚合优先于目录前缀匹配（例如 /api/admin/tenants/v2/:id/stats）。
  if (STATS_PATH_RE.test(p)) return { dedupe: true, ttlMs: 30_000 }
  for (const rule of TTL_RULES) {
    if (rule.re.test(p)) return { dedupe: true, ttlMs: rule.ttlMs }
  }
  return { dedupe: true, ttlMs: 0 }
}

export interface QueryScopeParts {
  epoch?: number | string | null
  tenantId?: string | null
  userId?: number | string | null
  role?: string | null
}

export function queryScopeKey(parts: QueryScopeParts): string {
  return `${parts.epoch ?? 0}|${parts.tenantId ?? 'default'}|${parts.userId ?? 'anon'}|${parts.role ?? ''}`
}

export function buildQueryKey(scope: string, method: string, path: string): string {
  return `${method.toUpperCase()} ${path} :: ${scope}`
}

export function getCachedQuery<T>(key: string): T | undefined {
  if (!cacheEnabled) return undefined
  const entry = resultCache.get(key)
  if (!entry) return undefined
  if (Date.now() > entry.expiresAt) {
    resultCache.delete(key)
    return undefined
  }
  return entry.value as T
}

export function setCachedQuery(key: string, value: unknown, ttlMs: number): void {
  if (!cacheEnabled || ttlMs <= 0 || value === undefined) return
  resultCache.set(key, {
    value,
    expiresAt: Date.now() + Math.min(ttlMs, MAX_TTL_MS),
  })
}

export function getInflightQuery<T>(key: string): Promise<T> | undefined {
  if (!cacheEnabled) return undefined
  return inflightCache.get(key) as Promise<T> | undefined
}

export function setInflightQuery(key: string, promise: Promise<unknown>): void {
  if (!cacheEnabled) return
  inflightCache.set(key, promise)
}

export function deleteInflightQuery(key: string, promise?: Promise<unknown>): void {
  if (!cacheEnabled) return
  if (promise && inflightCache.get(key) !== promise) return
  inflightCache.delete(key)
}

/** 清空全部只读缓存（登出 / 换号 / 写操作成功后调用）。 */
export function invalidateQueryCache(): void {
  resultCache.clear()
  inflightCache.clear()
}

/** @internal test helper */
export function clearQueryCache(): void {
  inflightCache.clear()
  resultCache.clear()
}

/** @internal test helper */
export function queryCacheSize(): number {
  return resultCache.size
}
