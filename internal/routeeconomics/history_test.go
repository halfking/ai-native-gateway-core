package routeeconomics

import (
	"context"
	"math"
	"os"
	"testing"
	"time"

	"github.com/kaixuan/llm-gateway-go/internal/testschema"
)

func TestHistoricalCostPostgres(t *testing.T) {
	t.Setenv("LLM_GATEWAY_CNY_TO_USD_FX", "7.2")
	pool, cleanup := testschema.NewWithSchema(t, os.Getenv("TEST_PG_URL"), `
		CREATE TABLE credentials(id bigint PRIMARY KEY, provider_id bigint NOT NULL);
		CREATE TABLE provider_models(id bigint PRIMARY KEY, raw_model_name text, outbound_model_name text, canonical_id bigint DEFAULT 11);
		CREATE TABLE credential_model_bindings(credential_id bigint, provider_model_id bigint, billing_mode text, plan_meta jsonb, currency text);
		CREATE TABLE models_canonical(id bigint PRIMARY KEY, canonical_name text);
		CREATE TABLE request_logs_with_current_month(
		  request_id text, tenant_id text, ts timestamptz, provider_id bigint, credential_id bigint, outbound_model text,
		  canonical_id bigint, request_status text, latency_ms int, cost_usd numeric, usage_source text,
		  prompt_tokens int, completion_tokens int, cache_read_tokens int, cache_write_tokens int,
		  egress_protocol text, quality_flags text[], task_type text, origin_actor text);
		INSERT INTO models_canonical VALUES (11, 'canonical'), (12, 'unused');
		INSERT INTO credentials VALUES (1, 100), (2, 200), (3, 300), (4, 400), (5, 500), (6, 600);
		INSERT INTO provider_models(id,raw_model_name,outbound_model_name) VALUES (1, 'internal-alias', 'upstream'), (2, 'upstream', NULL), (3, 'upstream', NULL);
		INSERT INTO credential_model_bindings VALUES
		  (1, 1, 'api', '{}', 'USD'),
		  (2, 2, 'token_plan', '{"monthly_cny":"72","included_tokens":5000000,"period_used_tokens":2000000}', 'CNY'),
		  (3, 2, 'free', '{}', 'USD'),
		  (4, 2, 'per_request', '{"request_price":"0.02"}', 'USD'),
		  (5, 2, 'code_plan', '{"period_fee":"50","period_currency":"USD","included_requests":1000}', 'USD'),
		  (6, 2, 'api', '{}', 'USD'), (6, 3, 'token_plan', '{"monthly_cny":"72"}', 'CNY');
	`)
	defer cleanup()
	ctx := context.Background()
	to := time.Now().UTC().Truncate(time.Second)
	from := to.Add(-3 * time.Hour)
	_, err := pool.Exec(ctx, `
		INSERT INTO request_logs_with_current_month
		SELECT v.id, 'tenant', $1::timestamptz + v.offset_sec * interval '1 second', NULL, v.cred, 'upstream', 11,
		       v.status, v.latency, v.amount, v.source, v.prompt, v.outtok, v.cache, 0, v.protocol, v.flags, NULL, NULL
		FROM (VALUES
		  ('a',0,1,'success',100,0.001,'llm',900,100,250,'openai-chat',NULL::text[]),
		  ('b',20,1,'success',300,0.009,'llm',1000,1000,1000,'anthropic-messages',NULL),
		  ('missing',30,1,'failure',900,0.002,'estimated',1000,0,0,'openai-chat',NULL),
		  ('plan',40,2,'success',100,9999,'llm',1000,1000,1000,'anthropic-messages',NULL),
		  ('free',50,3,'success',100,4,'llm',900,100,0,'openai-chat',NULL),
		  ('flat',55,4,'success',100,NULL,'llm',1000,0,0,'openai-chat',NULL),
		  ('request-plan',56,5,'success',100,NULL,'estimated',1000,0,0,'openai-chat',NULL),
		  ('conflict',57,6,'success',100,0.1,'llm',1000,0,0,'openai-chat',NULL),
		  ('probe',60,1,'success',99999,100,'llm',1,1,0,'openai-chat',ARRAY['probe']),
		  ('expired',-1,1,'success',99999,100,'llm',1,1,0,'openai-chat',NULL),
		  ('end',10800,1,'success',99999,100,'llm',1,1,0,'openai-chat',NULL)
		) v(id,offset_sec,cred,status,latency,amount,source,prompt,outtok,cache,protocol,flags)`, from)
	if err != nil {
		t.Fatal(err)
	}
	results, err := LoadStats(ctx, pool, from, to, true)
	if err != nil {
		t.Fatal(err)
	}
	if len(results) != 8 {
		t.Fatalf("got %d rows: %+v", len(results), results)
	}
	for _, result := range results {
		switch result.CredentialID {
		case 0:
			if result.Model == "unused" && (result.Requests != 0 || result.AverageUSDPerRequest != 0) {
				t.Fatalf("empty model: %+v", result)
			}
			if result.Model == "canonical" && (result.Requests != 8 || result.CostSamples != 6) {
				t.Fatalf("canonical: %+v", result)
			}
		case 1:
			if result.Requests != 3 || result.CostSamples != 2 || result.TokenCostSamples != 2 {
				t.Fatalf("API sample counts: %+v", result)
			}
			wantFloat(t, result.SuccessRate, 2.0/3)
			wantFloat(t, result.P95LatencyMS, 290)
			wantFloat(t, result.AverageUSDPerRequest, 0.005)
			wantFloat(t, result.P95USDPerRequest, 0.0086)
			wantFloat(t, result.AverageUSDPerMillion, 2.5)
			wantFloat(t, result.P95USDPerMillion, 2.9)
		case 2:
			wantFloat(t, result.AverageUSDPerRequest, 0.015)
			wantFloat(t, result.AverageUSDPerMillion, 5)
		case 3:
			if result.CostSamples != 1 || result.AverageUSDPerRequest != 0 {
				t.Fatalf("known zero: %+v", result)
			}
		case 4:
			wantFloat(t, result.AverageUSDPerRequest, 0.02)
		case 5:
			wantFloat(t, result.AverageUSDPerRequest, 0.05)
			if result.TokenCostSamples != 0 {
				t.Fatalf("estimated tokens: %+v", result)
			}
		case 6:
			if result.CostSamples != 0 || result.BillingMode != "unknown" {
				t.Fatalf("ambiguous binding: %+v", result)
			}
		}
	}
	cost, err := LoadRequest(ctx, pool, from, to, "plan")
	if err != nil || cost.Tokens != 3000 || cost.CostSource != "plan_observed_utilization" || !cost.TokenCostKnown {
		t.Fatalf("subscription request: %+v, %v", cost, err)
	}
	wantFloat(t, cost.USD, 0.015)
	wantFloat(t, cost.USDPerMillion, 5)
	usage, err := LoadPlanUsage(ctx, pool, from, to, 2)
	if err != nil || usage.SuccessfulCalls != 1 || usage.MeasuredRequests != 1 || usage.MeasuredTokens != 3000 {
		t.Fatalf("period usage: %+v, %v", usage, err)
	}
	unknown, err := LoadRequest(ctx, pool, from, to, "missing")
	if err != nil || unknown.USD != 0 || unknown.TokenCostKnown || unknown.CostSource != "unknown" {
		t.Fatalf("unknown request: %+v, %v", unknown, err)
	}
	_, err = pool.Exec(ctx, `
		CREATE TABLE provider_call_attempts(
		 attempt_id text PRIMARY KEY, tenant_id text, request_id text, delivery text,
		 provider_id bigint, credential_id bigint, model text, outcome text, finished_at timestamptz, sent_at timestamptz,
		 input_tokens bigint, output_tokens bigint, cache_read_tokens bigint, cache_write_tokens bigint,
		 rate_snapshot jsonb, reported_amount numeric, reported_semantics text, reported_currency text,
		 estimated_amount numeric, estimated_currency text);
		INSERT INTO credentials VALUES (7, 700);
		INSERT INTO credential_model_bindings VALUES (7, 2, 'per_token', '{}', 'USD');
		INSERT INTO provider_call_attempts VALUES
		 ('1','tenant','a','sent',100,1,'internal-alias','success',now(),now()-interval '1 second',
		   900,100,250,0,'{"protocol":"openai-chat"}',0.003,'openrouter_usage_cost_usd','USD',NULL,NULL),
		 ('2','tenant','a','sent',700,7,'upstream','failure',now(),now()-interval '2 seconds',
		   500,0,0,0,'{"supplier_contract":{"rate_id":"42"}}',NULL,NULL,NULL,0.002,'USD'),
		 ('3','other-tenant','a','sent',100,1,'internal-alias','success',now(),now()-interval '1 second',
		   900,100,250,0,'{}',50,'openrouter_usage_cost_usd','USD',NULL,NULL),
		 ('4','tenant','a','not_sent',100,1,'internal-alias','failure',now(),NULL,
		   NULL,NULL,NULL,NULL,'{}',NULL,NULL,NULL,NULL,NULL),
		 ('5','tenant','b','sent',100,1,'internal-alias','success',now(),now()-interval '1 second',
		   2000,1000,0,0,'{}',NULL,NULL,NULL,0.5,'USD');
	`)
	if err != nil {
		t.Fatal(err)
	}
	actual, err := LoadRequest(ctx, pool, from, to, "a")
	if err != nil || actual.CostScope != "recorded_supplier_attempts" || actual.RecordedAttempts != 2 ||
		actual.PricedAttempts != 2 || actual.Tokens != 1500 || actual.CostSource != "supplier_contract" {
		t.Fatalf("attempt-linked request: %+v, %v", actual, err)
	}
	wantFloat(t, actual.USD, 0.005)
	wantFloat(t, actual.USDPerMillion, 0.005*1e6/1500)
	partial, err := LoadRequest(ctx, pool, from, to, "b")
	if err != nil || partial.CostScope != "terminal_route" || partial.PricedAttempts != 0 {
		t.Fatalf("unverified legacy estimate: %+v, %v", partial, err)
	}
	wantFloat(t, partial.USD, 0.009)

	results, err = LoadStats(ctx, pool, from, to, true)
	if err != nil {
		t.Fatal(err)
	}
	foundFailover, foundAlias := false, false
	for _, result := range results {
		if result.CredentialID == 7 {
			foundFailover = result.Requests == 1 && result.SuccessRate == 0 && result.ContractCostSamples == 1
		}
		if result.CredentialID == 1 {
			foundAlias = result.Requests == 3 && result.ReportedCostSamples == 1 && result.Model == "upstream"
		}
	}
	if !foundAlias || !foundFailover {
		t.Fatalf("route evidence not attributed: %+v", results)
	}
	history := &History{}
	if err := history.Refresh(ctx, pool, DefaultWindow); err != nil {
		t.Fatal(err)
	}
	key := Key{ProviderID: 200, CredentialID: 2, Model: "upstream", BillingMode: "token_plan"}
	if recent := history.Latest(time.Now()); recent == nil || recent.Routes[key].CostSamples != 1 {
		t.Fatalf("no published plan stats: %+v", recent)
	}

	_, err = pool.Exec(ctx, `
		INSERT INTO credentials VALUES (8, 801), (9, 801), (10, 801);
		INSERT INTO models_canonical VALUES (13, 'minimax-m3.1-flash');
		INSERT INTO provider_models VALUES
		  (8, 'minimaxai/minimax-m3.1-flash', NULL, 13),
		  (9, 'other/minimax-m3.1-flash', NULL, 13),
		  (10, 'alternate/minimax-m3.1-flash', NULL, 12);
		INSERT INTO credential_model_bindings VALUES
		  (8, 8, 'free', '{}', 'USD'),
		  (9, 8, 'free', '{}', 'USD'), (9, 9, 'per_token', '{}', 'USD'),
		  (10, 10, 'free', '{}', 'USD');
		INSERT INTO request_logs_with_current_month(
		  request_id, tenant_id, ts, provider_id, credential_id, outbound_model, canonical_id, request_status,
		  latency_ms, usage_source, prompt_tokens, completion_tokens)
		SELECT id, 'tenant', now() - interval '20 minutes', 801, cred, 'minimax-m3.1-flash', canonical,
		  'success', 120, 'llm', 1000, 0
		FROM (VALUES ('alias-nvidia',8,13), ('alias-legacy',8,NULL), ('alias-ambiguous',9,13),
		  ('alias-legacy-ambiguous',9,NULL), ('alias-wrong-canonical',10,13)) v(id,cred,canonical);
		UPDATE provider_call_attempts
		   SET rate_snapshot = rate_snapshot || '{"routing_reference_estimated":true}'
		 WHERE attempt_id = '5';
	`)
	if err != nil {
		t.Fatal(err)
	}
	for _, request := range []string{"alias-nvidia", "alias-legacy"} {
		alias, err := LoadRequest(ctx, pool, from, to, request)
		if err != nil || alias.Model != "minimaxai/minimax-m3.1-flash" || alias.BillingMode != "free" ||
			alias.CostSource != "free" || !alias.TokenCostKnown {
			t.Fatalf("unique NVIDIA binding %s: %+v, %v", request, alias, err)
		}
	}
	for _, request := range []string{"alias-ambiguous", "alias-legacy-ambiguous", "alias-wrong-canonical"} {
		cost, err := LoadRequest(ctx, pool, from, to, request)
		if err != nil || cost.CostSource != "unknown" || cost.BillingMode != "unknown" {
			t.Fatalf("unsafe alias match %s: %+v, %v", request, cost, err)
		}
	}
	aliasStats, err := LoadStats(ctx, pool, from, to, true)
	if err != nil {
		t.Fatal(err)
	}
	for _, row := range aliasStats {
		if row.CredentialID == 0 && row.Model == "minimaxai/minimax-m3.1-flash" {
			t.Fatalf("legacy alias split the canonical totals: %+v", row)
		}
	}
	ref, err := LoadRequest(ctx, pool, from, to, "b")
	if err != nil || ref.CostSource != "supplier_reference_estimate" || ref.PricedAttempts != 1 || ref.USD != 0.5 {
		t.Fatalf("retained routed estimate: %+v, %v", ref, err)
	}

}

func wantFloat(t *testing.T, got, want float64) {
	t.Helper()
	if math.Abs(got-want) > 1e-8 {
		t.Errorf("got %g, want %g", got, want)
	}
}

func TestRoutingHistoryExpires(t *testing.T) {
	history := &History{}
	now := time.Now()
	if history.Latest(now) != nil {
		t.Fatal("empty history should fall back")
	}
	snapshot := &Snapshot{From: now.Add(-DefaultWindow), To: now}
	history.current.Store(snapshot)
	if history.Latest(now.Add(RefreshInterval)) != snapshot {
		t.Fatal("latest successful refresh should survive one missed tick")
	}
	if history.Latest(now.Add(2*RefreshInterval+time.Second)) != nil {
		t.Fatal("stale snapshot should fall back")
	}
}
