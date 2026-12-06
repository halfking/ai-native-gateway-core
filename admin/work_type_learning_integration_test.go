package admin

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/kaixuan/llm-gateway-go/autoroute"
)

func TestWorkTypeLearningPostgres(t *testing.T) {
	testPool := setupTestDB(t)
	conf := testPool.Config()
	testPool.Close()
	// All fixture tables are temporary. Keep one connection so the real
	// handlers see the fixtures without writing persistent test data.
	conf.MaxConns = 1
	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
	defer cancel()
	pool, err := pgxpool.NewWithConfig(ctx, conf)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()

	_, err = pool.Exec(ctx, `
		CREATE TEMP TABLE work_type_config(
			key text PRIMARY KEY, label text NOT NULL, l1_task_type text NOT NULL,
			enabled boolean NOT NULL, prompt_keywords text[] NOT NULL DEFAULT '{}'
		);
		INSERT INTO work_type_config (key, label, l1_task_type, enabled, prompt_keywords) VALUES
			('code_review', '代码审查', 'code', true, ARRAY['审查','review','重构','bug']),
			('code_gen', '代码生成', 'code', true, ARRAY['代码','编程','实现','函数']),
			('inactive', '已停用', 'code', false, ARRAY['废弃']);
		CREATE TEMP TABLE system_settings(
			key varchar(255) PRIMARY KEY, value jsonb NOT NULL, is_public boolean,
			category text, updated_at timestamptz, updated_by text
		);
		CREATE TEMP TABLE work_type_model_route(
			work_type_key text NOT NULL, canonical_name text NOT NULL, weight numeric,
			min_score numeric, task_quality_score numeric, tier text, enabled boolean NOT NULL
		);
		INSERT INTO work_type_model_route
		VALUES ('code_review', 'curated', 1, 0, 0, 'primary', true),
		       ('code_review', 'acc-fallback', 1, 0, 0, 'fallback', true),
		       ('code_review', 'excluded', 1, 0, 0, 'secondary', false);
		CREATE TEMP TABLE models_canonical(
			id bigint PRIMARY KEY, canonical_name text NOT NULL, status text
		);
		INSERT INTO models_canonical VALUES (1,'learned','active'), (2,'repeated','active'),
			(3,'below-rate','active'), (4,'disabled','disabled'), (5,'unavailable','active'),
			(6,'mismatch','active'), (7,'other','active'), (8,'excluded','active'),
			(9,'curated','active'), (10,'acc-fallback','active'), (11,'latest-failure','active');
		CREATE TEMP TABLE v_routable_credential_models (canonical_id bigint, is_routable boolean);
		INSERT INTO v_routable_credential_models SELECT id, id <> 5 FROM models_canonical;
		CREATE TEMP TABLE samples (
			work_type text NOT NULL, tenant_id text NOT NULL, gw_session_id text NOT NULL,
			request_id text NOT NULL, ts timestamptz NOT NULL DEFAULT NOW(),
			canonical_id bigint, client_model text, api_key_id bigint DEFAULT 41,
			credential_id bigint DEFAULT 5, upstream_status_code int DEFAULT 200,
			success boolean NOT NULL DEFAULT true, is_auto_request boolean,
			request_status text DEFAULT 'success',
			client_timeout boolean, stream_interrupted boolean, error_kind text,
			origin_stage text, task_type text, origin_actor text, request_type text,
			quality_flags text[]
		);
		CREATE TEMP VIEW request_logs_with_current_month AS SELECT * FROM samples;
		INSERT INTO samples (work_type, tenant_id, gw_session_id, request_id, canonical_id, client_model, success, request_status)
		SELECT 'code_review', 'default', CASE WHEN id=2 THEN 'gw-constant' ELSE 'gw-' || n END,
			'request-' || id || '-' || n,
			CASE WHEN id=6 THEN 1 ELSE id END,
			canonical_name, CASE WHEN id=1 THEN n>1 WHEN id=3 THEN n<=2 ELSE true END,
			CASE WHEN (id=1 AND n=1) OR (id=3 AND n>2) THEN 'failure' ELSE 'success' END
		FROM models_canonical CROSS JOIN generate_series(1,6) AS n WHERE id <> 7;
		INSERT INTO samples (work_type, tenant_id, gw_session_id, request_id, canonical_id, client_model, is_auto_request, origin_actor)
		SELECT 'code_review', 'default', 'auto-' || n, 'auto-' || n, 7, 'other', true, NULL FROM generate_series(1,6) AS n
		UNION ALL
		SELECT 'code_review', 'default', 'shadow-' || n, 'shadow-' || n, 7, 'other', false, 'goal-audit' FROM generate_series(1,6) AS n
		UNION ALL
		SELECT 'code_gen', 'default', 'sibling-' || n, 'sibling-' || n, 7, 'other', false, NULL FROM generate_series(1,6) AS n;
		INSERT INTO samples (work_type, tenant_id, gw_session_id, request_id, canonical_id, client_model, ts, origin_stage)
		SELECT 'code_review', 'default', 'stale-' || n, 'stale-' || n, 7, 'other', NOW() - INTERVAL '40 days', NULL
		FROM generate_series(1,6) AS n;
		INSERT INTO samples (work_type, tenant_id, gw_session_id, request_id, canonical_id, client_model, error_kind)
		SELECT 'code_review', 'default', 'mock-' || n, 'mock-' || n, 7, 'other', 'auto-only_mock'
		FROM generate_series(1,6) AS n;
		INSERT INTO samples (work_type, tenant_id, gw_session_id, request_id, canonical_id, client_model, origin_actor, quality_flags)
		SELECT 'code_review', 'default', 'flag-probe-' || n, 'flag-probe-' || n, 7, 'other', NULL, ARRAY['probe']
		FROM generate_series(1,6) AS n
		UNION ALL
		SELECT 'code_review', 'default', 'actor-probe-' || n, 'actor-probe-' || n, 7, 'other', 'self-check-worker', NULL
		FROM generate_series(1,6) AS n;
		INSERT INTO samples (work_type, tenant_id, gw_session_id, request_id, canonical_id, client_model, ts, stream_interrupted)
		SELECT 'code_review', 'default', 'gw-' || n, 'latest-failure-' || n, 11, 'latest-failure',
		       NOW() - INTERVAL '1 second', true
		FROM generate_series(1,3) AS n;
		UPDATE samples SET ts = NOW() - INTERVAL '2 seconds' WHERE request_id LIKE 'request-11-%';
		UPDATE samples SET request_status = 'rate_limited', upstream_status_code = 429
		WHERE request_id = 'request-1-1';
		INSERT INTO samples (work_type, tenant_id, gw_session_id, request_id, canonical_id, client_model,
			success, request_status, upstream_status_code)
		VALUES ('code_review', 'default', 'gateway-rate-cap', 'gateway-rate-cap', 1, 'learned', false, 'rate_limited', NULL),
		       ('code_review', 'default', 'gateway-throttle', 'gateway-throttle', 1, 'learned', false, 'rate_limited', 200);
	`)
	if err != nil {
		t.Fatalf("create fixture: %v", err)
	}

	handler := NewWorkTypeHandlers(pool)
	mux := http.NewServeMux()
	handler.RegisterWorkTypeRoutes(mux, func(fn http.HandlerFunc) http.HandlerFunc { return fn })
	const endpoint = "/api/admin/work-types/code_review/route-learning"
	type candidate struct {
		CanonicalName      string  `json:"canonical_name"`
		SuccessfulSessions int     `json:"successful_sessions"`
		TotalSessions      int     `json:"total_sessions"`
		SuccessRate        float64 `json:"success_rate"`
	}
	type payload struct {
		Enabled        bool        `json:"enabled"`
		MinSessions    int         `json:"min_sessions"`
		MinSuccessRate float64     `json:"min_success_rate"`
		WindowDays     int         `json:"window_days"`
		Candidates     []candidate `json:"candidates"`
	}
	request := func(method, body string, status int) payload {
		t.Helper()
		r := httptest.NewRequest(method, endpoint, strings.NewReader(body))
		r = setTestTenantContext(r, "default")
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, r)
		if w.Code != status {
			t.Fatalf("%s status = %d, want %d. Response %s", method, w.Code, status, w.Body)
		}
		var out payload
		if status == http.StatusOK {
			if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
				t.Fatal(err)
			}
		}
		return out
	}

	preview := request(http.MethodGet, "", http.StatusOK)
	want := []candidate{{"learned", 5, 6, 5.0 / 6}}
	if preview.Enabled || preview.MinSessions != 5 || preview.MinSuccessRate != 0.8 ||
		preview.WindowDays != 30 || !reflect.DeepEqual(preview.Candidates, want) {
		t.Fatalf("preview = %+v, want a disabled learner with candidates %+v", preview, want)
	}
	request(http.MethodPut, `{}`, http.StatusBadRequest)
	if got := request(http.MethodPut, `{"enabled":true}`, http.StatusOK); !got.Enabled {
		t.Fatal("PUT did not enable learning")
	}

	store := autoroute.NewWorkTypeRouteStore(pool)
	if err := store.Reload(ctx); err != nil {
		t.Fatal(err)
	}
	decider := &autoroute.Decider{}
	decider.SetWorkTypeRouteStore(store)
	for _, test := range []struct{ prompt, expected string }{
		{"请审查这段代码", "code_review"},
		{"请做代码审查", "code_review"},
		{"请先进行代码生成，再审查这段代码", ""},
		{"请重构这一段", "code_review"},
		{"请废弃这一段", ""},
	} {
		if got := decider.MatchWorkType("", test.prompt); got != test.expected {
			t.Errorf("work type for %q = %q, want %q", test.prompt, got, test.expected)
		}
	}
	if err := store.ReloadLearning(ctx); err != nil {
		t.Fatal(err)
	}
	scored := []autoroute.ScoredCandidate{
		{Candidate: autoroute.Candidate{CanonicalName: "excluded"}},
		{Candidate: autoroute.Candidate{CanonicalName: "learned"}},
		{Candidate: autoroute.Candidate{CanonicalName: "acc-fallback"}},
		{Candidate: autoroute.Candidate{CanonicalName: "curated"}},
	}
	if got := store.TierFailoverModelsWithWorkType(scored, "code", "code_review"); !reflect.DeepEqual(got, []string{"curated", "acc-fallback", "learned"}) {
		t.Fatalf("exact-key fallback order = %v", got)
	}
	if got := store.TierFailoverModelsWithWorkType(scored, "code", "code_gen"); !reflect.DeepEqual(got, []string{"curated", "acc-fallback"}) {
		t.Fatalf("same-L1 sibling unexpectedly received learned routes: %v", got)
	}
	if got := store.ApplyTierPolicyWithWorkType(scored[:2], "code", "code_review", nil); len(got) != 1 ||
		got[0].Candidate.CanonicalName != "learned" {
		t.Fatalf("learned route did not take over after configured tiers were unavailable: %+v", got)
	}

	// A newly configured exclusion wins immediately when the normal route
	// store reloads, even while the learning evidence is still cached.
	if _, err := pool.Exec(ctx, `
		INSERT INTO work_type_model_route VALUES ('code_review', 'learned', 1, 0, 0, 'fallback', false)
	`); err != nil {
		t.Fatal(err)
	}
	if err := store.Reload(ctx); err != nil {
		t.Fatal(err)
	}
	if got := store.TierFailoverModelsWithWorkType(scored, "code", "code_review"); !reflect.DeepEqual(got, []string{"curated", "acc-fallback"}) {
		t.Fatalf("newly disabled route still appears in the learned fallback: %v", got)
	}

	if _, err := pool.Exec(ctx, `
		DELETE FROM work_type_model_route WHERE work_type_key = 'code_review' AND canonical_name = 'learned'
	`); err != nil {
		t.Fatal(err)
	}
	if err := store.Reload(ctx); err != nil {
		t.Fatal(err)
	}
	if got := store.TierFailoverModelsWithWorkType(scored, "code", "code_review"); !reflect.DeepEqual(got, []string{"curated", "acc-fallback", "learned"}) {
		t.Fatalf("learned route did not recover eligibility before opt-out: %v", got)
	}

	request(http.MethodPut, `{"enabled":false}`, http.StatusOK)
	if err := store.ReloadLearning(ctx); err != nil {
		t.Fatal(err)
	}
	if got := store.TierFailoverModelsWithWorkType(scored, "code", "code_review"); !reflect.DeepEqual(got, []string{"curated", "acc-fallback"}) {
		t.Fatalf("fallback order after disabling learning = %v", got)
	}

	extendedKey := strings.Repeat("long_key_", 29)
	if _, err := pool.Exec(ctx, `INSERT INTO work_type_config (key, label, l1_task_type, enabled) VALUES ($1, 'Extended work type', 'code', true)`, extendedKey); err != nil {
		t.Fatal(err)
	}
	if err := autoroute.SetWorkTypeLearningEnabled(ctx, pool, extendedKey, true, "fixture"); err != nil {
		t.Fatal(err)
	}
	longPreview, err := autoroute.PreviewWorkTypeLearning(ctx, pool, extendedKey)
	if err != nil || !longPreview.Enabled {
		t.Fatalf("long work type key did not retain its opt-in: %+v, err=%v", longPreview, err)
	}
	if preview := request(http.MethodGet, "", http.StatusOK); preview.Enabled {
		t.Fatal("writing a sibling opt-in changed the disabled work type")
	}
}

func TestWorkTypeRoutesSerializeWithParentRowPostgres(t *testing.T) {
	control := setupTestDB(t)
	defer control.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	schema := fmt.Sprintf("work_type_route_lock_%d", time.Now().UnixNano())
	if _, err := control.Exec(ctx, "CREATE SCHEMA "+schema); err != nil {
		t.Fatal(err)
	}
	defer func() {
		if _, err := control.Exec(context.Background(), "DROP SCHEMA "+schema+" CASCADE"); err != nil {
			t.Error(err)
		}
	}()
	conf := control.Config()
	conf.MaxConns = 2
	conf.ConnConfig.RuntimeParams["search_path"] = schema
	conf.ConnConfig.RuntimeParams["application_name"] = schema
	pool, err := pgxpool.NewWithConfig(ctx, conf)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()

	if _, err := pool.Exec(ctx, `
		CREATE TABLE work_type_config (key text PRIMARY KEY);
		INSERT INTO work_type_config VALUES ('code_review');
		CREATE TABLE work_type_model_route (
			id bigserial PRIMARY KEY, work_type_key text NOT NULL, canonical_name text NOT NULL,
			weight numeric, min_score numeric, enabled boolean, tier text, task_quality_score numeric
		)
	`); err != nil {
		t.Fatal(err)
	}

	sync, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	// Simulate an ACC sync updating the parent before updating its routes.
	defer sync.Rollback(context.Background()) //nolint:errcheck
	var key string
	if err := sync.QueryRow(ctx, "SELECT key FROM work_type_config WHERE key = 'code_review' FOR UPDATE").Scan(&key); err != nil {
		t.Fatal(err)
	}
	done := make(chan *httptest.ResponseRecorder, 1)
	go func() {
		r := httptest.NewRequest(http.MethodPut, "/api/admin/work-types/code_review/routes", strings.NewReader("[]"))
		w := httptest.NewRecorder()
		NewWorkTypeHandlers(pool).handleSub(w, r)
		done <- w
	}()

	ticker := time.NewTicker(10 * time.Millisecond)
	defer ticker.Stop()
	waitForLock := time.NewTimer(4 * time.Second)
	defer waitForLock.Stop()
	waiting := false
	for !waiting {
		select {
		case r := <-done:
			t.Fatalf("manual replacement completed with %d while the work-type parent was locked", r.Code)
		case <-waitForLock.C:
			t.Fatal("manual replacement never waited for the work-type parent lock")
		case <-ticker.C:
			if err := control.QueryRow(ctx, `
				SELECT EXISTS (
					SELECT 1 FROM pg_stat_activity
					WHERE application_name = $1 AND wait_event_type = 'Lock'
				)
			`, schema).Scan(&waiting); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := sync.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	select {
	case r := <-done:
		if r.Code != http.StatusOK {
			t.Fatalf("manual replacement after lock release: status %d %s", r.Code, r.Body)
		}
	case <-ctx.Done():
		t.Fatal("manual replacement did not complete after releasing the work-type parent lock")
	}
}
