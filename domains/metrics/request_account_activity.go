package metrics

import (
	"context"
	"encoding/json"
	"errors"
	"time"
)

type ProjectedAccountActivity struct {
	Ready        bool
	UpdatedAt    *time.Time
	PendingSince *time.Time
	Payload      json.RawMessage
}

const accountActivityMeasures = `
	count(*) AS requests,
	coalesce(sum(total_tokens),0) AS tokens,
	coalesce(sum(credits_charged),0) AS credits,
	coalesce(sum(cost_amount) FILTER (WHERE cost_currency='USD'),0) AS cost_usd,
	count(*) FILTER (WHERE cost_amount <> 0 AND cost_currency IS DISTINCT FROM 'USD') AS cost_rows_outside_usd`

const accountUsageReadSQL = `
WITH projection AS (` + boardProjectionState + `)
SELECT backfill_complete, updated_at, pending_since,
	CASE WHEN backfill_complete THEN (
		SELECT coalesce(jsonb_agg(to_jsonb(accounts) ORDER BY requests DESC, tenant_id, username),'[]'::jsonb)
		FROM (
			SELECT m.tenant_id, m.owner_user AS username, count(*) AS requests,
				coalesce(sum(m.total_tokens),0) AS tokens, coalesce(sum(m.credits_charged),0) AS credits,
				max(m.occurred_at) AS last_active_at
			FROM public.request_metrics_projection m
			WHERE m.source_fact_id IS NOT NULL AND m.occurred_at >= $1 AND m.occurred_at < $2
			  AND ($3 = '' OR m.tenant_id=$3) AND ($4::boolean OR m.traffic_class='business')
			  AND EXISTS (SELECT 1 FROM public.users u WHERE u.tenant_id=m.tenant_id AND u.username=m.owner_user)
			GROUP BY m.tenant_id, m.owner_user
		) accounts
	) ELSE '[]'::jsonb END
FROM projection`

// ReadProjectedAccounts summarizes usage for registered users without merging identical names across tenants.
func ReadProjectedAccounts(ctx context.Context, db requestStatsDB, filter MetricsFilter) (ProjectedAccountActivity, error) {
	var result ProjectedAccountActivity
	err := db.QueryRow(ctx, accountUsageReadSQL, filter.StartTime, filter.EndTime, filter.TenantID, filter.IncludeProbes).
		Scan(&result.Ready, &result.UpdatedAt, &result.PendingSince, &result.Payload)
	return result, err
}

// accountActivityBucketLegs 是 buckets 的三条聚合腿。
//
// ★ 2026-12-19 慢查询根因修复轮（154 生产库实测）：
// 原实现用 `CROSS JOIN LATERAL (VALUES …)` 把每行摊成 3 行再 GROUP BY。
// 生产实测（tenant=default / 7 天窗口 / 528,123 行）：
//
//	Cross Join LATERAL → 1,584,285 行（3× 放大）→ HashAggregate 5.8s
//
// ⇒ 整条 accountActivityReadSQL 实测 8.59s，超过 usageAggregateTimeout(30s)
// 的余量（冷缓存下更慢）⇒ 端点 500。
//
// 改为三条独立 UNION ALL 腿：每腿只扫一次 bounded、各自 GROUP BY，
// **不再产生 3× 行放大** ⇒ 实测 buckets 5.8s → 3.0s，整条 8.59s → 3.17s。
//
// 口径等价性（逐项对齐原 CROSS JOIN LATERAL 形态）：
//
//   - models 腿：原 bucket_key=model、id=NULL ⇒ 此处 GROUP BY model、id=NULL。
//   - apps 腿：原 bucket_key 是「application_code 非空则取之、否则取
//     application_id 的文本形式、再否则取 __unknown__」这个 coalesce 表达式
//     ⇒ 此处按**同一表达式**分组（**不能用位置号 GROUP BY 2**：那会指向 id 列）。
//   - keys 腿：原 bucket_key=api_key_id 的文本形式；原 WHERE 里
//     「$4 非空 OR kind 不是 keys」这一项的语义是——**用户视角（$4 非空）保留
//     keys、租户视角（$4 为空）排除 keys**（$4 非空时整条件为真；为假时只保留
//     kind 不是 keys 的行）。⇒ 此处 WHERE 用 $4 非空来表达。
//     ★ 这个方向搞反过一次：首版写成 $4 为空 ⇒ 租户视角凭空多出 top_keys
//     （生产对拍实测：旧版 top_keys 为空、错误版本 13 条）⇒ 已按原 WHERE 改正。
//   - 原外层 max(d.name)：models/apps 的 name 与 bucket_key 同源（分组键即 name），
//     keys 的 name 是 prefix（同一 api_key_id 可能对应多个 prefix）⇒ 取 max，
//     与原 max(d.name) 一致。
//   - 原 WHERE d.bucket_key IS NOT NULL：models/apps 的 bucket_key 恒非空
//     （coalesce 兜底），keys 腿由 api_key_id IS NOT NULL 保证 ⇒ 等价。
//
// ⚠ 本段注释刻意不写 SQL 里的空串字面量（两个连续单引号）：gofmt 的
// doc comment 重写会把空串字面量规范化成右双引号字符，把注释内容改坏。
const accountActivityBucketLegs = `
	SELECT 'models' AS kind, NULL::bigint AS id, model AS name,
		count(*) AS requests,
		coalesce(sum(total_tokens),0) AS tokens,
		coalesce(sum(credits_charged),0) AS credits,
		coalesce(sum(cost_amount) FILTER (WHERE cost_currency='USD'),0) AS cost_usd,
		count(*) FILTER (WHERE cost_amount <> 0 AND cost_currency IS DISTINCT FROM 'USD') AS cost_rows_outside_usd
	FROM bounded GROUP BY model
	UNION ALL
	SELECT 'apps' AS kind, NULL::bigint AS id,
		coalesce(nullif(application_code,''), application_id::text, '__unknown__') AS name,
		count(*) AS requests,
		coalesce(sum(total_tokens),0) AS tokens,
		coalesce(sum(credits_charged),0) AS credits,
		coalesce(sum(cost_amount) FILTER (WHERE cost_currency='USD'),0) AS cost_usd,
		count(*) FILTER (WHERE cost_amount <> 0 AND cost_currency IS DISTINCT FROM 'USD') AS cost_rows_outside_usd
	FROM bounded
	GROUP BY coalesce(nullif(application_code,''), application_id::text, '__unknown__')
	UNION ALL
	SELECT 'keys' AS kind, api_key_id AS id, max(nullif(api_key_prefix,'')) AS name,
		count(*) AS requests,
		coalesce(sum(total_tokens),0) AS tokens,
		coalesce(sum(credits_charged),0) AS credits,
		coalesce(sum(cost_amount) FILTER (WHERE cost_currency='USD'),0) AS cost_usd,
		count(*) FILTER (WHERE cost_amount <> 0 AND cost_currency IS DISTINCT FROM 'USD') AS cost_rows_outside_usd
	FROM bounded WHERE api_key_id IS NOT NULL AND $4<>'' GROUP BY api_key_id`

const accountActivityReadSQL = `
WITH projection AS (` + boardProjectionState + `),
bounded AS MATERIALIZED (
	SELECT occurred_at, request_id, ` + requestModelKey + ` AS model, application_code, application_id,
		api_key_id, api_key_prefix, latency_ms, ttft_ms, total_tokens, credits_charged, status, cost_amount, cost_currency,
		prompt_tokens, completion_tokens, cached_tokens, cache_write_tokens
	FROM public.request_metrics_projection
	WHERE source_fact_id IS NOT NULL AND tenant_id=$3 AND ($4='' OR owner_user=$4) AND occurred_at >= $1 AND occurred_at < $2
	  AND ($6::boolean OR traffic_class='business') AND (SELECT backfill_complete FROM projection)
), kpi AS (
	SELECT ` + accountActivityMeasures + `,
		count(DISTINCT api_key_id) AS unique_keys, count(DISTINCT nullif(model,'__unknown__')) AS unique_models,
		count(DISTINCT application_id) AS unique_apps, coalesce(sum(prompt_tokens),0) AS input_tokens,
		coalesce(sum(completion_tokens),0) AS output_tokens, coalesce(sum(cached_tokens),0) AS cache_read_tokens,
		coalesce(sum(cache_write_tokens),0) AS cache_write_tokens, coalesce(avg(latency_ms),0) AS avg_latency_ms,
		count(*) FILTER (WHERE status <> 'success') AS errors,
		coalesce(count(*) FILTER (WHERE status <> 'success')::float8/nullif(count(*),0),0) AS error_rate,
		percentile_cont(0.95) WITHIN GROUP (ORDER BY latency_ms) FILTER (WHERE latency_ms>0)::bigint AS latency_p95_ms
	FROM bounded
), daily_counts AS (
	SELECT (occurred_at AT TIME ZONE $5)::date AS date, ` + accountActivityMeasures + `,
		count(*) FILTER (WHERE status='success') AS success,
		count(*) FILTER (WHERE status<>'success') AS errors
	FROM bounded GROUP BY 1
), daily AS (
	SELECT days.day::date AS date, coalesce(d.requests,0) AS requests, coalesce(d.tokens,0) AS tokens,
		coalesce(d.credits,0) AS credits, coalesce(d.cost_usd,0) AS cost_usd,
		coalesce(d.success,0) AS success, coalesce(d.errors,0) AS errors
	FROM generate_series(($1::timestamptz AT TIME ZONE $5)::date,
		(($2::timestamptz - interval '1 microsecond') AT TIME ZONE $5)::date, interval '1 day') AS days(day)
	LEFT JOIN daily_counts d ON d.date=days.day::date
), buckets AS (
` + accountActivityBucketLegs + `
), top_buckets AS (
	SELECT kind, jsonb_agg(to_jsonb(ranked) - 'kind' - 'rank' ORDER BY rank) AS rows
	FROM (
		SELECT kind, id, coalesce(name,id::text) AS name, requests, tokens, credits, cost_usd, cost_rows_outside_usd,
			row_number() OVER (PARTITION BY kind ORDER BY CASE WHEN $4='' THEN credits END DESC,
				CASE WHEN $4='' THEN cost_usd END DESC, requests DESC, name, id) AS rank FROM buckets
	) ranked WHERE rank<=CASE WHEN $4='' THEN 20 ELSE 5 END GROUP BY kind
), recent AS (
	SELECT request_id, occurred_at AS ts, model, ttft_ms AS first_chunk_ms, latency_ms AS total_ms, credits_charged AS credits, status
	FROM bounded WHERE $4<>'' ORDER BY occurred_at DESC, request_id LIMIT 10
)
SELECT backfill_complete, updated_at, pending_since,
	CASE WHEN backfill_complete THEN jsonb_build_object(
		'kpi', to_jsonb(kpi),
		'daily', coalesce((SELECT jsonb_agg(to_jsonb(daily) ORDER BY date) FROM daily),'[]'::jsonb),
		'top_models', coalesce((SELECT rows FROM top_buckets WHERE kind='models'),'[]'::jsonb),
		'top_apps', coalesce((SELECT rows FROM top_buckets WHERE kind='apps'),'[]'::jsonb),
		'top_keys', coalesce((SELECT rows FROM top_buckets WHERE kind='keys'),'[]'::jsonb),
		'recent_requests', coalesce((SELECT jsonb_agg(to_jsonb(recent) ORDER BY ts DESC, request_id) FROM recent),'[]'::jsonb),
		'cost_rows_outside_usd', kpi.cost_rows_outside_usd
	) ELSE '{}'::jsonb END
FROM projection CROSS JOIN kpi`

// ReadProjectedAccountActivity uses one bounded request snapshot for every account widget.
func ReadProjectedAccountActivity(ctx context.Context, db requestStatsDB, filter MetricsFilter, username, timezone string) (ProjectedAccountActivity, error) {
	if username == "" {
		return ProjectedAccountActivity{}, errors.New("account activity requires a username")
	}
	return readProjectedActivity(ctx, db, filter, username, timezone)
}

func ReadProjectedTenantActivity(ctx context.Context, db requestStatsDB, filter MetricsFilter, timezone string) (ProjectedAccountActivity, error) {
	return readProjectedActivity(ctx, db, filter, "", timezone)
}

func readProjectedActivity(ctx context.Context, db requestStatsDB, filter MetricsFilter, username, timezone string) (ProjectedAccountActivity, error) {
	var result ProjectedAccountActivity
	if filter.TenantID == "" {
		return result, errors.New("activity requires a tenant")
	}
	err := db.QueryRow(ctx, accountActivityReadSQL, filter.StartTime, filter.EndTime, filter.TenantID, username, timezone, filter.IncludeProbes).
		Scan(&result.Ready, &result.UpdatedAt, &result.PendingSince, &result.Payload)
	return result, err
}
