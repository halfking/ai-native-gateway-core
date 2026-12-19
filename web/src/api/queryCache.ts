// queryCache.ts — 统一只读查询缓存（桌面端）
//
// 规则（与 web-mobile/src/api/queryCache.ts 保持同名策略与同一张 TTL 表）：
//   · 仅 GET 参与；动作/写入（POST/PUT/PATCH/DELETE）永不缓存，成功后清空只读缓存；
//   · 同键在途请求合并为一次（single-flight）；失败不写入缓存；
//   · 缓存键 = 身份作用域（租户/用户/角色）+ 方法 + 完整路径（含查询串）；
//   · 敏感/导出/流式/认证类端点跳过缓存与去重；
//   · 缓存容器使用 canonical BoundedCache（容量 + TTL 双上界，避免模块级 Map 无界增长）。
import { BoundedCache } from '../lib/boundedCache'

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
  /* 非 Vite 运行时（例如纯 Node 脚本）：保持默认开启 */
}

/** 当前是否启用只读查询缓存（测试模式默认关闭）。 */
export function isQueryCacheEnabled(): boolean {
  return cacheEnabled
}

/** @internal test helper */
export function __setQueryCacheEnabledForTests(enabled: boolean): void {
  cacheEnabled = enabled
  if (!enabled) clearQueryCache()
}

export interface QueryPolicy {
  /** 是否允许在途去重。 */
  dedupe: boolean
  /** 缓存存活期（毫秒）；0 表示只去重、不缓存结果。 */
  ttlMs: number
}

function pathnameOf(path: string): string {
  const i = path.indexOf('?')
  return i < 0 ? path : path.slice(0, i)
}

// 同一份数据不重复缓存：客户端只为「无其他缓存层」的只读端点保存结果。
// 对服务端已有 TTL 结果缓存的端点（admin/read_cache.go），以及桌面端已有
// 本地缓存的详情端点（useApiKeyInfo / useCredentialLabels），这里只做在途
// 请求合并（ttlMs=0），不再叠加第二层结果缓存。
const NO_CACHE_PATH_RES = [
  /^\/api\/auth(\/|$)/,
  /^\/api\/attachments(\/|$)/,
  /^\/api\/system\/client-error(\/|$)/,
  /\/reveal(\/|$)/,
  /\/(export|download)(\/|$)/,
  /\/(live-stream|probe\/stream|free-pool\/stream)(\/|$)/,
  /^\/api\/logs\/[^/]+(\/|$)/,
]

// SERVER_CACHED_PATH_RES：服务端已持有结果缓存的端点，客户端仅去重。
const SERVER_CACHED_PATH_RES = [
  /^\/api\/admin\/billing\/usage-stats(\/|$)/,
  /^\/api\/admin\/tenants\/v2\/[^/]+\/stats(\/|$)/,
  /^\/api\/admin\/dashboard\/(v2\/)?(session-overview|session-trend|session-health|session-active|module-stats|errors|performance)(\/|$)/,
  /^\/api\/admin\/logs\/(files|stats)(\/|$)/,
  /^\/api\/credentials\/monitor-summary(\/|$)/,
  /^\/api\/keys\/[^/]+(\/|$)/,
]

const LOG_ADMIN_STATS_RE = /^\/api\/admin\/logs\/(files|stats|body-cache-stats)(\/|$)/
const STATS_PATH_RE = /\/(dashboard|usage|analytics|stats|monitor-summary|heatmap|sliding-window|routing-log|decisions|model-history|report-rollup|billing|overview|trend|summary|cost)(\/|$)/

const TTL_RULES: Array<{ re: RegExp; ttlMs: number }> = [
  { re: /^\/api\/routing\/(available-models|featured-models|featured|model-tree)(\/|$)/, ttlMs: 300_000 },
  { re: /^\/api\/models(\/|$)/, ttlMs: 300_000 },
  { re: /^\/api\/tags(\/|$)/, ttlMs: 300_000 },
  { re: /^\/api\/providers(\/|$)/, ttlMs: 120_000 },
  { re: /^\/api\/keys(\/|$)/, ttlMs: 60_000 },
  { re: /^\/api\/admin\/settings(\/|$)/, ttlMs: 300_000 },
  { re: /^\/api\/routing\/(policy|scoring-weights)(\/|$)/, ttlMs: 300_000 },
  { re: /^\/api\/admin\/(sanitize-rules|basic-config)(\/|$)/, ttlMs: 300_000 },
  { re: /^\/api\/self-check\/settings(\/|$)/, ttlMs: 300_000 },
  { re: /^\/api\/admin\/capabilities(\/|$)/, ttlMs: 60_000 },
  { re: /^\/api\/admin\/(tenants|orgs)(\/|$)/, ttlMs: 120_000 },
  { re: /^\/api\/users(\/|$)/, ttlMs: 120_000 },
]

export function queryCachePolicy(method: string, path: string): QueryPolicy {
  if (method.toUpperCase() !== 'GET') return { dedupe: false, ttlMs: 0 }
  if (!path.startsWith('/api/')) return { dedupe: false, ttlMs: 0 }
  const p = pathnameOf(path)
  if (NO_CACHE_PATH_RES.some((re) => re.test(p))) return { dedupe: false, ttlMs: 0 }
  if (SERVER_CACHED_PATH_RES.some((re) => re.test(p))) return { dedupe: true, ttlMs: 0 }

  if (LOG_ADMIN_STATS_RE.test(p)) return { dedupe: true, ttlMs: 15_000 }
  // 统计聚合优先于目录前缀匹配（例如 /api/admin/tenants/v2/:id/stats 必须按统计 TTL）。
  if (STATS_PATH_RE.test(p)) return { dedupe: true, ttlMs: 30_000 }
  for (const rule of TTL_RULES) {
    if (rule.re.test(p)) return { dedupe: true, ttlMs: rule.ttlMs }
  }
  // 其余 GET 只做在途合并（同一时刻多组件/多入口同时取同一 URL 只发一次），
  // 不做跨时间缓存，避免动态列表/详情在用户无感知时返回旧值。
  return { dedupe: true, ttlMs: 0 }
}

export interface QueryScopeParts {
  tenantId?: string | null
  userId?: number | string | null
  role?: string | null
}

export function queryScopeKey(parts: QueryScopeParts): string {
  return `${parts.tenantId ?? 'default'}|${parts.userId ?? 'anon'}|${parts.role ?? ''}`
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

/** 清空全部只读缓存（登出 / 切租户 / 任意写操作成功后调用）。 */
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

declare global {
  // eslint-disable-next-line no-var
  var __llmgwQueryCacheInvalidator: (() => void) | undefined
}

try {
  if (typeof globalThis !== 'undefined') {
    globalThis.__llmgwQueryCacheInvalidator = () => invalidateQueryCache()
  }
} catch {
  /* ignore */
}
