package omnifree

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"time"
)

// RunCatalogSync refreshes configured offers on startup and every five minutes.
func RunCatalogSync(ctx context.Context, db *sql.DB) {
	if disabled() {
		return
	}
	ticker := time.NewTicker(5 * time.Minute)
	defer ticker.Stop()
	for {
		run, cancel := context.WithTimeout(ctx, time.Minute)
		n, err := SyncConfiguredFreeModels(run, db)
		cancel()
		if err != nil && ctx.Err() == nil {
			slog.Warn("omnifree catalog sync failed", "error", err)
		}
		if n > 0 {
			slog.Info("omnifree catalog synced", "changed", n)
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

// SyncConfiguredFreeModels reconciles each tenant under its own RLS context.
// Only explicit free billing is authoritative. Missing prices often mean unpriced.
func SyncConfiguredFreeModels(ctx context.Context, db *sql.DB) (int64, error) {
	rows, err := db.QueryContext(ctx, "SELECT code FROM tenants WHERE status='active' ORDER BY code")
	if err != nil {
		return 0, err
	}
	defer rows.Close()
	var tenants []string
	for rows.Next() {
		var tenant string
		if err := rows.Scan(&tenant); err != nil {
			return 0, err
		}
		tenants = append(tenants, tenant)
	}
	if err := rows.Err(); err != nil {
		return 0, err
	}
	var count int64
	var failures error
	for _, tenant := range tenants {
		n, err := syncTenant(ctx, db, tenant)
		if err != nil {
			failures = errors.Join(failures, fmt.Errorf("tenant %q: %w", tenant, err))
		}
		count += n
		if ctx.Err() != nil {
			break
		}
	}
	return count, failures
}

func syncTenant(ctx context.Context, db *sql.DB, tenant string) (int64, error) {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	if _, err = tx.ExecContext(ctx, "SELECT set_config('app.current_tenant', $1, true)", tenant); err != nil {
		return 0, err
	}
	var n int64
	if err = tx.QueryRowContext(ctx, syncSQL, tenant, string(catalogJSON)).Scan(&n); err != nil {
		return 0, err
	}
	if err = tx.Commit(); err != nil {
		return 0, err
	}
	return n, nil
}

// Never change a manual/discovery row or revive an operator-disabled entry.
// Missing quota metadata is not a daily budget. Unknown terms remain excluded
// by the default auto/free template until reviewed. Treat unknown training as
// trainable for privacy filters while exposing null to the management UI.
const configuredOffers = `
WITH official(alias, endpoint, seed_code) AS (VALUES
 ('groq-free','https://api.groq.com/openai/v1','groq'),
 ('sambanova-free','https://api.sambanova.ai/v1','sambanova'),
 ('mistral-free','https://api.mistral.ai/v1','mistral'),
 ('pollinations-free','https://text.pollinations.ai/openai','pollinations'),
 ('huggingface-free','https://router.huggingface.co/v1','huggingface'),
 ('cloudflare-ai-free','https://api.cloudflare.com/client/v4/accounts','cloudflare-ai')
), configured AS (
 SELECT coalesce(nullif(trim(p.catalog_code),''),p.code) AS provider_code, mo.raw_model_name AS model_id,
 min(c.id) AS credential_id,
 (array_agg(coalesce(nullif(trim(mo.outbound_model_name),''),mo.raw_model_name) ORDER BY c.id))[1] AS outbound,
 coalesce(max(a.seed_code),nullif(trim(p.catalog_code),'')) AS seed_code
 FROM providers p
 LEFT JOIN official a ON a.alias=p.catalog_code
 JOIN credentials c ON c.provider_id=p.id AND c.tenant_id=p.tenant_id
 JOIN model_offers mo ON mo.credential_id=c.id
 WHERE p.tenant_id=$1 AND p.enabled AND NOT coalesce(p.manual_disabled,false)
 AND p.deleted_at IS NULL AND p.base_url<>'' AND p.protocol<>'' AND coalesce(nullif(trim(p.catalog_code),''),p.code)<>''
 AND coalesce(c.status,'active')='active' AND coalesce(c.lifecycle_status,'active')='active'
 AND NOT coalesce(c.manual_disabled,false) AND (c.expires_at IS NULL OR c.expires_at>now())
 AND coalesce(c.quota_state,'ok') NOT IN ('permanently_exhausted','balance_exhausted','periodic_exhausted')
 AND mo.available AND trim(mo.raw_model_name)<>'' AND coalesce(mo.unavailable_reason,'') NOT LIKE 'manual%'
 AND mo.billing_mode='free'
 AND coalesce(mo.unit_price_in_per_1m,0)=0 AND coalesce(mo.unit_price_out_per_1m,0)=0
 GROUP BY p.catalog_code,p.code,mo.raw_model_name
 HAVING bool_and(a.endpoint IS NULL OR rtrim(p.base_url,'/')=a.endpoint)
), offers AS (
 SELECT provider_code,model_id,min(credential_id) AS credential_id,
 (array_agg(outbound ORDER BY credential_id))[1] AS outbound,
 CASE WHEN count(seed_code)=count(*) THEN min(seed_code) END AS seed_code
 FROM configured GROUP BY provider_code,model_id
)`

const registeredFrom = ` FROM free_resource_catalog JOIN offers USING(provider_code,model_id)
 WHERE tenant_id=$1 AND enabled AND tos_verdict<>'avoid' AND free_type<>'discontinued'`

// RegisteredProbeSQL selects one matching free credential in the same snapshot
// as the catalog check. Never resolve the model through a fallback router.
const RegisteredProbeSQL = configuredOffers + `
 SELECT p.base_url,p.protocol,coalesce(p.kind,''),c.secret_ciphertext,r.outbound
 FROM (SELECT offers.credential_id,offers.outbound` + registeredFrom + ` AND provider_code=$2 AND model_id=$3) r
 JOIN credentials c ON c.id=r.credential_id AND c.tenant_id=$1
 JOIN providers p ON p.id=c.provider_id AND p.tenant_id=$1`

// RegisteredModelsSQL excludes seed-only rows with no matching free credential.
const RegisteredModelsSQL = configuredOffers + `
SELECT provider_code, model_id,
 CASE WHEN constraints_json->>'quota'='unknown' THEN 'unknown' ELSE free_type END,
 tos_verdict, CASE WHEN constraints_json->>'training'='unknown' THEN NULL ELSE trains_on_prompts END, enabled
` + registeredFrom + `
 ORDER BY provider_code,model_id`

const syncSQL = configuredOffers + `, eligible AS (
 SELECT o.*,s.display_name,s.free_type,s.tos_verdict,s.trains_on_prompts,s.daily_tokens,
 s.monthly_tokens,s.credit_tokens,s.pool_key,s.constraints_json,s.tos_notes
 FROM offers o LEFT JOIN jsonb_to_recordset($2::jsonb) AS s(
 provider_code text,model_id text,display_name text,free_type text,tos_verdict text,
 trains_on_prompts bool,daily_tokens bigint,monthly_tokens bigint,credit_tokens bigint,
 pool_key text,constraints_json jsonb,tos_notes text,enabled bool) ON s.provider_code=o.seed_code AND s.model_id=o.model_id
 WHERE s.enabled IS DISTINCT FROM false AND s.tos_verdict IS DISTINCT FROM 'avoid'
 AND s.free_type IS DISTINCT FROM 'discontinued'
), retired AS (
 UPDATE free_resource_catalog f SET enabled=false,disabled_at=now(),
 disabled_reason='configured-offer-unavailable',last_synced_at=now()
 WHERE f.tenant_id=$1 AND f.source_type='configured-offer' AND f.enabled
 AND NOT EXISTS(SELECT FROM eligible e WHERE e.provider_code=f.provider_code AND e.model_id=f.model_id)
 RETURNING 1
), added AS (
 INSERT INTO free_resource_catalog AS f(tenant_id,provider_code,model_id,display_name,
 free_type,tos_verdict,trains_on_prompts,daily_tokens,monthly_tokens,credit_tokens,
 pool_key,constraints_json,tos_notes,source_type,discovery_method,last_synced_at)
 SELECT $1,provider_code,model_id,coalesce(display_name,model_id),
 coalesce(free_type,'recurring-uncapped'),coalesce(tos_verdict,'unknown'),coalesce(trains_on_prompts,true),
 coalesce(daily_tokens,0),coalesce(monthly_tokens,0),coalesce(credit_tokens,0),
 pool_key,CASE WHEN free_type IS NULL THEN '{"quota":"unknown","training":"unknown"}'::jsonb
 ELSE coalesce(constraints_json,'{}'::jsonb) END,tos_notes,
 'configured-offer','auto-scan',now() FROM eligible
 ON CONFLICT(provider_code,model_id,tenant_id) DO UPDATE
 SET enabled=true,disabled_reason=NULL,disabled_at=NULL,last_synced_at=now()
 WHERE f.source_type='configured-offer' AND NOT f.enabled
 AND f.disabled_reason='configured-offer-unavailable' AND f.tos_verdict<>'avoid' AND f.free_type<>'discontinued'
 RETURNING 1
)
SELECT (SELECT count(*) FROM retired)+(SELECT count(*) FROM added)`
