package admin

import "github.com/kaixuan/llm-gateway-go/maas"

// ★ 2026-12-24 12h 修订审计 FIX-3（★ P0：usage_facts 未按终态去重 ⇒ 重复计数 ★）。
//
// ★ 为什么必须有这个 JOIN ★：
//
//	usage_facts 的唯一约束是 (event_id, revision, occurred_at)（537_usage_facts.sql:47）
//	⇒ **同一 event_id 出现新的 occurred_at（迟到终态）会插入第二行**——
//	domains/stats/event_writer.go:171-174 明写「a late final success can supersede
//	an earlier failure」。⇒ 不去重的读点会把请求数 / token / 积分**重复计数**，
//	且与同一次响应里来自 credit_ledger 的消耗额对不上（口径分叉）。
//
// ★ 仓内规范读点一律 JOIN stats_event_dedup（它是「终态那一行」的指针表）★：
//
//	domains/stats/daily_monthly_rollup.go:194
//	domains/stats/reconciliation.go:196 / 209 / 309
//
//	⇒ 本轮新增的读点（授权台账报表 / 用量统计 / 周期额度）同款对齐，
//	口径写在**一个常量**里 ⇒ 后续新增读点只需引用它，grep 可查。
const usageFactsDedupJoin = `
  JOIN stats_event_dedup d ON d.event_id = f.event_id AND d.occurred_at = f.occurred_at
    AND NOT EXISTS (SELECT 1 FROM usage_facts newer WHERE newer.event_id=f.event_id
                    AND newer.occurred_at=f.occurred_at AND newer.revision>f.revision)
`

// Projected ownership is historical. Key data is a fallback for owner names.
// Organization inference uses the original posting, never the current user.
const usageSubjectJoin = `
 LEFT JOIN request_metrics m ON m.tenant_id=f.tenant_id AND m.fact_request_id=f.request_id
   AND m.source_fact_id=f.fact_id AND m.occurred_at=f.occurred_at
` + maas.UsagePostingSQL + maas.UsageAccountSQL

// Never assign history to a new organization only because a member moved.
const usageOrg = maas.UsageOrgSQL
const usageOwner = maas.UsageOwnerSQL
