package streaming

import (
	"context"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/kaixuan/llm-gateway-go/domains/authentication"
	"github.com/kaixuan/llm-gateway-go/internal/modelpolicy"
)

func TestAutoRequestReselectSkipsForbiddenModels(t *testing.T) {
	dsn := os.Getenv("TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("TEST_DATABASE_URL is required for the model policy test")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	config, err := pgxpool.ParseConfig(dsn)
	if err != nil {
		t.Fatal(err)
	}
	config.MaxConns = 1
	config.ConnConfig.RuntimeParams["search_path"] = "pg_temp"
	pool, err := pgxpool.NewWithConfig(ctx, config)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	if _, err := pool.Exec(ctx, `
		CREATE TEMP TABLE tenant_model_policies_active (tenant_id text, canonical_name text, mode text);
		CREATE TEMP TABLE org_model_policies_active (org_id bigint, canonical_name text, mode text);
		CREATE TEMP TABLE user_model_policies_active (user_id bigint, canonical_name text, mode text);
		CREATE TEMP TABLE users (id bigint, org_id bigint, username text, enabled boolean, tenant_id text);
		CREATE TEMP TABLE organizations (id bigint, tenant_id text, code text, name text, description text, is_default boolean, enabled boolean, created_at timestamptz, updated_at timestamptz);
		CREATE TEMP TABLE applications (id bigint, enabled boolean, allowed_models_json jsonb);
		INSERT INTO tenant_model_policies_active VALUES ('review-tenant', 'tenant-denied', 'deny');
		INSERT INTO org_model_policies_active VALUES (4, 'org-denied', 'deny');
		INSERT INTO user_model_policies_active VALUES (5, 'user-denied', 'deny');
		INSERT INTO organizations(id,tenant_id,code,name,description,is_default,enabled,created_at,updated_at)
		VALUES (4, 'review-tenant', 'org-4', 'Org 4', '', true, true, now(), now()),
		    (7, 'other', 'org-7', 'Org 7', '', true, false, now(), now()),
		    (12, 'other', 'org-12', 'Org 12', '', false, true, now(), now()),
		    (13, 'default', 'org-13', 'Org 13', '', true, true, now(), now());
		INSERT INTO users VALUES (5, 4, 'review-owner', true, 'review-tenant'),
		    (8, NULL, 'review-owner', true, 'other'), (9, 4, 'suspended', false, 'review-tenant'),
		    (10, NULL, 'fallback', true, 'review-tenant'), (11, 12, 'wrong-org', true, 'review-tenant'),
		    (14, 13, 'default-disabled', false, 'default');
		INSERT INTO applications VALUES (6, true, '["tenant-denied","org-denied","user-denied","allowed"]');
	`); err != nil {
		t.Fatal(err)
	}
	checker := modelpolicy.New(pool)
	if err := checker.ReloadAll(ctx); err != nil {
		t.Fatal(err)
	}
	owner := "review-owner"
	key := &authentication.KeyInfo{TenantID: "review-tenant", OwnerUser: &owner, ApplicationID: 6}
	testScopedCatalog(t, checker, key)
	testOwnerAccess(t, ctx, checker)
	resolver := &reselectResolverStub{routable: map[string]bool{
		"tenant-denied": true, "org-denied": true, "user-denied": true, "app-denied": true, "allowed": true,
	}}
	h := &ChatHandler{provider: resolver, modelPolicy: checker}
	logCtx := &RequestLogContext{
		KeyInfo: key, IsAutoRequest: true,
		AutoReselectModels: []string{"tenant-denied", "org-denied"},
		AutoFallbackModels: []string{"user-denied", "app-denied", "allowed"},
	}
	result := h.autoRequestReselect(ctx, logCtx, "chosen", "smart", key.TenantID,
		[]byte(`{"model":"chosen","messages":[]}`))
	if !result.Switched || result.Model != "allowed" {
		t.Fatalf("reselected model = %q, want allowed", result.Model)
	}
	if !slices.Equal(resolver.asked, []string{"allowed"}) {
		t.Fatalf("provider resolution consulted %v, want only allowed", resolver.asked)
	}
}

type catalogPolicyVerifier struct {
	*modelsAuthStub
	key *authentication.KeyInfo
}

func (v catalogPolicyVerifier) Verify(context.Context, string) (*authentication.KeyInfo, error) {
	return v.key, nil
}

func testScopedCatalog(t *testing.T, checker *modelpolicy.Checker, key *authentication.KeyInfo) {
	t.Helper()
	h := newModelsHandlerForAuth(catalogPolicyVerifier{&modelsAuthStub{enabled: true}, key})
	h.SetModelPolicy(checker)
	h.rememberGoodEntries(modelsScopeAll, []modelEntry{{ID: "tenant-denied"}, {ID: "org-denied"}, {ID: "user-denied"}, {ID: "app-denied"}, {ID: "allowed"}})
	for _, gemini := range []bool{false, true} {
		w := httptest.NewRecorder()
		r := httptest.NewRequest("GET", "/v1/models?scope=all", nil)
		r.Header.Set("Authorization", "Bearer synthetic")
		if gemini {
			h.ServeGeminiModels(w, r)
		} else {
			h.ServeHTTP(w, r)
		}
		if w.Code != 200 || strings.Contains(w.Body.String(), "denied") || !strings.Contains(w.Body.String(), "allowed") {
			t.Fatalf("catalog gemini=%v status=%d body=%s", gemini, w.Code, w.Body.String())
		}
	}
	if saved, _ := h.lastGoodEntries(modelsScopeAll); len(saved) != 5 || saved[0].ID != "tenant-denied" {
		t.Fatal("per-key filtering mutated the shared catalog")
	}
}
