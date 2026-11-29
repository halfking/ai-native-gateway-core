// UsageTrendExplorer.filters.spec.ts —— 「页面上每一块数据都跟着过滤条件走」的接线钉测。
//
// ★ 事故（2026-11-29）：/admin/usage-trends 切换供应商后，表格/图表已按该供应商收敛，
//   上方 9 张统计卡却仍是全站——卡片走独立的 /api/usage/v2/summary，只带时间窗。
//   用户读成「选择不同供应商，数据没有过滤」。
// ★ 同族漏网：排行请求漏传 tenant_id；loadRankings 无过期响应保护（连续切换时慢响应盖新结果）。
//
// ★ 为什么是源码契约：同 pinned/totals spec——本页依赖 echarts+路由，不 mount；
//   后端口径由 admin/usage_trend_summary_filters_test.go 负责。
// ★ 判据纪律：每条断言都必须能在被测对象坏掉时变红。
import { describe, expect, it } from 'vitest'
import { readFile } from 'node:fs/promises'
import { resolve } from 'node:path'

async function read(rel: string): Promise<string> {
  for (const c of [resolve(process.cwd(), `web/src/${rel}`), resolve(process.cwd(), `src/${rel}`)]) {
    try {
      return await readFile(c, 'utf8')
    } catch {
      /* next */
    }
  }
  throw new Error(`${rel} not found`)
}

function stripComments(src: string): string {
  return src
    .replace(/\/\*[\s\S]*?\*\//g, '')
    .split('\n')
    .map((line) => {
      const idx = line.indexOf('//')
      if (idx === -1) return line
      const before = line.slice(0, idx)
      return before.trimEnd().endsWith(':') ? line : before
    })
    .join('\n')
}

describe('用量趋势：统计卡 / 排行随过滤条件变化', () => {
  it('① 统计卡不再走无过滤的 getUsageSummary；汇总随 trend-series 一起（with_summary）', async () => {
    const src = stripComments(await read('views/admin/UsageTrendExplorer.vue'))
    expect(src, '页面不得再单独调 getUsageSummary（只带时间窗 ⇒ 卡片不随供应商变化）')
      .not.toContain('getUsageSummary')
    expect(src, 'loadSeries 必须请求 with_summary').toContain('with_summary: true')
    expect(src, '卡片数据必须来自 series 响应的 summary').toContain('summary.value = resp.summary ?? null')
  })

  it('② 排行请求带租户条件（与序列同口径）', async () => {
    const src = stripComments(await read('views/admin/UsageTrendExplorer.vue'))
    // 取 loadRankings 块内查（loadSeries 里有 `tenant_id: tenantId.value || undefined`，全文 contains 会假绿）
    const rk = src.slice(src.indexOf('async function loadRankings()'), src.indexOf('watch(\n  [effectiveRange'))
    expect(rk).toContain('tenant_id: tenantId.value,')
    const api = stripComments(await read('api/usage.ts'))
    expect(api, 'getTopRankings 必须把 tenant_id 写进 query')
      .toContain("if (filters.tenant_id) qs.set('tenant_id', filters.tenant_id)")
    expect(api).toContain("if (q.with_summary) qs.set('with_summary', '1')")
  })

  it('③ loadRankings 有过期响应保护（连续切换供应商不被慢响应覆盖）', async () => {
    const src = stripComments(await read('views/admin/UsageTrendExplorer.vue'))
    const block = src.slice(src.indexOf('async function loadRankings()'), src.indexOf('watch(\n  [effectiveRange'))
    expect(block).toContain('const token = ++rankingsToken')
    // 成功落值、失败落错、收尾三处都要认 token
    expect((block.match(/token !== rankingsToken/g) ?? []).length).toBeGreaterThanOrEqual(3)
    expect(block).toContain('if (token === rankingsToken) rankingsLoading.value = false')
  })

  it('④ 过滤条件一变，序列（含汇总）与排行都重取', async () => {
    const src = stripComments(await read('views/admin/UsageTrendExplorer.vue'))
    const w = src.slice(src.indexOf('watch(\n  [effectiveRange'), src.indexOf('function syncQuery()'))
    expect(w).toContain('providerId')
    expect(w).toContain('void loadSeries()')
    expect(w).toContain('void loadRankings()')
  })
})
