package routeeconomics

import "fmt"

const noAttemptEvidenceSQL = `
attempt_amounts AS (
	SELECT NULL::text AS tenant_id, NULL::text AS request_id, NULL::numeric AS usd, NULL::bigint AS tokens, NULL::text AS source WHERE FALSE
), observations AS (
	SELECT resolved_recent.*, TRUE AS terminal, NULL::numeric AS attempt_usd, NULL::text AS attempt_source FROM resolved_recent
),`

// Pair by tenant and request, then group by the actual supplier route. A
// failed failover leg contributes to its own route even when the gateway
// eventually succeeded elsewhere. Without a complete route-level sum the
// request retains its lower-confidence log/plan estimate.
var attemptEvidenceSQL = `
request_keys AS (
	SELECT DISTINCT ON (tenant_id, request_id) tenant_id, request_id, ts, canonical_id
	FROM recent ORDER BY tenant_id, request_id, ts DESC
), attempt_amounts AS MATERIALIZED (
	SELECT k.tenant_id, k.request_id, k.ts, COALESCE(binding.canonical_id, k.canonical_id) AS canonical_id,
	       a.provider_id::int, a.credential_id::int, COALESCE(binding.model, a.model) AS model, a.outcome,
	       a.finished_at, a.sent_at,
	       CASE WHEN a.input_tokens IS NOT NULL AND a.output_tokens IS NOT NULL
	         THEN a.input_tokens + a.output_tokens +
	           CASE WHEN lower(a.rate_snapshot->>'protocol') = 'anthropic-messages'
	             THEN COALESCE(a.cache_read_tokens, 0) + COALESCE(a.cache_write_tokens, 0)
	             ELSE 0 END END AS tokens,
	       COALESCE(p.reported_usd, p.contract_usd, p.reference_usd) AS usd,
	       CASE WHEN p.reported_usd IS NOT NULL THEN 'supplier_reported'
	         WHEN p.contract_usd IS NOT NULL THEN 'supplier_contract'
	         WHEN p.reference_usd IS NOT NULL THEN 'supplier_reference_estimate' END AS source
	FROM request_keys k
	JOIN provider_call_attempts a ON a.tenant_id = k.tenant_id AND a.request_id = k.request_id
	  AND a.delivery = 'sent'
` + fmt.Sprintf(bindingModelLookup, "a.provider_id", "a.credential_id", "a.model", "k.canonical_id") + `
	CROSS JOIN LATERAL (
		SELECT
		  CASE WHEN a.reported_semantics = 'openrouter_usage_cost_usd'
		        AND a.reported_amount >= 0 AND a.reported_amount < 'Infinity'::numeric
		    THEN a.reported_amount / NULLIF(($3::jsonb->>upper(a.reported_currency))::numeric, 0) END AS reported_usd,
		  CASE WHEN a.rate_snapshot #>> '{supplier_contract,rate_id}' IS NOT NULL
		        AND a.estimated_amount >= 0 AND a.estimated_amount < 'Infinity'::numeric
		    THEN a.estimated_amount / NULLIF(($3::jsonb->>upper(a.estimated_currency))::numeric, 0) END AS contract_usd,
		  CASE WHEN a.rate_snapshot->>'routing_reference_estimated' = 'true'
		        AND a.estimated_amount >= 0 AND a.estimated_amount < 'Infinity'::numeric
		    THEN a.estimated_amount / NULLIF(($3::jsonb->>upper(a.estimated_currency))::numeric, 0) END AS reference_usd
	) p
), attempt_routes AS (
	SELECT tenant_id, request_id, MAX(ts) AS ts, MAX(canonical_id) AS canonical_id,
	       provider_id, credential_id, model,
	       bool_or(outcome = 'success') FILTER (WHERE outcome IN ('success','failure')) AS success,
	       MAX(EXTRACT(EPOCH FROM finished_at - sent_at) * 1000)
	         FILTER (WHERE finished_at > sent_at AND outcome = 'success')::int AS latency_ms,
	       CASE WHEN COUNT(tokens) = COUNT(*) THEN SUM(tokens)::bigint END AS tokens,
	       CASE WHEN COUNT(usd) = COUNT(*) THEN SUM(usd) END AS usd,
	       CASE WHEN bool_or(source = 'supplier_reference_estimate') THEN 'supplier_reference_estimate'
	            WHEN bool_and(source = 'supplier_reported') THEN 'supplier_reported' ELSE 'supplier_contract' END AS source,
	       COUNT(*) AS attempts
	FROM attempt_amounts
	WHERE provider_id > 0 AND credential_id > 0 AND NULLIF(model, '') IS NOT NULL
	GROUP BY tenant_id, request_id, provider_id, credential_id, model
), observations AS (
	SELECT r.request_id, r.tenant_id, r.ts, r.provider_id, r.credential_id, r.observed_model, r.canonical_id,
	       r.success, COALESCE(a.latency_ms, r.latency_ms) AS latency_ms, r.logged_usd,
	       CASE WHEN a.usd IS NOT NULL THEN COALESCE(a.tokens, CASE WHEN a.attempts = 1 THEN r.tokens ELSE 0 END)
	            ELSE r.tokens END AS tokens,
	       r.measured_usage, r.model, r.resolved_canonical_id, TRUE AS terminal, a.usd AS attempt_usd, a.source AS attempt_source
	FROM resolved_recent r LEFT JOIN attempt_routes a USING (tenant_id, request_id, provider_id, credential_id, model)
	UNION ALL
	SELECT a.request_id, a.tenant_id, a.ts, a.provider_id, a.credential_id, a.model, a.canonical_id,
	       a.success, a.latency_ms, NULL, COALESCE(a.tokens, 0), FALSE, a.model, a.canonical_id, FALSE, a.usd, a.source
	FROM attempt_routes a
	WHERE a.success IS NOT NULL AND NOT EXISTS (
	  SELECT 1 FROM resolved_recent r
	  WHERE r.tenant_id = a.tenant_id AND r.request_id = a.request_id
	    AND r.provider_id = a.provider_id AND r.credential_id = a.credential_id AND r.model = a.model
	)
),`
