// queryCache.inventory.test.ts — 逐 API 验证桌面端缓存策略
//
// 数据源：docs/frontend-performance/清单-端点与共享面-2026-12-17.csv（全量端点盘点）。
// 对盘点中的每个 (method, path) 逐个断言 queryCachePolicy 的期望：
//   · 非 GET → 不缓存/不去重；
//   · 非 /api/ 路径（如 /healthz、/maintain-api/*、/v1/*）→ 不缓存/不去重；
//   · 认证 / 附件 / reveal / export|download / 实时流 / 日志详情 → 不缓存/不去重；
//   · 服务端已有结果缓存（以及客户端另有本地缓存）的端点 → 只单飞（ttlMs=0）；
//   · 日志 body-cache-stats → 15s；统计聚合 → 30s；目录/配置按 TTL 表；
//   · 其余 GET → 仅单飞（ttlMs=0）。
import { readFileSync } from 'node:fs'
import { resolve } from 'node:path'
import { describe, expect, it } from 'vitest'
import { queryCachePolicy, type QueryPolicy } from './queryCache'

interface InventoryRow {
  method: string
  path: string
  category: string
}

function parseCSVLine(line: string): string[] {
  const out: string[] = []
  let cur = ''
  let inQuotes = false
  for (let i = 0; i < line.length; i++) {
    const ch = line[i]
    if (inQuotes) {
      if (ch === '"') {
        if (line[i + 1] === '"') {
          cur += '"'
          i++
        } else {
          inQuotes = false
        }
      } else {
        cur += ch
      }
    } else if (ch === '"') {
      inQuotes = true
    } else if (ch === ',') {
      out.push(cur)
      cur = ''
    } else {
      cur += ch
    }
  }
  out.push(cur)
  return out
}

function loadInventory(): InventoryRow[] {
  const file = resolve(process.cwd(), '../docs/frontend-performance/清单-端点与共享面-2026-12-17.csv')
  const text = readFileSync(file, 'utf8').replace(/^\uFEFF/, '')
  const lines = text.split(/\r?\n/).filter((l) => l.trim() !== '')
  const header = parseCSVLine(lines[0] ?? '')
  const iMethod = header.indexOf('method')
  const iPath = header.indexOf('path')
  const iCategory = header.indexOf('category')
  const seen = new Set<string>()
  const rows: InventoryRow[] = []
  for (const line of lines.slice(1)) {
    const cols = parseCSVLine(line)
    const method = (cols[iMethod] ?? '').toUpperCase()
    const path = cols[iPath] ?? ''
    if (!method || !path) continue
    const key = `${method} ${path}`
    if (seen.has(key)) continue
    seen.add(key)
    rows.push({ method, path, category: cols[iCategory] ?? '' })
  }
  return rows
}

const EXCLUDED_PATH_RES = [
  /^\/api\/auth(\/|$)/,
  /^\/api\/attachments(\/|$)/,
  /^\/api\/system\/client-error(\/|$)/,
  /\/reveal(\/|$)/,
  /\/(export|download)(\/|$)/,
  /\/(live-stream|probe\/stream|free-pool\/stream)(\/|$)/,
  /^\/api\/logs\/[^/]+(\/|$)/,
]

const SERVER_CACHED_PATH_RES = [
  /^\/api\/admin\/billing\/usage-stats(\/|$)/,
  /^\/api\/admin\/tenants\/v2\/[^/]+\/stats(\/|$)/,
  /^\/api\/admin\/dashboard\/(v2\/)?(session-overview|session-trend|session-health|session-active|module-stats|errors|performance)(\/|$)/,
  /^\/api\/admin\/logs\/(files|stats)(\/|$)/,
  /^\/api\/credentials\/monitor-summary(\/|$)/,
  /^\/api\/keys\/[^/]+(\/|$)/,
]

const STATS_PATH_RE =
  /\/(dashboard|usage|analytics|stats|monitor-summary|heatmap|sliding-window|routing-log|decisions|model-history|report-rollup|billing|overview|trend|summary|cost)(\/|$)/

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

function expectedPolicy(method: string, path: string): QueryPolicy {
  if (method !== 'GET') return { dedupe: false, ttlMs: 0 }
  if (!path.startsWith('/api/')) return { dedupe: false, ttlMs: 0 }
  const p = path.split('?')[0] ?? path
  if (EXCLUDED_PATH_RES.some((re) => re.test(p))) return { dedupe: false, ttlMs: 0 }
  if (SERVER_CACHED_PATH_RES.some((re) => re.test(p))) return { dedupe: true, ttlMs: 0 }
  if (/^\/api\/admin\/logs\/(files|stats|body-cache-stats)(\/|$)/.test(p)) return { dedupe: true, ttlMs: 15_000 }
  if (STATS_PATH_RE.test(p)) return { dedupe: true, ttlMs: 30_000 }
  for (const rule of TTL_RULES) {
    if (rule.re.test(p)) return { dedupe: true, ttlMs: rule.ttlMs }
  }
  return { dedupe: true, ttlMs: 0 }
}

const rows = loadInventory()

describe('queryCache 逐 API 盘点（桌面端全量端点）', () => {
  it('盘点非空且覆盖 GET 与写方法', () => {
    expect(rows.length).toBeGreaterThan(800)
    expect(rows.some((r) => r.method === 'GET')).toBe(true)
    expect(rows.some((r) => r.method !== 'GET')).toBe(true)
  })

  it.each(rows.map((r) => [`${r.method} ${r.path}`, r] as const))(
    '%s 的缓存策略符合逐 API 期望',
    (_label, row) => {
      expect(queryCachePolicy(row.method, row.path)).toEqual(expectedPolicy(row.method, row.path))
    },
  )

  it('实时/流式与导出/下载分类端点永不进入客户端缓存', () => {
    const sensitive = rows.filter((r) => r.category === '实时/流式' || r.category === '导出/下载')
    expect(sensitive.length).toBeGreaterThan(0)
    for (const row of sensitive) {
      expect(queryCachePolicy(row.method, row.path).dedupe).toBe(false)
      expect(queryCachePolicy(row.method, row.path).ttlMs).toBe(0)
    }
  })
})

// ── 验证结果表（清单-逐API验证结果-2026-12-18.csv）与真实策略逐行对拍 ──────────
// 防止结果表里的 client_cache_policy 与实际 queryCachePolicy 漂移（例如
// /api/admin/basic-config 与 /api/admin/sanitize-rules* 必须按 300s 目录 TTL 记账）。
interface ValidationRow {
  app: string
  method: string
  path: string
  policyLabel: string
}

function loadValidationResults(app: string): ValidationRow[] {
  const file = resolve(process.cwd(), '../docs/frontend-performance/清单-逐API验证结果-2026-12-18.csv')
  const text = readFileSync(file, 'utf8').replace(/^\uFEFF/, '')
  const lines = text.split(/\r?\n/).filter((l) => l.trim() !== '')
  const header = parseCSVLine(lines[0] ?? '')
  const iApp = header.indexOf('app')
  const iMethod = header.indexOf('method')
  const iPath = header.indexOf('path')
  const iPolicy = header.indexOf('client_cache_policy')
  const out: ValidationRow[] = []
  for (const line of lines.slice(1)) {
    const cols = parseCSVLine(line)
    if ((cols[iApp] ?? '') !== app) continue
    const method = (cols[iMethod] ?? '').toUpperCase()
    const path = cols[iPath] ?? ''
    if (!method || !path) continue
    out.push({ app, method, path, policyLabel: cols[iPolicy] ?? '' })
  }
  return out
}

function policyFromLabel(label: string): QueryPolicy {
  if (label.startsWith('写操作')) return { dedupe: false, ttlMs: 0 }
  if (label.startsWith('不缓存')) return { dedupe: false, ttlMs: 0 }
  if (label.includes('（不叠加结果缓存）') || label.includes('本地 60s')) return { dedupe: true, ttlMs: 0 }
  if (label.startsWith('仅单飞')) return { dedupe: true, ttlMs: 0 }
  const m = label.match(/ttlMs=(\d+)/)
  if (m) return { dedupe: true, ttlMs: Number(m[1]) }
  throw new Error(`unknown client_cache_policy label: ${label}`)
}

const validationRows = loadValidationResults('desktop')

describe('queryCache 逐 API 验证结果表一致性（桌面端 856 行）', () => {
  it('验证结果表行数与盘点一致', () => {
    expect(validationRows.length).toBe(rows.length)
  })

  it.each(validationRows.map((r) => [`${r.method} ${r.path}`, r] as const))(
    '%s 的 client_cache_policy 与真实 queryCachePolicy 一致',
    (_label, row) => {
      expect(queryCachePolicy(row.method, row.path)).toEqual(policyFromLabel(row.policyLabel))
    },
  )
})
