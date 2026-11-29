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

  // ★ 12h 审计轮 B-8：排行请求漏传 org_id ⇒ 带 ?org= 深链时「上半屏图表+9 卡
  //   按 org 过滤、下半屏 6 张排行卡是全租户」⇒ 同一屏两副口径。
  //   后端排行路由早已支持 org_id/user_id（admin/usage_trend_v2.go 的
  //   usageTrendFiltersFromRequest + 排行分支复用同一份 query）⇒ 纯前端漏传。
  it('⑤ 排行请求带组织维度（与序列同口径，不留全租户排行）', async () => {
    const src = stripComments(await read('views/admin/UsageTrendExplorer.vue'))
    const rk = src.slice(src.indexOf('async function loadRankings()'), src.indexOf('watch(\n  [effectiveRange'))
    expect(rk, '排行请求必须带 org_id（否则 ?org= 深链下排行仍是全租户）')
      .toContain('org_id: orgId.value || undefined')
    const api = stripComments(await read('api/usage.ts'))
    expect(api, 'getTopRankings 必须把 org_id 写进 query')
      .toContain("if (filters.org_id) qs.set('org_id', filters.org_id)")
    expect(api, 'getTopRankings 必须把 user_id 写进 query（后端已支持）')
      .toContain("if (filters.user_id) qs.set('user_id', filters.user_id)")
  })

  // ★ 12h 审计轮 B-11：失败路径保留**上一组过滤条件**的数字卡片 ⇒ 界面在说谎。
  //   图表保留旧数据是有意的（2026-11-23 决定），但「数字」必须清掉。
  it('⑥ 请求失败时清空数字卡片（不保留上一组过滤条件的数字）', async () => {
    const src = stripComments(await read('views/admin/UsageTrendExplorer.vue'))
    const series = src.slice(src.indexOf('async function loadSeries()'), src.indexOf('let rankingsToken'))
    const catchBlock = series.slice(series.indexOf('} catch (err) {'))
    expect(catchBlock, '失败路径必须清空 summary（否则卡片显示上一组过滤条件的数字）')
      .toContain('summary.value = null')
    // 成功路径也要清（缺省即空）⇒ 两处一致
    expect(series).toContain('summary.value = resp.summary ?? null')
  })
})
