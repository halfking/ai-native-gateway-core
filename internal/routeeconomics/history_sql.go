package routeeconomics

import (
	"fmt"

	"github.com/kaixuan/llm-gateway-go/internal/probekind"
)

// Keep the logged model alongside the resolved binding used by routing.
const recentFactsSQL = `
WITH recent AS MATERIALIZED (
	SELECT r.request_id, r.tenant_id, r.ts, COALESCE(r.provider_id, c.provider_id)::int AS provider_id,
	       r.credential_id::int AS credential_id, r.outbound_model AS observed_model, r.canonical_id,
	       r.request_status = 'success' AS success, r.latency_ms, r.cost_usd AS logged_usd,
	       CASE WHEN r.usage_source IN ('llm', 'corrected')
	         THEN GREATEST(COALESCE(r.prompt_tokens, 0), 0)::bigint
	            + GREATEST(COALESCE(r.completion_tokens, 0), 0)::bigint
	            + CASE WHEN lower(r.egress_protocol) = 'anthropic-messages'
	               THEN GREATEST(COALESCE(r.cache_read_tokens, 0), 0)::bigint
	                  + GREATEST(COALESCE(r.cache_write_tokens, 0), 0)::bigint
	               ELSE 0 END
	         ELSE 0 END AS tokens,
	       r.usage_source = 'llm' AS measured_usage
	FROM request_logs_with_current_month r
	LEFT JOIN credentials c ON c.id = r.credential_id
	WHERE r.request_status IN ('success', 'failure', 'rate_limited')
	  AND r.ts >= $1 AND r.ts < $2
	  AND r.credential_id > 0 AND COALESCE(r.provider_id, c.provider_id) > 0
	  AND NULLIF(r.outbound_model, '') IS NOT NULL
	  AND NOT COALESCE('probe' = ANY(r.quality_flags), FALSE)
	  AND COALESCE(r.task_type, '') <> 'probe_triggered'
	  AND COALESCE(r.origin_actor, '') NOT IN (`

// Exact outbound and raw names take precedence. A stripped namespace is
// allowed within the same credential, supplier and canonical model. Older
// logs with no canonical ID must name the binding's canonical model exactly.
// Multiple matching outbound identities at the best tier keep the log key.
const bindingModelLookup = `
	LEFT JOIN LATERAL (
		SELECT CASE WHEN COUNT(DISTINCT names.model) = 1 THEN MIN(names.model) END AS model,
		       CASE WHEN COUNT(DISTINCT names.model) = 1 AND COUNT(DISTINCT pm.canonical_id) = 1
		         THEN MIN(pm.canonical_id) END AS canonical_id
		FROM credentials cred
		JOIN credential_model_bindings b ON b.credential_id = cred.id
		JOIN provider_models pm ON pm.id = b.provider_model_id
		LEFT JOIN models_canonical mc ON mc.id = pm.canonical_id
		CROSS JOIN LATERAL (VALUES (COALESCE(NULLIF(pm.outbound_model_name, ''), pm.raw_model_name))) names(model)
		CROSS JOIN LATERAL (VALUES (CASE
		  WHEN names.model = %[3]s THEN 0
		  WHEN pm.raw_model_name = %[3]s THEN 1
		  WHEN (pm.canonical_id = %[4]s
		        OR (%[4]s IS NULL AND lower(mc.canonical_name) = lower(%[3]s)))
		    AND lower(regexp_replace(names.model, '^.*/', '')) = lower(regexp_replace(%[3]s, '^.*/', ''))
		    THEN 2 END)) match(rank)
		WHERE cred.provider_id = %[1]s AND cred.id = %[2]s AND match.rank IS NOT NULL
		GROUP BY match.rank ORDER BY match.rank LIMIT 1
	) binding ON true
`

var resolvedRecentSQL = `
resolved_recent AS (
	SELECT r.*, COALESCE(binding.model, r.observed_model) AS model,
	       COALESCE(binding.canonical_id, r.canonical_id) AS resolved_canonical_id
	FROM recent r
` + fmt.Sprintf(bindingModelLookup, "r.provider_id", "r.credential_id", "r.observed_model", "r.canonical_id") + `),`

func costFactsSQL(requestFilter string, evidence bool) string {
	attempts := noAttemptEvidenceSQL
	if evidence {
		attempts = attemptEvidenceSQL
	}
	return recentFactsSQL + probekind.SQLActorList() + ") " + requestFilter + "\n), " +
		resolvedRecentSQL + attempts + `
keys AS (
	SELECT DISTINCT provider_id, credential_id, model FROM observations
), contracts AS (
	SELECT DISTINCT k.provider_id, k.credential_id, k.model,
	       lower(COALESCE(NULLIF(trim(b.billing_mode), ''), 'per_token')) AS mode,
	       CASE WHEN lower(b.billing_mode) IN ('token_plan', 'code_plan', 'agent_plan', 'monthly', 'per_request')
	         THEN b.plan_meta - ARRAY['note', 'modality', 'input_per_1m', 'output_per_1m'] ELSE '{}'::jsonb END AS meta,
	       CASE WHEN lower(b.billing_mode) = 'per_request' THEN b.currency END AS currency
	FROM keys k
	JOIN credentials c ON c.id = k.credential_id AND c.provider_id = k.provider_id
	JOIN credential_model_bindings b ON b.credential_id = k.credential_id
	JOIN provider_models p ON p.id = b.provider_model_id
	 AND COALESCE(NULLIF(p.outbound_model_name, ''), p.raw_model_name) = k.model
), contract AS (
	SELECT *, COUNT(*) OVER (PARTITION BY provider_id, credential_id, model) AS matches
	FROM contracts
), tariff AS (
	SELECT k.*, CASE WHEN b.matches = 1 THEN b.mode ELSE 'unknown' END AS billing_mode,
	       CASE WHEN COALESCE(b.meta->>'period_fee', b.meta->>'monthly_cny') ~ '^[0-9]{1,16}([.][0-9]{1,12})?$'
	            THEN COALESCE(b.meta->>'period_fee', b.meta->>'monthly_cny')::numeric END
	       / NULLIF(($3::jsonb->>upper(COALESCE(b.meta->>'period_currency',
	         CASE WHEN b.meta ? 'monthly_cny' AND NOT (b.meta ? 'period_fee') THEN 'CNY' END)))::numeric, 0) AS fee_usd,
	       COALESCE(
	         CASE WHEN b.meta->>'period_used_tokens' ~ '^[1-9][0-9]{0,17}$' THEN (b.meta->>'period_used_tokens')::numeric END,
	         CASE WHEN b.meta->>'included_tokens' ~ '^[1-9][0-9]{0,17}$' THEN (b.meta->>'included_tokens')::numeric END
	       ) AS plan_tokens,
	       COALESCE(
	         CASE WHEN b.meta->>'period_used_requests' ~ '^[1-9][0-9]{0,17}$' THEN (b.meta->>'period_used_requests')::numeric END,
	         CASE WHEN b.meta->>'included_requests' ~ '^[1-9][0-9]{0,17}$' THEN (b.meta->>'included_requests')::numeric END
	       ) AS plan_requests,
	       (b.meta->>'period_used_tokens' ~ '^[1-9][0-9]{0,17}$') AS has_used_tokens,
	       (b.meta->>'period_used_requests' ~ '^[1-9][0-9]{0,17}$') AS has_used_requests,
	       CASE WHEN b.meta->>'request_price' ~ '^[0-9]{1,16}([.][0-9]{1,12})?$'
	            THEN (b.meta->>'request_price')::numeric END
	       / NULLIF(($3::jsonb->>upper(COALESCE(b.meta->>'request_currency', b.currency, 'USD')))::numeric, 0) AS request_price_usd
	FROM keys k LEFT JOIN contract b USING (provider_id, credential_id, model)
	WHERE b.matches IS NULL OR b.matches = 1
	UNION ALL
	SELECT DISTINCT provider_id, credential_id, model, 'unknown', NULL::numeric, NULL::numeric, NULL::numeric, FALSE, FALSE, NULL::numeric
	FROM contract WHERE matches > 1
), valued AS (
	SELECT r.*, t.billing_mode,
	       CASE
	         WHEN r.attempt_usd IS NOT NULL THEN r.attempt_usd
	         WHEN t.billing_mode = 'free' AND (r.success OR r.tokens > 0) THEN 0
	         WHEN t.billing_mode IN ('token_plan', 'code_plan', 'agent_plan', 'monthly') THEN
	           CASE WHEN t.has_used_tokens AND r.tokens > 0 THEN t.fee_usd * r.tokens / t.plan_tokens
	                WHEN t.has_used_requests AND r.success THEN t.fee_usd / t.plan_requests
	                WHEN t.plan_tokens IS NOT NULL AND r.tokens > 0 THEN t.fee_usd * r.tokens / t.plan_tokens
	                WHEN t.plan_requests IS NOT NULL AND r.success THEN t.fee_usd / t.plan_requests END
	         WHEN t.billing_mode = 'per_request' AND t.request_price_usd IS NOT NULL AND r.success THEN t.request_price_usd
	         WHEN t.billing_mode IN ('per_token', 'token', 'api', 'pay_as_you_go', 'per_request')
	           AND r.measured_usage AND r.logged_usd >= 0 AND r.logged_usd < 'Infinity'::numeric THEN r.logged_usd
	       END AS usd,
	       CASE
	         WHEN r.attempt_usd IS NOT NULL THEN r.attempt_source
	         WHEN t.billing_mode = 'free' THEN 'free'
	         WHEN t.billing_mode IN ('token_plan', 'code_plan', 'agent_plan', 'monthly') THEN
	           CASE WHEN (t.has_used_tokens AND r.tokens > 0) OR (t.has_used_requests AND r.success)
	             THEN 'plan_observed_utilization' ELSE 'plan_included_allowance' END
	         WHEN t.billing_mode = 'per_request' AND t.request_price_usd IS NOT NULL AND r.success THEN 'request_tariff'
	         ELSE 'logged_api_estimate'
	       END AS source
	FROM observations r JOIN tariff t USING (provider_id, credential_id, model)
), costs AS (
	SELECT valued.*, CASE WHEN usd IS NULL THEN 'unknown' ELSE source END AS cost_source FROM valued
)
`
}

const metricsSQL = `
	COUNT(*), COALESCE(AVG(success::int), 0)::float8,
	COUNT(latency_ms) FILTER (WHERE success AND latency_ms > 0),
	COALESCE(percentile_cont(0.95) WITHIN GROUP (ORDER BY latency_ms)
	  FILTER (WHERE success AND latency_ms > 0), 0)::float8,
	COUNT(usd), COUNT(usd) FILTER (WHERE tokens > 0),
	COUNT(*) FILTER (WHERE cost_source = 'supplier_reported'),
	COUNT(*) FILTER (WHERE cost_source = 'supplier_contract'),
	COUNT(*) FILTER (WHERE cost_source = 'supplier_reference_estimate'),
	COALESCE(AVG(usd), 0)::float8,
	COALESCE(percentile_cont(0.95) WITHIN GROUP (ORDER BY usd), 0)::float8,
	COALESCE((SUM(usd) FILTER (WHERE tokens > 0)) * 1000000 /
	  NULLIF(SUM(tokens) FILTER (WHERE usd IS NOT NULL AND tokens > 0), 0), 0)::float8,
	COALESCE(percentile_cont(0.95) WITHIN GROUP (ORDER BY usd * 1000000 / NULLIF(tokens, 0)), 0)::float8
`

const routeStatsSelect = `
	SELECT provider_id, credential_id, model, billing_mode, ` + metricsSQL + `
	FROM costs GROUP BY provider_id, credential_id, model, billing_mode
`

const perRequestSQL = `
, request_attempt_totals AS (
	SELECT tenant_id, request_id, COUNT(*) AS attempts, COUNT(usd) AS priced, SUM(usd) AS recorded_usd,
	       CASE WHEN COUNT(tokens) = COUNT(*) THEN SUM(tokens)::bigint END AS tokens,
	       CASE WHEN bool_or(source = 'supplier_reference_estimate') THEN 'supplier_reference_estimate'
	            WHEN bool_and(source = 'supplier_reported') THEN 'supplier_reported' ELSE 'supplier_contract' END AS source
	FROM attempt_amounts GROUP BY tenant_id, request_id
), per_request AS (
	SELECT c.request_id, c.tenant_id, c.ts, c.provider_id, c.credential_id, c.model,
	       c.resolved_canonical_id AS canonical_id,
	       c.billing_mode, c.success, c.latency_ms,
	       CASE WHEN a.priced = a.attempts THEN COALESCE(a.tokens, CASE WHEN a.attempts = 1 THEN c.tokens ELSE 0 END)
	            ELSE c.tokens END AS tokens,
	       CASE WHEN a.priced = a.attempts THEN a.recorded_usd ELSE c.usd END AS usd,
	       CASE WHEN a.priced = a.attempts THEN a.source ELSE c.cost_source END AS cost_source,
	       CASE WHEN a.priced = a.attempts THEN 'recorded_supplier_attempts' ELSE 'terminal_route' END AS cost_scope,
	       COALESCE(a.attempts, 0) AS attempts, COALESCE(a.priced, 0) AS priced,
	       COALESCE(a.recorded_usd, 0) AS recorded_usd
	FROM costs c LEFT JOIN request_attempt_totals a USING (tenant_id, request_id)
	WHERE c.terminal
)
`

const modelStatsSelect = `
	UNION ALL
	SELECT 0, 0, COALESCE(mc.canonical_name, per_request.model), 'all', ` + metricsSQL + `
	FROM per_request LEFT JOIN models_canonical mc ON mc.id = per_request.canonical_id
	GROUP BY COALESCE(mc.canonical_name, per_request.model)
	UNION ALL
	SELECT 0, 0, mc.canonical_name, 'all', 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0
	FROM models_canonical mc WHERE NOT EXISTS (SELECT 1 FROM per_request WHERE canonical_id = mc.id
	  OR (canonical_id IS NULL AND model = mc.canonical_name))
	ORDER BY 1, 2, 3, 4
`
